package agent

import (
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
func TeamConfigFromStore(rec store.LLMTeamConfigRecord) TeamConfig {
	timeout := rec.TimeoutSeconds
	if timeout < 5 || timeout > 300 {
		timeout = 60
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
		Timeout:  time.Duration(timeout) * time.Second,
	}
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
	for _, suffix := range []string{"/chat/completions", "/responses"} {
		if strings.HasSuffix(strings.ToLower(s), suffix) {
			s = strings.TrimRight(s[:len(s)-len(suffix)], "/")
		}
	}
	return strings.ToLower(s)
}

func buildProtocolURL(endpoint, apiType string) string {
	ep := strings.TrimRight(strings.TrimSpace(endpoint), "/")
	lower := strings.ToLower(ep)
	switch store.NormalizeAPIType(apiType) {
	case store.APITypeResponses:
		if strings.HasSuffix(lower, "/responses") {
			return ep
		}
		if strings.HasSuffix(lower, "/chat/completions") {
			ep = strings.TrimRight(ep[:len(ep)-len("/chat/completions")], "/")
		}
		return ep + "/responses"
	default:
		if strings.HasSuffix(lower, "/chat/completions") {
			return ep
		}
		if strings.HasSuffix(lower, "/responses") {
			ep = strings.TrimRight(ep[:len(ep)-len("/responses")], "/")
		}
		return ep + "/chat/completions"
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
	TotalAssets      string   `json:"total_assets"`
	TotalLiabilities string   `json:"total_liabilities"`
	NetWorth         string   `json:"net_worth"`
	ConfirmedCash    string   `json:"confirmed_cash"`
	IsPartial        bool     `json:"is_partial"`
	EstimatedCount   int      `json:"estimated_count"`
	MissingFX        []string `json:"missing_fx,omitempty"`
	Categories       []string `json:"categories,omitempty"`
	YoYNote          string   `json:"yoy_note,omitempty"`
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

// NewClient constructs a team client from static TeamConfig.
func NewClient(cfg TeamConfig) *Client {
	return &Client{
		cfg:        cfg,
		httpClient: &http.Client{},
	}
}

// NewDynamicClient constructs a team client whose config is resolved dynamically (e.g. from SQLite with env fallback).
func NewDynamicClient(fallback TeamConfig, provider func(context.Context) TeamConfig) *Client {
	return &Client{
		cfg:            fallback,
		configProvider: provider,
		httpClient:     &http.Client{},
	}
}

func (c *Client) effectiveConfig(ctx context.Context) TeamConfig {
	tc := c.cfg
	if c.configProvider != nil {
		dyn := c.configProvider(ctx)
		if dyn.HasAnyConfig() {
			tc = dyn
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

// Extract runs a full turn-by-turn team discussion synchronously (Pro -> Con -> Decision) and returns the proposal.
func (c *Client) Extract(ctx context.Context, userMessage string, ec ExtractContext) (DraftProposal, error) {
	return c.RunTeamTurn(ctx, userMessage, ec, nil)
}

// RunTeamTurn runs the 3-role team sequentially (Pro -> Con -> Decision), optionally emitting live events for SSE streaming.
func (c *Client) RunTeamTurn(ctx context.Context, userMessage string, ec ExtractContext, emit func(TeamEvent)) (DraftProposal, error) {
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
	proMsg := RoleMessage{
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
	conMsg := RoleMessage{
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
	proSummary := firstNonEmpty(proMsg.Content, "（正方未发言）")
	conSummary := firstNonEmpty(conMsg.Content, "（反方未发言）")
	decSystemPrompt := decCfg.EffectivePrompt() + decisionOutputContract()
	decUserPrompt := fmt.Sprintf(
		"当前复盘上下文（JSON）：\n%s\n\n用户本轮输入：\n%s\n\n【正方发言】：\n%s\n\n【反方发言】：\n%s\n\n请综合正反方观点直接回复用户，并将用户提到的具体财务数据整理为 JSON 候选修改。",
		string(contextJSON), userMessage, proSummary, conSummary,
	)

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
}

func (e *upstreamStatusError) Error() string {
	return fmt.Sprintf("upstream HTTP %d", e.StatusCode)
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
	apiType := store.NormalizeAPIType(cfg.APIType)
	if apiType == store.APITypeResponses {
		text, err := c.callResponses(ctx, cfg, timeout, systemPrompt, userPrompt, useJSONFormat, pingMaxTokens)
		if err != nil && useJSONFormat && isParamRejectError(err) {
			return c.callResponses(ctx, cfg, timeout, systemPrompt, userPrompt, false, pingMaxTokens)
		}
		return text, err
	}

	text, err := c.callChatCompletions(ctx, cfg, timeout, systemPrompt, userPrompt, useJSONFormat, pingMaxTokens, true)
	if err != nil && isParamRejectError(err) {
		// Retry once without optional response_format/temperature for strict OpenAI-compatible models/gateways.
		return c.callChatCompletions(ctx, cfg, timeout, systemPrompt, userPrompt, false, pingMaxTokens, false)
	}
	return text, err
}

func isParamRejectError(err error) bool {
	var statusErr *upstreamStatusError
	return errors.As(err, &statusErr) &&
		(statusErr.StatusCode == http.StatusBadRequest || statusErr.StatusCode == http.StatusUnprocessableEntity)
}

func (c *Client) callChatCompletions(
	ctx context.Context,
	cfg AgentConfig,
	timeout time.Duration,
	systemPrompt, userPrompt string,
	useJSONFormat bool,
	pingMaxTokens int,
	includeOptional bool,
) (string, error) {
	reqBody := map[string]any{
		"model": cfg.Model,
		"messages": []map[string]string{
			{"role": "system", "content": systemPrompt},
			{"role": "user", "content": userPrompt},
		},
	}
	if pingMaxTokens > 0 {
		reqBody["max_tokens"] = pingMaxTokens
	} else if includeOptional {
		reqBody["temperature"] = 0.2
		if useJSONFormat {
			reqBody["response_format"] = map[string]string{"type": "json_object"}
		}
	}

	endpoint := buildProtocolURL(cfg.Endpoint, store.APITypeChat)
	bodyBytes, err := c.postJSON(ctx, endpoint, cfg.APIKey, timeout, reqBody)
	if err != nil {
		return "", err
	}

	var apiResp struct {
		Choices []struct {
			Message struct {
				Content json.RawMessage `json:"content"`
			} `json:"message"`
		} `json:"choices"`
	}
	if err := json.Unmarshal(bodyBytes, &apiResp); err != nil {
		return "", fmt.Errorf("模型响应格式异常，请确认接口符合 OpenAI Chat Completions 协议")
	}
	if len(apiResp.Choices) == 0 {
		return "", fmt.Errorf("模型未返回有效内容")
	}
	text := extractChatContent(apiResp.Choices[0].Message.Content)
	if strings.TrimSpace(text) == "" && pingMaxTokens == 0 {
		return "", fmt.Errorf("模型返回内容为空")
	}
	return text, nil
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
		Type string `json:"type"`
		Text string `json:"text"`
	}
	if err := json.Unmarshal(trimmed, &parts); err == nil {
		var sb strings.Builder
		for _, p := range parts {
			if p.Text != "" {
				sb.WriteString(p.Text)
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
) (string, error) {
	reqBody := map[string]any{
		"model":        cfg.Model,
		"instructions": systemPrompt,
		"input":        userPrompt,
	}
	if pingMaxTokens > 0 {
		reqBody["max_output_tokens"] = pingMaxTokens
	} else if useJSONFormat {
		reqBody["text"] = map[string]any{
			"format": map[string]string{"type": "json_object"},
		}
	}

	endpoint := buildProtocolURL(cfg.Endpoint, store.APITypeResponses)
	bodyBytes, err := c.postJSON(ctx, endpoint, cfg.APIKey, timeout, reqBody)
	if err != nil {
		return "", err
	}

	text, ok := extractResponsesContent(bodyBytes)
	if !ok {
		return "", fmt.Errorf("模型响应格式异常，请确认接口符合 OpenAI Responses 协议")
	}
	if strings.TrimSpace(text) == "" && pingMaxTokens == 0 {
		return "", fmt.Errorf("模型未返回有效文本内容")
	}
	return text, nil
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

func (c *Client) postJSON(ctx context.Context, endpoint, apiKey string, timeout time.Duration, body map[string]any) ([]byte, error) {
	payloadBytes, err := json.Marshal(body)
	if err != nil {
		return nil, err
	}
	if timeout <= 0 {
		timeout = 60 * time.Second
	}
	reqCtx, cancel := context.WithTimeout(ctx, timeout)
	defer cancel()

	req, err := http.NewRequestWithContext(reqCtx, http.MethodPost, endpoint, bytes.NewReader(payloadBytes))
	if err != nil {
		return nil, err
	}
	req.Header.Set("Content-Type", "application/json")
	if apiKey != "" {
		req.Header.Set("Authorization", "Bearer "+apiKey)
	}

	resp, err := c.httpClient.Do(req)
	if err != nil {
		return nil, err
	}
	defer resp.Body.Close()

	bodyBytes, err := io.ReadAll(io.LimitReader(resp.Body, 2<<20))
	if err != nil {
		return nil, fmt.Errorf("读取模型响应失败: %w", err)
	}
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		return nil, &upstreamStatusError{StatusCode: resp.StatusCode}
	}
	return bodyBytes, nil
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
		switch statusErr.StatusCode {
		case http.StatusUnauthorized, http.StatusForbidden:
			return fmt.Errorf("%s鉴权失败（HTTP %d），请检查该角色的 API Key", prefix, statusErr.StatusCode)
		case http.StatusNotFound:
			return fmt.Errorf("%s端点或模型名称不存在（HTTP 404），请检查端点地址、接口类型与 Model 名称", prefix)
		case http.StatusTooManyRequests:
			return fmt.Errorf("%s触发限流或额度不足（HTTP 429），请稍后重试", prefix)
		case http.StatusBadRequest, http.StatusUnprocessableEntity:
			return fmt.Errorf("%s拒绝了请求参数（HTTP %d），请确认所选接口类型（Chat / Responses）与模型匹配", prefix, statusErr.StatusCode)
		default:
			return fmt.Errorf("%s模型服务暂时异常（HTTP %d），请稍后重试", prefix, statusErr.StatusCode)
		}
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
			cand, needsFX, summary, err := buildCandidateBalance(rop, ec, knownFX)
			if err != nil {
				proposal.Warnings = append(proposal.Warnings, fmt.Sprintf("已跳过无效余额项「%s」：%v", rop.DisplayName, err))
				continue
			}
			if needsFX != "" {
				missingFXWarnings[needsFX] = true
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
				for _, ref := range ec.ExistingBalances {
					if strings.EqualFold(strings.TrimSpace(ref.DisplayName), name) ||
						strings.Contains(strings.ToLower(ref.DisplayName), strings.ToLower(name)) ||
						(ref.Platform != "" && strings.EqualFold(strings.TrimSpace(ref.Platform), name)) {
						matchedAccID = ref.AccountID
						matchedItemID = ref.ItemID
						break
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
			if len(rop.MonthlyAmount) > 0 && string(rop.MonthlyAmount) != "null" && rop.MonthsCovered != nil && *rop.MonthsCovered > 0 {
				if mStr, err := rawNumToString(rop.MonthlyAmount); err == nil {
					if mm, err := review.ParseDecimalToMinor(mStr, curr); err == nil {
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

func buildCandidateBalance(rop rawModelOp, ec ExtractContext, knownFX map[string]bool) (store.CandidateBalanceOp, string, string, error) {
	curr := review.NormalizeCurrency(firstNonEmpty(rop.Currency, ec.ReportCurrency))
	amtStr, err := rawNumToString(rop.Amount)
	if err != nil {
		return store.CandidateBalanceOp{}, "", "", err
	}
	minor, err := review.ParseDecimalToMinor(amtStr, curr)
	if err != nil {
		return store.CandidateBalanceOp{}, "", "", err
	}

	name := strings.TrimSpace(rop.DisplayName)
	if name == "" {
		name = strings.TrimSpace(rop.Platform)
	}
	if name == "" {
		return store.CandidateBalanceOp{}, "", "", fmt.Errorf("缺少账户名称")
	}

	itemType := rop.ItemType
	if itemType != review.ItemTypeLiability {
		itemType = review.ItemTypeAsset
	}
	cat := strings.TrimSpace(rop.Category)
	if cat == "" {
		if itemType == review.ItemTypeLiability {
			cat = review.CatDebt
		} else {
			cat = review.CatOtherAsset
		}
	}
	valDate := firstNonEmpty(rop.ValuationDate, ec.Today)

	matchedAccID := strings.TrimSpace(rop.AccountID)
	matchedItemID := strings.TrimSpace(rop.ItemID)
	if matchedAccID == "" && matchedItemID == "" {
		for _, ref := range ec.ExistingBalances {
			if strings.EqualFold(strings.TrimSpace(ref.DisplayName), name) ||
				(rop.Platform != "" && strings.EqualFold(strings.TrimSpace(ref.Platform), strings.TrimSpace(rop.Platform)) && ref.Category == cat) {
				matchedAccID = ref.AccountID
				matchedItemID = ref.ItemID
				break
			}
		}
	}

	cand := store.CandidateBalanceOp{
		AccountID:     matchedAccID,
		ItemID:        matchedItemID,
		DisplayName:   name,
		Platform:      strings.TrimSpace(rop.Platform),
		ItemType:      itemType,
		Category:      cat,
		Market:        strings.TrimSpace(rop.Market),
		AmountMinor:   minor,
		Currency:      curr,
		ValuationDate: valDate,
		IsEstimated:   rop.IsEstimated,
		SourceQuote:   rop.SourceQuote,
	}

	needsFX := ""
	if !knownFX[curr] {
		needsFX = curr
	}

	for _, rch := range rop.Children {
		chCurr := review.NormalizeCurrency(firstNonEmpty(rch.Currency, curr))
		chAmtStr, err := rawNumToString(rch.Amount)
		if err != nil {
			continue
		}
		chMinor, err := review.ParseDecimalToMinor(chAmtStr, chCurr)
		if err != nil {
			continue
		}
		chName := firstNonEmpty(rch.DisplayName, review.CategoryLabel(rch.Category))
		chCat := firstNonEmpty(rch.Category, review.CatOtherAsset)
		if !knownFX[chCurr] && needsFX == "" {
			needsFX = chCurr
		}
		cand.Children = append(cand.Children, store.CandidateBalanceOp{
			DisplayName:   chName,
			Platform:      firstNonEmpty(rch.Platform, cand.Platform),
			ItemType:      firstNonEmpty(rch.ItemType, itemType),
			Category:      chCat,
			Market:        firstNonEmpty(rch.Market, cand.Market),
			AmountMinor:   chMinor,
			Currency:      chCurr,
			ValuationDate: firstNonEmpty(rch.ValuationDate, valDate),
			IsEstimated:   rch.IsEstimated || rop.IsEstimated,
			SourceQuote:   firstNonEmpty(rch.SourceQuote, rop.SourceQuote),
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
	return cand, needsFX, summary, nil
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
	end := strings.LastIndex(s, "}")
	if start >= 0 && end > start {
		return s[start : end+1]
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
