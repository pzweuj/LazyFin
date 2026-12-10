package store

import (
	"context"
	"database/sql"
	"fmt"
	"net/url"
	"strconv"
	"strings"
)

// Supported agent roles and OpenAI-compatible interface types.
const (
	AgentRolePro      = "pro"
	AgentRoleCon      = "con"
	AgentRoleDecision = "decision"

	APITypeChat      = "chat"
	APITypeResponses = "responses"
)

// AgentModelRecord stores one agent role's independent OpenAI-compatible model configuration.
type AgentModelRecord struct {
	Role         string `json:"role"`
	APIType      string `json:"api_type"` // chat | responses
	Endpoint     string `json:"endpoint"`
	APIKey       string `json:"api_key"`
	Model        string `json:"model"`
	SystemPrompt string `json:"system_prompt"`
}

// LLMTeamConfigRecord stores the full 3-agent team configuration persisted in SQLite app_settings.
type LLMTeamConfigRecord struct {
	Pro            AgentModelRecord `json:"pro"`
	Con            AgentModelRecord `json:"con"`
	Decision       AgentModelRecord `json:"decision"`
	TimeoutSeconds int              `json:"timeout_seconds"`
}

// AgentModelUpdateInput allows updating one agent role's configuration from the UI without exposing secrets.
type AgentModelUpdateInput struct {
	APIType      string `json:"api_type"`
	Endpoint     string `json:"endpoint"`
	APIKey       string `json:"api_key"`
	ClearAPIKey  bool   `json:"clear_api_key"`
	Model        string `json:"model"`
	SystemPrompt string `json:"system_prompt"`
}

// LLMTeamConfigUpdateInput updates one or more agent roles and shared timeout.
type LLMTeamConfigUpdateInput struct {
	Pro            *AgentModelUpdateInput `json:"pro,omitempty"`
	Con            *AgentModelUpdateInput `json:"con,omitempty"`
	Decision       *AgentModelUpdateInput `json:"decision,omitempty"`
	TimeoutSeconds int                    `json:"timeout_seconds"`
}

// NormalizeAPIType restricts protocol types strictly to OpenAI-compatible "chat" or "responses".
func NormalizeAPIType(raw string) string {
	switch strings.ToLower(strings.TrimSpace(raw)) {
	case APITypeResponses, "response":
		return APITypeResponses
	default:
		return APITypeChat
	}
}

func normalizeEndpointForKeyGuard(raw string) string {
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

func validateEndpointURL(raw string) error {
	ep := strings.TrimSpace(raw)
	if ep == "" {
		return nil
	}
	u, err := url.Parse(ep)
	if err != nil || (u.Scheme != "http" && u.Scheme != "https") || strings.TrimSpace(u.Host) == "" {
		return fmt.Errorf("%w: 端点地址必须为合法的 http:// 或 https:// URL", ErrInvalidOperation)
	}
	return nil
}

func loadSettingsMapQuery(ctx context.Context, q queryRower) (map[string]string, error) {
	rows, err := q.QueryContext(ctx, `
		SELECT key, value FROM app_settings
		WHERE key LIKE 'agent_%' OR key IN ('llm_base_url', 'llm_api_key', 'llm_model', 'llm_timeout_seconds')
	`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	m := make(map[string]string)
	for rows.Next() {
		var k, v string
		if err := rows.Scan(&k, &v); err != nil {
			return nil, err
		}
		m[k] = v
	}
	return m, rows.Err()
}

func teamConfigFromSettingsMap(m map[string]string) LLMTeamConfigRecord {
	readRole := func(role string) AgentModelRecord {
		prefix := "agent_" + role + "_"
		return AgentModelRecord{
			Role:         role,
			APIType:      NormalizeAPIType(m[prefix+"api_type"]),
			Endpoint:     strings.TrimRight(strings.TrimSpace(m[prefix+"endpoint"]), "/"),
			APIKey:       strings.TrimSpace(m[prefix+"api_key"]),
			Model:        strings.TrimSpace(m[prefix+"model"]),
			SystemPrompt: strings.TrimSpace(m[prefix+"prompt"]),
		}
	}

	pro := readRole(AgentRolePro)
	con := readRole(AgentRoleCon)
	dec := readRole(AgentRoleDecision)

	// Backward compatibility: if decision has no dedicated settings yet, fall back to legacy single-LLM keys.
	if dec.Endpoint == "" && dec.APIKey == "" && dec.Model == "" {
		legacyEndpoint := strings.TrimRight(strings.TrimSpace(m["llm_base_url"]), "/")
		legacyKey := strings.TrimSpace(m["llm_api_key"])
		legacyModel := strings.TrimSpace(m["llm_model"])
		if legacyEndpoint != "" || legacyKey != "" || legacyModel != "" {
			dec.Endpoint = legacyEndpoint
			dec.APIKey = legacyKey
			dec.Model = legacyModel
			dec.APIType = APITypeChat
		}
	}

	timeoutSec := 0
	if n, err := strconv.Atoi(strings.TrimSpace(m["llm_timeout_seconds"])); err == nil && n >= 5 && n <= 300 {
		timeoutSec = n
	}

	return LLMTeamConfigRecord{
		Pro:            pro,
		Con:            con,
		Decision:       dec,
		TimeoutSeconds: timeoutSec,
	}
}

// GetLLMTeamConfig reads persisted per-agent configurations atomically from app_settings,
// automatically migrating legacy single-agent llm_* keys into the decision role if present.
func (s *Store) GetLLMTeamConfig(ctx context.Context) (LLMTeamConfigRecord, error) {
	s.mu.RLock()
	defer s.mu.RUnlock()

	m, err := loadSettingsMapQuery(ctx, s.db)
	if err != nil {
		return LLMTeamConfigRecord{}, err
	}
	return teamConfigFromSettingsMap(m), nil
}

// SaveLLMTeamConfig persists per-agent model configurations atomically in a single SQLite transaction.
// Empty APIKey keeps each role's existing stored key ONLY when the endpoint stays unchanged (and ClearAPIKey=false);
// switching to a different endpoint without providing a new key clears the old key so secrets never leak across hosts.
func (s *Store) SaveLLMTeamConfig(ctx context.Context, in LLMTeamConfigUpdateInput) (LLMTeamConfigRecord, error) {
	for _, upd := range []*AgentModelUpdateInput{in.Pro, in.Con, in.Decision} {
		if upd != nil {
			if err := validateEndpointURL(upd.Endpoint); err != nil {
				return LLMTeamConfigRecord{}, err
			}
		}
	}

	s.mu.Lock()
	defer s.mu.Unlock()

	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return LLMTeamConfigRecord{}, err
	}

	m, err := loadSettingsMapQuery(ctx, tx)
	if err != nil {
		_ = tx.Rollback()
		return LLMTeamConfigRecord{}, err
	}
	cur := teamConfigFromSettingsMap(m)
	now := s.nowISO()

	upsertSetting := func(k, v string) error {
		_, err := tx.ExecContext(ctx, `
			INSERT INTO app_settings(key, value, updated_at) VALUES(?, ?, ?)
			ON CONFLICT(key) DO UPDATE SET value = excluded.value, updated_at = excluded.updated_at
		`, k, v, now)
		return err
	}

	saveRole := func(role string, prev AgentModelRecord, upd *AgentModelUpdateInput) error {
		if upd == nil {
			return nil
		}
		nextEndpoint := strings.TrimRight(strings.TrimSpace(upd.Endpoint), "/")
		endpointChanged := nextEndpoint != "" && prev.Endpoint != "" &&
			normalizeEndpointForKeyGuard(nextEndpoint) != normalizeEndpointForKeyGuard(prev.Endpoint)

		nextKey := prev.APIKey
		switch {
		case upd.ClearAPIKey:
			nextKey = ""
		case strings.TrimSpace(upd.APIKey) != "":
			nextKey = strings.TrimSpace(upd.APIKey)
		case endpointChanged:
			// Never carry an API key from one provider endpoint to a different provider endpoint.
			nextKey = ""
		}

		prefix := "agent_" + role + "_"
		pairs := map[string]string{
			prefix + "api_type": NormalizeAPIType(upd.APIType),
			prefix + "endpoint": nextEndpoint,
			prefix + "api_key":  nextKey,
			prefix + "model":    strings.TrimSpace(upd.Model),
			prefix + "prompt":   strings.TrimSpace(upd.SystemPrompt),
		}
		for k, v := range pairs {
			if err := upsertSetting(k, v); err != nil {
				return err
			}
		}
		return nil
	}

	if err := saveRole(AgentRolePro, cur.Pro, in.Pro); err != nil {
		_ = tx.Rollback()
		return LLMTeamConfigRecord{}, err
	}
	if err := saveRole(AgentRoleCon, cur.Con, in.Con); err != nil {
		_ = tx.Rollback()
		return LLMTeamConfigRecord{}, err
	}
	if err := saveRole(AgentRoleDecision, cur.Decision, in.Decision); err != nil {
		_ = tx.Rollback()
		return LLMTeamConfigRecord{}, err
	}
	if in.Decision != nil {
		// Remove legacy single-LLM keys once decision settings are explicitly saved so they cannot resurrect later.
		if _, err := tx.ExecContext(ctx, `DELETE FROM app_settings WHERE key IN ('llm_base_url', 'llm_api_key', 'llm_model')`); err != nil {
			_ = tx.Rollback()
			return LLMTeamConfigRecord{}, err
		}
	}

	timeout := in.TimeoutSeconds
	if timeout < 5 || timeout > 300 {
		timeout = cur.TimeoutSeconds
		if timeout < 5 || timeout > 300 {
			timeout = 60
		}
	}
	if err := upsertSetting("llm_timeout_seconds", strconv.Itoa(timeout)); err != nil {
		_ = tx.Rollback()
		return LLMTeamConfigRecord{}, err
	}

	updatedMap, err := loadSettingsMapQuery(ctx, tx)
	if err != nil {
		_ = tx.Rollback()
		return LLMTeamConfigRecord{}, err
	}
	if err := tx.Commit(); err != nil {
		return LLMTeamConfigRecord{}, err
	}
	return teamConfigFromSettingsMap(updatedMap), nil
}

// queryRower helper usage guard for sql import
var _ *sql.Tx

// MaskSecret returns a safe display mask for an API key without leaking the secret.
func MaskSecret(secret string) string {
	s := strings.TrimSpace(secret)
	if s == "" {
		return ""
	}
	if len(s) <= 8 {
		return "••••"
	}
	return s[:4] + "••••" + s[len(s)-4:]
}
