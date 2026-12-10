package store

import (
	"context"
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

func (s *Store) getAgentModelRecord(ctx context.Context, role string) (AgentModelRecord, error) {
	prefix := "agent_" + role + "_"
	apiType, err := s.GetSetting(ctx, prefix+"api_type")
	if err != nil {
		return AgentModelRecord{}, err
	}
	endpoint, err := s.GetSetting(ctx, prefix+"endpoint")
	if err != nil {
		return AgentModelRecord{}, err
	}
	apiKey, err := s.GetSetting(ctx, prefix+"api_key")
	if err != nil {
		return AgentModelRecord{}, err
	}
	model, err := s.GetSetting(ctx, prefix+"model")
	if err != nil {
		return AgentModelRecord{}, err
	}
	prompt, err := s.GetSetting(ctx, prefix+"prompt")
	if err != nil {
		return AgentModelRecord{}, err
	}

	return AgentModelRecord{
		Role:         role,
		APIType:      NormalizeAPIType(apiType),
		Endpoint:     strings.TrimRight(strings.TrimSpace(endpoint), "/"),
		APIKey:       strings.TrimSpace(apiKey),
		Model:        strings.TrimSpace(model),
		SystemPrompt: strings.TrimSpace(prompt),
	}, nil
}

// GetLLMTeamConfig reads persisted per-agent configurations from app_settings,
// automatically migrating legacy single-agent llm_* keys into the decision role if present.
func (s *Store) GetLLMTeamConfig(ctx context.Context) (LLMTeamConfigRecord, error) {
	pro, err := s.getAgentModelRecord(ctx, AgentRolePro)
	if err != nil {
		return LLMTeamConfigRecord{}, err
	}
	con, err := s.getAgentModelRecord(ctx, AgentRoleCon)
	if err != nil {
		return LLMTeamConfigRecord{}, err
	}
	dec, err := s.getAgentModelRecord(ctx, AgentRoleDecision)
	if err != nil {
		return LLMTeamConfigRecord{}, err
	}

	// Backward compatibility: if decision has no dedicated settings yet, fall back to legacy single-LLM keys.
	if dec.Endpoint == "" && dec.APIKey == "" && dec.Model == "" {
		legacyEndpoint, _ := s.GetSetting(ctx, "llm_base_url")
		legacyKey, _ := s.GetSetting(ctx, "llm_api_key")
		legacyModel, _ := s.GetSetting(ctx, "llm_model")
		if legacyEndpoint != "" || legacyKey != "" || legacyModel != "" {
			dec.Endpoint = strings.TrimRight(strings.TrimSpace(legacyEndpoint), "/")
			dec.APIKey = strings.TrimSpace(legacyKey)
			dec.Model = strings.TrimSpace(legacyModel)
			dec.APIType = APITypeChat
		}
	}

	timeoutStr, err := s.GetSetting(ctx, "llm_timeout_seconds")
	if err != nil {
		return LLMTeamConfigRecord{}, err
	}
	timeoutSec := 60
	if n, err := strconv.Atoi(strings.TrimSpace(timeoutStr)); err == nil && n >= 5 && n <= 300 {
		timeoutSec = n
	}

	return LLMTeamConfigRecord{
		Pro:            pro,
		Con:            con,
		Decision:       dec,
		TimeoutSeconds: timeoutSec,
	}, nil
}

// SaveLLMTeamConfig persists per-agent model configurations in app_settings.
// Empty APIKey keeps each role's existing stored key unless ClearAPIKey=true.
func (s *Store) SaveLLMTeamConfig(ctx context.Context, in LLMTeamConfigUpdateInput) (LLMTeamConfigRecord, error) {
	cur, err := s.GetLLMTeamConfig(ctx)
	if err != nil {
		return LLMTeamConfigRecord{}, err
	}

	saveRole := func(role string, prev AgentModelRecord, upd *AgentModelUpdateInput) error {
		if upd == nil {
			return nil
		}
		nextKey := prev.APIKey
		if upd.ClearAPIKey {
			nextKey = ""
		} else if strings.TrimSpace(upd.APIKey) != "" {
			nextKey = strings.TrimSpace(upd.APIKey)
		}

		prefix := "agent_" + role + "_"
		pairs := map[string]string{
			prefix + "api_type": NormalizeAPIType(upd.APIType),
			prefix + "endpoint": strings.TrimRight(strings.TrimSpace(upd.Endpoint), "/"),
			prefix + "api_key":  nextKey,
			prefix + "model":    strings.TrimSpace(upd.Model),
			prefix + "prompt":   strings.TrimSpace(upd.SystemPrompt),
		}
		for k, v := range pairs {
			if err := s.SetSetting(ctx, k, v); err != nil {
				return err
			}
		}
		return nil
	}

	if err := saveRole(AgentRolePro, cur.Pro, in.Pro); err != nil {
		return LLMTeamConfigRecord{}, err
	}
	if err := saveRole(AgentRoleCon, cur.Con, in.Con); err != nil {
		return LLMTeamConfigRecord{}, err
	}
	if err := saveRole(AgentRoleDecision, cur.Decision, in.Decision); err != nil {
		return LLMTeamConfigRecord{}, err
	}

	timeout := in.TimeoutSeconds
	if timeout < 5 || timeout > 300 {
		timeout = cur.TimeoutSeconds
		if timeout < 5 || timeout > 300 {
			timeout = 60
		}
	}
	if err := s.SetSetting(ctx, "llm_timeout_seconds", strconv.Itoa(timeout)); err != nil {
		return LLMTeamConfigRecord{}, err
	}

	return s.GetLLMTeamConfig(ctx)
}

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
