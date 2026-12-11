package httpapi

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"log"
	"net"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"time"

	"lazyfin/internal/agent"
	"lazyfin/internal/fx"
	"lazyfin/internal/review"
	"lazyfin/internal/store"
)

// AppVersion can be overridden at build time via -ldflags "-X lazyfin/internal/httpapi.AppVersion=vX.Y.Z".
var AppVersion = "0.3.0"

const (
	sessionCookieName = "lazyfin_session"
)

type ctxUserKey struct{}

type loginAttemptRecord struct {
	failures    int
	windowStart time.Time
	lockedUntil time.Time
}

type loginRateLimiter struct {
	mu      sync.Mutex
	entries map[string]*loginAttemptRecord
}

func newLoginRateLimiter() *loginRateLimiter {
	return &loginRateLimiter{entries: make(map[string]*loginAttemptRecord)}
}

func (l *loginRateLimiter) allow(ip string, now time.Time) (bool, time.Duration) {
	l.mu.Lock()
	defer l.mu.Unlock()
	rec, ok := l.entries[ip]
	if !ok {
		return true, 0
	}
	if now.Before(rec.lockedUntil) {
		return false, rec.lockedUntil.Sub(now)
	}
	if now.Sub(rec.windowStart) > 10*time.Minute {
		delete(l.entries, ip)
	}
	return true, 0
}

func (l *loginRateLimiter) recordFailure(ip string, now time.Time) {
	l.mu.Lock()
	defer l.mu.Unlock()
	if len(l.entries) > 2048 {
		for k, v := range l.entries {
			if now.Sub(v.windowStart) > 15*time.Minute && now.After(v.lockedUntil) {
				delete(l.entries, k)
			}
		}
	}
	rec, ok := l.entries[ip]
	if !ok || now.Sub(rec.windowStart) > 10*time.Minute {
		rec = &loginAttemptRecord{windowStart: now}
		l.entries[ip] = rec
	}
	rec.failures++
	if rec.failures >= 5 {
		shift := rec.failures - 5
		if shift > 4 {
			shift = 4
		}
		rec.lockedUntil = now.Add(time.Duration(15<<shift) * time.Second) // 15s, 30s, 60s, 120s, 240s
	}
}

func (l *loginRateLimiter) reset(ip string) {
	l.mu.Lock()
	defer l.mu.Unlock()
	delete(l.entries, ip)
}

func clientIP(r *http.Request) string {
	host, _, err := net.SplitHostPort(strings.TrimSpace(r.RemoteAddr))
	if err == nil && host != "" {
		return host
	}
	return strings.TrimSpace(r.RemoteAddr)
}

// Server exposes the LazyFin HTTP API and optional embedded static SPA.
type Server struct {
	store        *store.Store
	agent        *agent.Client
	fxFetcher    *fx.Fetcher
	staticFS     fs.FS
	mux          *http.ServeMux
	logger       *log.Logger
	loginLimiter *loginRateLimiter
	csrfCheck    bool
	authDisabled bool
}

// Options configures the HTTP server.
type Options struct {
	Store        *store.Store
	Agent        *agent.Client
	FXFetcher    *fx.Fetcher
	StaticFS     fs.FS
	Logger       *log.Logger
	CSRFCheck    bool
	AuthDisabled bool
}

// NewServer builds an HTTP handler with security, session auth & safe-logging middleware.
func NewServer(opts Options) *Server {
	l := opts.Logger
	if l == nil {
		l = log.New(os.Stdout, "[lazyfin] ", log.LstdFlags)
	}
	fetcher := opts.FXFetcher
	if fetcher == nil {
		fetcher = fx.NewFetcher()
	}
	s := &Server{
		store:        opts.Store,
		agent:        opts.Agent,
		fxFetcher:    fetcher,
		staticFS:     opts.StaticFS,
		mux:          http.NewServeMux(),
		logger:       l,
		loginLimiter: newLoginRateLimiter(),
		csrfCheck:    opts.CSRFCheck,
		authDisabled: opts.AuthDisabled,
	}
	s.registerRoutes()
	return s
}

func (s *Server) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	start := time.Now()
	sw := &statusWriter{ResponseWriter: w, status: http.StatusOK}

	// Standard security headers
	sw.Header().Set("X-Content-Type-Options", "nosniff")
	sw.Header().Set("X-Frame-Options", "DENY")
	sw.Header().Set("Referrer-Policy", "no-referrer")
	sw.Header().Set("Content-Security-Policy", "default-src 'self'; script-src 'self'; style-src 'self' 'unsafe-inline'; img-src 'self' data: blob:; font-src 'self' data:; connect-src 'self'; object-src 'none'; frame-ancestors 'none'; base-uri 'self'")

	// Same-origin / CSRF protection for all mutating API requests
	if s.csrfCheck && isWriteMethod(r.Method) && strings.HasPrefix(r.URL.Path, "/api/") {
		if err := verifySameOrigin(r); err != nil {
			writeError(sw, http.StatusForbidden, "跨站请求已被拦截："+err.Error())
			s.logRequest(r, sw.status, start)
			return
		}
	}

	// Session authentication for protected API routes
	if !s.authDisabled && strings.HasPrefix(r.URL.Path, "/api/") && !isPublicAPIRoute(r.URL.Path) {
		cookie, err := r.Cookie(sessionCookieName)
		if err != nil || strings.TrimSpace(cookie.Value) == "" {
			writeError(sw, http.StatusUnauthorized, "请先登录")
			s.logRequest(r, sw.status, start)
			return
		}
		user, err := s.store.ValidateSession(r.Context(), cookie.Value)
		if err != nil {
			writeError(sw, http.StatusUnauthorized, "登录已过期，请重新登录")
			s.logRequest(r, sw.status, start)
			return
		}
		r = r.WithContext(context.WithValue(r.Context(), ctxUserKey{}, user))
	}

	s.mux.ServeHTTP(sw, r)
	s.logRequest(r, sw.status, start)
}

func isPublicAPIRoute(path string) bool {
	return path == "/api/health" ||
		path == "/api/auth/me" ||
		path == "/api/auth/setup" ||
		path == "/api/auth/login"
}

func (s *Server) logRequest(r *http.Request, status int, start time.Time) {
	// Strictly log only method, path (without query params that might carry filters), status, and duration.
	// Never log request bodies, user quotes, financial figures, or API keys.
	s.logger.Printf("%s %s %d %dms", r.Method, r.URL.Path, status, time.Since(start).Milliseconds())
}

func (s *Server) registerRoutes() {
	s.mux.HandleFunc("GET /api/health", s.handleHealth)

	// Single-user authentication
	s.mux.HandleFunc("GET /api/auth/me", s.handleAuthMe)
	s.mux.HandleFunc("POST /api/auth/setup", s.handleAuthSetup)
	s.mux.HandleFunc("POST /api/auth/login", s.handleAuthLogin)
	s.mux.HandleFunc("POST /api/auth/logout", s.handleAuthLogout)
	s.mux.HandleFunc("PUT /api/auth/password", s.handleChangePassword)

	s.mux.HandleFunc("GET /api/overview", s.handleOverview)
	s.mux.HandleFunc("POST /api/settings/cloud-consent", s.handleCloudConsent)
	s.mux.HandleFunc("GET /api/settings/llm", s.handleGetLLMSettings)
	s.mux.HandleFunc("PUT /api/settings/llm", s.handleSaveLLMSettings)
	s.mux.HandleFunc("POST /api/settings/llm/test", s.handleTestLLM)

	s.mux.HandleFunc("POST /api/years", s.handleCreateYear)
	s.mux.HandleFunc("GET /api/years/{year}", s.handleGetYear)
	s.mux.HandleFunc("DELETE /api/years/{year}", s.handleDeleteYear)
	s.mux.HandleFunc("PUT /api/years/{year}/currency", s.handleUpdateYearCurrency)
	s.mux.HandleFunc("POST /api/years/{year}/archive", s.handleArchiveYear)
	s.mux.HandleFunc("POST /api/years/{year}/unarchive", s.handleUnarchiveYear)
	s.mux.HandleFunc("POST /api/years/{year}/discard-draft", s.handleDiscardDraft)
	s.mux.HandleFunc("PUT /api/years/{year}/notes", s.handleUpdateNotes)
	s.mux.HandleFunc("PUT /api/years/{year}/savings", s.handleUpdateSavings)

	s.mux.HandleFunc("POST /api/years/{year}/balances", s.handleUpsertBalance)
	s.mux.HandleFunc("PUT /api/years/{year}/balances/{id}/note", s.handleUpdateBalanceNote)
	s.mux.HandleFunc("DELETE /api/years/{year}/balances/{id}", s.handleDeleteBalance)
	s.mux.HandleFunc("POST /api/years/{year}/balances/confirm-carry-over", s.handleConfirmCarryOver)

	s.mux.HandleFunc("POST /api/years/{year}/cashflows", s.handleUpsertCashflow)
	s.mux.HandleFunc("POST /api/years/{year}/cashflows/copy-prior", s.handleCopyPriorCashflows)
	s.mux.HandleFunc("DELETE /api/years/{year}/cashflows/{id}", s.handleDeleteCashflow)

	s.mux.HandleFunc("PUT /api/years/{year}/fx", s.handleUpsertFX)
	s.mux.HandleFunc("POST /api/years/{year}/fx/sync", s.handleSyncFX)
	s.mux.HandleFunc("DELETE /api/years/{year}/fx/{currency}", s.handleDeleteFX)

	s.mux.HandleFunc("GET /api/years/{year}/chat", s.handleListChat)
	s.mux.HandleFunc("POST /api/years/{year}/chat/extract", s.handleChatExtract)
	s.mux.HandleFunc("POST /api/years/{year}/chat/stream", s.handleChatStream)
	s.mux.HandleFunc("POST /api/years/{year}/chat/{id}/dismiss", s.handleDismissChatTurn)
	s.mux.HandleFunc("POST /api/years/{year}/confirm", s.handleConfirmProposal)

	s.mux.HandleFunc("POST /api/pivot", s.handlePivot)

	s.mux.HandleFunc("GET /api/years/{year}/plan", s.handleGetPlan)
	s.mux.HandleFunc("PUT /api/years/{year}/plan", s.handleUpdatePlan)

	s.mux.HandleFunc("GET /api/export/ledger.csv", s.handleExportLedgerCSV)
	s.mux.HandleFunc("POST /api/export/pivot.csv", s.handleExportPivotCSV)

	s.mux.HandleFunc("POST /api/backup/export", s.handleBackupExport)
	s.mux.HandleFunc("POST /api/backup/restore", s.handleBackupRestore)

	if s.staticFS != nil {
		s.mux.Handle("/", s.spaHandler(s.staticFS))
	}
}

func (s *Server) handleHealth(w http.ResponseWriter, r *http.Request) {
	if err := s.store.Health(r.Context()); err != nil {
		writeJSON(w, http.StatusServiceUnavailable, map[string]any{
			"status": "degraded",
			"error":  "database unavailable",
		})
		return
	}
	// Never expose LLM endpoints, masked keys, models, or custom prompts on this unauthenticated endpoint.
	writeJSON(w, http.StatusOK, map[string]any{
		"status":  "ok",
		"version": AppVersion,
	})
}

func (s *Server) setSessionCookie(w http.ResponseWriter, r *http.Request, token string) {
	isHTTPS := r.TLS != nil || strings.EqualFold(strings.TrimSpace(r.Header.Get("X-Forwarded-Proto")), "https")
	http.SetCookie(w, &http.Cookie{
		Name:     sessionCookieName,
		Value:    token,
		Path:     "/",
		HttpOnly: true,
		SameSite: http.SameSiteLaxMode,
		Secure:   isHTTPS,
		MaxAge:   30 * 24 * 3600,
	})
}

func (s *Server) clearSessionCookie(w http.ResponseWriter, r *http.Request) {
	isHTTPS := r != nil && (r.TLS != nil || strings.EqualFold(strings.TrimSpace(r.Header.Get("X-Forwarded-Proto")), "https"))
	http.SetCookie(w, &http.Cookie{
		Name:     sessionCookieName,
		Value:    "",
		Path:     "/",
		HttpOnly: true,
		SameSite: http.SameSiteLaxMode,
		Secure:   isHTTPS,
		MaxAge:   -1,
	})
}

func (s *Server) handleAuthMe(w http.ResponseWriter, r *http.Request) {
	if s.authDisabled {
		writeJSON(w, http.StatusOK, map[string]any{
			"authenticated": true,
			"needs_setup":   false,
			"username":      "local",
		})
		return
	}
	hasUser, err := s.store.HasAnyUser(r.Context())
	if err != nil {
		writeStoreError(w, err)
		return
	}
	if !hasUser {
		writeJSON(w, http.StatusOK, map[string]any{
			"authenticated": false,
			"needs_setup":   true,
		})
		return
	}
	cookie, err := r.Cookie(sessionCookieName)
	if err == nil && strings.TrimSpace(cookie.Value) != "" {
		if u, err := s.store.ValidateSession(r.Context(), cookie.Value); err == nil {
			writeJSON(w, http.StatusOK, map[string]any{
				"authenticated": true,
				"needs_setup":   false,
				"username":      u.Username,
			})
			return
		}
	}
	writeJSON(w, http.StatusOK, map[string]any{
		"authenticated": false,
		"needs_setup":   false,
	})
}

func (s *Server) handleAuthSetup(w http.ResponseWriter, r *http.Request) {
	var body struct {
		Username string `json:"username"`
		Password string `json:"password"`
	}
	if err := decodeJSON(r, &body); err != nil {
		writeError(w, http.StatusBadRequest, err.Error())
		return
	}
	user, token, err := s.store.SetupSingleUser(r.Context(), body.Username, body.Password)
	if err != nil {
		if errors.Is(err, store.ErrAlreadyInitialized) {
			writeError(w, http.StatusConflict, "账户已初始化，请直接登录")
			return
		}
		writeStoreError(w, err)
		return
	}
	s.setSessionCookie(w, r, token)
	writeJSON(w, http.StatusOK, map[string]any{
		"authenticated": true,
		"needs_setup":   false,
		"username":      user.Username,
	})
}

func (s *Server) handleAuthLogin(w http.ResponseWriter, r *http.Request) {
	ip := clientIP(r)
	now := time.Now()
	if ok, retryAfter := s.loginLimiter.allow(ip, now); !ok {
		secs := int(retryAfter.Seconds()) + 1
		w.Header().Set("Retry-After", strconv.Itoa(secs))
		writeError(w, http.StatusTooManyRequests, fmt.Sprintf("登录尝试过于频繁，请 %d 秒后重试", secs))
		return
	}
	var body struct {
		Username string `json:"username"`
		Password string `json:"password"`
	}
	if err := decodeJSON(r, &body); err != nil {
		writeError(w, http.StatusBadRequest, err.Error())
		return
	}
	user, token, err := s.store.Login(r.Context(), body.Username, body.Password)
	if err != nil {
		if errors.Is(err, store.ErrInvalidCredentials) {
			s.loginLimiter.recordFailure(ip, time.Now())
			writeError(w, http.StatusUnauthorized, "用户名或密码错误")
			return
		}
		writeStoreError(w, err)
		return
	}
	s.loginLimiter.reset(ip)
	s.setSessionCookie(w, r, token)
	writeJSON(w, http.StatusOK, map[string]any{
		"authenticated": true,
		"needs_setup":   false,
		"username":      user.Username,
	})
}

func (s *Server) handleAuthLogout(w http.ResponseWriter, r *http.Request) {
	if cookie, err := r.Cookie(sessionCookieName); err == nil {
		_ = s.store.RevokeSession(r.Context(), cookie.Value)
	}
	s.clearSessionCookie(w, r)
	writeJSON(w, http.StatusOK, map[string]any{"logged_out": true})
}

func (s *Server) handleChangePassword(w http.ResponseWriter, r *http.Request) {
	u, ok := r.Context().Value(ctxUserKey{}).(store.AuthUser)
	if !ok {
		writeError(w, http.StatusUnauthorized, "请先登录")
		return
	}
	var body struct {
		CurrentPassword string `json:"current_password"`
		NewPassword     string `json:"new_password"`
	}
	if err := decodeJSON(r, &body); err != nil {
		writeError(w, http.StatusBadRequest, err.Error())
		return
	}
	token, err := s.store.ChangePassword(r.Context(), u.ID, body.CurrentPassword, body.NewPassword)
	if err != nil {
		if errors.Is(err, store.ErrInvalidCredentials) {
			writeError(w, http.StatusBadRequest, "当前密码不正确")
			return
		}
		writeStoreError(w, err)
		return
	}
	s.setSessionCookie(w, r, token)
	writeJSON(w, http.StatusOK, map[string]any{"updated": true})
}

func (s *Server) handleGetLLMSettings(w http.ResponseWriter, r *http.Request) {
	writeJSON(w, http.StatusOK, s.agent.Status(r.Context()))
}

func (s *Server) handleSaveLLMSettings(w http.ResponseWriter, r *http.Request) {
	var in store.LLMTeamConfigUpdateInput
	if err := decodeJSON(r, &in); err != nil {
		writeError(w, http.StatusBadRequest, err.Error())
		return
	}
	if _, err := s.store.SaveLLMTeamConfig(r.Context(), in); err != nil {
		writeStoreError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, s.agent.Status(r.Context()))
}

func (s *Server) handleTestLLM(w http.ResponseWriter, r *http.Request) {
	var body struct {
		Role string `json:"role"`
	}
	_ = decodeJSON(r, &body)
	res := s.agent.TestConnection(r.Context(), strings.TrimSpace(body.Role))
	writeJSON(w, http.StatusOK, res)
}

func (s *Server) handleOverview(w http.ResponseWriter, r *http.Request) {
	years, err := s.store.ListYearOverviews(r.Context())
	if err != nil {
		writeStoreError(w, err)
		return
	}
	accounts, err := s.store.ListAccounts(r.Context())
	if err != nil {
		writeStoreError(w, err)
		return
	}
	consentVal, _ := s.store.GetSetting(r.Context(), "cloud_llm_consent_ack")
	writeJSON(w, http.StatusOK, map[string]any{
		"years":                 years,
		"accounts":              accounts,
		"llm":                   s.agent.Status(r.Context()),
		"cloud_llm_consent_ack": consentVal == "1",
		"current_year":          time.Now().Year(),
	})
}

func (s *Server) handleCloudConsent(w http.ResponseWriter, r *http.Request) {
	if err := s.store.SetSetting(r.Context(), "cloud_llm_consent_ack", "1"); err != nil {
		writeStoreError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"acknowledged": true})
}

func (s *Server) handleCreateYear(w http.ResponseWriter, r *http.Request) {
	var body struct {
		Year           int    `json:"year"`
		ReportCurrency string `json:"report_currency"`
	}
	if err := decodeJSON(r, &body); err != nil {
		writeError(w, http.StatusBadRequest, err.Error())
		return
	}
	if body.Year == 0 {
		body.Year = time.Now().Year()
	}
	if body.ReportCurrency == "" {
		body.ReportCurrency = "CNY"
	}
	detail, err := s.store.EnsureYearArchive(r.Context(), body.Year, body.ReportCurrency)
	if err != nil {
		writeStoreError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, detail)
}

func (s *Server) handleGetYear(w http.ResponseWriter, r *http.Request) {
	year, err := parseYearParam(r)
	if err != nil {
		writeError(w, http.StatusBadRequest, "无效年份")
		return
	}
	versionID := strings.TrimSpace(r.URL.Query().Get("version_id"))
	detail, err := s.store.GetYearDetail(r.Context(), year, versionID)
	if err != nil {
		writeStoreError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, detail)
}

func (s *Server) handleArchiveYear(w http.ResponseWriter, r *http.Request) {
	year, err := parseYearParam(r)
	if err != nil {
		writeError(w, http.StatusBadRequest, "无效年份")
		return
	}
	detail, err := s.store.ArchiveYear(r.Context(), year)
	if err != nil {
		writeStoreError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, detail)
}

func (s *Server) handleUnarchiveYear(w http.ResponseWriter, r *http.Request) {
	year, err := parseYearParam(r)
	if err != nil {
		writeError(w, http.StatusBadRequest, "无效年份")
		return
	}
	detail, err := s.store.UnarchiveYear(r.Context(), year)
	if err != nil {
		writeStoreError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, detail)
}

func (s *Server) handleDeleteYear(w http.ResponseWriter, r *http.Request) {
	year, err := parseYearParam(r)
	if err != nil {
		writeError(w, http.StatusBadRequest, "无效年份")
		return
	}
	if err := s.store.DeleteYearArchive(r.Context(), year); err != nil {
		writeStoreError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"deleted": true, "year": year})
}

func (s *Server) handleUpdateYearCurrency(w http.ResponseWriter, r *http.Request) {
	year, err := parseYearParam(r)
	if err != nil {
		writeError(w, http.StatusBadRequest, "无效年份")
		return
	}
	var body struct {
		ReportCurrency string `json:"report_currency"`
	}
	if err := decodeJSON(r, &body); err != nil {
		writeError(w, http.StatusBadRequest, err.Error())
		return
	}
	detail, err := s.store.UpdateYearReportCurrency(r.Context(), year, body.ReportCurrency)
	if err != nil {
		writeStoreError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, detail)
}

func (s *Server) handleDiscardDraft(w http.ResponseWriter, r *http.Request) {
	year, err := parseYearParam(r)
	if err != nil {
		writeError(w, http.StatusBadRequest, "无效年份")
		return
	}
	detail, err := s.store.DiscardDraftVersion(r.Context(), year)
	if err != nil {
		writeStoreError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, detail)
}

func (s *Server) handleUpdateNotes(w http.ResponseWriter, r *http.Request) {
	year, err := parseYearParam(r)
	if err != nil {
		writeError(w, http.StatusBadRequest, "无效年份")
		return
	}
	var body struct {
		Notes string `json:"notes"`
	}
	if err := decodeJSON(r, &body); err != nil {
		writeError(w, http.StatusBadRequest, err.Error())
		return
	}
	detail, err := s.store.UpdateVersionNotes(r.Context(), year, body.Notes)
	if err != nil {
		writeStoreError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, detail)
}

func (s *Server) handleUpdateSavings(w http.ResponseWriter, r *http.Request) {
	year, err := parseYearParam(r)
	if err != nil {
		writeError(w, http.StatusBadRequest, "无效年份")
		return
	}
	var body struct {
		Clear       bool   `json:"clear"`
		Amount      string `json:"amount"`
		AmountMinor *int64 `json:"amount_minor"`
		Currency    string `json:"currency"`
		IsEstimated bool   `json:"is_estimated"`
		SourceQuote string `json:"source_quote"`
	}
	if err := decodeJSON(r, &body); err != nil {
		writeError(w, http.StatusBadRequest, err.Error())
		return
	}
	in := store.SavingsUpdateInput{
		Clear:       body.Clear,
		AmountMinor: body.AmountMinor,
		Currency:    body.Currency,
		IsEstimated: body.IsEstimated,
		SourceQuote: body.SourceQuote,
	}
	if !body.Clear && in.AmountMinor == nil && strings.TrimSpace(body.Amount) != "" {
		curr := review.NormalizeCurrency(body.Currency)
		minor, err := review.ParseDecimalToMinor(body.Amount, curr)
		if err != nil {
			writeError(w, http.StatusBadRequest, "金额格式无效")
			return
		}
		in.AmountMinor = &minor
	}
	detail, err := s.store.UpdateSelfReportedSavings(r.Context(), year, in)
	if err != nil {
		writeStoreError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, detail)
}

func (s *Server) handleUpsertBalance(w http.ResponseWriter, r *http.Request) {
	year, err := parseYearParam(r)
	if err != nil {
		writeError(w, http.StatusBadRequest, "无效年份")
		return
	}
	var body struct {
		store.BalanceUpsertInput
		Amount string `json:"amount,omitempty"`
	}
	if err := decodeJSON(r, &body); err != nil {
		writeError(w, http.StatusBadRequest, err.Error())
		return
	}
	in := body.BalanceUpsertInput
	if strings.TrimSpace(body.Amount) != "" {
		curr := review.NormalizeCurrency(in.Currency)
		minor, err := review.ParseDecimalToMinor(body.Amount, curr)
		if err != nil {
			writeError(w, http.StatusBadRequest, "余额格式无效")
			return
		}
		in.AmountMinor = minor
	}
	detail, err := s.store.UpsertBalanceItem(r.Context(), year, in)
	if err != nil {
		writeStoreError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, detail)
}

func (s *Server) handleUpdateBalanceNote(w http.ResponseWriter, r *http.Request) {
	year, err := parseYearParam(r)
	if err != nil {
		writeError(w, http.StatusBadRequest, "无效年份")
		return
	}
	id := strings.TrimSpace(r.PathValue("id"))
	if id == "" {
		writeError(w, http.StatusBadRequest, "缺少余额项 ID")
		return
	}
	var body struct {
		Note string `json:"note"`
	}
	if err := decodeJSON(r, &body); err != nil {
		writeError(w, http.StatusBadRequest, err.Error())
		return
	}
	detail, err := s.store.UpdateBalanceNote(r.Context(), year, id, body.Note)
	if err != nil {
		writeStoreError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, detail)
}

func (s *Server) handleDeleteBalance(w http.ResponseWriter, r *http.Request) {
	year, err := parseYearParam(r)
	if err != nil {
		writeError(w, http.StatusBadRequest, "无效年份")
		return
	}
	id := r.PathValue("id")
	detail, err := s.store.DeleteBalanceItem(r.Context(), year, id)
	if err != nil {
		writeStoreError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, detail)
}

func (s *Server) handleConfirmCarryOver(w http.ResponseWriter, r *http.Request) {
	year, err := parseYearParam(r)
	if err != nil {
		writeError(w, http.StatusBadRequest, "无效年份")
		return
	}
	var body struct {
		ItemIDs []string `json:"item_ids"`
	}
	// Empty body allowed (confirms all remaining)
	_ = decodeJSON(r, &body)
	detail, err := s.store.ConfirmCarryOverItems(r.Context(), year, body.ItemIDs)
	if err != nil {
		writeStoreError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, detail)
}

func (s *Server) handleUpsertCashflow(w http.ResponseWriter, r *http.Request) {
	year, err := parseYearParam(r)
	if err != nil {
		writeError(w, http.StatusBadRequest, "无效年份")
		return
	}
	var body struct {
		store.CashflowUpsertInput
		Amount        string `json:"amount,omitempty"`
		MonthlyAmount string `json:"monthly_amount,omitempty"`
	}
	if err := decodeJSON(r, &body); err != nil {
		writeError(w, http.StatusBadRequest, err.Error())
		return
	}
	in := body.CashflowUpsertInput
	curr := review.NormalizeCurrency(in.Currency)
	if strings.TrimSpace(body.MonthlyAmount) != "" {
		mm, err := review.ParseDecimalToMinor(body.MonthlyAmount, curr)
		if err != nil {
			writeError(w, http.StatusBadRequest, "月度金额格式无效")
			return
		}
		in.MonthlyAmountMinor = &mm
	}
	if strings.TrimSpace(body.Amount) != "" {
		am, err := review.ParseDecimalToMinor(body.Amount, curr)
		if err != nil {
			writeError(w, http.StatusBadRequest, "金额格式无效")
			return
		}
		in.AmountMinor = am
	}
	detail, err := s.store.UpsertCashflowItem(r.Context(), year, in)
	if err != nil {
		writeStoreError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, detail)
}

func (s *Server) handleCopyPriorCashflows(w http.ResponseWriter, r *http.Request) {
	year, err := parseYearParam(r)
	if err != nil {
		writeError(w, http.StatusBadRequest, "无效年份")
		return
	}
	detail, copied, err := s.store.CopyPriorRecurringCashflows(r.Context(), year)
	if err != nil {
		writeStoreError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{
		"detail": detail,
		"copied": copied,
	})
}

func (s *Server) handleDeleteCashflow(w http.ResponseWriter, r *http.Request) {
	year, err := parseYearParam(r)
	if err != nil {
		writeError(w, http.StatusBadRequest, "无效年份")
		return
	}
	id := r.PathValue("id")
	detail, err := s.store.DeleteCashflowItem(r.Context(), year, id)
	if err != nil {
		writeStoreError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, detail)
}

func (s *Server) handleUpsertFX(w http.ResponseWriter, r *http.Request) {
	year, err := parseYearParam(r)
	if err != nil {
		writeError(w, http.StatusBadRequest, "无效年份")
		return
	}
	var body struct {
		FromCurrency string `json:"from_currency"`
		ToCurrency   string `json:"to_currency"`
		Rate         string `json:"rate"`
		RateMicro    int64  `json:"rate_micro"`
		RateDate     string `json:"rate_date"`
		Source       string `json:"source"`
	}
	if err := decodeJSON(r, &body); err != nil {
		writeError(w, http.StatusBadRequest, err.Error())
		return
	}
	rm := body.RateMicro
	if rm <= 0 && strings.TrimSpace(body.Rate) != "" {
		parsed, err := review.ParseRateToMicro(body.Rate)
		if err != nil {
			writeError(w, http.StatusBadRequest, "汇率格式无效，请输入大于 0 的数字")
			return
		}
		rm = parsed
	}
	detail, err := s.store.UpsertFXRate(r.Context(), year, store.FXRateInput{
		FromCurrency: body.FromCurrency,
		ToCurrency:   body.ToCurrency,
		RateMicro:    rm,
		RateDate:     body.RateDate,
		Source:       body.Source,
	})
	if err != nil {
		writeStoreError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, detail)
}

func (s *Server) handleSyncFX(w http.ResponseWriter, r *http.Request) {
	year, err := parseYearParam(r)
	if err != nil {
		writeError(w, http.StatusBadRequest, "无效年份")
		return
	}
	var body struct {
		Currencies []string `json:"currencies"`
		Date       string   `json:"date"`
		Mode       string   `json:"mode"` // auto (default: historical YYYY-12-31 for past years) | latest
	}
	_ = decodeJSON(r, &body)

	detail, err := s.store.GetYearDetail(r.Context(), year, "")
	if err != nil {
		writeStoreError(w, err)
		return
	}
	reportCurr := review.NormalizeCurrency(detail.Version.ReportCurrency)

	// Collect all foreign currencies referenced in this year + any explicitly requested ones
	currSet := make(map[string]bool)
	for _, c := range body.Currencies {
		nc := review.NormalizeCurrency(c)
		if nc != "" && nc != reportCurr {
			currSet[nc] = true
		}
	}
	for _, b := range detail.Balances {
		nc := review.NormalizeCurrency(b.Currency)
		if nc != "" && nc != reportCurr {
			currSet[nc] = true
		}
	}
	for _, cf := range detail.Cashflows {
		nc := review.NormalizeCurrency(cf.Currency)
		if nc != "" && nc != reportCurr {
			currSet[nc] = true
		}
	}
	for _, existing := range detail.FXRates {
		nc := review.NormalizeCurrency(existing.FromCurrency)
		if nc != "" && nc != reportCurr {
			currSet[nc] = true
		}
	}
	if detail.Version.SelfReportedSavingsCurrency != "" {
		nc := review.NormalizeCurrency(detail.Version.SelfReportedSavingsCurrency)
		if nc != "" && nc != reportCurr {
			currSet[nc] = true
		}
	}
	// If no foreign currency exists yet, sync common major pairs (USD, HKD, EUR, JPY)
	if len(currSet) == 0 {
		for _, def := range []string{"USD", "HKD", "EUR", "JPY"} {
			if def != reportCurr {
				currSet[def] = true
			}
		}
	}

	targets := make([]string, 0, len(currSet))
	for c := range currSet {
		targets = append(targets, c)
	}

	var fetched map[string]fx.FetchedRate
	var missing []string
	historical := false
	switch {
	case strings.TrimSpace(body.Date) != "":
		historical = true
		fetched, missing, err = s.fxFetcher.FetchRatesForDate(r.Context(), strings.TrimSpace(body.Date), reportCurr, targets)
	case strings.EqualFold(strings.TrimSpace(body.Mode), "latest"):
		fetched, missing, err = s.fxFetcher.FetchLatestRates(r.Context(), reportCurr, targets)
	default:
		historical = year < time.Now().Year()
		fetched, missing, err = s.fxFetcher.FetchRatesForYear(r.Context(), year, reportCurr, targets)
	}
	if err != nil {
		writeError(w, http.StatusBadGateway, err.Error())
		return
	}

	updatedList := make([]fx.FetchedRate, 0, len(fetched))
	batchInputs := make([]store.FXRateInput, 0, len(fetched))
	for _, fr := range fetched {
		batchInputs = append(batchInputs, store.FXRateInput{
			FromCurrency: fr.FromCurrency,
			ToCurrency:   fr.ToCurrency,
			RateMicro:    fr.RateMicro,
			RateDate:     fr.RateDate,
			Source:       fr.Source,
		})
		updatedList = append(updatedList, fr)
	}
	if len(batchInputs) > 0 {
		updated, err := s.store.UpsertFXRates(r.Context(), year, batchInputs)
		if err != nil {
			writeStoreError(w, err)
			return
		}
		detail = updated
	}

	writeJSON(w, http.StatusOK, map[string]any{
		"detail":     detail,
		"updated":    updatedList,
		"missing":    missing,
		"historical": historical,
	})
}

func (s *Server) handleDeleteFX(w http.ResponseWriter, r *http.Request) {
	year, err := parseYearParam(r)
	if err != nil {
		writeError(w, http.StatusBadRequest, "无效年份")
		return
	}
	curr := r.PathValue("currency")
	detail, err := s.store.DeleteFXRate(r.Context(), year, curr)
	if err != nil {
		writeStoreError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, detail)
}

func (s *Server) handleListChat(w http.ResponseWriter, r *http.Request) {
	year, err := parseYearParam(r)
	if err != nil {
		writeError(w, http.StatusBadRequest, "无效年份")
		return
	}
	turns, err := s.store.ListChatTurns(r.Context(), year)
	if err != nil {
		writeStoreError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{
		"turns": turns,
		"llm":   s.agent.Status(r.Context()),
	})
}

func (s *Server) buildExtractContext(ctx context.Context, year int, detail store.YearDetailResponse) agent.ExtractContext {
	reportCurr := review.NormalizeCurrency(detail.Version.ReportCurrency)

	refs := make([]agent.CompactBalanceRef, 0, len(detail.Balances))
	for _, b := range detail.Balances {
		if b.SourceType == review.SourceDerivedRemainder {
			continue
		}
		parentID := ""
		if b.ParentItemID != nil {
			parentID = *b.ParentItemID
		}
		refs = append(refs, agent.CompactBalanceRef{
			ItemID:          b.ID,
			AccountID:       b.AccountID,
			ParentItemID:    parentID,
			DisplayName:     b.DisplayName,
			Platform:        b.Platform,
			ItemType:        b.ItemType,
			Category:        b.Category,
			Market:          b.Market,
			Amount:          review.FormatMinorPlain(b.AmountMinor, b.Currency),
			Currency:        b.Currency,
			ValuationDate:   b.ValuationDate,
			CarriedFromYear: b.CarriedFromYear,
			Confirmed:       b.ConfirmedAt != nil,
			IncludeInTotal:  b.IncludeInTotal,
			Note:            truncateRunes(b.Note, 160),
		})
	}
	cfRefs := make([]agent.CompactCashflowRef, 0, len(detail.Cashflows))
	for _, cf := range detail.Cashflows {
		cfRefs = append(cfRefs, agent.CompactCashflowRef{
			ID:        cf.ID,
			Direction: cf.Direction,
			Category:  cf.Category,
			Name:      cf.Name,
			Amount:    review.FormatMinorPlain(cf.AmountMinor, cf.Currency),
			Currency:  cf.Currency,
		})
	}
	var savRef *agent.CompactSavingsRef
	if detail.Version.SelfReportedSavingsMinor != nil {
		scurr := review.NormalizeCurrency(detail.Version.SelfReportedSavingsCurrency)
		savRef = &agent.CompactSavingsRef{
			Amount:      review.FormatMinorPlain(*detail.Version.SelfReportedSavingsMinor, scurr),
			Currency:    scurr,
			IsEstimated: detail.Version.SelfReportedSavingsEstimated,
		}
	}
	fxCurrs := make([]string, 0, len(detail.FXRates))
	for _, fxRate := range detail.FXRates {
		fxCurrs = append(fxCurrs, fxRate.FromCurrency)
	}

	var sumRef *agent.CompactSummaryRef
	if detail.Summary.HasBalances || len(detail.Cashflows) > 0 || strings.TrimSpace(detail.Version.Notes) != "" || detail.PriorPlanComparison != nil {
		catNotes := make([]string, 0, len(detail.Summary.Categories))
		for _, c := range detail.Summary.Categories {
			catNotes = append(catNotes, fmt.Sprintf("%s:%s %s", c.Label, review.FormatMinorPlain(c.TotalMinor, reportCurr), reportCurr))
		}
		yoyNote := ""
		if detail.Summary.YoY.HasPrior {
			if detail.Summary.YoY.Comparable && detail.Summary.YoY.DeltaMinor != nil {
				yoyNote = fmt.Sprintf("较 %d 年净资产变化 %s %s", detail.Summary.YoY.PriorYear, review.FormatMinorPlain(*detail.Summary.YoY.DeltaMinor, reportCurr), reportCurr)
			} else if detail.Summary.YoY.RawDeltaMinor != nil {
				yoyNote = fmt.Sprintf("较 %d 年账面变化 %s %s（口径变动）", detail.Summary.YoY.PriorYear, review.FormatMinorPlain(*detail.Summary.YoY.RawDeltaMinor, reportCurr), reportCurr)
			}
		}
		var totalInc, totalExp, derivedSav string
		if detail.Summary.Savings.HasIncome {
			totalInc = review.FormatMinorPlain(detail.Summary.Savings.TotalIncomeMinor, reportCurr) + " " + reportCurr
		}
		if detail.Summary.Savings.HasExpense {
			totalExp = review.FormatMinorPlain(detail.Summary.Savings.TotalExpenseMinor, reportCurr) + " " + reportCurr
		}
		if detail.Summary.Savings.DerivedMinor != nil {
			derivedSav = review.FormatMinorPlain(*detail.Summary.Savings.DerivedMinor, reportCurr) + " " + reportCurr
		}
		priorPlanNote := ""
		if pp := detail.PriorPlanComparison; pp != nil {
			pCurr := pp.PlanCurrency
			if pCurr == "" {
				pCurr = reportCurr
			}
			plannedCash := "未估算"
			if pp.PlannedEndingCashMinor != nil {
				plannedCash = review.FormatMinorPlain(*pp.PlannedEndingCashMinor, pCurr) + " " + pCurr
			}
			priorPlanNote = fmt.Sprintf("%d年选用「%s」（预计期末现金 %s，实际现金 %s %s，理由：%s）",
				pp.PlanYear, pp.SelectedScenarioName, plannedCash,
				review.FormatMinorPlain(pp.ActualEndingCashMinor, reportCurr), reportCurr, truncateRunes(pp.DecisionReason, 80))
		}
		nextPlanNote := ""
		if pc, pErr := s.store.GetPlanIfExists(ctx, year); pErr == nil && pc != nil {
			pCurr := pc.Plan.ReportCurrency
			if pCurr == "" {
				pCurr = reportCurr
			}
			parts := []string{fmt.Sprintf("目标%d年，期初现金 %s %s", pc.Plan.TargetYear, review.FormatMinorPlain(pc.Plan.OpeningCashMinor, pCurr), pCurr)}
			if pc.Plan.ExpectedIncomeMinor != nil {
				parts = append(parts, "预计收入 "+review.FormatMinorPlain(*pc.Plan.ExpectedIncomeMinor, pCurr))
			}
			if pc.Plan.LivingAndInsuranceMinor != nil {
				parts = append(parts, "生活及保费 "+review.FormatMinorPlain(*pc.Plan.LivingAndInsuranceMinor, pCurr))
			}
			if pc.Plan.RegularDebtServiceMinor > 0 {
				parts = append(parts, "常规还贷 "+review.FormatMinorPlain(pc.Plan.RegularDebtServiceMinor, pCurr))
			}
			if pc.Plan.SelectedScenarioID != nil {
				for _, sc := range pc.Scenarios {
					if sc.Scenario.ID == *pc.Plan.SelectedScenarioID {
						scDesc := fmt.Sprintf("已选方案「%s」（新增投资 %s，额外还本 %s", sc.Scenario.Name,
							review.FormatMinorPlain(sc.Scenario.NewInvestmentMinor, pCurr),
							review.FormatMinorPlain(sc.Scenario.ExtraDebtRepayMinor, pCurr))
						if sc.ProjectedEndingCashMinor != nil {
							scDesc += "，预计期末现金 " + review.FormatMinorPlain(*sc.ProjectedEndingCashMinor, pCurr)
						}
						scDesc += "）"
						parts = append(parts, scDesc)
						break
					}
				}
			}
			nextPlanNote = strings.Join(parts, "，")
		}
		var longTermDebtStr, liquidNetWorthStr string
		if detail.Summary.LongTermLiabilitiesMinor > 0 {
			longTermDebtStr = review.FormatMinorPlain(detail.Summary.LongTermLiabilitiesMinor, reportCurr) + " " + reportCurr
			liquidNetWorthStr = review.FormatMinorPlain(detail.Summary.LiquidNetWorthMinor, reportCurr) + " " + reportCurr
		}
		sumRef = &agent.CompactSummaryRef{
			TotalAssets:         review.FormatMinorPlain(detail.Summary.TotalAssetsMinor, reportCurr) + " " + reportCurr,
			TotalLiabilities:    review.FormatMinorPlain(detail.Summary.TotalLiabilitiesMinor, reportCurr) + " " + reportCurr,
			LongTermLiabilities: longTermDebtStr,
			NetWorth:            review.FormatMinorPlain(detail.Summary.NetWorthMinor, reportCurr) + " " + reportCurr,
			LiquidNetWorth:      liquidNetWorthStr,
			ConfirmedCash:       review.FormatMinorPlain(detail.Summary.ConfirmedCashMinor, reportCurr) + " " + reportCurr,
			TotalIncome:      totalInc,
			TotalExpense:     totalExp,
			DerivedSavings:   derivedSav,
			IsPartial:        detail.Summary.IsPartial,
			EstimatedCount:   detail.Summary.EstimatedCount,
			MissingFX:        detail.Summary.MissingFXCurrencies,
			Categories:       catNotes,
			YoYNote:          yoyNote,
			PriorPlanNote:    priorPlanNote,
			NextYearPlanNote: nextPlanNote,
			Notes:            truncateRunes(detail.Version.Notes, 240),
		}
	}

	var pendingTurns []agent.CompactPendingTurn
	var recentHistory []agent.CompactHistoryTurn
	if turns, tErr := s.store.ListChatTurns(ctx, year); tErr == nil {
		// Last 3 dialogue turns with the decision role for conversational continuity
		histStart := 0
		if len(turns) > 3 {
			histStart = len(turns) - 3
		}
		for _, ht := range turns[histStart:] {
			recentHistory = append(recentHistory, agent.CompactHistoryTurn{
				UserMessage:   ht.UserMessage,
				DecisionReply: ht.AssistantReply,
				Status:        ht.Status,
			})
		}

		var pending []store.ChatTurn
		for _, t := range turns {
			if t.Status == "pending" {
				pending = append(pending, t)
			}
		}
		if len(pending) > 2 {
			pending = pending[len(pending)-2:]
		}
		for _, pt := range pending {
			var p agent.DraftProposal
			_ = json.Unmarshal(pt.ProposalJSON, &p)
			var opSums []string
			for _, op := range p.Operations {
				if op.Summary != "" {
					opSums = append(opSums, op.Summary)
				}
			}
			var qPrompts []string
			for _, q := range p.Questions {
				if q.Prompt != "" {
					qPrompts = append(qPrompts, q.Prompt)
				}
			}
			pendingTurns = append(pendingTurns, agent.CompactPendingTurn{
				UserMessage:    pt.UserMessage,
				AssistantReply: pt.AssistantReply,
				PendingSummary: opSums,
				AskedQuestions: qPrompts,
			})
		}
	}

	return agent.ExtractContext{
		Year:                 year,
		VersionID:            detail.Version.ID,
		Revision:             detail.Version.Revision,
		ReportCurrency:       detail.Version.ReportCurrency,
		Today:                time.Now().Format("2006-01-02"),
		Summary:              sumRef,
		ExistingBalances:     refs,
		ExistingCashflows:    cfRefs,
		SelfReportedSavings:  savRef,
		ExistingFXCurrencies: fxCurrs,
		RecentPendingTurns:   pendingTurns,
		RecentHistory:        recentHistory,
	}
}

func (s *Server) handleChatExtract(w http.ResponseWriter, r *http.Request) {
	year, err := parseYearParam(r)
	if err != nil {
		writeError(w, http.StatusBadRequest, "无效年份")
		return
	}
	var body struct {
		Message string `json:"message"`
		Mode    string `json:"mode"` // team (default) | fast
	}
	if err := decodeJSON(r, &body); err != nil {
		writeError(w, http.StatusBadRequest, err.Error())
		return
	}
	msg := strings.TrimSpace(body.Message)
	if msg == "" {
		writeError(w, http.StatusBadRequest, "请输入本轮复盘内容")
		return
	}

	detail, err := s.store.GetYearDetail(r.Context(), year, "")
	if err != nil {
		writeStoreError(w, err)
		return
	}

	ec := s.buildExtractContext(r.Context(), year, detail)
	opts := agent.TurnOptions{FastMode: strings.EqualFold(strings.TrimSpace(body.Mode), "fast")}

	proposal, err := s.agent.RunTeamTurnWithOptions(r.Context(), msg, ec, opts, nil)
	if err != nil {
		if errors.Is(err, agent.ErrNotConfigured) {
			writeError(w, http.StatusServiceUnavailable, "尚未配置 Agent 团队模型，请点击右上角「Agent 配置」在页面中配置后使用；手工复盘、透视与规划可离线照常使用。")
			return
		}
		writeError(w, http.StatusBadGateway, err.Error())
		return
	}

	turn, err := s.store.SaveChatTurn(r.Context(), year, msg, proposal.AssistantReply, proposal)
	if err != nil {
		writeStoreError(w, err)
		return
	}

	writeJSON(w, http.StatusOK, map[string]any{
		"turn":     turn,
		"proposal": proposal,
	})
}

func (s *Server) handleChatStream(w http.ResponseWriter, r *http.Request) {
	year, err := parseYearParam(r)
	if err != nil {
		writeError(w, http.StatusBadRequest, "无效年份")
		return
	}
	var body struct {
		Message string `json:"message"`
		Mode    string `json:"mode"` // team (default) | fast
	}
	if err := decodeJSON(r, &body); err != nil {
		writeError(w, http.StatusBadRequest, err.Error())
		return
	}
	msg := strings.TrimSpace(body.Message)
	if msg == "" {
		writeError(w, http.StatusBadRequest, "请输入本轮复盘内容")
		return
	}

	detail, err := s.store.GetYearDetail(r.Context(), year, "")
	if err != nil {
		writeStoreError(w, err)
		return
	}

	if !s.agent.Status(r.Context()).Configured {
		writeError(w, http.StatusServiceUnavailable, "尚未配置 Agent 团队模型，请先在设置中配置决策角色端点与模型名称。")
		return
	}

	ec := s.buildExtractContext(r.Context(), year, detail)
	opts := agent.TurnOptions{FastMode: strings.EqualFold(strings.TrimSpace(body.Mode), "fast")}

	// Lift server WriteTimeout on this SSE stream so slow multi-role reasoning turns are never cut short mid-discussion.
	rc := http.NewResponseController(w)
	_ = rc.SetWriteDeadline(time.Time{})

	flusher, _ := w.(http.Flusher)
	w.Header().Set("Content-Type", "text/event-stream; charset=utf-8")
	w.Header().Set("Cache-Control", "no-cache")
	w.Header().Set("Connection", "keep-alive")
	w.Header().Set("X-Accel-Buffering", "no")
	w.WriteHeader(http.StatusOK)

	var writeMu sync.Mutex
	writeSSE := func(eventName string, payload any) {
		b, err := json.Marshal(payload)
		if err != nil {
			return
		}
		writeMu.Lock()
		_, _ = fmt.Fprintf(w, "event: %s\ndata: %s\n\n", eventName, string(b))
		if flusher != nil {
			flusher.Flush()
		}
		writeMu.Unlock()
	}

	// Periodic SSE keepalive comments prevent Nginx / NAS reverse proxies from dropping long-running LLM turns.
	keepaliveDone := make(chan struct{})
	go func() {
		ticker := time.NewTicker(15 * time.Second)
		defer ticker.Stop()
		for {
			select {
			case <-ticker.C:
				writeMu.Lock()
				_, _ = io.WriteString(w, ": keepalive\n\n")
				if flusher != nil {
					flusher.Flush()
				}
				writeMu.Unlock()
			case <-keepaliveDone:
				return
			case <-r.Context().Done():
				return
			}
		}
	}()

	proposal, err := s.agent.RunTeamTurnWithOptions(r.Context(), msg, ec, opts, func(ev agent.TeamEvent) {
		writeSSE(ev.Type, ev)
	})
	close(keepaliveDone)
	if err != nil {
		writeSSE("error", map[string]string{"error": err.Error()})
		return
	}

	// Persist with a short detached context so a last-millisecond client tab close never loses the completed turn.
	saveCtx, saveCancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer saveCancel()
	turn, err := s.store.SaveChatTurn(saveCtx, year, msg, proposal.AssistantReply, proposal)
	if err != nil {
		writeSSE("error", map[string]string{"error": "保存本轮对话失败"})
		return
	}

	writeSSE("done", map[string]any{
		"turn":     turn,
		"proposal": proposal,
	})
}

func (s *Server) handleDismissChatTurn(w http.ResponseWriter, r *http.Request) {
	year, err := parseYearParam(r)
	if err != nil {
		writeError(w, http.StatusBadRequest, "无效年份")
		return
	}
	id := r.PathValue("id")
	if err := s.store.DismissChatTurn(r.Context(), year, id); err != nil {
		writeStoreError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"dismissed": true})
}

func (s *Server) handleConfirmProposal(w http.ResponseWriter, r *http.Request) {
	year, err := parseYearParam(r)
	if err != nil {
		writeError(w, http.StatusBadRequest, "无效年份")
		return
	}
	var req store.ConfirmRequest
	if err := decodeJSON(r, &req); err != nil {
		writeError(w, http.StatusBadRequest, err.Error())
		return
	}
	resp, err := s.store.ConfirmProposal(r.Context(), year, req)
	if err != nil {
		writeStoreError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, resp)
}

func (s *Server) handlePivot(w http.ResponseWriter, r *http.Request) {
	var req review.PivotRequest
	if err := decodeJSON(r, &req); err != nil {
		writeError(w, http.StatusBadRequest, err.Error())
		return
	}
	datasets, err := s.store.ListAllDatasets(r.Context(), req.Years)
	if err != nil {
		writeStoreError(w, err)
		return
	}
	res := review.ComputePivot(req, datasets)
	writeJSON(w, http.StatusOK, res)
}

func (s *Server) handleGetPlan(w http.ResponseWriter, r *http.Request) {
	year, err := parseYearParam(r)
	if err != nil {
		writeError(w, http.StatusBadRequest, "无效年份")
		return
	}
	planCalc, err := s.store.GetOrCreatePlan(r.Context(), year)
	if err != nil {
		writeStoreError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, planCalc)
}

func (s *Server) handleUpdatePlan(w http.ResponseWriter, r *http.Request) {
	year, err := parseYearParam(r)
	if err != nil {
		writeError(w, http.StatusBadRequest, "无效年份")
		return
	}
	var in store.PlanUpdateInput
	if err := decodeJSON(r, &in); err != nil {
		writeError(w, http.StatusBadRequest, err.Error())
		return
	}
	planCalc, err := s.store.UpdatePlan(r.Context(), year, in)
	if err != nil {
		writeStoreError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, planCalc)
}

func (s *Server) handleExportLedgerCSV(w http.ResponseWriter, r *http.Request) {
	var years []int
	if raw := strings.TrimSpace(r.URL.Query().Get("years")); raw != "" {
		for _, part := range strings.Split(raw, ",") {
			if y, err := strconv.Atoi(strings.TrimSpace(part)); err == nil {
				years = append(years, y)
			}
		}
	}
	datasets, err := s.store.ListAllDatasets(r.Context(), years)
	if err != nil {
		writeStoreError(w, err)
		return
	}
	data, err := review.ExportLedgerCSV(datasets)
	if err != nil {
		writeError(w, http.StatusInternalServerError, "导出底表失败")
		return
	}
	filename := fmt.Sprintf("lazyfin-ledger-%s.csv", time.Now().Format("20060102"))
	w.Header().Set("Content-Type", "text/csv; charset=utf-8")
	w.Header().Set("Content-Disposition", fmt.Sprintf(`attachment; filename="%s"`, filename))
	w.WriteHeader(http.StatusOK)
	_, _ = w.Write(data)
}

func (s *Server) handleExportPivotCSV(w http.ResponseWriter, r *http.Request) {
	var req review.PivotRequest
	if err := decodeJSON(r, &req); err != nil {
		writeError(w, http.StatusBadRequest, err.Error())
		return
	}
	datasets, err := s.store.ListAllDatasets(r.Context(), req.Years)
	if err != nil {
		writeStoreError(w, err)
		return
	}
	pivot := review.ComputePivot(req, datasets)
	data, err := review.ExportPivotCSV(pivot)
	if err != nil {
		writeError(w, http.StatusInternalServerError, "导出透视表失败")
		return
	}
	filename := fmt.Sprintf("lazyfin-pivot-%s.csv", time.Now().Format("20060102"))
	w.Header().Set("Content-Type", "text/csv; charset=utf-8")
	w.Header().Set("Content-Disposition", fmt.Sprintf(`attachment; filename="%s"`, filename))
	w.WriteHeader(http.StatusOK)
	_, _ = w.Write(data)
}

func (s *Server) handleBackupExport(w http.ResponseWriter, r *http.Request) {
	tmpFile, err := os.CreateTemp("", "lazyfin-backup-*.db")
	if err != nil {
		writeError(w, http.StatusInternalServerError, "创建临时备份文件失败")
		return
	}
	tmpPath := tmpFile.Name()
	_ = tmpFile.Close()
	defer os.Remove(tmpPath)

	if err := s.store.BackupToFile(r.Context(), tmpPath); err != nil {
		writeError(w, http.StatusInternalServerError, "生成一致性备份失败")
		return
	}

	f, err := os.Open(tmpPath)
	if err != nil {
		writeError(w, http.StatusInternalServerError, "读取备份文件失败")
		return
	}
	defer f.Close()

	filename := fmt.Sprintf("lazyfin-backup-%s.db", time.Now().Format("20060102-150405"))
	w.Header().Set("Content-Type", "application/vnd.sqlite3")
	w.Header().Set("Content-Disposition", fmt.Sprintf(`attachment; filename="%s"`, filename))
	w.WriteHeader(http.StatusOK)
	_, _ = io.Copy(w, f)
}

func (s *Server) handleBackupRestore(w http.ResponseWriter, r *http.Request) {
	// Limit upload to 128 MiB
	r.Body = http.MaxBytesReader(w, r.Body, 128<<20)

	tmpFile, err := os.CreateTemp("", "lazyfin-restore-*.db")
	if err != nil {
		writeError(w, http.StatusInternalServerError, "无法创建临时恢复文件")
		return
	}
	tmpPath := tmpFile.Name()
	defer os.Remove(tmpPath)

	ct := r.Header.Get("Content-Type")
	var src io.Reader = r.Body
	if strings.HasPrefix(ct, "multipart/form-data") {
		if err := r.ParseMultipartForm(32 << 20); err != nil {
			_ = tmpFile.Close()
			writeError(w, http.StatusBadRequest, "解析上传文件失败")
			return
		}
		mf, _, err := r.FormFile("file")
		if err != nil {
			_ = tmpFile.Close()
			writeError(w, http.StatusBadRequest, "请上传备份文件（字段名 file）")
			return
		}
		defer mf.Close()
		src = mf
	}

	if _, err := io.Copy(tmpFile, src); err != nil {
		_ = tmpFile.Close()
		writeError(w, http.StatusBadRequest, "读取上传备份失败")
		return
	}
	if err := tmpFile.Close(); err != nil {
		writeError(w, http.StatusInternalServerError, "写入临时文件失败")
		return
	}

	if err := s.store.RestoreFromFile(r.Context(), tmpPath); err != nil {
		if errors.Is(err, store.ErrInvalidBackup) {
			writeError(w, http.StatusBadRequest, "备份文件校验未通过，请确认是有效的 LazyFin SQLite 备份。")
			return
		}
		writeError(w, http.StatusInternalServerError, "恢复备份失败")
		return
	}

	// Synchronize auth session cleanly after replacing the underlying database:
	// - If restored DB has a user and auth is enabled, re-issue a fresh session cookie for this already-authenticated owner
	//   (since sanitized backups intentionally strip old user_sessions).
	// - If restored DB is a legacy v1 backup with no users, clear cookie and report needs_setup=true cleanly.
	authPayload := map[string]any{
		"authenticated": true,
		"needs_setup":   false,
		"username":      "local",
	}
	if !s.authDisabled {
		u, token, hasUser, authErr := s.store.IssueSessionForSingleUser(context.Background())
		if authErr != nil {
			writeStoreError(w, authErr)
			return
		}
		if hasUser {
			s.setSessionCookie(w, r, token)
			authPayload = map[string]any{
				"authenticated": true,
				"needs_setup":   false,
				"username":      u.Username,
			}
		} else {
			s.clearSessionCookie(w, r)
			authPayload = map[string]any{
				"authenticated": false,
				"needs_setup":   true,
			}
		}
	}

	years, err := s.store.ListYearOverviews(context.Background())
	if err != nil {
		writeStoreError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{
		"restored": true,
		"years":    years,
		"auth":     authPayload,
	})
}

func (s *Server) spaHandler(staticFS fs.FS) http.Handler {
	fileServer := http.FileServer(http.FS(staticFS))
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if strings.HasPrefix(r.URL.Path, "/api/") {
			writeError(w, http.StatusNotFound, "接口不存在")
			return
		}
		cleanPath := strings.TrimPrefix(filepath.ToSlash(filepath.Clean(r.URL.Path)), "/")
		if cleanPath == "" || cleanPath == "." {
			cleanPath = "index.html"
		}
		if f, err := staticFS.Open(cleanPath); err == nil {
			_ = f.Close()
			if strings.HasPrefix(cleanPath, "assets/") {
				w.Header().Set("Cache-Control", "public, max-age=31536000, immutable")
			} else if cleanPath == "index.html" {
				w.Header().Set("Cache-Control", "no-cache")
			}
			fileServer.ServeHTTP(w, r)
			return
		}
		// SPA fallback to index.html
		indexBytes, err := fs.ReadFile(staticFS, "index.html")
		if err != nil {
			w.WriteHeader(http.StatusNotFound)
			_, _ = w.Write([]byte("Frontend assets not built yet. Run web build first."))
			return
		}
		w.Header().Set("Content-Type", "text/html; charset=utf-8")
		w.Header().Set("Cache-Control", "no-cache")
		w.WriteHeader(http.StatusOK)
		_, _ = w.Write(indexBytes)
	})
}

// --- Helpers & Middleware ---

type statusWriter struct {
	http.ResponseWriter
	status int
}

func (w *statusWriter) WriteHeader(code int) {
	w.status = code
	w.ResponseWriter.WriteHeader(code)
}

func (w *statusWriter) Flush() {
	if f, ok := w.ResponseWriter.(http.Flusher); ok {
		f.Flush()
	}
}

func (w *statusWriter) Unwrap() http.ResponseWriter {
	return w.ResponseWriter
}

func truncateRunes(s string, max int) string {
	s = strings.TrimSpace(s)
	runes := []rune(s)
	if len(runes) <= max {
		return s
	}
	return string(runes[:max]) + "…"
}

func isWriteMethod(m string) bool {
	return m == http.MethodPost || m == http.MethodPut || m == http.MethodPatch || m == http.MethodDelete
}

func verifySameOrigin(r *http.Request) error {
	if sfs := strings.ToLower(strings.TrimSpace(r.Header.Get("Sec-Fetch-Site"))); sfs != "" {
		if sfs != "same-origin" && sfs != "none" {
			return fmt.Errorf("Sec-Fetch-Site=%s", sfs)
		}
	}
	if origin := strings.TrimSpace(r.Header.Get("Origin")); origin != "" {
		u, err := url.Parse(origin)
		if err != nil {
			return fmt.Errorf("invalid Origin header")
		}
		if !sameHost(u.Host, r.Host) {
			return fmt.Errorf("Origin host mismatch")
		}
	}
	if strings.TrimSpace(r.Header.Get("X-LazyFin-Requested-With")) != "fetch" {
		return fmt.Errorf("missing X-LazyFin-Requested-With header")
	}
	return nil
}

func sameHost(a, b string) bool {
	a = strings.ToLower(strings.TrimSpace(a))
	b = strings.ToLower(strings.TrimSpace(b))
	if a == b {
		return true
	}
	normHostPort := func(hp string) (string, string) {
		h, p, err := net.SplitHostPort(hp)
		if err != nil {
			h = strings.Trim(hp, "[]")
			p = ""
		}
		if h == "localhost" || h == "::1" {
			h = "127.0.0.1"
		}
		return h, p
	}
	ha, pa := normHostPort(a)
	hb, pb := normHostPort(b)
	return ha != "" && ha == hb && pa == pb
}

func parseYearParam(r *http.Request) (int, error) {
	return strconv.Atoi(r.PathValue("year"))
}

func decodeJSON(r *http.Request, dst any) error {
	defer r.Body.Close()
	dec := json.NewDecoder(io.LimitReader(r.Body, 4<<20))
	if err := dec.Decode(dst); err != nil {
		if errors.Is(err, io.EOF) {
			return nil
		}
		return fmt.Errorf("请求体 JSON 格式错误")
	}
	return nil
}

func writeJSON(w http.ResponseWriter, status int, data any) {
	w.Header().Set("Content-Type", "application/json; charset=utf-8")
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(data)
}

func writeError(w http.ResponseWriter, status int, msg string) {
	writeJSON(w, status, map[string]string{"error": msg})
}

func writeStoreError(w http.ResponseWriter, err error) {
	switch {
	case errors.Is(err, store.ErrNotFound):
		writeError(w, http.StatusNotFound, "未找到对应年度或记录")
	case errors.Is(err, store.ErrVersionConflict):
		writeError(w, http.StatusConflict, "草稿已被其他编辑更新，请刷新页面后重新确认")
	case errors.Is(err, store.ErrInvalidOperation):
		writeError(w, http.StatusBadRequest, err.Error())
	default:
		writeError(w, http.StatusInternalServerError, "服务器内部错误")
	}
}
