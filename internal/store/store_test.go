package store

import (
	"context"
	"database/sql"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"lazyfin/internal/review"
)

func TestArchiveVersionFreezingAndInvalidRestoreGuard(t *testing.T) {
	dir := t.TempDir()
	st, err := Open(filepath.Join(dir, "lazyfin.db"))
	if err != nil {
		t.Fatalf("open store: %v", err)
	}
	defer st.Close()

	ctx := context.Background()
	if _, err := st.EnsureYearArchive(ctx, 2025, "CNY"); err != nil {
		t.Fatalf("ensure 2025: %v", err)
	}
	if _, err := st.UpsertBalanceItem(ctx, 2025, BalanceUpsertInput{
		DisplayName: "美股账户", Platform: "盈透", ItemType: "asset", Category: "stock",
		AmountMinor: 10000 * 100, Currency: "USD", ValuationDate: "2025-12-31", Confirmed: true,
	}); err != nil {
		t.Fatalf("upsert balance: %v", err)
	}
	if _, err := st.UpsertFXRate(ctx, 2025, FXRateInput{
		FromCurrency: "USD", ToCurrency: "CNY", RateMicro: 7000000, RateDate: "2025-12-31", Source: "v1-rate",
	}); err != nil {
		t.Fatalf("upsert fx: %v", err)
	}

	v1, err := st.ArchiveYear(ctx, 2025)
	if err != nil {
		t.Fatalf("archive v1: %v", err)
	}
	if v1.Version.VersionNo != 1 || v1.Version.Status != review.StatusArchived || v1.Summary.NetWorthMinor != 70000*100 {
		t.Fatalf("unexpected v1 archived state: %+v", v1.Summary)
	}

	// Modifying archived 2025 should fork v2 draft with new FX rate while keeping v1 frozen at 70,000 CNY
	v2, err := st.UpsertFXRate(ctx, 2025, FXRateInput{
		FromCurrency: "USD", ToCurrency: "CNY", RateMicro: 7500000, RateDate: "2025-12-31", Source: "v2-rate",
	})
	if err != nil {
		t.Fatalf("edit after archive: %v", err)
	}
	if v2.Version.VersionNo != 2 || v2.Version.Status != review.StatusDraft || v2.Summary.NetWorthMinor != 75000*100 {
		t.Fatalf("expected v2 draft with 7500000, got v%d status=%s nw=%d", v2.Version.VersionNo, v2.Version.Status, v2.Summary.NetWorthMinor)
	}

	// Reload old v1 explicitly -> must still reproduce 70,000 CNY exactly
	v1Reload, err := st.GetYearDetail(ctx, 2025, v1.Version.ID)
	if err != nil {
		t.Fatalf("reload v1: %v", err)
	}
	if v1Reload.Summary.NetWorthMinor != 70000*100 {
		t.Fatalf("v1 frozen net worth mutated! got %d", v1Reload.Summary.NetWorthMinor)
	}

	// Invalid restore file must be rejected cleanly without corrupting current store
	badFile := filepath.Join(dir, "not-a-db.txt")
	_ = os.WriteFile(badFile, []byte("corrupted garbage"), 0o600)
	if err := st.RestoreFromFile(ctx, badFile); err == nil {
		t.Fatalf("expected error restoring invalid file")
	}
	if err := st.Health(ctx); err != nil {
		t.Fatalf("store health broken after rejected restore: %v", err)
	}
}

func TestBackupSanitizesSecretsAuthResetAndYearManagement(t *testing.T) {
	dir := t.TempDir()
	st, err := Open(filepath.Join(dir, "lazyfin.db"))
	if err != nil {
		t.Fatalf("open store: %v", err)
	}
	defer st.Close()
	ctx := context.Background()

	// Setup user + per-agent LLM secrets
	if _, _, err := st.SetupSingleUser(ctx, "owner", "initial123"); err != nil {
		t.Fatalf("setup user: %v", err)
	}
	if _, err := st.SaveLLMTeamConfig(ctx, LLMTeamConfigUpdateInput{
		Pro: &AgentModelUpdateInput{
			APIType:  APITypeChat,
			Endpoint: "https://api.example-pro.com/v1",
			APIKey:   "sk-pro-secret-do-not-export",
			Model:    "pro-model-v1",
		},
		Con: &AgentModelUpdateInput{
			APIType:  APITypeResponses,
			Endpoint: "https://api.example-con.com/v1",
			APIKey:   "sk-con-secret-do-not-export",
			Model:    "con-model-v1",
		},
		Decision: &AgentModelUpdateInput{
			APIType:  APITypeChat,
			Endpoint: "https://api.example-decision.com/v1",
			APIKey:   "sk-decision-secret-do-not-export",
			Model:    "decision-model-v1",
		},
		TimeoutSeconds: 60,
	}); err != nil {
		t.Fatalf("save llm team: %v", err)
	}

	// Create 2025 with living + mortgage cashflows and manual parent-child split
	if _, err := st.EnsureYearArchive(ctx, 2025, "CNY"); err != nil {
		t.Fatalf("ensure 2025: %v", err)
	}
	d1, err := st.UpsertBalanceItem(ctx, 2025, BalanceUpsertInput{
		DisplayName: "支付宝", Platform: "支付宝", ItemType: "asset", Category: "other_asset",
		AmountMinor: 100000 * 100, Currency: "CNY", ValuationDate: "2025-12-31", Confirmed: true,
	})
	if err != nil {
		t.Fatalf("upsert parent: %v", err)
	}
	parentID := d1.Balances[0].ID
	parentAccID := d1.Balances[0].AccountID

	// Manual child split without explicit AccountID MUST inherit parent's AccountID
	d2, err := st.UpsertBalanceItem(ctx, 2025, BalanceUpsertInput{
		ParentItemID: &parentID, DisplayName: "支付宝基金", Platform: "支付宝", ItemType: "asset", Category: "fund",
		AmountMinor: 70000 * 100, Currency: "CNY", ValuationDate: "2025-12-31", Confirmed: true,
	})
	if err != nil {
		t.Fatalf("upsert child: %v", err)
	}
	for _, b := range d2.Balances {
		if b.AccountID != parentAccID {
			t.Fatalf("expected child %q to inherit parent account_id %s, got %s", b.DisplayName, parentAccID, b.AccountID)
		}
	}

	// Cashflows: living 100k + mortgage 50k + travel 20k -> plan must split living=100k, regular_debt=50k (NO double counting!)
	_, _ = st.UpsertCashflowItem(ctx, 2025, CashflowUpsertInput{Direction: "income", Category: "salary", Name: "工资", AmountMinor: 300000 * 100, Currency: "CNY"})
	_, _ = st.UpsertCashflowItem(ctx, 2025, CashflowUpsertInput{Direction: "expense", Category: "living", Name: "生活费", AmountMinor: 100000 * 100, Currency: "CNY"})
	_, _ = st.UpsertCashflowItem(ctx, 2025, CashflowUpsertInput{Direction: "expense", Category: "mortgage", Name: "房贷月供", AmountMinor: 50000 * 100, Currency: "CNY"})
	_, _ = st.UpsertCashflowItem(ctx, 2025, CashflowUpsertInput{Direction: "expense", Category: "travel", Name: "旅行", AmountMinor: 20000 * 100, Currency: "CNY"})

	planCalc, err := st.GetOrCreatePlan(ctx, 2025)
	if err != nil {
		t.Fatalf("get plan: %v", err)
	}
	if planCalc.Plan.LivingAndInsuranceMinor == nil || *planCalc.Plan.LivingAndInsuranceMinor != 100000*100 {
		t.Fatalf("expected living=10000000 (excluding mortgage & travel), got %v", planCalc.Plan.LivingAndInsuranceMinor)
	}
	if planCalc.Plan.RegularDebtServiceMinor != 50000*100 {
		t.Fatalf("expected regular_debt=5000000, got %d", planCalc.Plan.RegularDebtServiceMinor)
	}

	// Backup file MUST strip all agent API keys & user_sessions while retaining financial data & endpoints
	bakPath := filepath.Join(dir, "sanitized-backup.db")
	if err := st.BackupToFile(ctx, bakPath); err != nil {
		t.Fatalf("backup: %v", err)
	}
	bakDB, err := sql.Open("sqlite", bakPath)
	if err != nil {
		t.Fatalf("open backup: %v", err)
	}
	defer bakDB.Close()
	var sessCount, keyCount int
	_ = bakDB.QueryRow(`SELECT COUNT(*) FROM user_sessions`).Scan(&sessCount)
	_ = bakDB.QueryRow(`SELECT COUNT(*) FROM app_settings WHERE key = 'llm_api_key' OR key LIKE 'agent_%_api_key'`).Scan(&keyCount)
	if sessCount != 0 || keyCount != 0 {
		t.Fatalf("backup leaked secrets: sessions=%d api_keys=%d", sessCount, keyCount)
	}
	var decEndpoint, conAPIType string
	_ = bakDB.QueryRow(`SELECT value FROM app_settings WHERE key = 'agent_decision_endpoint'`).Scan(&decEndpoint)
	_ = bakDB.QueryRow(`SELECT value FROM app_settings WHERE key = 'agent_con_api_type'`).Scan(&conAPIType)
	if decEndpoint != "https://api.example-decision.com/v1" || conAPIType != APITypeResponses {
		t.Fatalf("backup should preserve non-secret agent settings, got endpoint=%q api_type=%q", decEndpoint, conAPIType)
	}

	// Archive v1, fork v2 via currency update, then discard v2 draft -> must return cleanly to v1 archived
	if _, err := st.ArchiveYear(ctx, 2025); err != nil {
		t.Fatalf("archive v1: %v", err)
	}
	v2, err := st.UpdateYearReportCurrency(ctx, 2025, "USD")
	if err != nil || v2.Version.VersionNo != 2 || v2.Version.ReportCurrency != "USD" {
		t.Fatalf("update currency failed: %+v err=%v", v2.Version, err)
	}
	reverted, err := st.DiscardDraftVersion(ctx, 2025)
	if err != nil || reverted.Version.VersionNo != 1 || reverted.Version.Status != review.StatusArchived || reverted.Version.ReportCurrency != "CNY" {
		t.Fatalf("discard draft failed: %+v err=%v", reverted.Version, err)
	}

	// ResetSingleUserPassword & ResetAuth preserve financial data
	if _, err := st.ResetSingleUserPassword(ctx, "newpass456"); err != nil {
		t.Fatalf("reset password: %v", err)
	}
	if _, _, err := st.Login(ctx, "owner", "newpass456"); err != nil {
		t.Fatalf("login with reset password failed: %v", err)
	}
	if err := st.ResetAuth(ctx); err != nil {
		t.Fatalf("reset auth: %v", err)
	}
	if has, _ := st.HasAnyUser(ctx); has {
		t.Fatalf("expected 0 users after ResetAuth")
	}

	// DeleteYearArchive removes year cleanly
	if err := st.DeleteYearArchive(ctx, 2025); err != nil {
		t.Fatalf("delete year: %v", err)
	}
	if yrs, _ := st.ListYearOverviews(ctx); len(yrs) != 0 {
		t.Fatalf("expected 0 years after deletion, got %d", len(yrs))
	}
}

func TestDailyArchiveVersionNumberingAndForkIDRemapping(t *testing.T) {
	dir := t.TempDir()
	st, err := Open(filepath.Join(dir, "lazyfin.db"))
	if err != nil {
		t.Fatalf("open store: %v", err)
	}
	defer st.Close()

	fakeNow := time.Date(2026, 12, 10, 10, 0, 0, 0, time.Local)
	st.nowFn = func() time.Time { return fakeNow }
	ctx := context.Background()

	// 1. Initial draft has no archive date / daily seq yet
	initDet, err := st.EnsureYearArchive(ctx, 2026, "CNY")
	if err != nil {
		t.Fatalf("ensure 2026: %v", err)
	}
	if initDet.Version.VersionLabel != "草稿" || initDet.Version.ArchiveDate != "" || initDet.Version.DailySeq != 0 {
		t.Fatalf("unexpected initial draft metadata: %+v", initDet.Version)
	}

	if _, err := st.UpsertBalanceItem(ctx, 2026, BalanceUpsertInput{
		DisplayName: "招行储蓄卡", Platform: "招行", ItemType: "asset", Category: "cash",
		AmountMinor: 100000 * 100, Currency: "CNY", ValuationDate: "2026-12-10", Confirmed: true,
	}); err != nil {
		t.Fatalf("add balance: %v", err)
	}
	if _, err := st.UpsertCashflowItem(ctx, 2026, CashflowUpsertInput{
		Direction: "expense", Category: "living", Name: "生活费", AmountMinor: 50000 * 100, Currency: "CNY",
	}); err != nil {
		t.Fatalf("add cashflow: %v", err)
	}

	// 2. First archive on 2026-12-10 -> "2026-12-10 第1版"
	arch1, err := st.ArchiveYear(ctx, 2026)
	if err != nil {
		t.Fatalf("archive #1: %v", err)
	}
	if arch1.Version.ArchiveDate != "2026-12-10" || arch1.Version.DailySeq != 1 || arch1.Version.VersionLabel != "2026-12-10 第1版" {
		t.Fatalf("unexpected arch1 version: %+v", arch1.Version)
	}
	v1Bal := arch1.Balances[0]

	// 3. Edit existing balance directly from archived v1 using v1's item ID -> MUST fork draft AND apply edit!
	fakeNow = time.Date(2026, 12, 10, 14, 0, 0, 0, time.Local)
	draft2, err := st.UpsertBalanceItem(ctx, 2026, BalanceUpsertInput{
		ID: v1Bal.ID, AccountID: v1Bal.AccountID, DisplayName: v1Bal.DisplayName, Platform: v1Bal.Platform,
		ItemType: "asset", Category: "cash", AmountMinor: 120000 * 100, Currency: "CNY",
		ValuationDate: "2026-12-10", Confirmed: true,
	})
	if err != nil {
		t.Fatalf("edit archived balance: %v", err)
	}
	if draft2.Version.VersionNo != 2 || draft2.Version.Status != review.StatusDraft || draft2.Version.VersionLabel != "修订草稿" {
		t.Fatalf("expected forked draft v2, got %+v", draft2.Version)
	}
	if draft2.Summary.NetWorthMinor != 120000*100 {
		t.Fatalf("expected remapped edit to update net worth to 12000000, got %d", draft2.Summary.NetWorthMinor)
	}
	// Verify v1 stayed untouched at 100,000
	v1Check, err := st.GetYearDetail(ctx, 2026, arch1.Version.ID)
	if err != nil || v1Check.Summary.NetWorthMinor != 100000*100 {
		t.Fatalf("v1 mutated after fork edit: nw=%d err=%v", v1Check.Summary.NetWorthMinor, err)
	}

	// 4. Second archive on the SAME day -> "2026-12-10 第2版"
	arch2, err := st.ArchiveYear(ctx, 2026)
	if err != nil {
		t.Fatalf("archive #2: %v", err)
	}
	if arch2.Version.ArchiveDate != "2026-12-10" || arch2.Version.DailySeq != 2 || arch2.Version.VersionLabel != "2026-12-10 第2版" {
		t.Fatalf("unexpected arch2 version: %+v", arch2.Version)
	}
	v2CashflowID := arch2.Cashflows[0].ID
	v2ParentID := arch2.Balances[0].ID
	v2ParentAccID := arch2.Balances[0].AccountID

	// 5. Delete existing cashflow directly from archived v2 using v2's ID -> MUST fork draft AND delete cleanly!
	draft3Del, err := st.DeleteCashflowItem(ctx, 2026, v2CashflowID)
	if err != nil {
		t.Fatalf("delete cashflow from archived v2: %v", err)
	}
	if draft3Del.Version.VersionNo != 3 || len(draft3Del.Cashflows) != 0 {
		t.Fatalf("expected v3 draft with 0 cashflows, got v%d count=%d", draft3Del.Version.VersionNo, len(draft3Del.Cashflows))
	}

	// Discard v3 draft -> reverts to arch2 and does NOT consume daily_seq 3
	reverted, err := st.DiscardDraftVersion(ctx, 2026)
	if err != nil || reverted.Version.ID != arch2.Version.ID || reverted.Version.VersionLabel != "2026-12-10 第2版" {
		t.Fatalf("discard v3 failed: %+v err=%v", reverted.Version, err)
	}

	// 6. Add child balance directly under archived v2's parent ID -> parent_item_id MUST remap to new draft's parent!
	draft3Child, err := st.UpsertBalanceItem(ctx, 2026, BalanceUpsertInput{
		ParentItemID: &v2ParentID, AccountID: v2ParentAccID, DisplayName: "招行活期", Platform: "招行",
		ItemType: "asset", Category: "cash", AmountMinor: 50000 * 100, Currency: "CNY",
		ValuationDate: "2026-12-10", Confirmed: true,
	})
	if err != nil {
		t.Fatalf("add child under archived v2 parent: %v", err)
	}
	if draft3Child.Summary.NetWorthMinor != 120000*100 {
		t.Fatalf("expected reconciled net worth 12000000 (50k + 70k remainder), got %d", draft3Child.Summary.NetWorthMinor)
	}
	var newParentID, childID string
	for _, b := range draft3Child.Balances {
		if b.ParentItemID == nil {
			newParentID = b.ID
		} else if b.DisplayName == "招行活期" {
			childID = b.ID
			if *b.ParentItemID == v2ParentID {
				t.Fatalf("child parent_item_id still points to archived v2 row!")
			}
		}
	}
	if newParentID == "" || childID == "" {
		t.Fatalf("expected parent and child in forked draft: %+v", draft3Child.Balances)
	}

	// Archive #3 on the SAME day -> "2026-12-10 第3版"
	fakeNow = time.Date(2026, 12, 10, 18, 0, 0, 0, time.Local)
	arch3, err := st.ArchiveYear(ctx, 2026)
	if err != nil {
		t.Fatalf("archive #3: %v", err)
	}
	if arch3.Version.ArchiveDate != "2026-12-10" || arch3.Version.DailySeq != 3 || arch3.Version.VersionLabel != "2026-12-10 第3版" {
		t.Fatalf("unexpected arch3 version: %+v", arch3.Version)
	}

	// 7. ConfirmProposal referencing archived v3's balance item_id -> MUST fork v4 AND apply update!
	var v3Child review.BalanceItem
	for _, b := range arch3.Balances {
		if b.DisplayName == "招行活期" {
			v3Child = b
		}
	}
	confResp, err := st.ConfirmProposal(ctx, 2026, ConfirmRequest{
		VersionID:        arch3.Version.ID,
		ExpectedRevision: arch3.Version.Revision,
		IdempotencyKey:   "idem-fork-from-arch3",
		Operations: []CandidateOperation{
			{
				OpID: "op-child-upd", Kind: "upsert_balance", Selected: true, SourceQuote: "活期改成 8 万",
				Balance: &CandidateBalanceOp{
					ItemID: v3Child.ID, AccountID: v3Child.AccountID, DisplayName: "招行活期", Platform: "招行",
					ItemType: "asset", Category: "cash", AmountMinor: 80000 * 100, Currency: "CNY", ValuationDate: "2026-12-10",
				},
			},
		},
	})
	if err != nil {
		t.Fatalf("confirm proposal on archived v3: %v", err)
	}
	if confResp.Detail.Version.VersionNo != 4 || confResp.Detail.Version.Status != review.StatusDraft {
		t.Fatalf("expected v4 draft after confirm, got %+v", confResp.Detail.Version)
	}
	foundUpdatedChild := false
	for _, b := range confResp.Detail.Balances {
		if b.DisplayName == "招行活期" && b.AmountMinor == 80000*100 {
			foundUpdatedChild = true
		}
	}
	if !foundUpdatedChild {
		t.Fatalf("confirm proposal on archived v3 did not remap and update child balance: %+v", confResp.Detail.Balances)
	}

	// 8. Advance to NEXT day (2026-12-11) and archive -> daily_seq MUST reset to 1 ("2026-12-11 第1版")
	fakeNow = time.Date(2026, 12, 11, 9, 0, 0, 0, time.Local)
	arch4, err := st.ArchiveYear(ctx, 2026)
	if err != nil {
		t.Fatalf("archive #4 next day: %v", err)
	}
	if arch4.Version.ArchiveDate != "2026-12-11" || arch4.Version.DailySeq != 1 || arch4.Version.VersionLabel != "2026-12-11 第1版" {
		t.Fatalf("expected 2026-12-11 第1版 on next day, got %+v", arch4.Version)
	}

	// 9. Verify Overview, Plan, YoY, and CSV Export all carry date+seq VersionLabel
	overviews, err := st.ListYearOverviews(ctx)
	if err != nil || len(overviews) != 1 || overviews[0].VersionLabel != "2026-12-11 第1版" {
		t.Fatalf("unexpected overview version label: %+v err=%v", overviews, err)
	}
	planCalc, err := st.GetOrCreatePlan(ctx, 2026)
	if err != nil || planCalc.BaseVersionLabel != "2026-12-11 第1版" {
		t.Fatalf("unexpected plan base version label: %+v err=%v", planCalc.BaseVersionLabel, err)
	}
	y2027, err := st.EnsureYearArchive(ctx, 2027, "CNY")
	if err != nil || y2027.Summary.YoY.PriorVersionLabel != "2026-12-11 第1版" {
		t.Fatalf("unexpected 2027 YoY prior version label: %+v err=%v", y2027.Summary.YoY, err)
	}
	datasets, err := st.ListAllDatasets(ctx, []int{2026})
	if err != nil {
		t.Fatalf("list datasets: %v", err)
	}
	csvBytes, err := review.ExportLedgerCSV(datasets)
	if err != nil || !strings.Contains(string(csvBytes), "2026-12-11 第1版") {
		t.Fatalf("expected CSV export to include 2026-12-11 第1版, err=%v", err)
	}
}

func TestMigration3BackfillsLegacyArchivedVersions(t *testing.T) {
	dir := t.TempDir()
	dbPath := filepath.Join(dir, "legacy-v2.db")

	// Build a pre-migration-3 database manually with migrations 1 & 2 applied
	rawDB, err := sql.Open("sqlite", dbPath)
	if err != nil {
		t.Fatalf("open raw db: %v", err)
	}
	_, err = rawDB.Exec(`CREATE TABLE schema_migrations (version INTEGER PRIMARY KEY, name TEXT NOT NULL, applied_at TEXT NOT NULL);`)
	if err != nil {
		t.Fatalf("create schema_migrations: %v", err)
	}
	for _, m := range migrations[:2] {
		if _, err := rawDB.Exec(m.sql); err != nil {
			t.Fatalf("apply legacy migration %d: %v", m.version, err)
		}
		if _, err := rawDB.Exec(`INSERT INTO schema_migrations(version, name, applied_at) VALUES(?, ?, '2025-12-31T12:00:00Z')`, m.version, m.name); err != nil {
			t.Fatalf("record migration %d: %v", m.version, err)
		}
	}
	// Insert 3 archived versions (2 on 2025-12-31, 1 on 2026-01-02) + 1 draft
	_, err = rawDB.Exec(`
		INSERT INTO annual_archives(year, report_currency, status, current_version_id, latest_archived_version_id, created_at, updated_at)
		VALUES(2025, 'CNY', 'draft', 'ver-4', 'ver-3', '2025-12-31T10:00:00Z', '2026-01-03T12:00:00Z');
		INSERT INTO archive_versions(id, year, version_no, status, revision, report_currency, archived_at, created_at, updated_at) VALUES
			('ver-1', 2025, 1, 'archived', 1, 'CNY', '2025-12-31T12:00:00Z', '2025-12-31T11:00:00Z', '2025-12-31T12:00:00Z'),
			('ver-2', 2025, 2, 'archived', 1, 'CNY', '2025-12-31T13:00:00Z', '2025-12-31T12:30:00Z', '2025-12-31T13:00:00Z'),
			('ver-3', 2025, 3, 'archived', 1, 'CNY', '2026-01-02T12:00:00Z', '2026-01-02T11:00:00Z', '2026-01-02T12:00:00Z'),
			('ver-4', 2025, 4, 'draft',    1, 'CNY', NULL,                   '2026-01-03T12:00:00Z', '2026-01-03T12:00:00Z');
	`)
	if err != nil {
		t.Fatalf("seed legacy data: %v", err)
	}
	_ = rawDB.Close()

	// Opening through store.Open must apply migration 3 and backfill archive_date & daily_seq
	st, err := Open(dbPath)
	if err != nil {
		t.Fatalf("store.Open migration 3 failed: %v", err)
	}
	defer st.Close()

	det, err := st.GetYearDetail(context.Background(), 2025, "")
	if err != nil {
		t.Fatalf("get 2025 detail: %v", err)
	}
	byID := make(map[string]review.ArchiveVersion)
	for _, v := range det.Versions {
		byID[v.ID] = v
	}
	if byID["ver-1"].ArchiveDate != "2025-12-31" || byID["ver-1"].DailySeq != 1 || byID["ver-1"].VersionLabel != "2025-12-31 第1版" {
		t.Fatalf("unexpected ver-1 backfill: %+v", byID["ver-1"])
	}
	if byID["ver-2"].ArchiveDate != "2025-12-31" || byID["ver-2"].DailySeq != 2 || byID["ver-2"].VersionLabel != "2025-12-31 第2版" {
		t.Fatalf("unexpected ver-2 backfill: %+v", byID["ver-2"])
	}
	if byID["ver-3"].ArchiveDate != "2026-01-02" || byID["ver-3"].DailySeq != 1 || byID["ver-3"].VersionLabel != "2026-01-02 第1版" {
		t.Fatalf("unexpected ver-3 backfill: %+v", byID["ver-3"])
	}
	if byID["ver-4"].ArchiveDate != "" || byID["ver-4"].DailySeq != 0 || byID["ver-4"].VersionLabel != "修订草稿" {
		t.Fatalf("unexpected ver-4 draft after backfill: %+v", byID["ver-4"])
	}
}

func TestUnarchiveYearRevertsToEditableDraftAndClearsFrozenConversions(t *testing.T) {
	dir := t.TempDir()
	st, err := Open(filepath.Join(dir, "unarchive.db"))
	if err != nil {
		t.Fatalf("open store: %v", err)
	}
	defer st.Close()

	fakeNow := time.Date(2026, 12, 10, 10, 0, 0, 0, time.Local)
	st.nowFn = func() time.Time { return fakeNow }

	ctx := context.Background()
	if _, err := st.EnsureYearArchive(ctx, 2026, "CNY"); err != nil {
		t.Fatalf("ensure 2026: %v", err)
	}
	if _, err := st.UpsertFXRate(ctx, 2026, FXRateInput{
		FromCurrency: "USD", ToCurrency: "CNY", RateMicro: 7_000_000, RateDate: "2026-12-10", Source: "手工",
	}); err != nil {
		t.Fatalf("fx: %v", err)
	}
	if _, err := st.UpsertBalanceItem(ctx, 2026, BalanceUpsertInput{
		DisplayName: "美股账户", Platform: "盈透", ItemType: "asset", Category: "stock",
		AmountMinor: 1000 * 100, Currency: "USD", ValuationDate: "2026-12-10", Confirmed: true,
	}); err != nil {
		t.Fatalf("add usd balance: %v", err)
	}

	// Archive v1 -> frozen at 7.00 (7,000 CNY)
	arch1, err := st.ArchiveYear(ctx, 2026)
	if err != nil || arch1.Version.Status != review.StatusArchived || arch1.Summary.NetWorthMinor != 7000*100 {
		t.Fatalf("archive v1 failed: %+v err=%v", arch1.Version, err)
	}

	// Unarchive v1 -> becomes editable draft with nil latest_archived_version_id and dynamic FX conversion
	unarch1, err := st.UnarchiveYear(ctx, 2026)
	if err != nil {
		t.Fatalf("unarchive v1 failed: %v", err)
	}
	if unarch1.Archive.Status != review.StatusDraft || unarch1.Archive.LatestArchivedVersionID != nil {
		t.Fatalf("expected draft archive with nil LatestArchivedVersionID, got %+v", unarch1.Archive)
	}
	if unarch1.Version.Status != review.StatusDraft || unarch1.Version.ArchiveDate != "" || unarch1.Version.DailySeq != 0 || unarch1.Version.VersionLabel != "草稿" {
		t.Fatalf("unexpected unarchived v1 version: %+v", unarch1.Version)
	}

	// Updating FX rate must immediately recompute net worth without forking v2!
	updFX, err := st.UpsertFXRate(ctx, 2026, FXRateInput{
		FromCurrency: "USD", ToCurrency: "CNY", RateMicro: 7_200_000, RateDate: "2026-12-10", Source: "手工",
	})
	if err != nil {
		t.Fatalf("update fx after unarchive: %v", err)
	}
	if updFX.Version.VersionNo != 1 || updFX.Summary.NetWorthMinor != 7200*100 {
		t.Fatalf("expected direct draft update on v1 with 720000 net worth, got v%d nw=%d", updFX.Version.VersionNo, updFX.Summary.NetWorthMinor)
	}

	// Re-archive v1 -> succeeds cleanly as 第1版, then edit -> v2 -> archive v2 -> unarchive v2 keeps v1 as LatestArchivedVersionID!
	reArch1, err := st.ArchiveYear(ctx, 2026)
	if err != nil || reArch1.Version.DailySeq != 1 || reArch1.Version.VersionLabel != "2026-12-10 第1版" {
		t.Fatalf("re-archive v1 failed: %+v err=%v", reArch1.Version, err)
	}
	v2Draft, err := st.UpsertBalanceItem(ctx, 2026, BalanceUpsertInput{
		ID: reArch1.Balances[0].ID, AccountID: reArch1.Balances[0].AccountID,
		DisplayName: "美股账户", Platform: "盈透", ItemType: "asset", Category: "stock",
		AmountMinor: 2000 * 100, Currency: "USD", ValuationDate: "2026-12-10", Confirmed: true,
	})
	if err != nil || v2Draft.Version.VersionNo != 2 {
		t.Fatalf("fork v2 failed: %+v err=%v", v2Draft.Version, err)
	}
	arch2, err := st.ArchiveYear(ctx, 2026)
	if err != nil || arch2.Version.DailySeq != 2 {
		t.Fatalf("archive v2 failed: %+v err=%v", arch2.Version, err)
	}

	unarch2, err := st.UnarchiveYear(ctx, 2026)
	if err != nil {
		t.Fatalf("unarchive v2 failed: %v", err)
	}
	if unarch2.Version.Status != review.StatusDraft || unarch2.Version.VersionLabel != "修订草稿" {
		t.Fatalf("unexpected unarchived v2 version: %+v", unarch2.Version)
	}
	if unarch2.Archive.LatestArchivedVersionID == nil || *unarch2.Archive.LatestArchivedVersionID != reArch1.Version.ID {
		t.Fatalf("expected LatestArchivedVersionID to fall back to v1 (%s), got %v", reArch1.Version.ID, unarch2.Archive.LatestArchivedVersionID)
	}
}
