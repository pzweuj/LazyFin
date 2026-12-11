package httpapi_test

import (
	"bytes"
	"context"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strings"
	"testing"

	"lazyfin/internal/agent"
	"lazyfin/internal/httpapi"
	"lazyfin/internal/review"
	"lazyfin/internal/store"
)

func doReq(t *testing.T, srv *httpapi.Server, method, path string, body any, withCSRF bool) *httptest.ResponseRecorder {
	t.Helper()
	var r io.Reader
	if body != nil {
		switch v := body.(type) {
		case []byte:
			r = bytes.NewReader(v)
		default:
			b, err := json.Marshal(v)
			if err != nil {
				t.Fatalf("marshal body: %v", err)
			}
			r = bytes.NewReader(b)
		}
	}
	req := httptest.NewRequest(method, path, r)
	req.Host = "127.0.0.1:8787"
	if body != nil {
		req.Header.Set("Content-Type", "application/json")
	}
	if withCSRF {
		req.Header.Set("X-LazyFin-Requested-With", "fetch")
		req.Header.Set("Origin", "http://127.0.0.1:8787")
	}
	rec := httptest.NewRecorder()
	srv.ServeHTTP(rec, req)
	return rec
}

func TestTwoYearEndToEndAcceptanceAndBackupRestore(t *testing.T) {
	dir1 := t.TempDir()
	st1, err := store.Open(filepath.Join(dir1, "lazyfin.db"))
	if err != nil {
		t.Fatalf("open store1: %v", err)
	}
	defer st1.Close()

	// Offline mode (no LLM key): everything manual, confirm, pivot, plan, export, backup must work!
	srv := httpapi.NewServer(httpapi.Options{
		Store:        st1,
		Agent:        agent.NewClient(agent.TeamConfig{}),
		CSRFCheck:    true,
		AuthDisabled: true,
	})

	// 1. CSRF guard test: missing header rejected with 403
	badRec := doReq(t, srv, "POST", "/api/years", map[string]any{"year": 2025}, false)
	if badRec.Code != http.StatusForbidden {
		t.Fatalf("expected 403 without CSRF header, got %d", badRec.Code)
	}

	// 2. Create 2025 archive
	rec := doReq(t, srv, "POST", "/api/years", map[string]any{"year": 2025, "report_currency": "CNY"}, true)
	if rec.Code != http.StatusOK {
		t.Fatalf("create 2025 failed: %d %s", rec.Code, rec.Body.String())
	}
	var y2025 store.YearDetailResponse
	_ = json.Unmarshal(rec.Body.Bytes(), &y2025)

	// 3. Batch idempotent confirmation: CMB 200k CNY + Alipay 100k with 70k Fund (30k auto unclassified!) + US Stock 30k USD + Self-reported savings 80k
	sav80k := int64(80000 * 100)
	confirmBody := store.ConfirmRequest{
		VersionID:        y2025.Version.ID,
		ExpectedRevision: y2025.Version.Revision,
		IdempotencyKey:   "idem-visit-1",
		Operations: []store.CandidateOperation{
			{
				OpID: "op1", Kind: "upsert_balance", Selected: true, SourceQuote: "招行大概 20 万",
				Balance: &store.CandidateBalanceOp{
					DisplayName: "招行储蓄卡", Platform: "招行", ItemType: "asset", Category: "cash",
					AmountMinor: 200000 * 100, Currency: "CNY", ValuationDate: "2025-12-28", IsEstimated: true,
				},
			},
			{
				OpID: "op2", Kind: "upsert_balance", Selected: true, SourceQuote: "支付宝共 10 万，其中基金 7 万",
				Balance: &store.CandidateBalanceOp{
					DisplayName: "支付宝", Platform: "支付宝", ItemType: "asset", Category: "other_asset",
					AmountMinor: 100000 * 100, Currency: "CNY", ValuationDate: "2025-12-28",
					Children: []store.CandidateBalanceOp{
						{DisplayName: "支付宝基金", Platform: "支付宝", ItemType: "asset", Category: "fund", Market: "美国", AmountMinor: 70000 * 100, Currency: "CNY"},
					},
				},
			},
			{
				OpID: "op3", Kind: "upsert_balance", Selected: true, SourceQuote: "美股 3 万美元",
				Balance: &store.CandidateBalanceOp{
					DisplayName: "美股账户", Platform: "盈透", ItemType: "asset", Category: "stock", Market: "美国",
					AmountMinor: 30000 * 100, Currency: "USD", ValuationDate: "2025-12-28",
				},
			},
			{
				OpID: "op4", Kind: "set_savings", Selected: true, SourceQuote: "今年存了 8 万",
				Savings: &store.SavingsUpdateInput{AmountMinor: &sav80k, Currency: "CNY", IsEstimated: false},
			},
			{
				OpID: "op5", Kind: "set_plan_preference", Selected: true, SourceQuote: "明年想多留点现金",
				PlanPreference: &store.CandidatePlanPrefOp{Note: "明年想多留点现金", SuggestedPreset: "more_cash"},
			},
		},
	}

	cRec := doReq(t, srv, "POST", "/api/years/2025/confirm", confirmBody, true)
	if cRec.Code != http.StatusOK {
		t.Fatalf("confirm failed: %d %s", cRec.Code, cRec.Body.String())
	}
	var cResp store.ConfirmResponse
	_ = json.Unmarshal(cRec.Body.Bytes(), &cResp)
	if cResp.Duplicate || cResp.AppliedCount != 5 {
		t.Fatalf("unexpected confirm response: dup=%v applied=%d", cResp.Duplicate, cResp.AppliedCount)
	}
	// Total CNY assets should be 200k + 70k + 30k(auto unclassified) = 300k (USD missing FX -> IsPartial=true)
	if cResp.Detail.Summary.TotalAssetsMinor != 300000*100 {
		t.Fatalf("expected 30000000 (anti-double-count + auto remainder), got %d", cResp.Detail.Summary.TotalAssetsMinor)
	}
	if !cResp.Detail.Summary.IsPartial || cResp.Detail.Summary.UnclassifiedCount != 1 {
		t.Fatalf("expected partial with 1 unclassified remainder")
	}

	// Retry exact same confirm request -> must be idempotent (duplicate=true, no duplicate rows!)
	cRecDup := doReq(t, srv, "POST", "/api/years/2025/confirm", confirmBody, true)
	if cRecDup.Code != http.StatusOK {
		t.Fatalf("duplicate confirm failed: %d", cRecDup.Code)
	}
	var cRespDup store.ConfirmResponse
	_ = json.Unmarshal(cRecDup.Body.Bytes(), &cRespDup)
	if !cRespDup.Duplicate {
		t.Fatalf("expected duplicate=true on idempotency retry")
	}
	if len(cRespDup.Detail.Balances) != len(cResp.Detail.Balances) {
		t.Fatalf("duplicate confirm created extra rows!")
	}

	// 4. Add USD -> CNY FX rate (7.20): 30,000 * 7.20 = 216,000 -> total assets = 516,000 CNY
	fxRec := doReq(t, srv, "PUT", "/api/years/2025/fx", map[string]any{
		"from_currency": "USD", "to_currency": "CNY", "rate": "7.20", "rate_date": "2025-12-31", "source": "央行中间价",
	}, true)
	if fxRec.Code != http.StatusOK {
		t.Fatalf("upsert fx failed: %d %s", fxRec.Code, fxRec.Body.String())
	}
	var afterFX store.YearDetailResponse
	_ = json.Unmarshal(fxRec.Body.Bytes(), &afterFX)
	if afterFX.Summary.NetWorthMinor != 516000*100 {
		t.Fatalf("expected net worth 51600000 after USD FX, got %d", afterFX.Summary.NetWorthMinor)
	}

	// Verify Pivot matches Annual Review total identically
	pivRec := doReq(t, srv, "POST", "/api/pivot", review.PivotRequest{
		Metric: "asset", RowDim: "platform", ColDim: "category", ValueMode: "converted", Years: []int{2025},
	}, true)
	var pivRes review.PivotResult
	_ = json.Unmarshal(pivRec.Body.Bytes(), &pivRes)
	if pivRes.GrandTotal == nil || *pivRes.GrandTotal.AmountMinor != afterFX.Summary.NetWorthMinor {
		t.Fatalf("pivot total %v != summary %d", pivRes.GrandTotal, afterFX.Summary.NetWorthMinor)
	}

	// 5. Make 2026 Next-Year Plan & verify investment change shifts ending cash 1:1
	planGet := doReq(t, srv, "GET", "/api/years/2025/plan", nil, false)
	var planCalc review.PlanCalculation
	_ = json.Unmarshal(planGet.Body.Bytes(), &planCalc)
	if planCalc.Plan.AgentPreferenceNote != "明年想多留点现金" {
		t.Fatalf("expected agent preference note preserved on plan, got %q", planCalc.Plan.AgentPreferenceNote)
	}

	inc300k := int64(300000 * 100)
	liv150k := int64(150000 * 100)
	chosenID := planCalc.Plan.Scenarios[1].ID // 增加现金储备
	planCalc.Plan.Scenarios[1].NewInvestmentMinor = 20000 * 100
	planPut := doReq(t, srv, "PUT", "/api/years/2025/plan", store.PlanUpdateInput{
		ExpectedIncomeMinor:     &inc300k,
		LivingAndInsuranceMinor: &liv150k,
		SelectedScenarioID:      &chosenID,
		DecisionReason:          strPtr("保留更多流动现金应对波动"),
		MarkSaved:               true,
		Scenarios:               planCalc.Plan.Scenarios,
	}, true)
	if planPut.Code != http.StatusOK {
		t.Fatalf("save plan failed: %d %s", planPut.Code, planPut.Body.String())
	}
	var savedPlan review.PlanCalculation
	_ = json.Unmarshal(planPut.Body.Bytes(), &savedPlan)
	// Opening cash (200k) + 300k - 150k - 20k = 330k
	if *savedPlan.Scenarios[1].ProjectedEndingCashMinor != 330000*100 {
		t.Fatalf("expected projected ending cash 33000000, got %d", *savedPlan.Scenarios[1].ProjectedEndingCashMinor)
	}

	// 6. Archive 2025 v1
	archRec := doReq(t, srv, "POST", "/api/years/2025/archive", nil, true)
	if archRec.Code != http.StatusOK {
		t.Fatalf("archive 2025 failed: %d", archRec.Code)
	}

	// 7. Backup to .db and restore into a brand-new empty Store (simulating next-year recovery on empty volume!)
	bakRec := doReq(t, srv, "POST", "/api/backup/export", nil, true)
	if bakRec.Code != http.StatusOK || len(bakRec.Body.Bytes()) < 4096 {
		t.Fatalf("backup export failed: code=%d size=%d", bakRec.Code, bakRec.Body.Len())
	}

	dir2 := t.TempDir()
	st2, err := store.Open(filepath.Join(dir2, "lazyfin.db"))
	if err != nil {
		t.Fatalf("open empty store2: %v", err)
	}
	defer st2.Close()
	srv2 := httpapi.NewServer(httpapi.Options{
		Store:        st2,
		Agent:        agent.NewClient(agent.TeamConfig{}),
		CSRFCheck:    true,
		AuthDisabled: true,
	})

	restoreRec := doReq(t, srv2, "POST", "/api/backup/restore", bakRec.Body.Bytes(), true)
	if restoreRec.Code != http.StatusOK {
		t.Fatalf("restore failed: %d %s", restoreRec.Code, restoreRec.Body.String())
	}

	// 8. Visit 2 (2026) on restored volume: creates 2026 carrying over 2025 accounts with old valuation date!
	y2026Rec := doReq(t, srv2, "POST", "/api/years", map[string]any{"year": 2026, "report_currency": "CNY"}, true)
	if y2026Rec.Code != http.StatusOK {
		t.Fatalf("create 2026 failed: %d %s", y2026Rec.Code, y2026Rec.Body.String())
	}
	var y2026 store.YearDetailResponse
	_ = json.Unmarshal(y2026Rec.Body.Bytes(), &y2026)
	if len(y2026.Balances) == 0 || y2026.Summary.UnconfirmedCarryOverCount == 0 {
		t.Fatalf("expected carried-over unconfirmed balances from 2025")
	}
	// Prior plan comparison should immediately show 2025's saved plan for 2026!
	if y2026.PriorPlanComparison == nil || y2026.PriorPlanComparison.DecisionReason != "保留更多流动现金应对波动" {
		t.Fatalf("expected prior plan comparison on 2026 page, got %+v", y2026.PriorPlanComparison)
	}

	// Update CMB to 260,000, set 2026 USD FX = 7.20, batch confirm remaining carry-over accounts
	var cmbID, cmbAccID string
	for _, b := range y2026.Balances {
		if b.DisplayName == "招行储蓄卡" {
			cmbID = b.ID
			cmbAccID = b.AccountID
			if b.ValuationDate != "2025-12-28" {
				t.Fatalf("carry-over should retain old valuation date 2025-12-28, got %s", b.ValuationDate)
			}
		}
	}
	_ = doReq(t, srv2, "POST", "/api/years/2026/balances", map[string]any{
		"id": cmbID, "account_id": cmbAccID, "display_name": "招行储蓄卡", "platform": "招行",
		"item_type": "asset", "category": "cash", "amount": "260000", "currency": "CNY",
		"valuation_date": "2026-12-09", "confirmed": true,
	}, true)
	_ = doReq(t, srv2, "PUT", "/api/years/2026/fx", map[string]any{
		"from_currency": "USD", "to_currency": "CNY", "rate": "7.20", "rate_date": "2026-12-09",
	}, true)
	confRec := doReq(t, srv2, "POST", "/api/years/2026/balances/confirm-carry-over", map[string]any{}, true)
	var y2026Done store.YearDetailResponse
	_ = json.Unmarshal(confRec.Body.Bytes(), &y2026Done)

	if y2026Done.Summary.UnconfirmedCarryOverCount != 0 {
		t.Fatalf("expected all carry-over items confirmed")
	}
	if !y2026Done.Summary.YoY.Comparable || y2026Done.Summary.YoY.DeltaMinor == nil || *y2026Done.Summary.YoY.DeltaMinor != 60000*100 {
		t.Fatalf("expected comparable YoY delta +6000000, got %+v", y2026Done.Summary.YoY)
	}

	// 9. Skip a year (create 2028 directly, leaving 2027 blank) -> must succeed cleanly!
	y2028Rec := doReq(t, srv2, "POST", "/api/years", map[string]any{"year": 2028, "report_currency": "CNY"}, true)
	if y2028Rec.Code != http.StatusOK {
		t.Fatalf("skipping 2027 to create 2028 failed: %d", y2028Rec.Code)
	}

	// 10. Ledger CSV export check
	csvRec := doReq(t, srv2, "GET", "/api/export/ledger.csv", nil, false)
	if csvRec.Code != http.StatusOK || !strings.Contains(csvRec.Body.String(), "招行储蓄卡") {
		t.Fatalf("CSV export failed: %d", csvRec.Code)
	}

	// 11. Archive 2026 then unarchive back to draft
	arch26 := doReq(t, srv2, "POST", "/api/years/2026/archive", nil, true)
	if arch26.Code != http.StatusOK {
		t.Fatalf("archive 2026 failed: %d %s", arch26.Code, arch26.Body.String())
	}
	unarch26 := doReq(t, srv2, "POST", "/api/years/2026/unarchive", nil, true)
	if unarch26.Code != http.StatusOK {
		t.Fatalf("unarchive 2026 failed: %d %s", unarch26.Code, unarch26.Body.String())
	}
	var unarchDet store.YearDetailResponse
	_ = json.Unmarshal(unarch26.Body.Bytes(), &unarchDet)
	if unarchDet.Version.Status != review.StatusDraft || unarchDet.Archive.Status != review.StatusDraft {
		t.Fatalf("expected unarchived 2026 to revert to draft, got ver=%s arch=%s", unarchDet.Version.Status, unarchDet.Archive.Status)
	}
}

func strPtr(s string) *string { return &s }

func TestSingleUserAuthAndInPageLLMConfig(t *testing.T) {
	dir := t.TempDir()
	st, err := store.Open(filepath.Join(dir, "lazyfin.db"))
	if err != nil {
		t.Fatalf("open store: %v", err)
	}
	defer st.Close()

	mockLLM := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/v1/chat/completions":
			if r.Header.Get("Authorization") != "Bearer sk-decision-secret" {
				w.WriteHeader(http.StatusUnauthorized)
				return
			}
			w.Header().Set("Content-Type", "application/json")
			_, _ = w.Write([]byte(`{"choices":[{"message":{"content":"{\"assistant_reply\":\"团队已汇总完毕。\",\"operations\":[],\"questions\":[]}"}}]}`))
		case "/v1/responses":
			if r.Header.Get("Authorization") != "Bearer sk-con-secret" {
				w.WriteHeader(http.StatusUnauthorized)
				return
			}
			w.Header().Set("Content-Type", "application/json")
			_, _ = w.Write([]byte(`{"output_text":"反方风险提醒：注意保持应急流动资金。"}`))
		default:
			http.NotFound(w, r)
		}
	}))
	defer mockLLM.Close()

	dynAgent := agent.NewDynamicClient(agent.TeamConfig{}, func(ctx context.Context) agent.TeamConfig {
		rec, err := st.GetLLMTeamConfig(ctx)
		if err != nil {
			return agent.TeamConfig{}
		}
		return agent.TeamConfigFromStore(rec)
	})

	srv := httpapi.NewServer(httpapi.Options{
		Store:     st,
		Agent:     dynAgent,
		CSRFCheck: true,
	})

	// 1. Unauthenticated overview must return 401
	unauth := doReq(t, srv, "GET", "/api/overview", nil, false)
	if unauth.Code != http.StatusUnauthorized {
		t.Fatalf("expected 401 when unauthenticated, got %d", unauth.Code)
	}

	// 2. Auth me shows needs_setup=true
	me := doReq(t, srv, "GET", "/api/auth/me", nil, false)
	if !strings.Contains(me.Body.String(), `"needs_setup":true`) {
		t.Fatalf("expected needs_setup=true, got %s", me.Body.String())
	}

	// 3. Setup single user and capture session cookie
	setupRec := doReq(t, srv, "POST", "/api/auth/setup", map[string]string{
		"username": "owner", "password": "strongpassword123",
	}, true)
	if setupRec.Code != http.StatusOK {
		t.Fatalf("setup failed: %d %s", setupRec.Code, setupRec.Body.String())
	}
	cookies := setupRec.Result().Cookies()
	if len(cookies) == 0 {
		t.Fatalf("expected session cookie after setup")
	}
	sessionCookie := cookies[0]

	// Second setup must be rejected with 409
	setup2 := doReq(t, srv, "POST", "/api/auth/setup", map[string]string{
		"username": "hacker", "password": "password123",
	}, true)
	if setup2.Code != http.StatusConflict {
		t.Fatalf("expected 409 on second setup, got %d", setup2.Code)
	}

	// Helper to send authenticated request
	doAuth := func(method, path string, body any) *httptest.ResponseRecorder {
		var r io.Reader
		if body != nil {
			b, _ := json.Marshal(body)
			r = bytes.NewReader(b)
		}
		req := httptest.NewRequest(method, path, r)
		req.Host = "127.0.0.1:8787"
		req.AddCookie(sessionCookie)
		if body != nil {
			req.Header.Set("Content-Type", "application/json")
		}
		req.Header.Set("X-LazyFin-Requested-With", "fetch")
		req.Header.Set("Origin", "http://127.0.0.1:8787")
		rec := httptest.NewRecorder()
		srv.ServeHTTP(rec, req)
		return rec
	}

	// 4. Authenticated overview succeeds
	ov := doAuth("GET", "/api/overview", nil)
	if ov.Code != http.StatusOK {
		t.Fatalf("expected 200 authenticated overview, got %d", ov.Code)
	}

	// 5. Save per-agent LLM settings in-page and test both chat & responses roles + SSE stream!
	saveLLM := doAuth("PUT", "/api/settings/llm", map[string]any{
		"decision": map[string]any{
			"api_type": "chat",
			"endpoint": mockLLM.URL + "/v1",
			"api_key":  "sk-decision-secret",
			"model":    "decision-model",
		},
		"con": map[string]any{
			"api_type": "responses",
			"endpoint": mockLLM.URL + "/v1",
			"api_key":  "sk-con-secret",
			"model":    "con-model",
		},
		"timeout_seconds": 30,
	})
	if saveLLM.Code != http.StatusOK {
		t.Fatalf("save LLM failed: %d %s", saveLLM.Code, saveLLM.Body.String())
	}
	if strings.Contains(saveLLM.Body.String(), "sk-decision-secret") || strings.Contains(saveLLM.Body.String(), "sk-con-secret") {
		t.Fatalf("raw API keys must never be returned in response!")
	}

	testDec := doAuth("POST", "/api/settings/llm/test", map[string]any{"role": "decision"})
	if testDec.Code != http.StatusOK || !strings.Contains(testDec.Body.String(), `"ok":true`) {
		t.Fatalf("expected decision LLM test ok=true, got %d %s", testDec.Code, testDec.Body.String())
	}
	testCon := doAuth("POST", "/api/settings/llm/test", map[string]any{"role": "con"})
	if testCon.Code != http.StatusOK || !strings.Contains(testCon.Body.String(), `"ok":true`) || !strings.Contains(testCon.Body.String(), `"api_type":"responses"`) {
		t.Fatalf("expected con responses test ok=true, got %d %s", testCon.Code, testCon.Body.String())
	}

	// Create 2026 & verify SSE chat stream runs Pro -> Con -> Decision and persists turn
	_ = doAuth("POST", "/api/years", map[string]any{"year": 2026, "report_currency": "CNY"})
	streamRec := doAuth("POST", "/api/years/2026/chat/stream", map[string]any{"message": "帮我点评一下配置"})
	if streamRec.Code != http.StatusOK {
		t.Fatalf("expected 200 SSE chat stream, got %d %s", streamRec.Code, streamRec.Body.String())
	}
	sseBody := streamRec.Body.String()
	if !strings.Contains(sseBody, "event: role_message") || !strings.Contains(sseBody, "event: done") {
		t.Fatalf("expected role_message and done SSE events, got: %s", sseBody)
	}

	// 6. Logout revokes session
	_ = doAuth("POST", "/api/auth/logout", nil)
	afterLogout := doAuth("GET", "/api/overview", nil)
	if afterLogout.Code != http.StatusUnauthorized {
		t.Fatalf("expected 401 after logout, got %d", afterLogout.Code)
	}
}

func TestAuthenticatedBackupRestoreSessionHandoffAndPresetSelection(t *testing.T) {
	dir := t.TempDir()
	st, err := store.Open(filepath.Join(dir, "lazyfin.db"))
	if err != nil {
		t.Fatalf("open store: %v", err)
	}
	defer st.Close()

	srv := httpapi.NewServer(httpapi.Options{
		Store:     st,
		Agent:     agent.NewClient(agent.TeamConfig{}),
		CSRFCheck: true,
	})

	setupRec := doReq(t, srv, "POST", "/api/auth/setup", map[string]string{
		"username": "alice", "password": "password123",
	}, true)
	if setupRec.Code != http.StatusOK {
		t.Fatalf("setup failed: %d", setupRec.Code)
	}
	sessionCookie := setupRec.Result().Cookies()[0]

	doAuth := func(method, path string, body any) *httptest.ResponseRecorder {
		var r io.Reader
		if body != nil {
			switch v := body.(type) {
			case []byte:
				r = bytes.NewReader(v)
			default:
				b, _ := json.Marshal(body)
				r = bytes.NewReader(b)
			}
		}
		req := httptest.NewRequest(method, path, r)
		req.Host = "127.0.0.1:8787"
		req.AddCookie(sessionCookie)
		if body != nil {
			req.Header.Set("Content-Type", "application/json")
		}
		req.Header.Set("X-LazyFin-Requested-With", "fetch")
		req.Header.Set("Origin", "http://127.0.0.1:8787")
		rec := httptest.NewRecorder()
		srv.ServeHTTP(rec, req)
		return rec
	}

	// Create 2026 and test ConfirmProposal deterministic ordering:
	// put set_plan_preference (more_cash) BEFORE upsert_balance -> plan must still receive 200k cash AND auto-select more_cash!
	yRec := doAuth("POST", "/api/years", map[string]any{"year": 2026, "report_currency": "CNY"})
	var y26 store.YearDetailResponse
	_ = json.Unmarshal(yRec.Body.Bytes(), &y26)

	confRec := doAuth("POST", "/api/years/2026/confirm", store.ConfirmRequest{
		VersionID:        y26.Version.ID,
		ExpectedRevision: y26.Version.Revision,
		IdempotencyKey:   "order-test-1",
		Operations: []store.CandidateOperation{
			{
				OpID: "op-pref", Kind: "set_plan_preference", Selected: true,
				PlanPreference: &store.CandidatePlanPrefOp{Note: "明年偏保守多留现金", SuggestedPreset: "more_cash"},
			},
			{
				OpID: "op-bal", Kind: "upsert_balance", Selected: true,
				Balance: &store.CandidateBalanceOp{
					DisplayName: "招行活期", Platform: "招行", ItemType: "asset", Category: "cash",
					AmountMinor: 200000 * 100, Currency: "CNY", ValuationDate: "2026-12-10",
				},
			},
		},
	})
	if confRec.Code != http.StatusOK {
		t.Fatalf("confirm failed: %d %s", confRec.Code, confRec.Body.String())
	}

	planRec := doAuth("GET", "/api/years/2026/plan", nil)
	var pc review.PlanCalculation
	_ = json.Unmarshal(planRec.Body.Bytes(), &pc)
	if pc.Plan.OpeningCashMinor != 200000*100 {
		t.Fatalf("expected opening cash 20000000 regardless of op ordering, got %d", pc.Plan.OpeningCashMinor)
	}
	if pc.Plan.SelectedScenarioID == nil {
		t.Fatalf("expected suggested_preset=more_cash to auto-select scenario")
	}
	var selectedPreset string
	for _, sc := range pc.Plan.Scenarios {
		if sc.ID == *pc.Plan.SelectedScenarioID {
			selectedPreset = sc.PresetKey
		}
	}
	if selectedPreset != review.PlanPresetMoreCash {
		t.Fatalf("expected selected preset more_cash, got %q", selectedPreset)
	}

	// Export sanitized backup & restore into authenticated instance -> must issue fresh cookie and NOT 401!
	bakRec := doAuth("POST", "/api/backup/export", nil)
	if bakRec.Code != http.StatusOK {
		t.Fatalf("backup export failed: %d", bakRec.Code)
	}
	restoreRec := doAuth("POST", "/api/backup/restore", bakRec.Body.Bytes())
	if restoreRec.Code != http.StatusOK {
		t.Fatalf("backup restore failed: %d %s", restoreRec.Code, restoreRec.Body.String())
	}
	newCookies := restoreRec.Result().Cookies()
	if len(newCookies) == 0 {
		t.Fatalf("expected refreshed session cookie after restoring sanitized backup")
	}
	sessionCookie = newCookies[0]
	ovAfter := doAuth("GET", "/api/overview", nil)
	if ovAfter.Code != http.StatusOK {
		t.Fatalf("expected 200 on overview immediately after restore with refreshed cookie, got %d", ovAfter.Code)
	}
}

func TestHealthPrivacyCSPAndLoginRateLimit(t *testing.T) {
	dir := t.TempDir()
	st, err := store.Open(filepath.Join(dir, "rate-limit.db"))
	if err != nil {
		t.Fatalf("open store: %v", err)
	}
	defer st.Close()

	srv := httpapi.NewServer(httpapi.Options{
		Store: st,
		Agent: agent.NewClient(agent.TeamConfig{
			Decision: agent.AgentConfig{
				Role:     store.AgentRoleDecision,
				APIType:  store.APITypeChat,
				Endpoint: "https://secret.internal.example/v1",
				APIKey:   "sk-top-secret",
				Model:    "private-model",
			},
		}),
		CSRFCheck: true,
	})

	// 1. Unauthenticated /api/health must NOT leak LLM config and MUST include CSP header
	hRec := doReq(t, srv, "GET", "/api/health", nil, false)
	if hRec.Code != http.StatusOK {
		t.Fatalf("health failed: %d", hRec.Code)
	}
	if strings.Contains(hRec.Body.String(), "llm") || strings.Contains(hRec.Body.String(), "secret.internal") {
		t.Fatalf("/api/health must not expose llm status or endpoints: %s", hRec.Body.String())
	}
	if hRec.Header().Get("Content-Security-Policy") == "" {
		t.Fatalf("expected Content-Security-Policy header on responses")
	}

	// 2. Setup user and trigger login rate limiting after repeated wrong passwords
	setupRec := doReq(t, srv, "POST", "/api/auth/setup", map[string]string{
		"username": "owner", "password": "correctpassword",
	}, true)
	if setupRec.Code != http.StatusOK {
		t.Fatalf("setup failed: %d", setupRec.Code)
	}

	var saw429 bool
	for i := 0; i < 8; i++ {
		bad := doReq(t, srv, "POST", "/api/auth/login", map[string]string{
			"username": "owner", "password": "wrongpassword",
		}, true)
		if bad.Code == http.StatusTooManyRequests {
			saw429 = true
			if bad.Header().Get("Retry-After") == "" {
				t.Fatalf("expected Retry-After header on 429 response")
			}
			break
		}
	}
	if !saw429 {
		t.Fatalf("expected 429 Too Many Requests after repeated failed logins")
	}
}

func TestFastModeStreamAndCopyPriorCashflowsEndpoint(t *testing.T) {
	dir := t.TempDir()
	st, err := store.Open(filepath.Join(dir, "fast-copy.db"))
	if err != nil {
		t.Fatalf("open store: %v", err)
	}
	defer st.Close()

	var hitModels []string
	mockLLM := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var body map[string]any
		_ = json.NewDecoder(r.Body).Decode(&body)
		m, _ := body["model"].(string)
		hitModels = append(hitModels, m)
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{"choices":[{"message":{"content":"{\"assistant_reply\":\"快速模式已解析。\",\"operations\":[],\"questions\":[]}"}}]}`))
	}))
	defer mockLLM.Close()

	srv := httpapi.NewServer(httpapi.Options{
		Store: st,
		Agent: agent.NewClient(agent.TeamConfig{
			Pro:      agent.AgentConfig{Role: store.AgentRolePro, APIType: store.APITypeChat, Endpoint: mockLLM.URL + "/v1", Model: "pro-model"},
			Con:      agent.AgentConfig{Role: store.AgentRoleCon, APIType: store.APITypeChat, Endpoint: mockLLM.URL + "/v1", Model: "con-model"},
			Decision: agent.AgentConfig{Role: store.AgentRoleDecision, APIType: store.APITypeChat, Endpoint: mockLLM.URL + "/v1", Model: "decision-model"},
		}),
		CSRFCheck:    true,
		AuthDisabled: true,
	})

	// Seed 2025 with recurring salary + one-off travel, archive 2025, create 2026
	_ = doReq(t, srv, "POST", "/api/years", map[string]any{"year": 2025, "report_currency": "CNY"}, true)
	_ = doReq(t, srv, "POST", "/api/years/2025/cashflows", map[string]any{"direction": "income", "category": "salary", "name": "年薪", "amount": "300000", "currency": "CNY"}, true)
	_ = doReq(t, srv, "POST", "/api/years/2025/cashflows", map[string]any{"direction": "expense", "category": "travel", "name": "海岛游", "amount": "20000", "currency": "CNY"}, true)
	_ = doReq(t, srv, "POST", "/api/years/2025/archive", nil, true)
	_ = doReq(t, srv, "POST", "/api/years", map[string]any{"year": 2026, "report_currency": "CNY"}, true)

	// 1. Copy prior recurring cashflows endpoint
	cpRec := doReq(t, srv, "POST", "/api/years/2026/cashflows/copy-prior", nil, true)
	if cpRec.Code != http.StatusOK {
		t.Fatalf("copy-prior failed: %d %s", cpRec.Code, cpRec.Body.String())
	}
	var cpResp struct {
		Copied int                      `json:"copied"`
		Detail store.YearDetailResponse `json:"detail"`
	}
	_ = json.Unmarshal(cpRec.Body.Bytes(), &cpResp)
	if cpResp.Copied != 1 || len(cpResp.Detail.Cashflows) != 1 || cpResp.Detail.Cashflows[0].Name != "年薪" {
		t.Fatalf("unexpected copy-prior response: %+v", cpResp)
	}

	// 2. Fast-mode SSE stream calls only decision-model
	streamRec := doReq(t, srv, "POST", "/api/years/2026/chat/stream", map[string]any{
		"message": "确认以上数据",
		"mode":    "fast",
	}, true)
	if streamRec.Code != http.StatusOK {
		t.Fatalf("fast chat stream failed: %d %s", streamRec.Code, streamRec.Body.String())
	}
	if len(hitModels) != 1 || hitModels[0] != "decision-model" {
		t.Fatalf("expected fast stream to call only decision-model, got %v", hitModels)
	}
	if !strings.Contains(streamRec.Body.String(), "event: done") {
		t.Fatalf("expected done SSE event in fast mode stream: %s", streamRec.Body.String())
	}

	// 3. Inline balance note endpoint + verify note is forwarded into Agent ExtractContext
	var seenPromptWithNote bool
	noteLLM := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		raw, _ := io.ReadAll(r.Body)
		if strings.Contains(string(raw), "应急备用金活期") {
			seenPromptWithNote = true
		}
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{"choices":[{"message":{"content":"{\"assistant_reply\":\"已读取到你的备注。\",\"operations\":[],\"questions\":[]}"}}]}`))
	}))
	defer noteLLM.Close()

	noteSrv := httpapi.NewServer(httpapi.Options{
		Store: st,
		Agent: agent.NewClient(agent.TeamConfig{
			Decision: agent.AgentConfig{Role: store.AgentRoleDecision, APIType: store.APITypeChat, Endpoint: noteLLM.URL + "/v1", Model: "dec"},
		}),
		CSRFCheck:    true,
		AuthDisabled: true,
	})
	balRec := doReq(t, noteSrv, "POST", "/api/years/2026/balances", map[string]any{
		"display_name": "招行活期", "platform": "招行", "item_type": "asset", "category": "cash",
		"amount": "150000", "currency": "CNY", "valuation_date": "2026-12-11", "note": "初始备注",
	}, true)
	if balRec.Code != http.StatusOK {
		t.Fatalf("add balance failed: %d %s", balRec.Code, balRec.Body.String())
	}
	var balDet store.YearDetailResponse
	_ = json.Unmarshal(balRec.Body.Bytes(), &balDet)
	if len(balDet.Balances) == 0 || balDet.Balances[0].Note != "初始备注" {
		t.Fatalf("expected initial note saved, got %+v", balDet.Balances)
	}

	noteUpd := doReq(t, noteSrv, "PUT", "/api/years/2026/balances/"+balDet.Balances[0].ID+"/note", map[string]any{
		"note": "应急备用金活期",
	}, true)
	if noteUpd.Code != http.StatusOK {
		t.Fatalf("update balance note failed: %d %s", noteUpd.Code, noteUpd.Body.String())
	}
	var afterNote store.YearDetailResponse
	_ = json.Unmarshal(noteUpd.Body.Bytes(), &afterNote)
	if afterNote.Balances[0].Note != "应急备用金活期" {
		t.Fatalf("expected updated note, got %q", afterNote.Balances[0].Note)
	}

	chatRec := doReq(t, noteSrv, "POST", "/api/years/2026/chat/stream", map[string]any{
		"message": "看一下我的现金配置", "mode": "fast",
	}, true)
	if chatRec.Code != http.StatusOK || !seenPromptWithNote {
		t.Fatalf("expected Agent request context to receive balance note (code=%d seen=%v)", chatRec.Code, seenPromptWithNote)
	}
}
