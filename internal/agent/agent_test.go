package agent

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"

	"lazyfin/internal/store"
)

func TestMultiAgentTeamTurnOrderAndMixedChatResponsesProtocols(t *testing.T) {
	var mu sync.Mutex
	callOrder := make([]string, 0, 3)

	// 1. Pro role uses OpenAI Chat Completions (/v1/chat/completions) with its own API key & model
	proSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/v1/chat/completions" {
			t.Errorf("pro expected /v1/chat/completions, got %s", r.URL.Path)
			http.NotFound(w, r)
			return
		}
		if r.Header.Get("Authorization") != "Bearer sk-pro-only" {
			w.WriteHeader(http.StatusUnauthorized)
			return
		}
		var body map[string]any
		_ = json.NewDecoder(r.Body).Decode(&body)
		if body["model"] != "pro-growth-model" {
			t.Errorf("unexpected pro model: %v", body["model"])
		}
		mu.Lock()
		callOrder = append(callOrder, "pro")
		mu.Unlock()

		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(map[string]any{
			"choices": []map[string]any{
				{"message": map[string]string{"content": "正方观点：今年储蓄8万且美股配置良好，具备积极配置空间。"}},
			},
		})
	}))
	defer proSrv.Close()

	// 2. Con role uses OpenAI Responses API (/v1/responses) with a different endpoint, key & model
	conSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/v1/responses" {
			t.Errorf("con expected /v1/responses, got %s", r.URL.Path)
			http.NotFound(w, r)
			return
		}
		if r.Header.Get("Authorization") != "Bearer sk-con-only" {
			w.WriteHeader(http.StatusUnauthorized)
			return
		}
		var body struct {
			Model        string `json:"model"`
			Instructions string `json:"instructions"`
			Input        string `json:"input"`
		}
		_ = json.NewDecoder(r.Body).Decode(&body)
		if body.Model != "con-risk-model" {
			t.Errorf("unexpected con model: %v", body.Model)
		}
		if body.Input != "ping" && !strings.Contains(body.Input, "正方观点：今年储蓄8万") {
			t.Errorf("expected Con prompt to receive Pro speech, got: %s", body.Input)
		}
		mu.Lock()
		callOrder = append(callOrder, "con")
		mu.Unlock()

		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(map[string]any{
			"output": []map[string]any{
				{
					"type": "message",
					"content": []map[string]any{
						{"type": "output_text", "text": "反方观点：美股缺少美元汇率，招行金额为估算值，需优先核对汇率并守住现金垫。"},
					},
				},
			},
		})
	}))
	defer conSrv.Close()

	// 3. Decision role uses OpenAI Responses API (explicit full URL) to synthesize both sides & emit JSON ops
	decSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/v1/responses" {
			t.Errorf("decision expected /v1/responses, got %s", r.URL.Path)
			http.NotFound(w, r)
			return
		}
		if r.Header.Get("Authorization") != "Bearer sk-decision-only" {
			w.WriteHeader(http.StatusUnauthorized)
			return
		}
		var body struct {
			Model string `json:"model"`
			Input string `json:"input"`
		}
		_ = json.NewDecoder(r.Body).Decode(&body)
		if !strings.Contains(body.Input, "正方观点") || !strings.Contains(body.Input, "反方观点") {
			t.Errorf("expected Decision prompt to include both Pro and Con speeches")
		}
		mu.Lock()
		callOrder = append(callOrder, "decision")
		mu.Unlock()

		modelJSON := `{
			"assistant_reply": "综合正方对储蓄进展的肯定与反方对美元汇率及流动性的提醒，建议先补齐美元汇率并确认以下草稿。",
			"operations": [
				{
					"kind": "upsert_balance",
					"source_quote": "招行大概 20 万",
					"display_name": "招行储蓄卡",
					"platform": "招行",
					"item_type": "asset",
					"category": "cash",
					"amount": "200000",
					"currency": "CNY",
					"is_estimated": true
				},
				{
					"kind": "upsert_balance",
					"source_quote": "美股 3 万美元",
					"display_name": "美股账户",
					"platform": "盈透",
					"item_type": "asset",
					"category": "stock",
					"market": "美国",
					"amount": "30000",
					"currency": "USD",
					"is_estimated": false
				},
				{
					"kind": "set_savings",
					"source_quote": "今年存了 8 万",
					"amount": "80000",
					"currency": "CNY",
					"is_estimated": false
				},
				{
					"kind": "set_plan_preference",
					"source_quote": "明年想多留点现金",
					"note": "增加现金储备",
					"suggested_preset": "more_cash"
				}
			],
			"questions": []
		}`
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(map[string]any{
			"output_text": modelJSON,
		})
	}))
	defer decSrv.Close()

	client := NewClient(TeamConfig{
		Pro: AgentConfig{
			Role:     store.AgentRolePro,
			APIType:  store.APITypeChat,
			Endpoint: proSrv.URL + "/v1",
			APIKey:   "sk-pro-only",
			Model:    "pro-growth-model",
		},
		Con: AgentConfig{
			Role:     store.AgentRoleCon,
			APIType:  store.APITypeResponses,
			Endpoint: conSrv.URL + "/v1",
			APIKey:   "sk-con-only",
			Model:    "con-risk-model",
		},
		Decision: AgentConfig{
			Role:     store.AgentRoleDecision,
			APIType:  store.APITypeResponses,
			Endpoint: decSrv.URL + "/v1/responses", // explicit full endpoint should not double-append /responses
			APIKey:   "sk-decision-only",
			Model:    "decision-chief-model",
		},
	})

	events := make([]string, 0, 6)
	prop, err := client.RunTeamTurn(
		context.Background(),
		"招行大概 20 万，美股 3 万美元，今年存了 8 万。明年想多留点现金。",
		ExtractContext{
			Year:           2026,
			VersionID:      "ver-1",
			Revision:       1,
			ReportCurrency: "CNY",
			Today:          "2026-12-09",
		},
		func(ev TeamEvent) {
			events = append(events, ev.Type+":"+ev.Role)
		},
	)
	if err != nil {
		t.Fatalf("RunTeamTurn failed: %v", err)
	}

	if strings.Join(callOrder, "->") != "pro->con->decision" {
		t.Fatalf("expected strict turn order pro->con->decision, got %v", callOrder)
	}
	expectedEvents := "role_start:pro,role_message:pro,role_start:con,role_message:con,role_start:decision,role_message:decision"
	if strings.Join(events, ",") != expectedEvents {
		t.Fatalf("expected SSE event sequence %s, got %s", expectedEvents, strings.Join(events, ","))
	}
	if len(prop.TeamMessages) != 3 {
		t.Fatalf("expected 3 team messages, got %d", len(prop.TeamMessages))
	}
	if prop.TeamMessages[0].Model != "pro-growth-model" || prop.TeamMessages[1].APIType != store.APITypeResponses || prop.TeamMessages[2].Role != store.AgentRoleDecision {
		t.Fatalf("unexpected team metadata: %+v", prop.TeamMessages)
	}
	if len(prop.Operations) != 4 {
		t.Fatalf("expected 4 operations, got %d", len(prop.Operations))
	}
	if prop.Operations[0].Balance.AmountMinor != 20000000 || !prop.Operations[0].Balance.IsEstimated {
		t.Fatalf("unexpected CMB balance op: %+v", prop.Operations[0].Balance)
	}
	if prop.Operations[1].NeedsFXCurrency != "USD" {
		t.Fatalf("expected NeedsFXCurrency=USD, got %q", prop.Operations[1].NeedsFXCurrency)
	}
	if len(prop.Warnings) == 0 {
		t.Fatalf("expected missing USD FX warning")
	}

	// Verify per-role connection test hits ONLY configured chat/responses protocol
	resPro := client.TestConnection(context.Background(), store.AgentRolePro)
	if !resPro.OK || resPro.APIType != store.APITypeChat {
		t.Fatalf("expected pro test OK on chat, got %+v", resPro)
	}
	resCon := client.TestConnection(context.Background(), store.AgentRoleCon)
	if !resCon.OK || resCon.APIType != store.APITypeResponses {
		t.Fatalf("expected con test OK on responses, got %+v", resCon)
	}
}

func TestUnconfiguredReturnsErrNotConfigured(t *testing.T) {
	client := NewClient(TeamConfig{})
	if client.Status().Configured {
		t.Fatalf("expected Configured=false")
	}
	_, err := client.Extract(context.Background(), "hello", ExtractContext{Year: 2026})
	if err != ErrNotConfigured {
		t.Fatalf("expected ErrNotConfigured, got %v", err)
	}
}

func TestAPIKeyNotLeakedAcrossDifferentRoleEndpoints(t *testing.T) {
	tc := TeamConfig{
		Decision: AgentConfig{
			Role:     store.AgentRoleDecision,
			APIType:  store.APITypeChat,
			Endpoint: "https://api.provider-a.com/v1",
			APIKey:   "sk-provider-a-secret",
			Model:    "model-a",
		},
		Pro: AgentConfig{
			Role:     store.AgentRolePro,
			APIType:  store.APITypeChat,
			Endpoint: "http://127.0.0.1:11434/v1",
			Model:    "local-model",
		},
		Con: AgentConfig{
			Role: store.AgentRoleCon,
			// Blank endpoint inherits Decision's endpoint & key cleanly
		},
	}

	proEff, proInh := tc.ResolveRole(store.AgentRolePro)
	if proInh {
		t.Fatalf("pro with explicit endpoint should not be marked inherited")
	}
	if proEff.APIKey != "" {
		t.Fatalf("decision API key must NEVER leak to a different endpoint!")
	}

	conEff, conInh := tc.ResolveRole(store.AgentRoleCon)
	if !conInh || conEff.Endpoint != tc.Decision.Endpoint || conEff.APIKey != tc.Decision.APIKey {
		t.Fatalf("con with blank endpoint should inherit decision config, got %+v inh=%v", conEff, conInh)
	}
}

func TestExtractFallbackWithoutResponseFormatAndDeleteAndSubCashflow(t *testing.T) {
	decCalls := 0
	mockSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var body map[string]any
		_ = json.NewDecoder(r.Body).Decode(&body)
		// Simulate gateway rejecting response_format: json_object on decision call
		if _, hasRF := body["response_format"]; hasRF {
			decCalls++
			w.WriteHeader(http.StatusBadRequest)
			return
		}
		msgs, _ := body["messages"].([]any)
		sysText := ""
		if len(msgs) > 0 {
			if m0, ok := msgs[0].(map[string]any); ok {
				sysText, _ = m0["content"].(string)
			}
		}
		var reply string
		if strings.Contains(sysText, "强制输出格式契约") {
			decCalls++
			reply = `{
				"assistant_reply": "已处理信用卡销户，并整理全年总支出及其中保费。",
				"operations": [
					{"kind": "delete_balance", "source_quote": "招行信用卡已销户", "display_name": "招行信用卡"},
					{"kind": "upsert_cashflow", "direction": "expense", "category": "living", "display_name": "全年总支出", "amount": "150000", "currency": "CNY", "source_quote": "全年总支出15万"},
					{"kind": "upsert_cashflow", "direction": "expense", "category": "insurance", "display_name": "保费", "parent_name": "全年总支出", "amount": "20000", "currency": "CNY", "source_quote": "其中保费2万"}
				],
				"questions": []
			}`
		} else {
			reply = "角色简明发言内容。"
		}

		resp := map[string]any{
			"choices": []map[string]any{{"message": map[string]string{"content": reply}}},
		}
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(resp)
	}))
	defer mockSrv.Close()

	client := NewClient(TeamConfig{
		Decision: AgentConfig{
			Role:     store.AgentRoleDecision,
			APIType:  store.APITypeChat,
			Endpoint: mockSrv.URL,
			Model:    "local-model",
		},
	})
	prop, err := client.Extract(context.Background(), "招行信用卡已销户，全年总支出15万其中保费2万", ExtractContext{
		Year:           2026,
		VersionID:      "v1",
		Revision:       1,
		ReportCurrency: "CNY",
		Today:          "2026-12-10",
		ExistingBalances: []CompactBalanceRef{
			{ItemID: "item-cc", AccountID: "acc-cc", DisplayName: "招行信用卡", Platform: "招行", ItemType: "liability", Category: "debt"},
		},
	})
	if err != nil {
		t.Fatalf("Extract with fallback failed: %v", err)
	}
	if decCalls != 2 {
		t.Fatalf("expected 2 decision calls (initial 400 + fallback without response_format), got %d", decCalls)
	}
	if len(prop.Operations) != 3 {
		t.Fatalf("expected 3 ops, got %d", len(prop.Operations))
	}
	if prop.Operations[0].Kind != "delete_balance" || prop.Operations[0].DeleteBalance.ItemID != "item-cc" {
		t.Fatalf("unexpected delete_balance op: %+v", prop.Operations[0])
	}
	if prop.Operations[2].CashflowParentName != "全年总支出" {
		t.Fatalf("expected CashflowParentName='全年总支出', got %q", prop.Operations[2].CashflowParentName)
	}
}

func TestChatPingDropsRejectedMaxTokensAndExtractsSSEOrStreamFallback(t *testing.T) {
	// Case 1: Gateway rejects max_tokens (e.g. reasoning / newer OpenAI models) AND requires stream=true on /v1/chat/completions
	var sawNonStream400, sawStreamSuccess bool
	streamOnlySrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/v1/chat/completions" {
			http.NotFound(w, r)
			return
		}
		var body map[string]any
		_ = json.NewDecoder(r.Body).Decode(&body)
		if _, hasMax := body["max_tokens"]; hasMax {
			w.WriteHeader(http.StatusBadRequest)
			_ = json.NewEncoder(w).Encode(map[string]any{
				"error": map[string]string{"message": "Unsupported parameter: 'max_tokens' is not supported"},
			})
			return
		}
		if stream, _ := body["stream"].(bool); !stream {
			sawNonStream400 = true
			w.WriteHeader(http.StatusBadRequest)
			_ = json.NewEncoder(w).Encode(map[string]any{
				"error": map[string]string{"message": "Stream must be set to true"},
			})
			return
		}

		sawStreamSuccess = true
		w.Header().Set("Content-Type", "text/event-stream")
		msgs, _ := body["messages"].([]any)
		sysText := ""
		if len(msgs) > 0 {
			if m0, ok := msgs[0].(map[string]any); ok {
				sysText, _ = m0["content"].(string)
			}
		}

		var content string
		if strings.Contains(sysText, "强制输出格式契约") {
			content = `<think>先分析一下 {草稿: 1} </think>{"assistant_reply":"已整理招行余额。","operations":[{"kind":"upsert_balance","display_name":"招行储蓄卡","category":"cash","amount":"100000","currency":"CNY","source_quote":"招行10万"}],"questions":[]}`
		} else {
			content = "pong"
		}

		mid := len(content) / 2
		chunk1, _ := json.Marshal(map[string]any{
			"choices": []map[string]any{{"delta": map[string]string{"content": content[:mid]}}},
		})
		chunk2, _ := json.Marshal(map[string]any{
			"choices": []map[string]any{{"delta": map[string]string{"content": content[mid:]}}},
		})
		_, _ = w.Write([]byte("data: " + string(chunk1) + "\n\n"))
		_, _ = w.Write([]byte("data: " + string(chunk2) + "\n\n"))
		_, _ = w.Write([]byte("data: [DONE]\n\n"))
	}))
	defer streamOnlySrv.Close()

	client := NewClient(TeamConfig{
		Decision: AgentConfig{
			Role:     store.AgentRoleDecision,
			APIType:  store.APITypeChat,
			Endpoint: streamOnlySrv.URL + "/v1",
			APIKey:   "sk-test",
			Model:    "gpt-5-mini",
		},
	})

	testRes := client.TestConnection(context.Background(), store.AgentRoleDecision)
	if !testRes.OK {
		t.Fatalf("expected TestConnection to succeed after dropping max_tokens and falling back to stream=true, got: %+v", testRes)
	}
	if !sawNonStream400 || !sawStreamSuccess {
		t.Fatalf("expected non-stream 400 followed by stream=true success (nonStream400=%v, stream=%v)", sawNonStream400, sawStreamSuccess)
	}

	prop, err := client.Extract(context.Background(), "招行10万", ExtractContext{
		Year:           2026,
		VersionID:      "v1",
		Revision:       1,
		ReportCurrency: "CNY",
		Today:          "2026-12-10",
	})
	if err != nil {
		t.Fatalf("expected Extract over stream=true chat fallback to succeed, got: %v", err)
	}
	if len(prop.Operations) != 1 || prop.Operations[0].Balance.AmountMinor != 10000000 {
		t.Fatalf("unexpected operations from streamed chat + think stripping: %+v", prop.Operations)
	}

	// Case 2: Gateway returns SSE text/event-stream directly even when stream was omitted
	directSSESrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "text/event-stream; charset=utf-8")
		c1, _ := json.Marshal(map[string]any{
			"choices": []map[string]any{{"delta": map[string]string{"content": "ok"}}},
		})
		_, _ = w.Write([]byte("data: " + string(c1) + "\n\ndata: [DONE]\n\n"))
	}))
	defer directSSESrv.Close()

	directClient := NewClient(TeamConfig{
		Decision: AgentConfig{
			Role:     store.AgentRoleDecision,
			APIType:  store.APITypeChat,
			Endpoint: directSSESrv.URL + "/v1",
			APIKey:   "sk-test",
			Model:    "chat-model",
		},
	})
	if res := directClient.TestConnection(context.Background(), store.AgentRoleDecision); !res.OK {
		t.Fatalf("expected direct SSE response without stream param to succeed, got: %+v", res)
	}
}

func TestMergeTeamConfigFieldGranularityAndEndpointIsolation(t *testing.T) {
	envCfg := TeamConfig{
		Decision: AgentConfig{
			Role:     store.AgentRoleDecision,
			APIType:  store.APITypeChat,
			Endpoint: "https://api.env-host.example/v1",
			APIKey:   "sk-env-secret",
			Model:    "env-model",
		},
		Timeout: 60 * 1e9,
	}

	// 1. DB only overrides SystemPrompt & Timeout -> env endpoint/key/model must stay intact
	dbPromptOnly := TeamConfig{
		Decision: AgentConfig{
			Role:         store.AgentRoleDecision,
			SystemPrompt: "自定义决策提示词",
		},
		Timeout: 90 * 1e9,
	}
	merged := MergeTeamConfig(envCfg, dbPromptOnly)
	if merged.Decision.Endpoint != envCfg.Decision.Endpoint || merged.Decision.APIKey != envCfg.Decision.APIKey || merged.Decision.Model != envCfg.Decision.Model {
		t.Fatalf("prompt-only DB override must preserve env endpoint/key/model, got %+v", merged.Decision)
	}
	if merged.Decision.SystemPrompt != "自定义决策提示词" || merged.Timeout != 90*1e9 {
		t.Fatalf("expected custom prompt & timeout applied, got %+v timeout=%v", merged.Decision, merged.Timeout)
	}

	// 2. DB switches Decision to a different host without an API key -> env key must NOT leak!
	dbNewHost := TeamConfig{
		Decision: AgentConfig{
			Role:     store.AgentRoleDecision,
			APIType:  store.APITypeChat,
			Endpoint: "https://api.other-host.example/v1",
			Model:    "other-model",
		},
	}
	mergedSwitched := MergeTeamConfig(envCfg, dbNewHost)
	if mergedSwitched.Decision.APIKey != "" {
		t.Fatalf("env APIKey must NEVER leak to a switched DB endpoint, got %q", mergedSwitched.Decision.APIKey)
	}
}

func TestFastModeSkipsProAndCon(t *testing.T) {
	var called []string
	var mu sync.Mutex
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var body map[string]any
		_ = json.NewDecoder(r.Body).Decode(&body)
		model, _ := body["model"].(string)
		mu.Lock()
		called = append(called, model)
		mu.Unlock()
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(map[string]any{
			"choices": []map[string]any{{
				"message": map[string]string{
					"content": `{"assistant_reply":"快速录入完成。","operations":[{"kind":"upsert_balance","display_name":"招行","category":"cash","amount":"50000","currency":"CNY","source_quote":"招行5万"}],"questions":[]}`,
				},
			}},
		})
	}))
	defer srv.Close()

	client := NewClient(TeamConfig{
		Pro:      AgentConfig{Role: store.AgentRolePro, APIType: store.APITypeChat, Endpoint: srv.URL + "/v1", Model: "pro-m"},
		Con:      AgentConfig{Role: store.AgentRoleCon, APIType: store.APITypeChat, Endpoint: srv.URL + "/v1", Model: "con-m"},
		Decision: AgentConfig{Role: store.AgentRoleDecision, APIType: store.APITypeChat, Endpoint: srv.URL + "/v1", Model: "dec-m"},
	})

	var evRoles []string
	prop, err := client.RunTeamTurnWithOptions(context.Background(), "招行5万", ExtractContext{
		Year: 2026, VersionID: "v1", Revision: 1, ReportCurrency: "CNY", Today: "2026-12-10",
	}, TurnOptions{FastMode: true}, func(ev TeamEvent) {
		evRoles = append(evRoles, ev.Type+":"+ev.Role)
	})
	if err != nil {
		t.Fatalf("fast mode failed: %v", err)
	}
	if len(called) != 1 || called[0] != "dec-m" {
		t.Fatalf("expected only decision model called in fast mode, got %v", called)
	}
	if strings.Join(evRoles, ",") != "role_start:decision,role_message:decision" {
		t.Fatalf("unexpected fast mode events: %v", evRoles)
	}
	if len(prop.Operations) != 1 || prop.Operations[0].Balance.AmountMinor != 50000*100 {
		t.Fatalf("unexpected fast mode ops: %+v", prop.Operations)
	}
}

func TestCandidateValidationSafetyRedactionAndBalancedJSON(t *testing.T) {
	// 1. Balanced JSON extraction with trailing brace in prose
	rawText := `说明如下：{"assistant_reply":"ok {1}","operations":[],"questions":[]} 以上是说明 {结束}`
	extracted := extractJSONObject(rawText)
	if extracted != `{"assistant_reply":"ok {1}","operations":[],"questions":[]}` {
		t.Fatalf("extractJSONObject failed on trailing brace prose: %q", extracted)
	}

	// 2. Exact non-sk secret redaction
	secret := "custom-gateway-token-xyz98765"
	redacted := redactExactSecret("upstream failed with token "+secret+" on auth", secret)
	if strings.Contains(redacted, secret) {
		t.Fatalf("expected custom secret to be redacted, got %q", redacted)
	}

	// 3. No platform+category fuzzy overwrite, negative rejection, child FX warning, ambiguous delete guard
	ectx := ExtractContext{
		Year:           2026,
		VersionID:      "v1",
		Revision:       1,
		ReportCurrency: "CNY",
		Today:          "2026-12-10",
		ExistingBalances: []CompactBalanceRef{
			{ItemID: "b-us", AccountID: "acc-us", DisplayName: "盈透美股", Platform: "盈透", ItemType: "asset", Category: "stock"},
			{ItemID: "b-cmb-1", AccountID: "acc-c1", DisplayName: "招行一卡通", Platform: "招行", ItemType: "asset", Category: "cash"},
			{ItemID: "b-cmb-2", AccountID: "acc-c2", DisplayName: "招行信用卡", Platform: "招行", ItemType: "liability", Category: "debt"},
		},
	}

	rawJSON := `{
		"assistant_reply": "测试",
		"operations": [
			{"kind": "upsert_balance", "display_name": "盈透港股", "platform": "盈透", "item_type": "asset", "category": "stock", "amount": "10000", "currency": "HKD", "source_quote": "盈透港股1万港币"},
			{"kind": "upsert_balance", "display_name": "负值测试", "item_type": "asset", "category": "cash", "amount": "-500", "currency": "CNY", "source_quote": "负500"},
			{
				"kind": "upsert_balance", "display_name": "多币种账户", "platform": "汇丰", "item_type": "asset", "category": "other_asset", "amount": "10000", "currency": "CNY",
				"children": [{"display_name": "欧元子户", "item_type": "asset", "category": "cash", "amount": "1000", "currency": "EUR"}]
			},
			{"kind": "delete_balance", "display_name": "招行", "source_quote": "招行删掉"}
		],
		"questions": []
	}`
	prop, err := ValidateAndBuildProposal(rawJSON, ectx)
	if err != nil {
		t.Fatalf("ValidateAndBuildProposal failed: %v", err)
	}
	if len(prop.Operations) != 2 {
		t.Fatalf("expected exactly 2 valid ops (sibling HKD + parent/child), got %d: %+v warnings=%v", len(prop.Operations), prop.Operations, prop.Warnings)
	}
	hkOp := prop.Operations[0]
	if hkOp.Balance.ItemID != "" || hkOp.Balance.AccountID != "" {
		t.Fatalf("sibling account on same platform+category must NOT hijack existing item_id/account_id: %+v", hkOp.Balance)
	}
	joinedWarn := strings.Join(prop.Warnings, " | ")
	if !strings.Contains(joinedWarn, "HKD") || !strings.Contains(joinedWarn, "EUR") {
		t.Fatalf("expected warnings to report both HKD and child EUR missing FX, got: %s", joinedWarn)
	}
	if !strings.Contains(joinedWarn, "负数") || !strings.Contains(joinedWarn, "删除") {
		t.Fatalf("expected warnings for negative amount and ambiguous delete, got: %s", joinedWarn)
	}
}

func TestBalanceNoteExtractionPreservationAndNoteOnlyUpdate(t *testing.T) {
	ectx := ExtractContext{
		Year:           2026,
		VersionID:      "v1",
		Revision:       1,
		ReportCurrency: "CNY",
		Today:          "2026-12-11",
		ExistingBalances: []CompactBalanceRef{
			{
				ItemID: "b-cmb", AccountID: "acc-cmb", DisplayName: "招行储蓄卡", Platform: "招行",
				ItemType: "asset", Category: "cash", Amount: "200000.00", Currency: "CNY",
				ValuationDate: "2026-12-01", Confirmed: true, IncludeInTotal: true,
				Note: "原有应急金备注",
			},
			{
				ItemID: "b-loan", AccountID: "acc-loan", DisplayName: "房贷", Platform: "建行",
				ItemType: "liability", Category: "debt", Amount: "800000.00", Currency: "CNY",
				ValuationDate: "2026-12-01", Confirmed: true, IncludeInTotal: true,
			},
			{
				ItemID: "b-fund-child", AccountID: "acc-alipay", ParentItemID: "b-alipay", DisplayName: "支付宝基金", Platform: "支付宝",
				ItemType: "asset", Category: "fund", Amount: "60000.00", Currency: "CNY",
				ValuationDate: "2026-12-01", Confirmed: true, IncludeInTotal: true,
			},
		},
	}

	rawJSON := `{
		"assistant_reply": "已更新金额并补充备注。",
		"operations": [
			{"kind": "upsert_balance", "display_name": "招行储蓄卡", "amount": "220000", "currency": "CNY", "source_quote": "招行涨到22万"},
			{"kind": "upsert_balance", "display_name": "房贷", "note": "利率 3.45%，2038年到期", "source_quote": "房贷备注利率3.45%"},
			{"kind": "upsert_balance", "display_name": "支付宝基金", "note": "标普500定投", "source_quote": "支付宝基金备注标普500定投"}
		],
		"questions": []
	}`
	prop, err := ValidateAndBuildProposal(rawJSON, ectx)
	if err != nil {
		t.Fatalf("ValidateAndBuildProposal failed: %v", err)
	}
	if len(prop.Operations) != 3 {
		t.Fatalf("expected 3 ops, got %d (warnings=%v)", len(prop.Operations), prop.Warnings)
	}

	// 1. Updating amount without specifying note MUST preserve existing note
	cmb := prop.Operations[0].Balance
	if cmb.AmountMinor != 220000*100 || cmb.Note != "原有应急金备注" {
		t.Fatalf("expected CMB amount 22000000 and preserved note, got %+v", cmb)
	}

	// 2. Note-only update without repeating amount MUST inherit existing amount, currency, item_type, valuation_date
	loan := prop.Operations[1].Balance
	if loan.ItemID != "b-loan" || loan.AmountMinor != 800000*100 || loan.ItemType != "liability" || loan.Note != "利率 3.45%，2038年到期" || loan.ValuationDate != "2026-12-01" {
		t.Fatalf("unexpected note-only loan op: %+v", loan)
	}
	if !strings.Contains(prop.Operations[1].Summary, "备注：") {
		t.Fatalf("expected note preview in summary, got %q", prop.Operations[1].Summary)
	}

	// 3. Note-only update matching unique child by display_name MUST resolve child's item_id and inherit amount
	child := prop.Operations[2].Balance
	if child.ItemID != "b-fund-child" || child.AmountMinor != 60000*100 || child.Note != "标普500定投" {
		t.Fatalf("unexpected child note-only op: %+v", child)
	}

	// 4. Long-term mortgage category preserved (including normalizing "mortgage" -> "long_term_debt")
	mortProp, err := ValidateAndBuildProposal(`{
		"assistant_reply": "已记录房贷。",
		"operations": [
			{"kind": "upsert_balance", "display_name": "公积金房贷", "item_type": "liability", "category": "long_term_debt", "amount": "1200000", "currency": "CNY"},
			{"kind": "upsert_balance", "display_name": "商业房贷", "category": "mortgage", "amount": "800000", "currency": "CNY"}
		],
		"questions": []
	}`, ectx)
	if err != nil || len(mortProp.Operations) != 2 {
		t.Fatalf("expected 2 mortgage balance ops, got err=%v ops=%+v", err, mortProp.Operations)
	}
	for _, op := range mortProp.Operations {
		if op.Balance.ItemType != "liability" || op.Balance.Category != "long_term_debt" {
			t.Fatalf("expected liability/long_term_debt, got %+v", op.Balance)
		}
	}
}
