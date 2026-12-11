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

func TestStoreValidationSecurityAndIntegrityHardening(t *testing.T) {
	dir := t.TempDir()
	st, err := Open(filepath.Join(dir, "hardening.db"))
	if err != nil {
		t.Fatalf("open store: %v", err)
	}
	defer st.Close()
	ctx := context.Background()

	// 1. Rune-based password length validation ("密码" is 6 UTF-8 bytes but only 2 runes -> must reject)
	if _, _, err := st.SetupSingleUser(ctx, "owner", "密码"); err == nil {
		t.Fatalf("expected 2-rune Chinese password to be rejected")
	}
	if _, _, err := st.SetupSingleUser(ctx, "owner", "密码测试12"); err != nil {
		t.Fatalf("expected 6-rune Chinese+digit password to succeed, got %v", err)
	}

	// 2. LLM endpoint scheme validation, automatic key clearing on endpoint switch, and legacy key cleanup
	if _, err := st.SaveLLMTeamConfig(ctx, LLMTeamConfigUpdateInput{
		Decision: &AgentModelUpdateInput{Endpoint: "javascript:alert(1)", Model: "m"},
	}); err == nil {
		t.Fatalf("expected non-http(s) endpoint to be rejected")
	}
	if _, err := st.SaveLLMTeamConfig(ctx, LLMTeamConfigUpdateInput{
		Decision: &AgentModelUpdateInput{
			APIType:  APITypeChat,
			Endpoint: "https://api.host-a.example/v1",
			APIKey:   "sk-host-a-secret",
			Model:    "model-a",
		},
	}); err != nil {
		t.Fatalf("save host-a failed: %v", err)
	}
	// Switching Decision to host-b without sending a new key MUST clear old host-a key
	afterSwitch, err := st.SaveLLMTeamConfig(ctx, LLMTeamConfigUpdateInput{
		Decision: &AgentModelUpdateInput{
			APIType:  APITypeChat,
			Endpoint: "https://api.host-b.example/v1",
			Model:    "model-b",
		},
	})
	if err != nil {
		t.Fatalf("switch endpoint failed: %v", err)
	}
	if afterSwitch.Decision.APIKey != "" {
		t.Fatalf("expected APIKey cleared after switching endpoint without new key, got %q", afterSwitch.Decision.APIKey)
	}

	// 3. Cross-year version_id lookup must fail with ErrNotFound
	y25, err := st.EnsureYearArchive(ctx, 2025, "CNY")
	if err != nil {
		t.Fatalf("ensure 2025: %v", err)
	}
	if _, err := st.EnsureYearArchive(ctx, 2026, "CNY"); err != nil {
		t.Fatalf("ensure 2026: %v", err)
	}
	if _, err := st.GetYearDetail(ctx, 2026, y25.Version.ID); err == nil {
		t.Fatalf("expected GetYearDetail to reject cross-year version_id")
	}

	// 4. Negative amounts & invalid parent-child nesting/type mismatches must be rejected
	if _, err := st.UpsertBalanceItem(ctx, 2026, BalanceUpsertInput{
		DisplayName: "负余额", ItemType: "asset", Category: "cash", AmountMinor: -100, Currency: "CNY",
	}); err == nil {
		t.Fatalf("expected negative balance amount to be rejected")
	}
	if _, err := st.UpsertCashflowItem(ctx, 2026, CashflowUpsertInput{
		Direction: "income", Category: "salary", Name: "负工资", AmountMinor: -100, Currency: "CNY",
	}); err == nil {
		t.Fatalf("expected negative cashflow amount to be rejected")
	}

	dParent, err := st.UpsertBalanceItem(ctx, 2026, BalanceUpsertInput{
		DisplayName: "总账户", Platform: "招行", ItemType: "asset", Category: "other_asset", AmountMinor: 100000 * 100, Currency: "CNY", Confirmed: true,
	})
	if err != nil {
		t.Fatalf("add parent: %v", err)
	}
	pID := dParent.Balances[0].ID

	// Self-parent rejected
	if _, err := st.UpsertBalanceItem(ctx, 2026, BalanceUpsertInput{
		ID: pID, ParentItemID: &pID, DisplayName: "总账户", ItemType: "asset", Category: "other_asset", AmountMinor: 100000 * 100, Currency: "CNY", Confirmed: true,
	}); err == nil {
		t.Fatalf("expected self-parent balance to be rejected")
	}
	// Mismatched item_type under asset parent rejected
	if _, err := st.UpsertBalanceItem(ctx, 2026, BalanceUpsertInput{
		ParentItemID: &pID, DisplayName: "误挂负债", ItemType: "liability", Category: "debt", AmountMinor: 10000 * 100, Currency: "CNY", Confirmed: true,
	}); err == nil {
		t.Fatalf("expected liability child under asset parent to be rejected")
	}
	// Add valid child, then reject 3rd-level grandchild
	dChild, err := st.UpsertBalanceItem(ctx, 2026, BalanceUpsertInput{
		ParentItemID: &pID, DisplayName: "二级子项", ItemType: "asset", Category: "cash", AmountMinor: 40000 * 100, Currency: "CNY", Confirmed: true,
	})
	if err != nil {
		t.Fatalf("add valid child: %v", err)
	}
	var childID string
	for _, b := range dChild.Balances {
		if b.DisplayName == "二级子项" {
			childID = b.ID
		}
	}
	if _, err := st.UpsertBalanceItem(ctx, 2026, BalanceUpsertInput{
		ParentItemID: &childID, DisplayName: "三级孙项", ItemType: "asset", Category: "cash", AmountMinor: 10000 * 100, Currency: "CNY", Confirmed: true,
	}); err == nil {
		t.Fatalf("expected 3-level nested balance to be rejected")
	}

	// 5. RestoreFromFile must reject DB with broken foreign keys and keep current store healthy
	brokenFKPath := filepath.Join(dir, "broken-fk.db")
	if err := st.BackupToFile(ctx, brokenFKPath); err != nil {
		t.Fatalf("backup for fk test: %v", err)
	}
	rawBroken, err := sql.Open("sqlite", brokenFKPath)
	if err != nil {
		t.Fatalf("open broken copy: %v", err)
	}
	_, _ = rawBroken.Exec(`PRAGMA foreign_keys = OFF; INSERT INTO balance_items(id, version_id, account_id, display_name, item_type, category, amount_minor, currency, valuation_date, source_type, created_at, updated_at) VALUES('orphan-1', 'nonexistent-ver', 'nonexistent-acc', '孤儿项', 'asset', 'cash', 100, 'CNY', '2026-12-10', 'manual', '2026-12-10T00:00:00Z', '2026-12-10T00:00:00Z');`)
	_ = rawBroken.Close()
	if err := st.RestoreFromFile(ctx, brokenFKPath); err == nil {
		t.Fatalf("expected RestoreFromFile to reject DB with foreign key violation")
	}
	if err := st.Health(ctx); err != nil {
		t.Fatalf("live store must remain healthy after rejected restore: %v", err)
	}
}

func TestCurrencyChangeResetsPlanAndCustomizationPreservation(t *testing.T) {
	dir := t.TempDir()
	st, err := Open(filepath.Join(dir, "plan-currency.db"))
	if err != nil {
		t.Fatalf("open store: %v", err)
	}
	defer st.Close()
	ctx := context.Background()

	if _, err := st.EnsureYearArchive(ctx, 2026, "CNY"); err != nil {
		t.Fatalf("ensure 2026: %v", err)
	}
	_, _ = st.UpsertBalanceItem(ctx, 2026, BalanceUpsertInput{
		DisplayName: "现金", ItemType: "asset", Category: "cash", AmountMinor: 100000 * 100, Currency: "CNY", Confirmed: true,
	})
	_, _ = st.UpsertBalanceItem(ctx, 2026, BalanceUpsertInput{
		DisplayName: "房贷", ItemType: "liability", Category: "debt", AmountMinor: 200000 * 100, Currency: "CNY", Confirmed: true,
	})
	_, _ = st.UpsertCashflowItem(ctx, 2026, CashflowUpsertInput{
		Direction: "income", Category: "salary", Name: "工资", AmountMinor: 300000 * 100, Currency: "CNY",
	})

	p1, err := st.GetOrCreatePlan(ctx, 2026)
	if err != nil {
		t.Fatalf("get plan: %v", err)
	}
	if len(p1.Plan.Scenarios) != 4 {
		t.Fatalf("expected 4 initial scenarios including early_repay, got %d", len(p1.Plan.Scenarios))
	}

	// Customize plan: remove early_repay scenario, clear ExpectedIncomeMinor, select then clear SelectedScenarioID
	onlyTwo := []review.PlanScenario{p1.Plan.Scenarios[0], p1.Plan.Scenarios[1]}
	if _, err := st.UpdatePlan(ctx, 2026, PlanUpdateInput{
		ClearExpectedIncome:   true,
		ClearSelectedScenario: true,
		Scenarios:             onlyTwo,
	}); err != nil {
		t.Fatalf("customize plan: %v", err)
	}
	pReload, err := st.GetOrCreatePlan(ctx, 2026)
	if err != nil {
		t.Fatalf("reload customized plan: %v", err)
	}
	if len(pReload.Plan.Scenarios) != 2 {
		t.Fatalf("expected deleted early_repay NOT to be re-inserted, got %d scenarios", len(pReload.Plan.Scenarios))
	}
	if pReload.Plan.ExpectedIncomeMinor != nil {
		t.Fatalf("expected user-cleared ExpectedIncomeMinor to stay nil, got %v", *pReload.Plan.ExpectedIncomeMinor)
	}
	if pReload.Plan.SelectedScenarioID != nil {
		t.Fatalf("expected SelectedScenarioID cleared")
	}

	// Changing report currency CNY -> USD must reset unsaved plan numeric fields & currency cleanly
	if _, err := st.UpdateYearReportCurrency(ctx, 2026, "USD"); err != nil {
		t.Fatalf("update report currency: %v", err)
	}
	pUSD, err := st.GetOrCreatePlan(ctx, 2026)
	if err != nil {
		t.Fatalf("get plan after currency change: %v", err)
	}
	if pUSD.Plan.ReportCurrency != "USD" {
		t.Fatalf("expected plan ReportCurrency=USD, got %q", pUSD.Plan.ReportCurrency)
	}
	if pUSD.Plan.OpeningCashMinor != 0 {
		t.Fatalf("expected CNY opening cash cleared on USD switch without FX, got %d", pUSD.Plan.OpeningCashMinor)
	}
	if len(pUSD.Plan.Scenarios) < 2 {
		t.Fatalf("expected scenarios regenerated after currency reset, got %d", len(pUSD.Plan.Scenarios))
	}
}

func TestConfirmProposalCrossYearIdempotencyZeroOpsAndPendingTurns(t *testing.T) {
	dir := t.TempDir()
	st, err := Open(filepath.Join(dir, "confirm-guards.db"))
	if err != nil {
		t.Fatalf("open store: %v", err)
	}
	defer st.Close()
	ctx := context.Background()

	y25, err := st.EnsureYearArchive(ctx, 2025, "CNY")
	if err != nil {
		t.Fatalf("ensure 2025: %v", err)
	}
	arch25, err := st.ArchiveYear(ctx, 2025)
	if err != nil {
		t.Fatalf("archive 2025: %v", err)
	}

	// 1. 0 selected operations must fail BEFORE forking archived 2025!
	if _, err := st.ConfirmProposal(ctx, 2025, ConfirmRequest{
		VersionID:        arch25.Version.ID,
		ExpectedRevision: arch25.Version.Revision,
		IdempotencyKey:   "zero-op-key",
		Operations:       []CandidateOperation{{OpID: "op1", Kind: "upsert_balance", Selected: false}},
	}); err == nil {
		t.Fatalf("expected error on 0 selected operations")
	}
	check25, _ := st.GetYearDetail(ctx, 2025, "")
	if check25.Version.Status != review.StatusArchived || check25.Version.VersionNo != 1 {
		t.Fatalf("0 selected ops must NOT fork archived version, got v%d status=%s", check25.Version.VersionNo, check25.Version.Status)
	}

	// 2. Same idempotency key used on 2025 and 2026 must be scoped per year
	y26, err := st.EnsureYearArchive(ctx, 2026, "CNY")
	if err != nil {
		t.Fatalf("ensure 2026: %v", err)
	}
	_ = y25
	res25, err := st.ConfirmProposal(ctx, 2025, ConfirmRequest{
		VersionID:        arch25.Version.ID,
		ExpectedRevision: arch25.Version.Revision,
		IdempotencyKey:   "shared-key",
		Operations: []CandidateOperation{{
			OpID: "op-25", Kind: "upsert_balance", Selected: true,
			Balance: &CandidateBalanceOp{DisplayName: "招行25", ItemType: "asset", Category: "cash", AmountMinor: 1000 * 100, Currency: "CNY"},
		}},
	})
	if err != nil || res25.Duplicate {
		t.Fatalf("2025 confirm failed: err=%v dup=%v", err, res25.Duplicate)
	}
	// Reusing the exact same idempotency key on another year MUST be rejected (never returning 2025's cached detail!)
	if _, err := st.ConfirmProposal(ctx, 2026, ConfirmRequest{
		VersionID:        y26.Version.ID,
		ExpectedRevision: y26.Version.Revision,
		IdempotencyKey:   "shared-key",
		Operations: []CandidateOperation{{
			OpID: "op-26", Kind: "upsert_balance", Selected: true,
			Balance: &CandidateBalanceOp{DisplayName: "招行26", ItemType: "asset", Category: "cash", AmountMinor: 2000 * 100, Currency: "CNY"},
		}},
	}); err == nil {
		t.Fatalf("expected cross-year reuse of the same idempotency key to be rejected")
	}

	// 3. Pending turn with actionable ops stays pending while clarifying-only (0-op) turn is auto-confirmed
	turnWithOps, _ := st.SaveChatTurn(ctx, 2026, "msg1", "reply1", map[string]any{
		"operations": []map[string]any{{"op_id": "op-a"}},
	})
	turnClarify, _ := st.SaveChatTurn(ctx, 2026, "msg2", "reply2", map[string]any{
		"operations": []any{},
	})
	turnTarget, _ := st.SaveChatTurn(ctx, 2026, "msg3", "reply3", map[string]any{
		"operations": []map[string]any{{"op_id": "op-b"}},
	})
	latest26, _ := st.GetYearDetail(ctx, 2026, "")
	if _, err := st.ConfirmProposal(ctx, 2026, ConfirmRequest{
		VersionID:        latest26.Version.ID,
		ExpectedRevision: latest26.Version.Revision,
		IdempotencyKey:   "turn-status-check",
		TurnID:           turnTarget.ID,
		Operations: []CandidateOperation{{
			OpID: "op-b", Kind: "upsert_balance", Selected: true,
			Balance: &CandidateBalanceOp{DisplayName: "工商", ItemType: "asset", Category: "cash", AmountMinor: 3000 * 100, Currency: "CNY"},
		}},
	}); err != nil {
		t.Fatalf("confirm turnTarget failed: %v", err)
	}
	turns, _ := st.ListChatTurns(ctx, 2026)
	statusByID := map[string]string{}
	for _, tr := range turns {
		statusByID[tr.ID] = tr.Status
	}
	if statusByID[turnTarget.ID] != "confirmed" {
		t.Fatalf("expected target turn confirmed, got %q", statusByID[turnTarget.ID])
	}
	if statusByID[turnClarify.ID] != "confirmed" {
		t.Fatalf("expected 0-op clarifying turn auto-confirmed, got %q", statusByID[turnClarify.ID])
	}
	if statusByID[turnWithOps.ID] != "pending" {
		t.Fatalf("expected earlier turn with actionable operations to stay pending, got %q", statusByID[turnWithOps.ID])
	}
}

func TestCopyPriorRecurringCashflows(t *testing.T) {
	dir := t.TempDir()
	st, err := Open(filepath.Join(dir, "copy-cf.db"))
	if err != nil {
		t.Fatalf("open store: %v", err)
	}
	defer st.Close()
	ctx := context.Background()

	_, _ = st.EnsureYearArchive(ctx, 2025, "CNY")
	_, _ = st.UpsertCashflowItem(ctx, 2025, CashflowUpsertInput{Direction: "income", Category: "salary", Name: "工资", AmountMinor: 300000 * 100, Currency: "CNY"})
	_, _ = st.UpsertCashflowItem(ctx, 2025, CashflowUpsertInput{Direction: "expense", Category: "living", Name: "生活费", AmountMinor: 120000 * 100, Currency: "CNY"})
	_, _ = st.UpsertCashflowItem(ctx, 2025, CashflowUpsertInput{Direction: "expense", Category: "travel", Name: "日本旅行", AmountMinor: 30000 * 100, Currency: "CNY"})
	_, _ = st.ArchiveYear(ctx, 2025)

	_, _ = st.EnsureYearArchive(ctx, 2026, "CNY")
	det, copied, err := st.CopyPriorRecurringCashflows(ctx, 2026)
	if err != nil {
		t.Fatalf("CopyPriorRecurringCashflows failed: %v", err)
	}
	if copied != 2 || len(det.Cashflows) != 2 {
		t.Fatalf("expected 2 recurring cashflows copied (excluding travel), got copied=%d len=%d", copied, len(det.Cashflows))
	}
	for _, cf := range det.Cashflows {
		if !cf.IsEstimated || cf.SourceType != review.SourceCarryOver {
			t.Fatalf("expected copied cashflow marked estimated+carry_over, got %+v", cf)
		}
		if cf.Category == "travel" {
			t.Fatalf("one-off travel expense must not be copied")
		}
	}
}

func TestBalanceNoteCRUDCarryOverForkAndAgentChildUpdate(t *testing.T) {
	dir := t.TempDir()
	st, err := Open(filepath.Join(dir, "balance-notes.db"))
	if err != nil {
		t.Fatalf("open store: %v", err)
	}
	defer st.Close()
	ctx := context.Background()

	_, _ = st.EnsureYearArchive(ctx, 2026, "CNY")
	d1, err := st.UpsertBalanceItem(ctx, 2026, BalanceUpsertInput{
		DisplayName: "房贷", Platform: "建行", ItemType: "liability", Category: "debt",
		AmountMinor: 800000 * 100, Currency: "CNY", ValuationDate: "2026-12-10",
		Note: "利率 3.45%，2038年到期", SourceQuote: "原话摘录", Confirmed: true,
	})
	if err != nil {
		t.Fatalf("upsert balance with note: %v", err)
	}
	if d1.Balances[0].Note != "利率 3.45%，2038年到期" {
		t.Fatalf("expected note saved, got %q", d1.Balances[0].Note)
	}

	// Archive v1, then UpdateBalanceNote -> must fork v2 while keeping v1 immutable & preserving source_quote
	arch1, err := st.ArchiveYear(ctx, 2026)
	if err != nil {
		t.Fatalf("archive 2026: %v", err)
	}
	v2, err := st.UpdateBalanceNote(ctx, 2026, arch1.Balances[0].ID, "LPR 调整后 3.30%")
	if err != nil {
		t.Fatalf("UpdateBalanceNote on archived: %v", err)
	}
	if v2.Version.VersionNo != 2 || v2.Version.Status != review.StatusDraft {
		t.Fatalf("expected forked draft v2, got %+v", v2.Version)
	}
	if v2.Balances[0].Note != "LPR 调整后 3.30%" || v2.Balances[0].SourceQuote != "原话摘录" {
		t.Fatalf("expected updated note with preserved source_quote, got note=%q quote=%q", v2.Balances[0].Note, v2.Balances[0].SourceQuote)
	}
	v1Reload, _ := st.GetYearDetail(ctx, 2026, arch1.Version.ID)
	if v1Reload.Balances[0].Note != "利率 3.45%，2038年到期" {
		t.Fatalf("v1 frozen note mutated: %q", v1Reload.Balances[0].Note)
	}

	// Archive v2, create 2027 -> note must carry over, and UpdateBalanceNote on carried-over item must NOT auto-confirm it
	_, _ = st.ArchiveYear(ctx, 2026)
	y27, err := st.EnsureYearArchive(ctx, 2027, "CNY")
	if err != nil {
		t.Fatalf("ensure 2027: %v", err)
	}
	if len(y27.Balances) != 1 || y27.Balances[0].Note != "LPR 调整后 3.30%" || y27.Balances[0].ConfirmedAt != nil {
		t.Fatalf("expected carried-over unconfirmed item with note, got %+v", y27.Balances)
	}
	y27Note, err := st.UpdateBalanceNote(ctx, 2027, y27.Balances[0].ID, "准备今年提前还 10 万")
	if err != nil {
		t.Fatalf("update carried-over note: %v", err)
	}
	if y27Note.Balances[0].Note != "准备今年提前还 10 万" || y27Note.Balances[0].ConfirmedAt != nil {
		t.Fatalf("UpdateBalanceNote must preserve unconfirmed carry-over status, got %+v", y27Note.Balances[0])
	}

	// Parent + child balance: Agent ConfirmProposal updating child note must preserve parent_item_id
	dParent, _ := st.UpsertBalanceItem(ctx, 2027, BalanceUpsertInput{
		DisplayName: "支付宝", Platform: "支付宝", ItemType: "asset", Category: "other_asset",
		AmountMinor: 100000 * 100, Currency: "CNY", Confirmed: true,
	})
	var pID string
	for _, b := range dParent.Balances {
		if b.DisplayName == "支付宝" {
			pID = b.ID
		}
	}
	dChild, _ := st.UpsertBalanceItem(ctx, 2027, BalanceUpsertInput{
		ParentItemID: &pID, DisplayName: "支付宝基金", Platform: "支付宝", ItemType: "asset", Category: "fund",
		AmountMinor: 60000 * 100, Currency: "CNY", Confirmed: true,
	})
	var child review.BalanceItem
	for _, b := range dChild.Balances {
		if b.DisplayName == "支付宝基金" {
			child = b
		}
	}
	conf, err := st.ConfirmProposal(ctx, 2027, ConfirmRequest{
		VersionID:        dChild.Version.ID,
		ExpectedRevision: dChild.Version.Revision,
		IdempotencyKey:   "child-note-update",
		Operations: []CandidateOperation{{
			OpID: "op-child-note", Kind: "upsert_balance", Selected: true,
			Balance: &CandidateBalanceOp{
				ItemID: child.ID, AccountID: child.AccountID, DisplayName: child.DisplayName,
				Platform: child.Platform, ItemType: child.ItemType, Category: child.Category,
				AmountMinor: child.AmountMinor, Currency: child.Currency, ValuationDate: child.ValuationDate,
				Note: "主要定投纳指 100",
			},
		}},
	})
	if err != nil {
		t.Fatalf("confirm child note update: %v", err)
	}
	var foundChild bool
	for _, b := range conf.Detail.Balances {
		if b.ID == child.ID {
			foundChild = true
			if b.ParentItemID == nil || *b.ParentItemID != pID {
				t.Fatalf("child detached from parent after AI note update: %+v", b)
			}
			if b.Note != "主要定投纳指 100" {
				t.Fatalf("expected child note updated, got %q", b.Note)
			}
		}
	}
	if !foundChild {
		t.Fatalf("child balance missing after confirm")
	}

	// Verify long_term_debt category is preserved and reflected in YearOverviewItem
	dMort, err := st.UpsertBalanceItem(ctx, 2027, BalanceUpsertInput{
		DisplayName: "30年按揭房贷", Platform: "工行", ItemType: "liability", Category: review.CatLongTermDebt,
		AmountMinor: 1800000 * 100, Currency: "CNY", Confirmed: true,
	})
	if err != nil {
		t.Fatalf("upsert long_term_debt: %v", err)
	}
	if dMort.Summary.LongTermLiabilitiesMinor != 1800000*100 {
		t.Fatalf("expected LongTermLiabilitiesMinor=180000000, got %d", dMort.Summary.LongTermLiabilitiesMinor)
	}
	ovs, err := st.ListYearOverviews(ctx)
	if err != nil {
		t.Fatalf("list overviews: %v", err)
	}
	var saw2027Overview bool
	for _, ov := range ovs {
		if ov.Year == 2027 {
			saw2027Overview = true
			if ov.LongTermLiabilitiesMinor != 1800000*100 || ov.LiquidNetWorthMinor == nil {
				t.Fatalf("expected overview to carry LongTermLiabilitiesMinor & LiquidNetWorthMinor, got %+v", ov)
			}
		}
	}
	if !saw2027Overview {
		t.Fatalf("expected 2027 overview")
	}
}
