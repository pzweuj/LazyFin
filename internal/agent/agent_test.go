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
