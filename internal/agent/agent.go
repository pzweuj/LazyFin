package agent

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/url"
	"os"
	"strconv"
	"strings"
	"time"

	"github.com/google/uuid"

	"lazyfin/internal/review"
	"lazyfin/internal/store"
)

// ErrNotConfigured is returned when the decision agent has no configured LLM endpoint.
var ErrNotConfigured = errors.New("llm endpoint not configured")

// AgentConfig holds one agent role's OpenAI-compatible model configuration (chat or responses only).
type AgentConfig struct {
	Role         string // pro | con | decision
	APIType      string // chat | responses
	Endpoint     string
	APIKey       string
	Model        string
	SystemPrompt string
}

// TeamConfig holds independent configurations for all three roles in the Agent team.
type TeamConfig struct {
	Pro      AgentConfig
	Con      AgentConfig
	Decision AgentConfig
	Timeout  time.Duration
}

// TeamConfigFromEnv reads optional fallback model configuration from server environment variables.
func TeamConfigFromEnv() TeamConfig {
	globalEndpoint := firstNonEmpty(os.Getenv("LAZYFIN_LLM_ENDPOINT"), os.Getenv("LAZYFIN_LLM_BASE_URL"))
	globalKey := strings.TrimSpace(os.Getenv("LAZYFIN_LLM_API_KEY"))
	globalModel := strings.TrimSpace(os.Getenv("LAZYFIN_LLM_MODEL"))
	globalAPIType := store.NormalizeAPIType(os.Getenv("LAZYFIN_LLM_API_TYPE"))

	if globalEndpoint == "" && globalKey != "" {
		globalEndpoint = "https://api.openai.com/v1"
	}
	if globalModel == "" && globalEndpoint != "" {
		globalModel = "gpt-4o-mini"
	}

	readRole := func(role, envPrefix string, fallbackToGlobal bool) AgentConfig {
		ep := strings.TrimRight(strings.TrimSpace(os.Getenv(envPrefix+"ENDPOINT")), "/")
		key := strings.TrimSpace(os.Getenv(envPrefix + "API_KEY"))
		model := strings.TrimSpace(os.Getenv(envPrefix + "MODEL"))
		apiTypeRaw := strings.TrimSpace(os.Getenv(envPrefix + "API_TYPE"))

		if fallbackToGlobal {
			if ep == "" {
				ep = strings.TrimRight(globalEndpoint, "/")
			}
			if key == "" {
				key = globalKey
			}
			if model == "" {
				model = globalModel
			}
			if apiTypeRaw == "" {
				apiTypeRaw = globalAPIType
			}
		}

		apiType := store.APITypeChat
		if apiTypeRaw != "" {
			apiType = store.NormalizeAPIType(apiTypeRaw)
		}
		return AgentConfig{
			Role:     role,
			APIType:  apiType,
			Endpoint: ep,
			APIKey:   key,
			Model:    model,
		}
	}

	timeoutSec := 60
	if raw := strings.TrimSpace(os.Getenv("LAZYFIN_LLM_TIMEOUT_SECONDS")); raw != "" {
		if n, err := strconv.Atoi(raw); err == nil && n >= 5 && n <= 300 {
			timeoutSec = n
		}
	}

	return TeamConfig{
		Pro:      readRole(store.AgentRolePro, "LAZYFIN_AGENT_PRO_", false),
		Con:      readRole(store.AgentRoleCon, "LAZYFIN_AGENT_CON_", false),
		Decision: readRole(store.AgentRoleDecision, "LAZYFIN_AGENT_DECISION_", true),
		Timeout:  time.Duration(timeoutSec) * time.Second,
	}
}

// TeamConfigFromStore converts a persisted store record to a runtime TeamConfig.
// A zero TimeoutSeconds is preserved as 0 so MergeTeamConfig can inherit environment fallback cleanly.
func TeamConfigFromStore(rec store.LLMTeamConfigRecord) TeamConfig {
	var timeout time.Duration
	if rec.TimeoutSeconds >= 5 && rec.TimeoutSeconds <= 300 {
		timeout = time.Duration(rec.TimeoutSeconds) * time.Second
	}
	toAgent := func(role string, r store.AgentModelRecord) AgentConfig {
		return AgentConfig{
			Role:         role,
			APIType:      store.NormalizeAPIType(r.APIType),
			Endpoint:     strings.TrimRight(strings.TrimSpace(r.Endpoint), "/"),
			APIKey:       strings.TrimSpace(r.APIKey),
			Model:        strings.TrimSpace(r.Model),
			SystemPrompt: strings.TrimSpace(r.SystemPrompt),
		}
	}
	return TeamConfig{
		Pro:      toAgent(store.AgentRolePro, rec.Pro),
		Con:      toAgent(store.AgentRoleCon, rec.Con),
		Decision: toAgent(store.AgentRoleDecision, rec.Decision),
		Timeout:  timeout,
	}
}

// MergeTeamConfig overlays persisted DB settings onto environment defaults at field/role granularity.
// Editing a prompt or timeout in the UI will never wipe out env-configured endpoints/keys,
// and switching a role to a different endpoint in the DB will never carry over an env API key from another host.
func MergeTeamConfig(base, override TeamConfig) TeamConfig {
	mergeRole := func(b, o AgentConfig) AgentConfig {
		out := b
		if out.Role == "" {
			out.Role = o.Role
		}
		oEp := strings.TrimRight(strings.TrimSpace(o.Endpoint), "/")
		bEp := strings.TrimRight(strings.TrimSpace(b.Endpoint), "/")
		endpointSwitched := oEp != "" && bEp != "" && !sameBaseEndpoint(oEp, bEp)

		if oEp != "" {
			out.Endpoint = oEp
			out.APIType = store.NormalizeAPIType(o.APIType)
		} else if o.Model != "" && o.APIType != "" {
			out.APIType = store.NormalizeAPIType(o.APIType)
		}
		if strings.TrimSpace(o.Model) != "" {
			out.Model = strings.TrimSpace(o.Model)
		}
		if strings.TrimSpace(o.APIKey) != "" {
			out.APIKey = strings.TrimSpace(o.APIKey)
		} else if endpointSwitched {
			out.APIKey = ""
		}
		if strings.TrimSpace(o.SystemPrompt) != "" {
			out.SystemPrompt = strings.TrimSpace(o.SystemPrompt)
		}
		if out.APIType == "" {
			out.APIType = store.APITypeChat
		}
		return out
	}

	out := TeamConfig{
		Pro:      mergeRole(base.Pro, override.Pro),
		Con:      mergeRole(base.Con, override.Con),
		Decision: mergeRole(base.Decision, override.Decision),
		Timeout:  base.Timeout,
	}
	if override.Timeout > 0 {
		out.Timeout = override.Timeout
	}
	if out.Timeout <= 0 {
		out.Timeout = 60 * time.Second
	}
	return out
}

// HasAnyConfig reports whether any role has at least one setting configured.
func (tc TeamConfig) HasAnyConfig() bool {
	for _, a := range []AgentConfig{tc.Decision, tc.Pro, tc.Con} {
		if a.Endpoint != "" || a.APIKey != "" || a.Model != "" || a.SystemPrompt != "" {
			return true
		}
	}
	return false
}

// IsLocalEndpoint reports whether Endpoint points to a local/LAN host.
func (c AgentConfig) IsLocalEndpoint() bool {
	if c.Endpoint == "" {
		return false
	}
	u, err := url.Parse(c.Endpoint)
	if err != nil {
		return false
	}
	host := strings.ToLower(u.Hostname())
	if host == "localhost" || host == "host.docker.internal" || strings.HasSuffix(host, ".local") {
		return true
	}
	ip := net.ParseIP(host)
	if ip != nil && (ip.IsLoopback() || ip.IsPrivate()) {
		return true
	}
	return false
}

// IsConfigured reports whether this role has enough settings to invoke an OpenAI-compatible endpoint.
func (c AgentConfig) IsConfigured() bool {
	if strings.TrimSpace(c.Endpoint) == "" || strings.TrimSpace(c.Model) == "" {
		return false
	}
	if strings.TrimSpace(c.APIKey) != "" {
		return true
	}
	return c.IsLocalEndpoint()
}

// EffectivePrompt returns the role's custom prompt or built-in default prompt.
func (c AgentConfig) EffectivePrompt() string {
	if strings.TrimSpace(c.SystemPrompt) != "" {
		return strings.TrimSpace(c.SystemPrompt)
	}
	return GetRoleMeta(c.Role).DefaultPrompt
}

// ResolveRole resolves the effective runtime config for a role.
// If Pro or Con leaves Endpoint empty, it inherits Decision's endpoint (and API key only on the same endpoint).
func (tc TeamConfig) ResolveRole(role string) (effective AgentConfig, inherited bool) {
	dec := tc.Decision
	dec.Role = store.AgentRoleDecision
	dec.APIType = store.NormalizeAPIType(dec.APIType)
	dec.Endpoint = strings.TrimRight(strings.TrimSpace(dec.Endpoint), "/")
	dec.Model = strings.TrimSpace(dec.Model)
	dec.APIKey = strings.TrimSpace(dec.APIKey)

	if role == "" || role == store.AgentRoleDecision {
		return dec, false
	}

	var cur AgentConfig
	switch role {
	case store.AgentRolePro:
		cur = tc.Pro
		cur.Role = store.AgentRolePro
	case store.AgentRoleCon:
		cur = tc.Con
		cur.Role = store.AgentRoleCon
	default:
		return dec, false
	}

	cur.Endpoint = strings.TrimRight(strings.TrimSpace(cur.Endpoint), "/")
	cur.Model = strings.TrimSpace(cur.Model)
	cur.APIKey = strings.TrimSpace(cur.APIKey)
	cur.APIType = store.NormalizeAPIType(cur.APIType)

	if cur.Endpoint == "" {
		if dec.Endpoint != "" {
			inherited = true
			cur.Endpoint = dec.Endpoint
			if cur.APIKey == "" {
				cur.APIKey = dec.APIKey
			}
			if cur.Model == "" {
				cur.Model = dec.Model
				cur.APIType = dec.APIType
			}
		}
	} else if cur.APIKey == "" && sameBaseEndpoint(cur.Endpoint, dec.Endpoint) {
		// Safe key sharing only when explicitly pointing at the exact same endpoint.
		cur.APIKey = dec.APIKey
	}

	if cur.Model == "" && inherited {
		cur.Model = dec.Model
	}
	return cur, inherited
}

func sameBaseEndpoint(a, b string) bool {
	na := normalizeEndpointBase(a)
	nb := normalizeEndpointBase(b)
	return na != "" && na == nb
}

func normalizeEndpointBase(raw string) string {
	s := strings.TrimRight(strings.TrimSpace(raw), "/")
	if idx := strings.Index(s, "?"); idx >= 0 {
		s = strings.TrimRight(s[:idx], "/")
	}
	for _, suffix := range []string{"/chat/completions", "/responses"} {
		if strings.HasSuffix(strings.ToLower(s), suffix) {
			s = strings.TrimRight(s[:len(s)-len(suffix)], "/")
		}
	}
	return strings.ToLower(s)
}

func buildProtocolURL(endpoint, apiType string) string {
	ep := strings.TrimSpace(endpoint)
	query := ""
	if idx := strings.Index(ep, "?"); idx >= 0 {
		query = ep[idx:]
		ep = ep[:idx]
	}
	ep = strings.TrimRight(ep, "/")
	lower := strings.ToLower(ep)
	switch store.NormalizeAPIType(apiType) {
	case store.APITypeResponses:
		if strings.HasSuffix(lower, "/responses") {
			return ep + query
		}
		if strings.HasSuffix(lower, "/chat/completions") {
			ep = strings.TrimRight(ep[:len(ep)-len("/chat/completions")], "/")
		}
		return ep + "/responses" + query
	default:
		if strings.HasSuffix(lower, "/chat/completions") {
			return ep + query
		}
		if strings.HasSuffix(lower, "/responses") {
			ep = strings.TrimRight(ep[:len(ep)-len("/responses")], "/")
		}
		return ep + "/chat/completions" + query
	}
}

// RolePublicStatus exposes safe, non-secret configuration status for one agent role.
type RolePublicStatus struct {
	Role              string `json:"role"`
	Name              string `json:"name"`
	Stance            string `json:"stance"`
	Description       string `json:"description"`
	APIType           string `json:"api_type"`
	Endpoint          string `json:"endpoint,omitempty"`
	EffectiveEndpoint string `json:"effective_endpoint,omitempty"`
	EndpointHost      string `json:"endpoint_host,omitempty"`
	Model             string `json:"model,omitempty"`
	EffectiveModel    string `json:"effective_model,omitempty"`
	Configured        bool   `json:"configured"`
	Inherited         bool   `json:"inherited"`
	IsCloud           bool   `json:"is_cloud"`
	HasAPIKey         bool   `json:"has_api_key"`
	APIKeyMasked      string `json:"api_key_masked,omitempty"`
	SystemPrompt      string `json:"system_prompt,omitempty"`
	DefaultPrompt     string `json:"default_prompt"`
}

// PublicStatus exposes safe, non-secret metadata for the entire Agent team.
type PublicStatus struct {
	Configured       bool               `json:"configured"`
	IsCloud          bool               `json:"is_cloud"`
	EndpointHost     string             `json:"endpoint_host,omitempty"`
	Model            string             `json:"model,omitempty"`
	TimeoutSeconds   int                `json:"timeout_seconds"`
	Agents           []RolePublicStatus `json:"agents"`
	DataScopeSummary []string           `json:"data_scope_summary"`
}

// PublicStatus computes safe UI-facing metadata without ever exposing raw API keys.
func (tc TeamConfig) PublicStatus() PublicStatus {
	timeoutSec := int(tc.Timeout.Seconds())
	if timeoutSec < 5 || timeoutSec > 300 {
		timeoutSec = 60
	}

	rawByRole := map[string]AgentConfig{
		store.AgentRolePro:      tc.Pro,
		store.AgentRoleCon:      tc.Con,
		store.AgentRoleDecision: tc.Decision,
	}

	agents := make([]RolePublicStatus, 0, len(roleOrder))
	anyCloud := false
	cloudHostsSeen := make(map[string]bool)
	cloudHosts := make([]string, 0)

	for _, r := range roleOrder {
		meta := GetRoleMeta(r)
		raw := rawByRole[r]
		eff, inherited := tc.ResolveRole(r)
		effHost := extractHost(eff.Endpoint)
		isCloud := eff.IsConfigured() && !eff.IsLocalEndpoint()
		if isCloud {
			anyCloud = true
			if effHost != "" && !cloudHostsSeen[effHost] {
				cloudHostsSeen[effHost] = true
				cloudHosts = append(cloudHosts, effHost)
			}
		}

		agents = append(agents, RolePublicStatus{
			Role:              r,
			Name:              meta.Name,
			Stance:            meta.Stance,
			Description:       meta.Description,
			APIType:           eff.APIType,
			Endpoint:          strings.TrimRight(strings.TrimSpace(raw.Endpoint), "/"),
			EffectiveEndpoint: eff.Endpoint,
			EndpointHost:      effHost,
			Model:             strings.TrimSpace(raw.Model),
			EffectiveModel:    eff.Model,
			Configured:        eff.IsConfigured(),
			Inherited:         inherited,
			IsCloud:           isCloud,
			HasAPIKey:         strings.TrimSpace(raw.APIKey) != "",
			APIKeyMasked:      store.MaskSecret(raw.APIKey),
			SystemPrompt:      strings.TrimSpace(raw.SystemPrompt),
			DefaultPrompt:     meta.DefaultPrompt,
		})
	}

	decEff, _ := tc.ResolveRole(store.AgentRoleDecision)
	hostSummary := strings.Join(cloudHosts, " / ")
	if hostSummary == "" {
		hostSummary = extractHost(decEff.Endpoint)
	}

	return PublicStatus{
		Configured:     decEff.IsConfigured(),
		IsCloud:        anyCloud,
		EndpointHost:   hostSummary,
		Model:          decEff.Model,
		TimeoutSeconds: timeoutSec,
		Agents:         agents,
		DataScopeSummary: []string{
			"当前输入的自然语言内容及本年度最近几轮团队对话摘要",
			"当前复盘年份、报告币种、今日日期及年度汇总概览（总资产/总负债/净资产/分类占比）",
			"本年度候选账户、已有收支项目名与自报结余摘要（用于解决指代、正反方讨论与防重复）",
			"已录入的汇率币种列表（正方、反方、决策三个角色会按顺序接收上述上下文并轮流发言）",
		},
	}
}

func extractHost(rawURL string) string {
	u, err := url.Parse(strings.TrimSpace(rawURL))
	if err != nil {
		return ""
	}
	return u.Host
}

// CompactSummaryRef passes current year financial totals so Pro/Con/Decision can give grounded analysis.
type CompactSummaryRef struct {
	TotalAssets         string   `json:"total_assets"`
	TotalLiabilities    string   `json:"total_liabilities"`
	LongTermLiabilities string   `json:"long_term_liabilities,omitempty"`
	NetWorth            string   `json:"net_worth"`
	LiquidNetWorth      string   `json:"liquid_net_worth,omitempty"`
	ConfirmedCash       string   `json:"confirmed_cash"`
	TotalIncome      string   `json:"total_income,omitempty"`
	TotalExpense     string   `json:"total_expense,omitempty"`
	DerivedSavings   string   `json:"derived_savings,omitempty"`
	IsPartial        bool     `json:"is_partial"`
	EstimatedCount   int      `json:"estimated_count"`
	MissingFX        []string `json:"missing_fx,omitempty"`
	Categories       []string `json:"categories,omitempty"`
	YoYNote          string   `json:"yoy_note,omitempty"`
	PriorPlanNote    string   `json:"prior_plan_note,omitempty"`
	NextYearPlanNote string   `json:"next_year_plan_note,omitempty"`
	Notes            string   `json:"notes,omitempty"`
}

// CompactHistoryTurn passes recent dialogue history with the decision role for multi-turn continuity.
type CompactHistoryTurn struct {
	UserMessage   string `json:"user_message"`
	DecisionReply string `json:"decision_reply"`
	Status        string `json:"status"`
}

// CompactBalanceRef is the minimal account context sent to resolve references like "招行" or "其他差不多".
type CompactBalanceRef struct {
	ItemID          string `json:"item_id"`
	AccountID       string `json:"account_id"`
	ParentItemID    string `json:"parent_item_id,omitempty"`
	DisplayName     string `json:"display_name"`
	Platform        string `json:"platform,omitempty"`
	ItemType        string `json:"item_type"`
	Category        string `json:"category"`
	Market          string `json:"market,omitempty"`
	Amount          string `json:"amount"`
	Currency        string `json:"currency"`
	ValuationDate   string `json:"valuation_date"`
	CarriedFromYear *int   `json:"carried_from_year,omitempty"`
	Confirmed       bool   `json:"confirmed"`
	IncludeInTotal  bool   `json:"include_in_total"`
	Note            string `json:"note,omitempty"`
}

// CompactCashflowRef is the minimal existing cashflow context sent to prevent duplicates and link sub-items.
type CompactCashflowRef struct {
	ID        string `json:"id"`
	Direction string `json:"direction"`
	Category  string `json:"category"`
	Name      string `json:"name"`
	Amount    string `json:"amount"`
	Currency  string `json:"currency"`
}

// CompactSavingsRef summarizes existing self-reported savings in the current draft.
type CompactSavingsRef struct {
	Amount      string `json:"amount"`
	Currency    string `json:"currency"`
	IsEstimated bool   `json:"is_estimated"`
}

// CompactPendingTurn passes minimal context of recent unconfirmed turns so clicking clarifying options works seamlessly.
type CompactPendingTurn struct {
	UserMessage    string   `json:"user_message"`
	AssistantReply string   `json:"assistant_reply"`
	PendingSummary []string `json:"pending_operations,omitempty"`
	AskedQuestions []string `json:"asked_questions,omitempty"`
}

// ExtractContext is the compact per-turn context shared across the Agent team.
type ExtractContext struct {
	Year                 int                  `json:"year"`
	VersionID            string               `json:"version_id"`
	Revision             int                  `json:"revision"`
	ReportCurrency       string               `json:"report_currency"`
	Today                string               `json:"today"`
	Summary              *CompactSummaryRef   `json:"summary,omitempty"`
	ExistingBalances     []CompactBalanceRef  `json:"existing_balances"`
	ExistingCashflows    []CompactCashflowRef `json:"existing_cashflows,omitempty"`
	SelfReportedSavings  *CompactSavingsRef   `json:"self_reported_savings,omitempty"`
	ExistingFXCurrencies []string             `json:"existing_fx_currencies"`
	RecentPendingTurns   []CompactPendingTurn `json:"recent_pending_turns,omitempty"`
	RecentHistory        []CompactHistoryTurn `json:"recent_history,omitempty"`
}

// ClarifyingQuestion is an optional skippable question when ambiguity affects totals.
type ClarifyingQuestion struct {
	ID      string   `json:"id"`
	Prompt  string   `json:"prompt"`
	Options []string `json:"options,omitempty"`
}

// RoleMessage records one agent role's contribution in the turn-by-turn team discussion.
type RoleMessage struct {
	Role       string `json:"role"` // pro | con | decision
	Name       string `json:"name"`
	Stance     string `json:"stance"`
	Model      string `json:"model"`
	APIType    string `json:"api_type"`
	Content    string `json:"content"`
	DurationMS int64  `json:"duration_ms"`
	Error      string `json:"error,omitempty"`
}

// TeamEvent is emitted during RunTeamTurn for real-time turn-by-turn SSE streaming.
type TeamEvent struct {
	Type    string       `json:"type"` // role_start | role_message
	Role    string       `json:"role,omitempty"`
	Name    string       `json:"name,omitempty"`
	Stance  string       `json:"stance,omitempty"`
	Model   string       `json:"model,omitempty"`
	APIType string       `json:"api_type,omitempty"`
	Message *RoleMessage `json:"message,omitempty"`
}

// DraftProposal is the validated, editable proposal + team roundtable transcript returned to the UI.
type DraftProposal struct {
	VersionID        string                     `json:"version_id"`
	ExpectedRevision int                        `json:"expected_revision"`
	AssistantReply   string                     `json:"assistant_reply"`
	TeamMessages     []RoleMessage              `json:"team_messages,omitempty"`
	Operations       []store.CandidateOperation `json:"operations"`
	Questions        []ClarifyingQuestion       `json:"questions,omitempty"`
	Warnings         []string                   `json:"warnings,omitempty"`
}

// Client orchestrates the 3-role Agent team using strictly OpenAI-compatible chat or responses APIs.
type Client struct {
	cfg            TeamConfig
	configProvider func(context.Context) TeamConfig
	httpClient     *http.Client
}

func newSafeHTTPClient() *http.Client {
	return &http.Client{
		CheckRedirect: func(req *http.Request, via []*http.Request) error {
			if len(via) >= 3 {
				return fmt.Errorf("too many redirects")
			}
			if len(via) > 0 && !strings.EqualFold(req.URL.Host, via[0].URL.Host) {
				return fmt.Errorf("blocked cross-host redirect to %s", req.URL.Host)
			}
			return nil
		},
	}
}

// NewClient constructs a team client from static TeamConfig.
func NewClient(cfg TeamConfig) *Client {
	return &Client{
		cfg:        cfg,
		httpClient: newSafeHTTPClient(),
	}
}

// NewDynamicClient constructs a team client whose config is resolved dynamically (e.g. from SQLite with env fallback).
func NewDynamicClient(fallback TeamConfig, provider func(context.Context) TeamConfig) *Client {
	return &Client{
		cfg:            fallback,
		configProvider: provider,
		httpClient:     newSafeHTTPClient(),
	}
}

func (c *Client) effectiveConfig(ctx context.Context) TeamConfig {
	tc := c.cfg
	if c.configProvider != nil {
		dyn := c.configProvider(ctx)
		if dyn.HasAnyConfig() || dyn.Timeout > 0 {
			tc = MergeTeamConfig(c.cfg, dyn)
		}
	}
	if tc.Timeout <= 0 {
		tc.Timeout = 60 * time.Second
	}
	return tc
}

// Status returns public non-secret status of the active Agent team configuration.
func (c *Client) Status(ctx ...context.Context) PublicStatus {
	useCtx := context.Background()
	if len(ctx) > 0 && ctx[0] != nil {
		useCtx = ctx[0]
	}
	return c.effectiveConfig(useCtx).PublicStatus()
}

// TestResult summarizes a live connectivity test against one agent role's OpenAI-compatible endpoint.
type TestResult struct {
	OK        bool   `json:"ok"`
	Role      string `json:"role"`
	APIType   string `json:"api_type"`
	LatencyMS int64  `json:"latency_ms"`
	Message   string `json:"message"`
	Model     string `json:"model"`
}

// TestConnection verifies connectivity directly via the role's configured chat or responses endpoint.
func (c *Client) TestConnection(ctx context.Context, role string) TestResult {
	if role == "" {
		role = store.AgentRoleDecision
	}
	meta := GetRoleMeta(role)
	tc := c.effectiveConfig(ctx)
	cfg, inherited := tc.ResolveRole(meta.Role)

	if !cfg.IsConfigured() {
		return TestResult{
			OK:      false,
			Role:    meta.Role,
			APIType: cfg.APIType,
			Model:   cfg.Model,
			Message: fmt.Sprintf("请先为「%s」填写端点地址、模型名称与 API Key（本地端点可免 Key）。", meta.Name),
		}
	}

	start := time.Now()
	timeout := 20 * time.Second
	if tc.Timeout > 0 && tc.Timeout < timeout {
		timeout = tc.Timeout
	}

	_, err := c.callModel(ctx, cfg, timeout, "You are a connectivity probe.", "ping", false, 16)
	ms := time.Since(start).Milliseconds()
	if err != nil {
		return TestResult{
			OK:        false,
			Role:      meta.Role,
			APIType:   cfg.APIType,
			LatencyMS: ms,
			Model:     cfg.Model,
			Message:   formatFriendlyRoleError(meta.Name, err).Error(),
		}
	}

	inhNote := ""
	if inherited {
		inhNote = "（继承决策端点）"
	}
	return TestResult{
		OK:        true,
		Role:      meta.Role,
		APIType:   cfg.APIType,
		LatencyMS: ms,
		Model:     cfg.Model,
		Message:   fmt.Sprintf("连接成功（%dms），%s 接口与模型 %s 响应正常%s。", ms, apiTypeLabel(cfg.APIType), cfg.Model, inhNote),
	}
}

// TurnOptions controls optional per-turn execution behavior.
type TurnOptions struct {
	FastMode bool // If true, skip Pro/Con roundtable and go directly to Decision for rapid bookkeeping or clarifying replies.
}

// Extract runs a full turn-by-turn team discussion synchronously (Pro -> Con -> Decision) and returns the proposal.
func (c *Client) Extract(ctx context.Context, userMessage string, ec ExtractContext) (DraftProposal, error) {
	return c.RunTeamTurnWithOptions(ctx, userMessage, ec, TurnOptions{}, nil)
}

// RunTeamTurn runs the 3-role team sequentially (Pro -> Con -> Decision), optionally emitting live events for SSE streaming.
func (c *Client) RunTeamTurn(ctx context.Context, userMessage string, ec ExtractContext, emit func(TeamEvent)) (DraftProposal, error) {
	return c.RunTeamTurnWithOptions(ctx, userMessage, ec, TurnOptions{}, emit)
}

// RunTeamTurnWithOptions runs either the full Pro -> Con -> Decision roundtable or Decision-only fast mode.
func (c *Client) RunTeamTurnWithOptions(ctx context.Context, userMessage string, ec ExtractContext, opts TurnOptions, emit func(TeamEvent)) (DraftProposal, error) {
	tc := c.effectiveConfig(ctx)
	decCfg, _ := tc.ResolveRole(store.AgentRoleDecision)
	if !decCfg.IsConfigured() {
		return DraftProposal{}, ErrNotConfigured
	}
	userMessage = strings.TrimSpace(userMessage)
	if userMessage == "" {
		return DraftProposal{}, fmt.Errorf("empty message")
	}

	proCfg, _ := tc.ResolveRole(store.AgentRolePro)
	conCfg, _ := tc.ResolveRole(store.AgentRoleCon)
	contextJSON, _ := json.Marshal(ec)

	teamMessages := make([]RoleMessage, 0, 3)
	var extraWarnings []string
	var proMsg, conMsg RoleMessage

	if !opts.FastMode {
		// --- Turn 1: Pro (正方) ---
		proMeta := GetRoleMeta(store.AgentRolePro)
		if emit != nil {
			emit(TeamEvent{
				Type:    "role_start",
				Role:    proMeta.Role,
				Name:    proMeta.Name,
				Stance:  proMeta.Stance,
				Model:   proCfg.Model,
				APIType: proCfg.APIType,
			})
		}
		proStart := time.Now()
		proMsg = RoleMessage{
			Role:    proMeta.Role,
			Name:    proMeta.Name,
			Stance:  proMeta.Stance,
			Model:   proCfg.Model,
			APIType: proCfg.APIType,
		}
		if !proCfg.IsConfigured() {
			proMsg.Error = "未配置模型端点"
			extraWarnings = append(extraWarnings, "正方角色尚未配置可用模型端点，本轮已跳过其发言。")
		} else {
			proUserPrompt := fmt.Sprintf("当前复盘上下文（JSON）：\n%s\n\n用户本轮输入：\n%s\n\n请以「正方」立场发表简明观点。", string(contextJSON), userMessage)
			proText, err := c.callModel(ctx, proCfg, tc.Timeout, proCfg.EffectivePrompt(), proUserPrompt, false, 0)
			proMsg.DurationMS = time.Since(proStart).Milliseconds()
			if err != nil {
				proMsg.Error = formatFriendlyRoleError(proMeta.Name, err).Error()
				extraWarnings = append(extraWarnings, proMsg.Error)
			} else {
				proMsg.Content = strings.TrimSpace(proText)
			}
		}
		teamMessages = append(teamMessages, proMsg)
		if emit != nil {
			cp := proMsg
			emit(TeamEvent{Type: "role_message", Role: cp.Role, Name: cp.Name, Stance: cp.Stance, Model: cp.Model, APIType: cp.APIType, Message: &cp})
		}

		// --- Turn 2: Con (反方) ---
		conMeta := GetRoleMeta(store.AgentRoleCon)
		if emit != nil {
			emit(TeamEvent{
				Type:    "role_start",
				Role:    conMeta.Role,
				Name:    conMeta.Name,
				Stance:  conMeta.Stance,
				Model:   conCfg.Model,
				APIType: conCfg.APIType,
			})
		}
		conStart := time.Now()
		conMsg = RoleMessage{
			Role:    conMeta.Role,
			Name:    conMeta.Name,
			Stance:  conMeta.Stance,
			Model:   conCfg.Model,
			APIType: conCfg.APIType,
		}
		if !conCfg.IsConfigured() {
			conMsg.Error = "未配置模型端点"
			extraWarnings = append(extraWarnings, "反方角色尚未配置可用模型端点，本轮已跳过其发言。")
		} else {
			proSpeech := proMsg.Content
			if proSpeech == "" {
				proSpeech = "（正方本轮未能发言）"
			}
			conUserPrompt := fmt.Sprintf(
				"当前复盘上下文（JSON）：\n%s\n\n用户本轮输入：\n%s\n\n【正方刚才的发言】：\n%s\n\n请以「反方」立场回应正方并指出风险、流动性与口径盲点。",
				string(contextJSON), userMessage, proSpeech,
			)
			conText, err := c.callModel(ctx, conCfg, tc.Timeout, conCfg.EffectivePrompt(), conUserPrompt, false, 0)
			conMsg.DurationMS = time.Since(conStart).Milliseconds()
			if err != nil {
				conMsg.Error = formatFriendlyRoleError(conMeta.Name, err).Error()
				extraWarnings = append(extraWarnings, conMsg.Error)
			} else {
				conMsg.Content = strings.TrimSpace(conText)
			}
		}
		teamMessages = append(teamMessages, conMsg)
		if emit != nil {
			cp := conMsg
			emit(TeamEvent{Type: "role_message", Role: cp.Role, Name: cp.Name, Stance: cp.Stance, Model: cp.Model, APIType: cp.APIType, Message: &cp})
		}
	}

	// --- Turn 3: Decision (决策角色总结 & 结构化草稿整理) ---
	decMeta := GetRoleMeta(store.AgentRoleDecision)
	if emit != nil {
		emit(TeamEvent{
			Type:    "role_start",
			Role:    decMeta.Role,
			Name:    decMeta.Name,
			Stance:  decMeta.Stance,
			Model:   decCfg.Model,
			APIType: decCfg.APIType,
		})
	}
	decStart := time.Now()
	decSystemPrompt := decCfg.EffectivePrompt() + decisionOutputContract()
	var decUserPrompt string
	if opts.FastMode {
		decUserPrompt = fmt.Sprintf(
			"当前复盘上下文（JSON）：\n%s\n\n用户本轮输入：\n%s\n\n（本轮为快速整理/澄清补全模式，已跳过正反方长篇辩论）请简明直接回复用户，并将用户提到的具体财务数据整理为 JSON 候选修改。",
			string(contextJSON), userMessage,
		)
	} else {
		proSummary := firstNonEmpty(proMsg.Content, "（正方未发言）")
		conSummary := firstNonEmpty(conMsg.Content, "（反方未发言）")
		decUserPrompt = fmt.Sprintf(
			"当前复盘上下文（JSON）：\n%s\n\n用户本轮输入：\n%s\n\n【正方发言】：\n%s\n\n【反方发言】：\n%s\n\n请综合正反方观点直接回复用户，并将用户提到的具体财务数据整理为 JSON 候选修改。",
			string(contextJSON), userMessage, proSummary, conSummary,
		)
	}

	decContent, err := c.callModel(ctx, decCfg, tc.Timeout, decSystemPrompt, decUserPrompt, true, 0)
	if err != nil {
		return DraftProposal{}, formatFriendlyRoleError(decMeta.Name, err)
	}

	rawJSON := extractJSONObject(decContent)
	proposal, err := ValidateAndBuildProposal(rawJSON, ec)
	if err != nil {
		// Graceful fallback: if the decision model replied in plain prose without JSON (e.g. pure advice turn),
		// preserve its prose reply cleanly instead of failing the whole conversation.
		plain := strings.TrimSpace(decContent)
		if plain != "" && !strings.HasPrefix(plain, "{") {
			proposal = DraftProposal{
				VersionID:        ec.VersionID,
				ExpectedRevision: ec.Revision,
				AssistantReply:   plain,
				Operations:       make([]store.CandidateOperation, 0),
			}
		} else {
			return DraftProposal{}, err
		}
	}

	decMsg := RoleMessage{
		Role:       decMeta.Role,
		Name:       decMeta.Name,
		Stance:     decMeta.Stance,
		Model:      decCfg.Model,
		APIType:    decCfg.APIType,
		Content:    proposal.AssistantReply,
		DurationMS: time.Since(decStart).Milliseconds(),
	}
	teamMessages = append(teamMessages, decMsg)
	proposal.TeamMessages = teamMessages
	if len(extraWarnings) > 0 {
		proposal.Warnings = append(extraWarnings, proposal.Warnings...)
	}

	if emit != nil {
		cp := decMsg
		emit(TeamEvent{Type: "role_message", Role: cp.Role, Name: cp.Name, Stance: cp.Stance, Model: cp.Model, APIType: cp.APIType, Message: &cp})
	}
	return proposal, nil
}

type upstreamStatusError struct {
	StatusCode int
	Detail     string
}

func (e *upstreamStatusError) Error() string {
	if e.Detail != "" {
		return fmt.Sprintf("upstream HTTP %d: %s", e.StatusCode, e.Detail)
	}
	return fmt.Sprintf("upstream HTTP %d", e.StatusCode)
}

type upstreamPayloadError struct {
	Message string
}

func (e *upstreamPayloadError) Error() string {
	return e.Message
}

type chatFormatError struct {
	Message string
}

func (e *chatFormatError) Error() string {
	return e.Message
}

type chatCallOptions struct {
	includeOptional bool
	maxTokens       int
	isPing          bool
	stream          bool
	mergeSystem     bool
}

func redactRoleErr(err error, apiKey string) error {
	if err == nil {
		return nil
	}
	var payloadErr *upstreamPayloadError
	if errors.As(err, &payloadErr) {
		return &upstreamPayloadError{Message: redactExactSecret(payloadErr.Message, apiKey)}
	}
	var statusErr *upstreamStatusError
	if errors.As(err, &statusErr) {
		return &upstreamStatusError{StatusCode: statusErr.StatusCode, Detail: redactExactSecret(statusErr.Detail, apiKey)}
	}
	return err
}

// callModel invokes strictly OpenAI-compatible chat (/chat/completions) or responses (/responses).
func (c *Client) callModel(
	ctx context.Context,
	cfg AgentConfig,
	timeout time.Duration,
	systemPrompt, userPrompt string,
	useJSONFormat bool,
	pingMaxTokens int,
) (string, error) {
	text, err := c.callModelInner(ctx, cfg, timeout, systemPrompt, userPrompt, useJSONFormat, pingMaxTokens)
	return text, redactRoleErr(err, cfg.APIKey)
}

func (c *Client) callModelInner(
	ctx context.Context,
	cfg AgentConfig,
	timeout time.Duration,
	systemPrompt, userPrompt string,
	useJSONFormat bool,
	pingMaxTokens int,
) (string, error) {
	apiType := store.NormalizeAPIType(cfg.APIType)
	if apiType == store.APITypeResponses {
		text, err := c.callResponses(ctx, cfg, timeout, systemPrompt, userPrompt, useJSONFormat, pingMaxTokens, false)
		if err != nil && isRetryableProtocolError(err) && (useJSONFormat || pingMaxTokens > 0) {
			text, err = c.callResponses(ctx, cfg, timeout, systemPrompt, userPrompt, false, 0, false)
		}
		if err != nil && isRetryableProtocolError(err) {
			if streamText, streamErr := c.callResponses(ctx, cfg, timeout, systemPrompt, userPrompt, false, 0, true); streamErr == nil {
				return streamText, nil
			}
		}
		return text, err
	}

	isPing := pingMaxTokens > 0
	text, err := c.callChatCompletions(ctx, cfg, timeout, systemPrompt, userPrompt, useJSONFormat, chatCallOptions{
		includeOptional: true,
		maxTokens:       pingMaxTokens,
		isPing:          isPing,
		stream:          false,
	})
	if err == nil {
		return text, nil
	}
	if !isRetryableProtocolError(err) {
		return "", err
	}

	mergeSystem := mentionsSystemRoleError(err)

	// Retry 1: strip optional params (temperature / response_format / max_tokens) for strict models/gateways.
	text2, err2 := c.callChatCompletions(ctx, cfg, timeout, systemPrompt, userPrompt, false, chatCallOptions{
		includeOptional: false,
		maxTokens:       0,
		isPing:          isPing,
		stream:          false,
		mergeSystem:     mergeSystem,
	})
	if err2 == nil {
		return text2, nil
	}
	if !isRetryableProtocolError(err2) {
		return "", err2
	}
	if mentionsSystemRoleError(err2) {
		mergeSystem = true
	}

	// Retry 2: fallback to streaming SSE ("stream": true) for proxies/relays that reject non-stream chat completions.
	text3, err3 := c.callChatCompletions(ctx, cfg, timeout, systemPrompt, userPrompt, false, chatCallOptions{
		includeOptional: false,
		maxTokens:       0,
		isPing:          isPing,
		stream:          true,
		mergeSystem:     mergeSystem,
	})
	if err3 == nil {
		return text3, nil
	}
	return "", preferInformativeError(err3, err2)
}

func isRetryableProtocolError(err error) bool {
	var statusErr *upstreamStatusError
	if errors.As(err, &statusErr) {
		switch statusErr.StatusCode {
		case http.StatusBadRequest,
			http.StatusUnprocessableEntity:
			return true
		default:
			return false
		}
	}
	var payloadErr *upstreamPayloadError
	if errors.As(err, &payloadErr) {
		return true
	}
	var fmtErr *chatFormatError
	return errors.As(err, &fmtErr)
}

func mentionsSystemRoleError(err error) bool {
	if err == nil {
		return false
	}
	lower := strings.ToLower(err.Error())
	return strings.Contains(lower, "system") &&
		(strings.Contains(lower, "role") || strings.Contains(lower, "unsupported") || strings.Contains(lower, "not allowed"))
}

func preferInformativeError(primary, fallback error) error {
	if primary == nil {
		return fallback
	}
	if fallback == nil {
		return primary
	}
	var pStatus, fStatus *upstreamStatusError
	if errors.As(primary, &pStatus) && pStatus.Detail == "" && errors.As(fallback, &fStatus) && fStatus.Detail != "" {
		return fallback
	}
	return primary
}

func (c *Client) callChatCompletions(
	ctx context.Context,
	cfg AgentConfig,
	timeout time.Duration,
	systemPrompt, userPrompt string,
	useJSONFormat bool,
	opts chatCallOptions,
) (string, error) {
	messages := make([]map[string]string, 0, 2)
	if opts.mergeSystem || strings.TrimSpace(systemPrompt) == "" {
		combined := strings.TrimSpace(userPrompt)
		if strings.TrimSpace(systemPrompt) != "" {
			combined = strings.TrimSpace(systemPrompt) + "\n\n" + combined
		}
		messages = append(messages, map[string]string{"role": "user", "content": combined})
	} else {
		messages = append(messages,
			map[string]string{"role": "system", "content": systemPrompt},
			map[string]string{"role": "user", "content": userPrompt},
		)
	}

	reqBody := map[string]any{
		"model":    cfg.Model,
		"messages": messages,
	}
	if opts.stream {
		reqBody["stream"] = true
	}
	if opts.maxTokens > 0 {
		reqBody["max_tokens"] = opts.maxTokens
	} else if opts.includeOptional && !opts.isPing {
		reqBody["temperature"] = 0.2
		if useJSONFormat {
			reqBody["response_format"] = map[string]string{"type": "json_object"}
		}
	}

	accept := "application/json, text/event-stream"
	if opts.stream {
		accept = "text/event-stream, application/json"
	}

	endpoint := buildProtocolURL(cfg.Endpoint, store.APITypeChat)
	bodyBytes, contentType, err := c.postJSON(ctx, endpoint, cfg.APIKey, timeout, reqBody, accept)
	if err != nil {
		return "", err
	}

	return parseChatCompletionsResponse(bodyBytes, contentType, opts.isPing)
}

func parseChatCompletionsResponse(bodyBytes []byte, contentType string, isPing bool) (string, error) {
	if isSSEResponse(bodyBytes, contentType) {
		return parseChatCompletionsSSE(bodyBytes, isPing)
	}

	var apiResp struct {
		Error *struct {
			Message string `json:"message"`
		} `json:"error"`
		Message string `json:"message"`
		Choices []struct {
			Message struct {
				Content json.RawMessage `json:"content"`
			} `json:"message"`
			Delta struct {
				Content json.RawMessage `json:"content"`
			} `json:"delta"`
			Text string `json:"text"`
		} `json:"choices"`
	}
	if err := json.Unmarshal(bodyBytes, &apiResp); err != nil {
		return "", &chatFormatError{Message: "模型响应格式异常，请确认接口符合 OpenAI Chat Completions 协议"}
	}
	if apiResp.Error != nil && strings.TrimSpace(apiResp.Error.Message) != "" && len(apiResp.Choices) == 0 {
		return "", &upstreamPayloadError{Message: sanitizeUpstreamDetail(apiResp.Error.Message)}
	}
	if len(apiResp.Choices) == 0 {
		if strings.TrimSpace(apiResp.Message) != "" {
			return "", &upstreamPayloadError{Message: sanitizeUpstreamDetail(apiResp.Message)}
		}
		return "", &chatFormatError{Message: "模型未返回有效内容"}
	}
	text := extractChatContent(apiResp.Choices[0].Message.Content)
	if text == "" {
		text = extractChatContent(apiResp.Choices[0].Delta.Content)
	}
	if text == "" {
		text = apiResp.Choices[0].Text
	}
	if strings.TrimSpace(text) == "" && !isPing {
		return "", fmt.Errorf("模型返回内容为空")
	}
	return text, nil
}

func parseChatCompletionsSSE(bodyBytes []byte, isPing bool) (string, error) {
	var sb strings.Builder
	sawChoices := false
	scanner := bufio.NewScanner(bytes.NewReader(bodyBytes))
	scanner.Buffer(make([]byte, 0, 64*1024), 2<<20)

	for scanner.Scan() {
		line := strings.TrimSpace(scanner.Text())
		if line == "" || strings.HasPrefix(line, ":") || strings.HasPrefix(line, "event:") {
			continue
		}
		if !strings.HasPrefix(line, "data:") {
			continue
		}
		payload := strings.TrimSpace(strings.TrimPrefix(line, "data:"))
		if payload == "" || payload == "[DONE]" {
			continue
		}
		var chunk struct {
			Error *struct {
				Message string `json:"message"`
			} `json:"error"`
			Choices []struct {
				Delta struct {
					Content json.RawMessage `json:"content"`
				} `json:"delta"`
				Message struct {
					Content json.RawMessage `json:"content"`
				} `json:"message"`
				Text string `json:"text"`
			} `json:"choices"`
		}
		if err := json.Unmarshal([]byte(payload), &chunk); err != nil {
			continue
		}
		if chunk.Error != nil && strings.TrimSpace(chunk.Error.Message) != "" && len(chunk.Choices) == 0 {
			return "", &upstreamPayloadError{Message: sanitizeUpstreamDetail(chunk.Error.Message)}
		}
		if len(chunk.Choices) == 0 {
			continue
		}
		sawChoices = true
		part := extractChatContent(chunk.Choices[0].Delta.Content)
		if part == "" {
			part = extractChatContent(chunk.Choices[0].Message.Content)
		}
		if part == "" {
			part = chunk.Choices[0].Text
		}
		if part != "" {
			sb.WriteString(part)
		}
	}

	if !sawChoices {
		return "", &chatFormatError{Message: "模型流式响应中未包含有效的 Chat Completions 数据块"}
	}
	text := sb.String()
	if strings.TrimSpace(text) == "" && !isPing {
		return "", fmt.Errorf("模型返回内容为空")
	}
	return text, nil
}

func isSSEResponse(bodyBytes []byte, contentType string) bool {
	if strings.Contains(strings.ToLower(contentType), "text/event-stream") {
		return true
	}
	trimmed := bytes.TrimSpace(bytes.TrimPrefix(bodyBytes, []byte("\xef\xbb\xbf")))
	return bytes.HasPrefix(trimmed, []byte("data:")) || bytes.HasPrefix(trimmed, []byte("event:"))
}

func extractChatContent(raw json.RawMessage) string {
	trimmed := bytes.TrimSpace(raw)
	if len(trimmed) == 0 || string(trimmed) == "null" {
		return ""
	}
	var str string
	if err := json.Unmarshal(trimmed, &str); err == nil {
		return str
	}
	var parts []struct {
		Type string          `json:"type"`
		Text json.RawMessage `json:"text"`
	}
	if err := json.Unmarshal(trimmed, &parts); err == nil {
		var sb strings.Builder
		for _, p := range parts {
			tTrim := bytes.TrimSpace(p.Text)
			if len(tTrim) == 0 || string(tTrim) == "null" {
				continue
			}
			var tStr string
			if err := json.Unmarshal(tTrim, &tStr); err == nil {
				sb.WriteString(tStr)
				continue
			}
			var tObj struct {
				Value string `json:"value"`
			}
			if err := json.Unmarshal(tTrim, &tObj); err == nil && tObj.Value != "" {
				sb.WriteString(tObj.Value)
			}
		}
		return sb.String()
	}
	return ""
}

func (c *Client) callResponses(
	ctx context.Context,
	cfg AgentConfig,
	timeout time.Duration,
	systemPrompt, userPrompt string,
	useJSONFormat bool,
	pingMaxTokens int,
	stream bool,
) (string, error) {
	reqBody := map[string]any{
		"model":        cfg.Model,
		"instructions": systemPrompt,
		"input":        userPrompt,
	}
	if stream {
		reqBody["stream"] = true
	}
	if pingMaxTokens > 0 {
		reqBody["max_output_tokens"] = pingMaxTokens
	} else if useJSONFormat {
		reqBody["text"] = map[string]any{
			"format": map[string]string{"type": "json_object"},
		}
	}

	accept := "application/json, text/event-stream"
	if stream {
		accept = "text/event-stream, application/json"
	}

	endpoint := buildProtocolURL(cfg.Endpoint, store.APITypeResponses)
	bodyBytes, contentType, err := c.postJSON(ctx, endpoint, cfg.APIKey, timeout, reqBody, accept)
	if err != nil {
		return "", err
	}

	if isSSEResponse(bodyBytes, contentType) {
		text, ok, sseErr := extractResponsesSSE(bodyBytes)
		if sseErr != nil {
			return "", sseErr
		}
		if !ok {
			return "", &chatFormatError{Message: "模型响应格式异常，请确认接口符合 OpenAI Responses 协议"}
		}
		if strings.TrimSpace(text) == "" && pingMaxTokens == 0 {
			return "", fmt.Errorf("模型未返回有效文本内容")
		}
		return text, nil
	}

	if errMsg := extractJSONErrorMessage(bodyBytes); errMsg != "" {
		return "", &upstreamPayloadError{Message: errMsg}
	}

	text, ok := extractResponsesContent(bodyBytes)
	if !ok {
		return "", &chatFormatError{Message: "模型响应格式异常，请确认接口符合 OpenAI Responses 协议"}
	}
	if strings.TrimSpace(text) == "" && pingMaxTokens == 0 {
		return "", fmt.Errorf("模型未返回有效文本内容")
	}
	return text, nil
}

func extractResponsesSSE(bodyBytes []byte) (string, bool, error) {
	var deltas strings.Builder
	var completedText string
	found := false

	scanner := bufio.NewScanner(bytes.NewReader(bodyBytes))
	scanner.Buffer(make([]byte, 0, 64*1024), 2<<20)
	for scanner.Scan() {
		line := strings.TrimSpace(scanner.Text())
		if !strings.HasPrefix(line, "data:") {
			continue
		}
		payload := strings.TrimSpace(strings.TrimPrefix(line, "data:"))
		if payload == "" || payload == "[DONE]" {
			continue
		}
		var ev struct {
			Type  string `json:"type"`
			Delta string `json:"delta"`
			Text  string `json:"text"`
			Error *struct {
				Message string `json:"message"`
			} `json:"error"`
			Response json.RawMessage `json:"response"`
		}
		if err := json.Unmarshal([]byte(payload), &ev); err != nil {
			continue
		}
		if ev.Error != nil && strings.TrimSpace(ev.Error.Message) != "" {
			return "", false, &upstreamPayloadError{Message: sanitizeUpstreamDetail(ev.Error.Message)}
		}
		if ev.Type == "response.output_text.delta" && ev.Delta != "" {
			found = true
			deltas.WriteString(ev.Delta)
		} else if ev.Type == "response.output_text.done" && ev.Text != "" && deltas.Len() == 0 {
			found = true
			deltas.WriteString(ev.Text)
		} else if len(ev.Response) > 0 {
			if txt, ok := extractResponsesContent(ev.Response); ok {
				found = true
				if strings.TrimSpace(txt) != "" {
					completedText = txt
				}
			}
		}
	}

	if deltas.Len() > 0 {
		return deltas.String(), true, nil
	}
	return completedText, found, nil
}

func extractResponsesContent(bodyBytes []byte) (string, bool) {
	var resp struct {
		OutputText string `json:"output_text"`
		Output     []struct {
			Type    string `json:"type"`
			Content []struct {
				Type string `json:"type"`
				Text string `json:"text"`
			} `json:"content"`
		} `json:"output"`
	}
	if err := json.Unmarshal(bodyBytes, &resp); err != nil {
		return "", false
	}
	if strings.TrimSpace(resp.OutputText) != "" {
		return resp.OutputText, true
	}
	var sb strings.Builder
	foundStructure := len(resp.Output) > 0
	for _, item := range resp.Output {
		for _, part := range item.Content {
			if part.Text != "" && (part.Type == "" || part.Type == "output_text" || part.Type == "text") {
				sb.WriteString(part.Text)
			}
		}
	}
	if sb.Len() > 0 {
		return sb.String(), true
	}
	return "", foundStructure
}

func (c *Client) postJSON(ctx context.Context, endpoint, apiKey string, timeout time.Duration, body map[string]any, accept string) ([]byte, string, error) {
	payloadBytes, err := json.Marshal(body)
	if err != nil {
		return nil, "", err
	}
	if timeout <= 0 {
		timeout = 60 * time.Second
	}
	reqCtx, cancel := context.WithTimeout(ctx, timeout)
	defer cancel()

	req, err := http.NewRequestWithContext(reqCtx, http.MethodPost, endpoint, bytes.NewReader(payloadBytes))
	if err != nil {
		return nil, "", err
	}
	req.Header.Set("Content-Type", "application/json")
	if accept != "" {
		req.Header.Set("Accept", accept)
	}
	if apiKey != "" {
		req.Header.Set("Authorization", "Bearer "+apiKey)
	}

	resp, err := c.httpClient.Do(req)
	if err != nil {
		return nil, "", err
	}
	defer resp.Body.Close()

	bodyBytes, err := io.ReadAll(io.LimitReader(resp.Body, 2<<20))
	if err != nil {
		return nil, "", fmt.Errorf("读取模型响应失败: %w", err)
	}
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		return nil, "", &upstreamStatusError{
			StatusCode: resp.StatusCode,
			Detail:     redactExactSecret(extractUpstreamErrorDetail(bodyBytes), apiKey),
		}
	}
	return bodyBytes, resp.Header.Get("Content-Type"), nil
}

func redactExactSecret(detail, secret string) string {
	s := strings.TrimSpace(secret)
	if len(s) >= 6 && strings.Contains(detail, s) {
		return strings.ReplaceAll(detail, s, "••••")
	}
	return detail
}

func extractJSONErrorMessage(bodyBytes []byte) string {
	var parsed struct {
		Error *struct {
			Message string `json:"message"`
		} `json:"error"`
		Detail  string `json:"detail"`
		Message string `json:"message"`
		Output  any    `json:"output"`
		Choices any    `json:"choices"`
	}
	if err := json.Unmarshal(bodyBytes, &parsed); err != nil {
		return ""
	}
	if parsed.Output != nil || parsed.Choices != nil {
		return ""
	}
	if parsed.Error != nil && strings.TrimSpace(parsed.Error.Message) != "" {
		return sanitizeUpstreamDetail(parsed.Error.Message)
	}
	if strings.TrimSpace(parsed.Message) != "" {
		return sanitizeUpstreamDetail(parsed.Message)
	}
	if strings.TrimSpace(parsed.Detail) != "" {
		return sanitizeUpstreamDetail(parsed.Detail)
	}
	return ""
}

func extractUpstreamErrorDetail(bodyBytes []byte) string {
	trimmed := strings.TrimSpace(string(bodyBytes))
	if trimmed == "" {
		return ""
	}
	var parsed struct {
		Error *struct {
			Message string `json:"message"`
		} `json:"error"`
		Message string `json:"message"`
		Detail  string `json:"detail"`
	}
	if err := json.Unmarshal(bodyBytes, &parsed); err == nil {
		if parsed.Error != nil && strings.TrimSpace(parsed.Error.Message) != "" {
			return sanitizeUpstreamDetail(parsed.Error.Message)
		}
		if strings.TrimSpace(parsed.Message) != "" {
			return sanitizeUpstreamDetail(parsed.Message)
		}
		if strings.TrimSpace(parsed.Detail) != "" {
			return sanitizeUpstreamDetail(parsed.Detail)
		}
	}
	lower := strings.ToLower(trimmed)
	if strings.HasPrefix(lower, "<!doctype") || strings.HasPrefix(lower, "<html") {
		return ""
	}
	return sanitizeUpstreamDetail(trimmed)
}

func sanitizeUpstreamDetail(raw string) string {
	s := strings.Join(strings.Fields(strings.TrimSpace(raw)), " ")
	if s == "" {
		return ""
	}
	// Redact any secret token echoed back by an upstream gateway.
	fields := strings.Split(s, " ")
	for i, f := range fields {
		clean := strings.Trim(f, `"'.,:;()[]`)
		if strings.HasPrefix(clean, "sk-") && len(clean) > 10 {
			fields[i] = strings.Replace(f, clean, "sk-••••", 1)
		}
	}
	s = strings.Join(fields, " ")
	runes := []rune(s)
	if len(runes) > 180 {
		return string(runes[:180]) + "…"
	}
	return s
}

func apiTypeLabel(t string) string {
	if store.NormalizeAPIType(t) == store.APITypeResponses {
		return "Responses"
	}
	return "Chat Completions"
}

func formatFriendlyRoleError(roleName string, err error) error {
	prefix := ""
	if roleName != "" {
		prefix = fmt.Sprintf("「%s」", roleName)
	}
	if errors.Is(err, context.DeadlineExceeded) {
		return fmt.Errorf("%s请求超时，可在设置中调大超时秒数后重试", prefix)
	}
	var statusErr *upstreamStatusError
	if errors.As(err, &statusErr) {
		detailSuffix := ""
		if statusErr.Detail != "" {
			detailSuffix = "（" + statusErr.Detail + "）"
		}
		switch statusErr.StatusCode {
		case http.StatusUnauthorized, http.StatusForbidden:
			return fmt.Errorf("%s鉴权失败（HTTP %d），请检查该角色的 API Key%s", prefix, statusErr.StatusCode, detailSuffix)
		case http.StatusNotFound:
			return fmt.Errorf("%s端点或模型名称不存在（HTTP 404），请检查端点地址、接口类型与 Model 名称%s", prefix, detailSuffix)
		case http.StatusTooManyRequests:
			return fmt.Errorf("%s触发限流或额度不足（HTTP 429），请稍后重试%s", prefix, detailSuffix)
		case http.StatusBadRequest, http.StatusUnprocessableEntity:
			return fmt.Errorf("%s拒绝了请求参数（HTTP %d），请确认所选接口类型（Chat / Responses）与模型匹配%s", prefix, statusErr.StatusCode, detailSuffix)
		default:
			return fmt.Errorf("%s模型服务暂时异常（HTTP %d），请稍后重试%s", prefix, statusErr.StatusCode, detailSuffix)
		}
	}
	var payloadErr *upstreamPayloadError
	if errors.As(err, &payloadErr) {
		return fmt.Errorf("%s模型接口返回错误：%s", prefix, payloadErr.Message)
	}
	var fmtErr *chatFormatError
	if errors.As(err, &fmtErr) {
		return fmt.Errorf("%s%s", prefix, fmtErr.Message)
	}
	return fmt.Errorf("%s无法连接模型服务，请检查网络与端点地址（%v）", prefix, err)
}

// rawModelResponse is the strict wire schema expected from the decision role LLM.
type rawModelResponse struct {
	AssistantReply string        `json:"assistant_reply"`
	Operations     []rawModelOp  `json:"operations"`
	Questions      []rawQuestion `json:"questions"`
}

type rawQuestion struct {
	Prompt  string   `json:"prompt"`
	Options []string `json:"options"`
}

type rawModelOp struct {
	Kind            string          `json:"kind"`
	SourceQuote     string          `json:"source_quote"`
	DisplayName     string          `json:"display_name"`
	ParentName      string          `json:"parent_name"`
	Platform        string          `json:"platform"`
	ItemType        string          `json:"item_type"`
	Category        string          `json:"category"`
	Market          string          `json:"market"`
	Amount          json.RawMessage `json:"amount"`
	MonthlyAmount   json.RawMessage `json:"monthly_amount"`
	MonthsCovered   *int            `json:"months_covered"`
	Currency        string          `json:"currency"`
	ValuationDate   string          `json:"valuation_date"`
	IsEstimated     bool            `json:"is_estimated"`
	Direction       string          `json:"direction"`
	AccountID       string          `json:"account_id"`
	ItemID          string          `json:"item_id"`
	Children        []rawModelOp    `json:"children"`
	FromCurrency    string          `json:"from_currency"`
	ToCurrency      string          `json:"to_currency"`
	Rate            json.RawMessage `json:"rate"`
	RateDate        string          `json:"rate_date"`
	RateSource      string          `json:"rate_source"`
	Note            string          `json:"note"`
	SuggestedPreset string          `json:"suggested_preset"`
	ExpectedIncome  json.RawMessage `json:"expected_income"`
	LivingExpense   json.RawMessage `json:"living_expense"`
	AccountNames    []string        `json:"account_names"`
}

// ValidateAndBuildProposal parses model JSON output, validates every number and currency using exact
// fixed-point math, resolves existing accounts to prevent duplicates, and flags missing FX rates.
func ValidateAndBuildProposal(rawJSON string, ec ExtractContext) (DraftProposal, error) {
	var parsed rawModelResponse
	if err := json.Unmarshal([]byte(rawJSON), &parsed); err != nil {
		return DraftProposal{}, fmt.Errorf("决策角色返回的 JSON 结构无效: %w", err)
	}

	reportCurr := review.NormalizeCurrency(ec.ReportCurrency)
	knownFX := make(map[string]bool)
	knownFX[reportCurr] = true
	for _, c := range ec.ExistingFXCurrencies {
		knownFX[review.NormalizeCurrency(c)] = true
	}

	for _, rop := range parsed.Operations {
		if rop.Kind == "upsert_fx_rate" {
			fc := review.NormalizeCurrency(rop.FromCurrency)
			if fc != "" {
				knownFX[fc] = true
			}
		}
	}

	proposal := DraftProposal{
		VersionID:        ec.VersionID,
		ExpectedRevision: ec.Revision,
		AssistantReply:   strings.TrimSpace(parsed.AssistantReply),
		Operations:       make([]store.CandidateOperation, 0),
	}
	if proposal.AssistantReply == "" {
		proposal.AssistantReply = "已综合正反方讨论意见并整理出以下候选修改，确认前你可以直接编辑每一项。"
	}

	missingFXWarnings := make(map[string]bool)

	for _, rop := range parsed.Operations {
		switch rop.Kind {
		case "upsert_balance":
			cand, missingCurrs, childWarnings, summary, err := buildCandidateBalance(rop, ec, knownFX)
			if err != nil {
				proposal.Warnings = append(proposal.Warnings, fmt.Sprintf("已跳过无效余额项「%s」：%v", rop.DisplayName, err))
				continue
			}
			proposal.Warnings = append(proposal.Warnings, childWarnings...)
			needsFX := ""
			for _, mc := range missingCurrs {
				missingFXWarnings[mc] = true
				if needsFX == "" {
					needsFX = mc
				}
			}
			proposal.Operations = append(proposal.Operations, store.CandidateOperation{
				OpID:            uuid.NewString(),
				Kind:            "upsert_balance",
				Selected:        true,
				Summary:         summary,
				SourceQuote:     rop.SourceQuote,
				NeedsFXCurrency: needsFX,
				Balance:         &cand,
			})

		case "delete_balance":
			name := firstNonEmpty(rop.DisplayName, rop.Platform)
			matchedAccID := strings.TrimSpace(rop.AccountID)
			matchedItemID := strings.TrimSpace(rop.ItemID)
			if matchedAccID == "" && matchedItemID == "" && name != "" {
				// Prefer exact DisplayName match first; only fall back to substring/platform if uniquely unambiguous
				for _, ref := range ec.ExistingBalances {
					if strings.EqualFold(strings.TrimSpace(ref.DisplayName), name) {
						matchedAccID = ref.AccountID
						matchedItemID = ref.ItemID
						break
					}
				}
				if matchedAccID == "" && matchedItemID == "" {
					var candidates []CompactBalanceRef
					lowerName := strings.ToLower(name)
					for _, ref := range ec.ExistingBalances {
						if ref.ParentItemID != "" {
							continue
						}
						if strings.Contains(strings.ToLower(ref.DisplayName), lowerName) ||
							(ref.Platform != "" && strings.EqualFold(strings.TrimSpace(ref.Platform), name)) {
							candidates = append(candidates, ref)
						}
					}
					if len(candidates) == 1 {
						matchedAccID = candidates[0].AccountID
						matchedItemID = candidates[0].ItemID
					} else if len(candidates) > 1 {
						proposal.Warnings = append(proposal.Warnings, fmt.Sprintf("删除指令「%s」匹配到多个已有账户，已跳过以避免误删，请指定具体账户名称。", name))
						continue
					}
				}
			}
			if matchedItemID == "" && matchedAccID == "" && name == "" {
				continue
			}
			proposal.Operations = append(proposal.Operations, store.CandidateOperation{
				OpID:        uuid.NewString(),
				Kind:        "delete_balance",
				Selected:    true,
				Summary:     fmt.Sprintf("移除已销户/结清项目：%s", firstNonEmpty(name, "指定账户")),
				SourceQuote: rop.SourceQuote,
				DeleteBalance: &store.CandidateDeleteBalanceOp{
					ItemID:      matchedItemID,
					AccountID:   matchedAccID,
					DisplayName: name,
				},
			})

		case "carry_over_remaining":
			var matchedIDs []string
			if len(rop.AccountNames) > 0 {
				for _, name := range rop.AccountNames {
					for _, ref := range ec.ExistingBalances {
						if ref.CarriedFromYear != nil && !ref.Confirmed &&
							(strings.Contains(strings.ToLower(ref.DisplayName), strings.ToLower(name)) ||
								strings.Contains(strings.ToLower(ref.Platform), strings.ToLower(name))) {
							matchedIDs = append(matchedIDs, ref.ItemID)
						}
					}
				}
			}
			summary := "确认沿用其余未变动的上年账户（保留原估值日期）"
			if len(matchedIDs) > 0 {
				summary = fmt.Sprintf("确认沿用指定的 %d 个上年账户（保留原估值日期）", len(matchedIDs))
			}
			proposal.Operations = append(proposal.Operations, store.CandidateOperation{
				OpID:             uuid.NewString(),
				Kind:             "carry_over_remaining",
				Selected:         true,
				Summary:          summary,
				SourceQuote:      rop.SourceQuote,
				CarryOverItemIDs: matchedIDs,
			})

		case "set_savings":
			curr := review.NormalizeCurrency(firstNonEmpty(rop.Currency, reportCurr))
			amtStr, err := rawNumToString(rop.Amount)
			if err != nil {
				proposal.Warnings = append(proposal.Warnings, "自报年度结余金额格式无效，已跳过。")
				continue
			}
			minor, err := review.ParseDecimalToMinor(amtStr, curr)
			if err != nil {
				proposal.Warnings = append(proposal.Warnings, "自报年度结余金额解析失败，已跳过。")
				continue
			}
			needsFX := ""
			if !knownFX[curr] {
				needsFX = curr
				missingFXWarnings[curr] = true
			}
			estTag := ""
			if rop.IsEstimated {
				estTag = "（估算）"
			}
			proposal.Operations = append(proposal.Operations, store.CandidateOperation{
				OpID:            uuid.NewString(),
				Kind:            "set_savings",
				Selected:        true,
				Summary:         fmt.Sprintf("自报年度结余：%s %s%s", review.FormatMinorPlain(minor, curr), curr, estTag),
				SourceQuote:     rop.SourceQuote,
				NeedsFXCurrency: needsFX,
				Savings: &store.SavingsUpdateInput{
					AmountMinor: &minor,
					Currency:    curr,
					IsEstimated: rop.IsEstimated,
					SourceQuote: rop.SourceQuote,
				},
			})

		case "upsert_cashflow":
			curr := review.NormalizeCurrency(firstNonEmpty(rop.Currency, reportCurr))
			dir := rop.Direction
			if dir != review.DirIncome && dir != review.DirExpense && dir != review.DirAllocation {
				dir = review.DirExpense
			}
			var minor int64
			var monthlyPtr *int64
			var monthsPtr *int
			if len(rop.MonthlyAmount) > 0 && string(rop.MonthlyAmount) != "null" && rop.MonthsCovered != nil && *rop.MonthsCovered >= 1 && *rop.MonthsCovered <= 24 {
				if mStr, err := rawNumToString(rop.MonthlyAmount); err == nil {
					if mm, err := review.ParseDecimalToMinor(mStr, curr); err == nil && mm >= 0 {
						monthlyPtr = &mm
						mc := *rop.MonthsCovered
						monthsPtr = &mc
						minor = mm * int64(mc)
					}
				}
			}
			if monthlyPtr == nil {
				aStr, err := rawNumToString(rop.Amount)
				if err != nil {
					proposal.Warnings = append(proposal.Warnings, fmt.Sprintf("收支项「%s」金额无效，已跳过。", rop.DisplayName))
					continue
				}
				mm, err := review.ParseDecimalToMinor(aStr, curr)
				if err != nil {
					proposal.Warnings = append(proposal.Warnings, fmt.Sprintf("收支项「%s」金额解析失败，已跳过。", rop.DisplayName))
					continue
				}
				if mm < 0 {
					proposal.Warnings = append(proposal.Warnings, fmt.Sprintf("收支项「%s」金额不能为负数，已跳过。", rop.DisplayName))
					continue
				}
				minor = mm
			}
			name := firstNonEmpty(rop.DisplayName, review.CategoryLabel(rop.Category))
			needsFX := ""
			if !knownFX[curr] {
				needsFX = curr
				missingFXWarnings[curr] = true
			}
			summaryText := fmt.Sprintf("全年%s · %s：%s %s", dirLabel(dir), name, review.FormatMinorPlain(minor, curr), curr)
			if strings.TrimSpace(rop.ParentName) != "" {
				summaryText += fmt.Sprintf("（归属「%s」其中项，不重复计入）", strings.TrimSpace(rop.ParentName))
			}
			proposal.Operations = append(proposal.Operations, store.CandidateOperation{
				OpID:               uuid.NewString(),
				Kind:               "upsert_cashflow",
				Selected:           true,
				Summary:            summaryText,
				SourceQuote:        rop.SourceQuote,
				NeedsFXCurrency:    needsFX,
				CashflowParentName: strings.TrimSpace(rop.ParentName),
				Cashflow: &store.CashflowUpsertInput{
					Direction:          dir,
					Category:           rop.Category,
					Name:               name,
					MonthlyAmountMinor: monthlyPtr,
					MonthsCovered:      monthsPtr,
					AmountMinor:        minor,
					Currency:           curr,
					IsEstimated:        rop.IsEstimated,
					SourceType:         review.SourceAgent,
					SourceQuote:        rop.SourceQuote,
				},
			})

		case "upsert_fx_rate":
			fc := review.NormalizeCurrency(rop.FromCurrency)
			tc := review.NormalizeCurrency(firstNonEmpty(rop.ToCurrency, reportCurr))
			rStr, err := rawNumToString(rop.Rate)
			if err != nil {
				proposal.Warnings = append(proposal.Warnings, fmt.Sprintf("汇率 %s->%s 格式无效，已跳过。", fc, tc))
				continue
			}
			rateMicro, err := review.ParseRateToMicro(rStr)
			if err != nil {
				proposal.Warnings = append(proposal.Warnings, fmt.Sprintf("汇率 %s->%s 解析失败，已跳过。", fc, tc))
				continue
			}
			rDate := firstNonEmpty(rop.RateDate, ec.Today)
			rSrc := firstNonEmpty(rop.RateSource, "对话录入")
			proposal.Operations = append(proposal.Operations, store.CandidateOperation{
				OpID:        uuid.NewString(),
				Kind:        "upsert_fx_rate",
				Selected:    true,
				Summary:     fmt.Sprintf("汇率 %s → %s = %s", fc, tc, review.FormatRateMicro(rateMicro)),
				SourceQuote: rop.SourceQuote,
				FXRate: &store.FXRateInput{
					FromCurrency: fc,
					ToCurrency:   tc,
					RateMicro:    rateMicro,
					RateDate:     rDate,
					Source:       rSrc,
				},
			})

		case "set_plan_preference":
			note := strings.TrimSpace(rop.Note)
			var expInc, livExp *int64
			if len(rop.ExpectedIncome) > 0 && string(rop.ExpectedIncome) != "null" {
				if s, err := rawNumToString(rop.ExpectedIncome); err == nil {
					if m, err := review.ParseDecimalToMinor(s, reportCurr); err == nil {
						expInc = &m
					}
				}
			}
			if len(rop.LivingExpense) > 0 && string(rop.LivingExpense) != "null" {
				if s, err := rawNumToString(rop.LivingExpense); err == nil {
					if m, err := review.ParseDecimalToMinor(s, reportCurr); err == nil {
						livExp = &m
					}
				}
			}
			if note == "" && expInc == nil && livExp == nil {
				continue
			}
			proposal.Operations = append(proposal.Operations, store.CandidateOperation{
				OpID:        uuid.NewString(),
				Kind:        "set_plan_preference",
				Selected:    true,
				Summary:     fmt.Sprintf("明年计划偏好：%s", firstNonEmpty(note, "更新预算假设")),
				SourceQuote: rop.SourceQuote,
				PlanPreference: &store.CandidatePlanPrefOp{
					Note:                note,
					SuggestedPreset:     rop.SuggestedPreset,
					ExpectedIncomeMinor: expInc,
					LivingExpenseMinor:  livExp,
				},
			})
		}
	}

	for _, q := range parsed.Questions {
		if strings.TrimSpace(q.Prompt) == "" {
			continue
		}
		proposal.Questions = append(proposal.Questions, ClarifyingQuestion{
			ID:      uuid.NewString(),
			Prompt:  strings.TrimSpace(q.Prompt),
			Options: q.Options,
		})
	}

	for curr := range missingFXWarnings {
		proposal.Warnings = append(proposal.Warnings, fmt.Sprintf("检测到外币 %s 尚未设置折算 %s 的汇率；你可以先确认其余数字，稍后在汇率栏补充。", curr, reportCurr))
	}

	return proposal, nil
}

func buildCandidateBalance(rop rawModelOp, ec ExtractContext, knownFX map[string]bool) (store.CandidateBalanceOp, []string, []string, string, error) {
	name := strings.TrimSpace(rop.DisplayName)
	if name == "" {
		name = strings.TrimSpace(rop.Platform)
	}

	// Safe account matching (performed first so note-only or metadata-only updates can inherit existing amount/currency):
	// 1. Validate explicit item_id / account_id against existing context.
	// 2. Otherwise match ONLY by exact DisplayName (disambiguated by platform) or unique single-account platform match.
	// NEVER blindly match by (Platform + Category), which would silently overwrite sibling accounts on the same broker/bank!
	var matchedRef *CompactBalanceRef
	if rawItemID := strings.TrimSpace(rop.ItemID); rawItemID != "" {
		for i := range ec.ExistingBalances {
			if ec.ExistingBalances[i].ItemID == rawItemID {
				matchedRef = &ec.ExistingBalances[i]
				break
			}
		}
	}
	if matchedRef == nil {
		if rawAccID := strings.TrimSpace(rop.AccountID); rawAccID != "" {
			for i := range ec.ExistingBalances {
				if ec.ExistingBalances[i].AccountID == rawAccID && ec.ExistingBalances[i].ParentItemID == "" {
					matchedRef = &ec.ExistingBalances[i]
					break
				}
			}
		}
	}
	if matchedRef == nil && name != "" {
		plat := strings.TrimSpace(rop.Platform)
		var exactMatches []*CompactBalanceRef
		for i := range ec.ExistingBalances {
			ref := &ec.ExistingBalances[i]
			if ref.ParentItemID != "" {
				continue
			}
			if strings.EqualFold(strings.TrimSpace(ref.DisplayName), name) {
				exactMatches = append(exactMatches, ref)
			}
		}
		if len(exactMatches) == 1 {
			matchedRef = exactMatches[0]
		} else if len(exactMatches) > 1 && plat != "" {
			for _, ref := range exactMatches {
				if strings.EqualFold(strings.TrimSpace(ref.Platform), plat) {
					matchedRef = ref
					break
				}
			}
		}
		// If no top-level account matched, allow unique exact DisplayName match on an existing child sub-item (e.g. updating a child's note)
		if matchedRef == nil && len(rop.Children) == 0 {
			var childExact []*CompactBalanceRef
			for i := range ec.ExistingBalances {
				ref := &ec.ExistingBalances[i]
				if ref.ParentItemID == "" {
					continue
				}
				if strings.EqualFold(strings.TrimSpace(ref.DisplayName), name) {
					childExact = append(childExact, ref)
				}
			}
			if len(childExact) == 1 {
				matchedRef = childExact[0]
			}
		}
		// If user only spoke the platform name (e.g. "招行 25万") and there is uniquely ONE top-level account on that platform
		if matchedRef == nil && plat != "" && strings.EqualFold(name, plat) {
			var platMatches []*CompactBalanceRef
			for i := range ec.ExistingBalances {
				ref := &ec.ExistingBalances[i]
				if ref.ParentItemID == "" && strings.EqualFold(strings.TrimSpace(ref.Platform), plat) {
					platMatches = append(platMatches, ref)
				}
			}
			if len(platMatches) == 1 {
				matchedRef = platMatches[0]
			}
		}
	}

	if name == "" && matchedRef != nil {
		name = matchedRef.DisplayName
	}
	if name == "" {
		return store.CandidateBalanceOp{}, nil, nil, "", fmt.Errorf("缺少账户名称")
	}

	matchedAccID := ""
	matchedItemID := ""
	if matchedRef != nil {
		matchedAccID = matchedRef.AccountID
		matchedItemID = matchedRef.ItemID
	}

	currFallback := ec.ReportCurrency
	if matchedRef != nil && strings.TrimSpace(matchedRef.Currency) != "" {
		currFallback = matchedRef.Currency
	}
	curr := review.NormalizeCurrency(firstNonEmpty(rop.Currency, currFallback))

	amtStr, err := rawNumToString(rop.Amount)
	if err != nil {
		if matchedRef != nil && strings.TrimSpace(matchedRef.Amount) != "" {
			amtStr = matchedRef.Amount
		} else {
			return store.CandidateBalanceOp{}, nil, nil, "", err
		}
	}
	minor, err := review.ParseDecimalToMinor(amtStr, curr)
	if err != nil {
		return store.CandidateBalanceOp{}, nil, nil, "", err
	}
	if minor < 0 {
		return store.CandidateBalanceOp{}, nil, nil, "", fmt.Errorf("余额金额不能为负数（负债请直接填正数本金）")
	}

	cat := strings.TrimSpace(rop.Category)
	if cat == "mortgage" {
		cat = review.CatLongTermDebt
	}
	if cat == "" && matchedRef != nil {
		cat = matchedRef.Category
	}
	itemType := strings.TrimSpace(rop.ItemType)
	if itemType == "" && matchedRef != nil {
		itemType = matchedRef.ItemType
	}
	if review.IsLiabilityCategory(cat) {
		itemType = review.ItemTypeLiability
	} else if itemType != review.ItemTypeLiability {
		itemType = review.ItemTypeAsset
	}
	if cat == "" {
		if itemType == review.ItemTypeLiability {
			cat = review.CatDebt
		} else {
			cat = review.CatOtherAsset
		}
	}
	if itemType == review.ItemTypeLiability && !review.IsLiabilityCategory(cat) {
		cat = review.CatDebt
	}
	platform := strings.TrimSpace(rop.Platform)
	if platform == "" && matchedRef != nil {
		platform = matchedRef.Platform
	}
	market := strings.TrimSpace(rop.Market)
	if market == "" && matchedRef != nil {
		market = matchedRef.Market
	}
	valDateFallback := ec.Today
	rawAmtTrimmed := strings.TrimSpace(string(rop.Amount))
	if matchedRef != nil && (rawAmtTrimmed == "" || rawAmtTrimmed == "null") && matchedRef.ValuationDate != "" {
		valDateFallback = matchedRef.ValuationDate
	}
	valDate := firstNonEmpty(rop.ValuationDate, valDateFallback)

	// Preserve existing note if AI omitted note while updating amount; apply new note if provided
	note := strings.TrimSpace(rop.Note)
	if note == "" && matchedRef != nil {
		note = matchedRef.Note
	}

	cand := store.CandidateBalanceOp{
		AccountID:     matchedAccID,
		ItemID:        matchedItemID,
		DisplayName:   name,
		Platform:      platform,
		ItemType:      itemType,
		Category:      cat,
		Market:        market,
		AmountMinor:   minor,
		Currency:      curr,
		ValuationDate: valDate,
		IsEstimated:   rop.IsEstimated,
		SourceQuote:   rop.SourceQuote,
		Note:          note,
	}

	missingSet := make(map[string]bool)
	var missingCurrs []string
	recordMissingFX := func(c string) {
		if !knownFX[c] && !missingSet[c] {
			missingSet[c] = true
			missingCurrs = append(missingCurrs, c)
		}
	}
	recordMissingFX(curr)

	var childWarnings []string
	for _, rch := range rop.Children {
		chName := firstNonEmpty(rch.DisplayName, review.CategoryLabel(rch.Category))
		var matchedChild *CompactBalanceRef
		if matchedItemID != "" && chName != "" {
			for i := range ec.ExistingBalances {
				ref := &ec.ExistingBalances[i]
				if ref.ParentItemID == matchedItemID && strings.EqualFold(strings.TrimSpace(ref.DisplayName), chName) {
					matchedChild = ref
					break
				}
			}
		}
		chCurrFallback := curr
		if matchedChild != nil && matchedChild.Currency != "" {
			chCurrFallback = matchedChild.Currency
		}
		chCurr := review.NormalizeCurrency(firstNonEmpty(rch.Currency, chCurrFallback))
		chAmtStr, err := rawNumToString(rch.Amount)
		if err != nil {
			if matchedChild != nil && matchedChild.Amount != "" {
				chAmtStr = matchedChild.Amount
			} else {
				childWarnings = append(childWarnings, fmt.Sprintf("「%s」下子项「%s」金额缺失，已跳过。", name, rch.DisplayName))
				continue
			}
		}
		chMinor, err := review.ParseDecimalToMinor(chAmtStr, chCurr)
		if err != nil || chMinor < 0 {
			childWarnings = append(childWarnings, fmt.Sprintf("「%s」下子项「%s」金额无效，已跳过。", name, rch.DisplayName))
			continue
		}
		chType := firstNonEmpty(rch.ItemType, itemType)
		if chType != itemType {
			chType = itemType
		}
		chCat := strings.TrimSpace(rch.Category)
		if chCat == "mortgage" {
			chCat = review.CatLongTermDebt
		}
		if chCat == "" {
			if chType == review.ItemTypeLiability {
				if review.IsLiabilityCategory(cat) {
					chCat = cat
				} else {
					chCat = review.CatDebt
				}
			} else {
				chCat = review.CatOtherAsset
			}
		}
		if chType == review.ItemTypeLiability && !review.IsLiabilityCategory(chCat) {
			chCat = review.CatDebt
		}
		chNote := strings.TrimSpace(rch.Note)
		if chNote == "" && matchedChild != nil {
			chNote = matchedChild.Note
		}
		chItemID := ""
		if matchedChild != nil {
			chItemID = matchedChild.ItemID
		}
		recordMissingFX(chCurr)
		cand.Children = append(cand.Children, store.CandidateBalanceOp{
			ItemID:        chItemID,
			DisplayName:   chName,
			Platform:      firstNonEmpty(rch.Platform, cand.Platform),
			ItemType:      chType,
			Category:      chCat,
			Market:        firstNonEmpty(rch.Market, cand.Market),
			AmountMinor:   chMinor,
			Currency:      chCurr,
			ValuationDate: firstNonEmpty(rch.ValuationDate, valDate),
			IsEstimated:   rch.IsEstimated || rop.IsEstimated,
			SourceQuote:   firstNonEmpty(rch.SourceQuote, rop.SourceQuote),
			Note:          chNote,
		})
	}

	estTag := ""
	if cand.IsEstimated {
		estTag = "（约）"
	}
	summary := fmt.Sprintf("%s：%s %s%s", cand.DisplayName, review.FormatMinorPlain(cand.AmountMinor, cand.Currency), cand.Currency, estTag)
	if len(cand.Children) > 0 {
		summary += fmt.Sprintf("（含 %d 项拆分，不重复加总）", len(cand.Children))
	}
	if cand.Note != "" && (matchedRef == nil || cand.Note != matchedRef.Note) {
		notePreview := cand.Note
		if runes := []rune(notePreview); len(runes) > 28 {
			notePreview = string(runes[:28]) + "…"
		}
		summary += " · 备注：" + notePreview
	}
	return cand, missingCurrs, childWarnings, summary, nil
}

func rawNumToString(raw json.RawMessage) (string, error) {
	s := strings.TrimSpace(string(raw))
	if s == "" || s == "null" {
		return "", fmt.Errorf("missing numeric value")
	}
	if strings.HasPrefix(s, `"`) && strings.HasSuffix(s, `"`) {
		var unq string
		if err := json.Unmarshal(raw, &unq); err != nil {
			return "", err
		}
		return strings.TrimSpace(unq), nil
	}
	return s, nil
}

func extractJSONObject(s string) string {
	s = strings.TrimSpace(s)
	// Strip <think>...</think> reasoning blocks if a reasoning model emitted them before JSON.
	for {
		lower := strings.ToLower(s)
		startThink := strings.Index(lower, "<think>")
		if startThink < 0 {
			break
		}
		endThink := strings.Index(lower[startThink:], "</think>")
		if endThink < 0 {
			break
		}
		s = strings.TrimSpace(s[:startThink] + s[startThink+endThink+len("</think>"):])
	}
	if strings.HasPrefix(s, "```") {
		lines := strings.Split(s, "\n")
		if len(lines) >= 2 {
			lines = lines[1:]
			if len(lines) > 0 && strings.HasPrefix(strings.TrimSpace(lines[len(lines)-1]), "```") {
				lines = lines[:len(lines)-1]
			}
			s = strings.Join(lines, "\n")
		}
	}
	start := strings.Index(s, "{")
	if start >= 0 {
		// Scan for the balanced JSON object matching the opening brace so trailing prose containing '}' won't break parsing.
		depth := 0
		inString := false
		escaped := false
		for i := start; i < len(s); i++ {
			ch := s[i]
			if inString {
				if escaped {
					escaped = false
					continue
				}
				if ch == '\\' {
					escaped = true
				} else if ch == '"' {
					inString = false
				}
				continue
			}
			switch ch {
			case '"':
				inString = true
			case '{':
				depth++
			case '}':
				depth--
				if depth == 0 {
					return s[start : i+1]
				}
			}
		}
		end := strings.LastIndex(s, "}")
		if end > start {
			return s[start : end+1]
		}
	}
	return s
}

func firstNonEmpty(vals ...string) string {
	for _, v := range vals {
		if strings.TrimSpace(v) != "" {
			return strings.TrimSpace(v)
		}
	}
	return ""
}

func dirLabel(d string) string {
	switch d {
	case review.DirIncome:
		return "收入"
	case review.DirAllocation:
		return "资金调配"
	default:
		return "支出"
	}
}
