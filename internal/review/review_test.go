package review

import (
	"bytes"
	"strings"
	"testing"
)

func TestMoneyFixedPointAndFX(t *testing.T) {
	cny, err := ParseDecimalToMinor("200000.50", "CNY")
	if err != nil || cny != 20000050 {
		t.Fatalf("unexpected CNY minor: %d, err=%v", cny, err)
	}
	jpy, err := ParseDecimalToMinor("15000", "JPY")
	if err != nil || jpy != 15000 {
		t.Fatalf("unexpected JPY minor: %d, err=%v", jpy, err)
	}

	rate, err := ParseRateToMicro("7.25")
	if err != nil || rate != 7250000 {
		t.Fatalf("unexpected rate micro: %d, err=%v", rate, err)
	}

	// 30,000 USD * 7.25 = 217,500 CNY
	usdMinor, _ := ParseDecimalToMinor("30000", "USD")
	conv, err := ConvertMinor(usdMinor, "USD", "CNY", rate)
	if err != nil || conv != 21750000 {
		t.Fatalf("expected 21750000, got %d (err=%v)", conv, err)
	}

	// JPY (0 digits) -> CNY (2 digits)
	jpyRate, _ := ParseRateToMicro("0.0485")
	jpyConv, err := ConvertMinor(10000, "JPY", "CNY", jpyRate)
	if err != nil || jpyConv != 48500 {
		t.Fatalf("expected 48500 (485.00 CNY), got %d (err=%v)", jpyConv, err)
	}

	if NormalizeCurrency("美元") != "USD" || NormalizeCurrency("人民币") != "CNY" {
		t.Fatalf("currency alias normalization failed")
	}
}

func TestParentChildAntiDoubleCountingAndMissingFX(t *testing.T) {
	ver := ArchiveVersion{
		ID:             "v1",
		Year:           2026,
		VersionNo:      1,
		Status:         StatusDraft,
		ReportCurrency: "CNY",
	}
	parentID := "p1"
	balances := []BalanceItem{
		{
			ID: "p1", AccountID: "acc-alipay", DisplayName: "支付宝", Platform: "支付宝",
			ItemType: ItemTypeAsset, Category: CatOtherAsset, AmountMinor: 10000000, Currency: "CNY",
			IncludeInTotal: true, ValuationDate: "2026-12-01",
		},
		{
			ID: "c1", AccountID: "acc-alipay", ParentItemID: &parentID, DisplayName: "支付宝基金", Platform: "支付宝",
			ItemType: ItemTypeAsset, Category: CatFund, AmountMinor: 7000000, Currency: "CNY",
			IncludeInTotal: true, ValuationDate: "2026-12-01",
		},
		{
			ID: "c2", AccountID: "acc-alipay", ParentItemID: &parentID, DisplayName: "支付宝余额", Platform: "支付宝",
			ItemType: ItemTypeAsset, Category: CatCash, AmountMinor: 3000000, Currency: "CNY",
			IncludeInTotal: true, ValuationDate: "2026-12-01",
		},
		{
			ID: "b-usd", AccountID: "acc-ibkr", DisplayName: "美股账户", Platform: "盈透",
			ItemType: ItemTypeAsset, Category: CatStock, Market: "美国", AmountMinor: 3000000, Currency: "USD",
			IncludeInTotal: true, IsEstimated: true, ValuationDate: "2026-12-01",
		},
	}

	// Without USD FX rate -> total CNY assets should be 100,000 (not 200,000!), IsPartial = true
	sum, _, _ := ComputeYearSummary(ver, balances, nil, nil, nil, nil, nil)
	if sum.TotalAssetsMinor != 10000000 {
		t.Fatalf("expected 10000000 (no double counting), got %d", sum.TotalAssetsMinor)
	}
	if !sum.IsPartial || len(sum.MissingFXCurrencies) != 1 || sum.MissingFXCurrencies[0] != "USD" {
		t.Fatalf("expected partial with missing USD FX, got isPartial=%v missing=%v", sum.IsPartial, sum.MissingFXCurrencies)
	}

	// With USD FX rate 7.25 -> 100,000 + 217,500 = 317,500 CNY
	fx := []FXRate{{FromCurrency: "USD", ToCurrency: "CNY", RateMicro: 7250000, RateDate: "2026-12-01", Source: "manual"}}
	sum2, _, _ := ComputeYearSummary(ver, balances, nil, fx, nil, nil, nil)
	if sum2.TotalAssetsMinor != 31750000 || sum2.IsPartial {
		t.Fatalf("expected 31750000 non-partial, got %d partial=%v", sum2.TotalAssetsMinor, sum2.IsPartial)
	}

	// Pivot Platform x Category must match summary total identically
	ds := []YearDataset{{Version: ver, Balances: balances, FXRates: fx}}
	piv := ComputePivot(PivotRequest{
		Metric: "asset", RowDim: "platform", ColDim: "category", ValueMode: "converted",
	}, ds)
	if piv.GrandTotal == nil || piv.GrandTotal.AmountMinor == nil || *piv.GrandTotal.AmountMinor != sum2.TotalAssetsMinor {
		t.Fatalf("pivot grand total mismatch with annual summary")
	}

	// Cross-year balance pivot disables horizontal row totals
	pivCross := ComputePivot(PivotRequest{
		Metric: "asset", RowDim: "category", ColDim: "year", ValueMode: "converted",
	}, ds)
	if pivCross.ShowRowTotals {
		t.Fatalf("expected ShowRowTotals=false for cross-year balance pivot")
	}

	// CSV exports include UTF-8 BOM
	ledgerCSV, err := ExportLedgerCSV(ds)
	if err != nil || !bytes.HasPrefix(ledgerCSV, utf8BOM) || !strings.Contains(string(ledgerCSV), "支付宝基金") {
		t.Fatalf("ledger CSV export invalid: err=%v", err)
	}
	pivotCSV, err := ExportPivotCSV(piv)
	if err != nil || !bytes.HasPrefix(pivotCSV, utf8BOM) || !strings.Contains(string(pivotCSV), "列小计") {
		t.Fatalf("pivot CSV export invalid: err=%v", err)
	}
}

func TestNextYearPlanFormulaSpecExample(t *testing.T) {
	// Spec Section 5 exact example (amounts in CNY minor units: 1万 = 1_000_000):
	// Opening cash 20万, income 30万, living+insurance 15万, regular debt 5万 -> pre-allocation 30万
	// Baseline: invest 6万, repay 0 -> ending cash 24万
	// More cash: invest 2万, repay 0 -> ending cash 28万
	// Early repay: invest 6万, repay 5万 -> ending cash 19万
	inc := int64(300000 * 100)
	liv := int64(150000 * 100)
	plan := NextYearPlan{
		ID:                      "p1",
		BaseYear:                2026,
		TargetYear:              2027,
		ReportCurrency:          "CNY",
		OpeningCashMinor:        200000 * 100,
		ExpectedIncomeMinor:     &inc,
		LivingAndInsuranceMinor: &liv,
		RegularDebtServiceMinor: 50000 * 100,
		OneOffExpenseMinor:      0,
		IncomeStressDropMinor:   0,
		Scenarios: []PlanScenario{
			{ID: "s1", PresetKey: PlanPresetBaseline, Name: "按现有计划", NewInvestmentMinor: 60000 * 100, ExtraDebtRepayMinor: 0},
			{ID: "s2", PresetKey: PlanPresetMoreCash, Name: "增加现金储备", NewInvestmentMinor: 20000 * 100, ExtraDebtRepayMinor: 0},
			{ID: "s3", PresetKey: PlanPresetEarlyRepay, Name: "提前还款", NewInvestmentMinor: 60000 * 100, ExtraDebtRepayMinor: 50000 * 100},
		},
	}

	calc := ComputePlan(plan, YearSummary{ConfirmedCashMinor: 200000 * 100})
	if !calc.Ready {
		t.Fatalf("expected plan ready")
	}
	if *calc.PreAllocationCashMinor != 300000*100 {
		t.Fatalf("expected pre-alloc 30000000, got %d", *calc.PreAllocationCashMinor)
	}
	want := []int64{240000 * 100, 280000 * 100, 190000 * 100}
	for i, w := range want {
		got := *calc.Scenarios[i].ProjectedEndingCashMinor
		if got != w {
			t.Fatalf("scenario %d (%s): want %d, got %d", i, calc.Scenarios[i].Scenario.Name, w, got)
		}
	}

	// Stress test: income drops by 50,000 -> every scenario drops by exactly 50,000
	plan.IncomeStressDropMinor = 50000 * 100
	calcStress := ComputePlan(plan, YearSummary{ConfirmedCashMinor: 200000 * 100})
	if *calcStress.Scenarios[0].ProjectedEndingCashMinor != 190000*100 {
		t.Fatalf("expected stress ending cash 19000000, got %d", *calcStress.Scenarios[0].ProjectedEndingCashMinor)
	}

	// Missing income -> Ready=false
	plan.ExpectedIncomeMinor = nil
	calcMissing := ComputePlan(plan, YearSummary{})
	if calcMissing.Ready || len(calcMissing.MissingFields) == 0 {
		t.Fatalf("expected Ready=false when income is missing")
	}
}

func TestPivotSafetyAndCashflowAllocationSeparation(t *testing.T) {
	v2025 := ArchiveVersion{ID: "v25", Year: 2025, VersionNo: 1, Status: StatusArchived, ReportCurrency: "CNY"}
	v2026 := ArchiveVersion{ID: "v26", Year: 2026, VersionNo: 1, Status: StatusDraft, ReportCurrency: "CNY"}
	p25 := "p25"
	frozen100k := int64(10000000)
	ds := []YearDataset{
		{
			Version: v2025,
			Balances: []BalanceItem{
				{ID: "p25", AccountID: "acc-alipay", DisplayName: "支付宝", Platform: "支付宝", ItemType: ItemTypeAsset, Category: CatOtherAsset, AmountMinor: 10000000, Currency: "CNY", IncludeInTotal: true, FrozenConvertedMinor: &frozen100k},
				{ID: "c25-1", AccountID: "acc-alipay", ParentItemID: &p25, DisplayName: "支付宝基金", Platform: "支付宝", ItemType: ItemTypeAsset, Category: CatFund, AmountMinor: 7000000, Currency: "CNY", IncludeInTotal: true, IsEstimated: true},
				{ID: "c25-2", AccountID: "acc-alipay", ParentItemID: &p25, DisplayName: "支付宝 · 未分类余项", Platform: "支付宝", ItemType: ItemTypeAsset, Category: CatUnclassified, AmountMinor: 3000000, Currency: "CNY", IncludeInTotal: true, IsUnclassified: true, SourceType: SourceDerivedRemainder},
			},
			Cashflows: []CashflowItem{
				{ID: "cf1", Direction: DirIncome, Category: "salary", Name: "工资", AmountMinor: 30000000, Currency: "CNY", IncludeInTotal: true},
				{ID: "cf2", Direction: DirExpense, Category: "living", Name: "生活费", AmountMinor: 15000000, Currency: "CNY", IncludeInTotal: true},
				{ID: "cf3", Direction: DirAllocation, Category: "investment_transfer", Name: "定投买入", AmountMinor: 6000000, Currency: "CNY", IncludeInTotal: true},
			},
		},
		{
			Version: v2026,
			Balances: []BalanceItem{
				{ID: "b26", AccountID: "acc-alipay", DisplayName: "支付宝", Platform: "支付宝", ItemType: ItemTypeAsset, Category: CatFund, AmountMinor: 12000000, Currency: "CNY", IncludeInTotal: true},
			},
		},
	}

	// 1. Multi-year balance pivot with ColDim=category MUST auto-split by year and NEVER sum 2025+2026 together
	pivMulti := ComputePivot(PivotRequest{Metric: "asset", RowDim: "account", ColDim: "category", ValueMode: "converted"}, ds)
	if !pivMulti.MultiYearSplitApplied || pivMulti.ShowRowTotals {
		t.Fatalf("expected multi-year balance split with ShowRowTotals=false, got split=%v totals=%v", pivMulti.MultiYearSplitApplied, pivMulti.ShowRowTotals)
	}
	if len(pivMulti.Rows) != 1 || pivMulti.Rows[0].Label != "支付宝" {
		t.Fatalf("expected parent account label '支付宝' (not unclassified remainder), got %+v", pivMulti.Rows)
	}

	// 2. Cashflow pivot must keep allocation visible in rows while excluding it from net cashflow totals (300k - 150k = 150k, NOT 210k)
	pivCF := ComputePivot(PivotRequest{Metric: "cashflow", RowDim: "platform", ColDim: "year", ValueMode: "converted", Years: []int{2025}}, ds)
	if pivCF.GrandTotal == nil || pivCF.GrandTotal.AmountMinor == nil || *pivCF.GrandTotal.AmountMinor != 15000000 {
		t.Fatalf("expected cashflow grand total 15000000 (excluding allocation), got %+v", pivCF.GrandTotal)
	}
	if pivCF.AllocationNote == "" {
		t.Fatalf("expected allocation note when allocation rows are present")
	}

	// 3. Archived cross-currency pivot must NOT treat USD frozen minor as CNY
	vUSD := ArchiveVersion{ID: "v-usd", Year: 2025, VersionNo: 1, Status: StatusArchived, ReportCurrency: "USD"}
	frozenUSD := int64(1000000) // $10,000 frozen in USD
	dsUSD := []YearDataset{{
		Version:  vUSD,
		Balances: []BalanceItem{{ID: "u1", AccountID: "a-u", DisplayName: "美股", Platform: "IBKR", ItemType: ItemTypeAsset, Category: CatStock, AmountMinor: 1000000, Currency: "USD", IncludeInTotal: true, FrozenConvertedMinor: &frozenUSD}},
	}}
	pivCrossCurr := ComputePivot(PivotRequest{Metric: "asset", RowDim: "platform", ColDim: "category", ValueMode: "converted", ReportCurrency: "CNY"}, dsUSD)
	if pivCrossCurr.GrandTotal == nil || !pivCrossCurr.GrandTotal.HasMissingFX || pivCrossCurr.GrandTotal.AmountMinor != nil {
		t.Fatalf("expected missing FX when pivoting USD archived snapshot into CNY without FX rate, got %+v", pivCrossCurr.GrandTotal)
	}

	// 4. Pivot CSV keeps numeric cells pure numeric (no inline "[估算]" corrupting Excel formulas)
	pivSingle := ComputePivot(PivotRequest{Metric: "asset", RowDim: "account", ColDim: "category", ValueMode: "converted", Years: []int{2025}}, ds)
	pivCSV, err := ExportPivotCSV(pivSingle)
	if err != nil {
		t.Fatalf("export pivot csv: %v", err)
	}
	if strings.Contains(string(pivCSV), "70000.00 [估算]") {
		t.Fatalf("pivot CSV must not append [估算] inside numeric cell: %s", string(pivCSV))
	}
	if !strings.Contains(string(pivCSV), "含估算") {
		t.Fatalf("pivot CSV should report estimated status in dedicated status column")
	}
}

func TestSavingsSingleSideGuardAndYoYDualScope(t *testing.T) {
	y25 := 2025
	v25 := ArchiveVersion{ID: "v25", Year: 2025, VersionNo: 1, Status: StatusArchived, ReportCurrency: "CNY"}
	v26 := ArchiveVersion{ID: "v26", Year: 2026, VersionNo: 1, Status: StatusDraft, ReportCurrency: "CNY"}

	priorBals := []BalanceItem{
		{ID: "b1", AccountID: "acc-cmb", DisplayName: "招行", ItemType: ItemTypeAsset, Category: CatCash, AmountMinor: 20000000, Currency: "CNY", IncludeInTotal: true, ValuationDate: "2025-12-31"},
	}
	currBals := []BalanceItem{
		// Unconfirmed carry-over cash + newly opened brokerage account
		{ID: "b2", AccountID: "acc-cmb", DisplayName: "招行", ItemType: ItemTypeAsset, Category: CatCash, AmountMinor: 20000000, Currency: "CNY", IncludeInTotal: true, ValuationDate: "2025-12-31", CarriedFromYear: &y25, ConfirmedAt: nil},
		{ID: "b3", AccountID: "acc-new", DisplayName: "新开证券", ItemType: ItemTypeAsset, Category: CatStock, AmountMinor: 5000000, Currency: "CNY", IncludeInTotal: true, ValuationDate: "2026-12-10"},
	}
	// Expense-only cashflow (no income)
	cfs := []CashflowItem{
		{ID: "c1", Direction: DirExpense, Category: "mortgage", Name: "房贷月供", AmountMinor: 9600000, Currency: "CNY", IncludeInTotal: true},
	}

	sum, _, _ := ComputeYearSummary(v26, currBals, cfs, nil, &v25, priorBals, nil)
	if sum.Savings.DerivedMinor != nil || sum.Savings.DerivedMissingSide != "income" || sum.Savings.Status != "unknown" {
		t.Fatalf("expense-only cashflow must not derive negative savings: %+v", sum.Savings)
	}
	if sum.ConfirmedCashMinor != 0 || sum.TotalCashMinor != 20000000 {
		t.Fatalf("unconfirmed carry-over cash must not pollute ConfirmedCashMinor: confirmed=%d total=%d", sum.ConfirmedCashMinor, sum.TotalCashMinor)
	}
	if !sum.YoY.ScopeChanged || sum.YoY.RawDeltaMinor == nil || *sum.YoY.RawDeltaMinor != 5000000 {
		t.Fatalf("expected ScopeChanged with RawDeltaMinor=+5000000, got %+v", sum.YoY)
	}
	if sum.YoY.SameScopeDeltaMinor == nil || *sum.YoY.SameScopeDeltaMinor != 0 || sum.YoY.SameScopeAccountCount != 1 {
		t.Fatalf("expected SameScopeDeltaMinor=0 across 1 shared account, got %+v", sum.YoY)
	}
}

func TestMoneyOverflowAndPlainDecimalValidation(t *testing.T) {
	invalidAmounts := []string{"1/3", "1e100", "1E5", strings.Repeat("9", 40), "9223372036854775807", "12.3.4", "abc"}
	for _, raw := range invalidAmounts {
		if _, err := ParseDecimalToMinor(raw, "CNY"); err == nil {
			t.Fatalf("expected ParseDecimalToMinor(%q) to fail", raw)
		}
	}
	for _, raw := range []string{"1/3", "1e20", "0", "-7.25", "9999999999999999"} {
		if _, err := ParseRateToMicro(raw); err == nil {
			t.Fatalf("expected ParseRateToMicro(%q) to fail", raw)
		}
	}
	if _, err := ConvertMinor(1<<62, "USD", "CNY", 7_250_000); err == nil {
		t.Fatalf("expected ConvertMinor to reject int64 overflow")
	}
	if v, err := ParseDecimalToMinor("-1,234.56", "CNY"); err != nil || v != -123456 {
		t.Fatalf("expected -123456, got %d err=%v", v, err)
	}
}

func TestCategorySeparationPartialFXIsolationAndYoYParentNames(t *testing.T) {
	vPrior := ArchiveVersion{ID: "vp", Year: 2025, VersionNo: 1, Status: StatusArchived, ReportCurrency: "USD"}
	vCurr := ArchiveVersion{ID: "vc", Year: 2026, VersionNo: 1, Status: StatusDraft, ReportCurrency: "CNY"}

	pAsset := "p-asset"
	pLiab := "p-liab"
	currBals := []BalanceItem{
		{ID: pAsset, AccountID: "acc-alipay", DisplayName: "支付宝", Platform: "支付宝", ItemType: ItemTypeAsset, Category: CatOtherAsset, AmountMinor: 100000 * 100, Currency: "CNY", IncludeInTotal: true},
		{ID: "c-a1", AccountID: "acc-alipay", ParentItemID: &pAsset, DisplayName: "支付宝基金", Platform: "支付宝", ItemType: ItemTypeAsset, Category: CatFund, AmountMinor: 60000 * 100, Currency: "CNY", IncludeInTotal: true},
		{ID: "c-a2", AccountID: "acc-alipay", ParentItemID: &pAsset, DisplayName: "支付宝 · 未分类余项", Platform: "支付宝", ItemType: ItemTypeAsset, Category: CatUnclassified, AmountMinor: 40000 * 100, Currency: "CNY", IncludeInTotal: true, IsUnclassified: true},
		{ID: pLiab, AccountID: "acc-debt", DisplayName: "综合贷款", Platform: "银行", ItemType: ItemTypeLiability, Category: CatDebt, AmountMinor: 50000 * 100, Currency: "CNY", IncludeInTotal: true},
		{ID: "c-l1", AccountID: "acc-debt", ParentItemID: &pLiab, DisplayName: "消费贷", Platform: "银行", ItemType: ItemTypeLiability, Category: CatDebt, AmountMinor: 20000 * 100, Currency: "CNY", IncludeInTotal: true},
		{ID: "c-l2", AccountID: "acc-debt", ParentItemID: &pLiab, DisplayName: "综合贷款 · 未分类余项", Platform: "银行", ItemType: ItemTypeLiability, Category: CatUnclassified, AmountMinor: 30000 * 100, Currency: "CNY", IncludeInTotal: true, IsUnclassified: true},
	}
	// Cashflow-only foreign currency missing FX must NOT make balance-sheet net worth partial
	cfs := []CashflowItem{
		{ID: "cf-eur", Direction: DirExpense, Category: "travel", Name: "欧洲旅行", AmountMinor: 2000 * 100, Currency: "EUR", IncludeInTotal: true},
	}
	priorBals := []BalanceItem{
		{ID: "pb1", AccountID: "acc-alipay", DisplayName: "支付宝", Platform: "支付宝", ItemType: ItemTypeAsset, Category: CatFund, AmountMinor: 10000 * 100, Currency: "USD", IncludeInTotal: true},
	}

	sum, _, _ := ComputeYearSummary(vCurr, currBals, cfs, nil, &vPrior, priorBals, nil)
	if len(sum.MissingFXCurrencies) != 1 || sum.MissingFXCurrencies[0] != "EUR" {
		t.Fatalf("expected EUR reported in MissingFXCurrencies, got %v", sum.MissingFXCurrencies)
	}
	var sawFXNoteWithoutNetWorthImpact bool
	for _, w := range sum.Warnings {
		if w.Code == "missing_fx" && strings.Contains(w.Message, "净资产汇总不受影响") {
			sawFXNoteWithoutNetWorthImpact = true
		}
	}
	if !sawFXNoteWithoutNetWorthImpact {
		t.Fatalf("expected missing_fx warning stating net worth is unaffected, got %+v", sum.Warnings)
	}
	// Verify cashflow-only missing FX on clean balances (no unclassified remainders) leaves IsPartial=false
	cleanBals := []BalanceItem{
		{ID: "clean-1", AccountID: "acc-clean", DisplayName: "招行", ItemType: ItemTypeAsset, Category: CatCash, AmountMinor: 100000 * 100, Currency: "CNY", IncludeInTotal: true},
	}
	cleanSum, _, _ := ComputeYearSummary(vCurr, cleanBals, cfs, nil, nil, nil, nil)
	if cleanSum.IsPartial {
		t.Fatalf("cashflow-only missing FX must not set balance IsPartial=true; warnings=%+v", cleanSum.Warnings)
	}
	var sawAssetUnclass, sawLiabUnclass bool
	for _, cat := range sum.Categories {
		if cat.Category == CatUnclassified && cat.ItemType == ItemTypeAsset && cat.TotalMinor == 40000*100 {
			sawAssetUnclass = true
		}
		if cat.Category == CatUnclassified && cat.ItemType == ItemTypeLiability && cat.TotalMinor == 30000*100 && cat.Label == "未分类负债" {
			sawLiabUnclass = true
		}
	}
	if !sawAssetUnclass || !sawLiabUnclass {
		t.Fatalf("expected separate asset and liability unclassified categories, got %+v", sum.Categories)
	}
	if sum.YoY.PriorReportCurrency != "USD" || sum.YoY.Comparable {
		t.Fatalf("expected cross-currency YoY with PriorReportCurrency=USD and Comparable=false, got %+v", sum.YoY)
	}
}

func TestMultiYearMixedCurrencyPivotAndCashflowDirectionSeparation(t *testing.T) {
	v25 := ArchiveVersion{ID: "v25", Year: 2025, VersionNo: 1, Status: StatusArchived, ReportCurrency: "USD"}
	v26 := ArchiveVersion{ID: "v26", Year: 2026, VersionNo: 1, Status: StatusDraft, ReportCurrency: "CNY"}
	frozenUSD := int64(10000 * 100)
	ds := []YearDataset{
		{
			Version: v25,
			Balances: []BalanceItem{
				{ID: "b25", AccountID: "a1", DisplayName: "IBKR", Platform: "IBKR", ItemType: ItemTypeAsset, Category: CatStock, AmountMinor: 10000 * 100, Currency: "USD", IncludeInTotal: true, FrozenConvertedMinor: &frozenUSD},
			},
		},
		{
			Version: v26,
			Balances: []BalanceItem{
				{ID: "b26", AccountID: "a2", DisplayName: "招行", Platform: "招行", ItemType: ItemTypeAsset, Category: CatCash, AmountMinor: 100000 * 100, Currency: "CNY", IncludeInTotal: true},
			},
			Cashflows: []CashflowItem{
				{ID: "cf-alloc", Direction: DirAllocation, Category: "other", Name: "其他配置", AmountMinor: 10000 * 100, Currency: "CNY", IncludeInTotal: true},
				{ID: "cf-exp", Direction: DirExpense, Category: "other", Name: "其他支出", AmountMinor: 20000 * 100, Currency: "CNY", IncludeInTotal: true},
				{ID: "cf-inc", Direction: DirIncome, Category: "other", Name: "其他收入", AmountMinor: 50000 * 100, Currency: "CNY", IncludeInTotal: true},
			},
		},
	}

	piv := ComputePivot(PivotRequest{Metric: "asset", RowDim: "platform", ColDim: "year", ValueMode: "converted"}, ds)
	if piv.ShowRowTotals || piv.MixedCurrencyNote == "" {
		t.Fatalf("expected mixed currency segregation with ShowRowTotals=false and note, got totals=%v note=%q", piv.ShowRowTotals, piv.MixedCurrencyNote)
	}
	if len(piv.Columns) != 2 || !strings.Contains(piv.Columns[0].Label, "USD") || !strings.Contains(piv.Columns[1].Label, "CNY") {
		t.Fatalf("expected columns labeled with their respective currencies, got %+v", piv.Columns)
	}

	pivCF := ComputePivot(PivotRequest{Metric: "cashflow", RowDim: "category", ColDim: "year", ValueMode: "converted", Years: []int{2026}}, ds)
	if len(pivCF.Rows) != 3 {
		t.Fatalf("expected 3 separate cashflow direction rows for category 'other', got %+v", pivCF.Rows)
	}
	if !strings.HasPrefix(pivCF.Rows[0].Key, DirIncome+":") || !strings.HasPrefix(pivCF.Rows[1].Key, DirExpense+":") || !strings.HasPrefix(pivCF.Rows[2].Key, DirAllocation+":") {
		t.Fatalf("expected semantic cashflow row ordering income -> expense -> allocation, got %+v", pivCF.Rows)
	}
}

func TestPlanRunwayMonthsAndWarnings(t *testing.T) {
	inc := int64(120000 * 100)
	liv := int64(120000 * 100) // 10,000/month
	plan := NextYearPlan{
		ID:                      "p-warn",
		BaseYear:                2026,
		TargetYear:              2027,
		ReportCurrency:          "CNY",
		OpeningCashMinor:        240000 * 100, // 240k + (120k - 150k) - 120k living - 80k extra repay = 10k -> 1.0 month runway
		ExpectedIncomeMinor:     &inc,
		LivingAndInsuranceMinor: &liv,
		IncomeStressDropMinor:   150000 * 100, // exceeds expected income (120k)
		Scenarios: []PlanScenario{
			{ID: "s1", PresetKey: PlanPresetEarlyRepay, Name: "提前还款", NewInvestmentMinor: 0, ExtraDebtRepayMinor: 80000 * 100},
		},
	}
	calc := ComputePlan(plan, YearSummary{
		ConfirmedCashMinor:    240000 * 100,
		TotalLiabilitiesMinor: 50000 * 100,
	})
	if len(calc.Warnings) == 0 {
		t.Fatalf("expected plan-level warning when stress drop exceeds expected income")
	}
	sc := calc.Scenarios[0]
	if sc.CashRunwayMonths == nil || *sc.CashRunwayMonths != 1.0 {
		var got float64
		if sc.CashRunwayMonths != nil {
			got = *sc.CashRunwayMonths
		}
		t.Fatalf("expected CashRunwayMonths=1.0, got %v (ptr=%v)", got, sc.CashRunwayMonths)
	}
	if sc.DebtPrincipalReduced != 50000*100 {
		t.Fatalf("expected DebtPrincipalReduced capped at base liabilities 5000000, got %d", sc.DebtPrincipalReduced)
	}
	if len(sc.Warnings) == 0 {
		t.Fatalf("expected scenario warning when extra debt repay exceeds base liabilities")
	}
}

func TestCSVFormulaInjectionSanitizationAndStatusColumn(t *testing.T) {
	v := ArchiveVersion{ID: "v1", Year: 2026, VersionNo: 1, Status: StatusDraft, ReportCurrency: "CNY"}
	ds := []YearDataset{{
		Version: v,
		Balances: []BalanceItem{
			{ID: "b1", AccountID: "a1", DisplayName: "=SUM(A1:A2)", Platform: "+招行", ItemType: ItemTypeAsset, Category: CatCash, AmountMinor: 1000 * 100, Currency: "USD", IncludeInTotal: true, SourceQuote: "@evil", Note: "=利率3.5%"},
		},
		Cashflows: []CashflowItem{
			{ID: "cf1", Direction: DirExpense, Category: "living", Name: "-房租", AmountMinor: 5000 * 100, Currency: "CNY", IncludeInTotal: true},
		},
	}}

	ledgerBytes, err := ExportLedgerCSV(ds)
	if err != nil {
		t.Fatalf("ExportLedgerCSV: %v", err)
	}
	ledgerStr := string(ledgerBytes)
	if !strings.Contains(ledgerStr, "'=SUM(A1:A2)") || !strings.Contains(ledgerStr, "'+招行") || !strings.Contains(ledgerStr, "'@evil") || !strings.Contains(ledgerStr, "'=利率3.5%") || !strings.Contains(ledgerStr, "'-房租") {
		t.Fatalf("expected formula-injection prefixes sanitized in ledger CSV:\n%s", ledgerStr)
	}
	if !strings.Contains(ledgerStr, ",备注,") || !strings.Contains(ledgerStr, "折算状态") || !strings.Contains(ledgerStr, "缺少汇率") {
		t.Fatalf("expected note column and conversion status column with 缺少汇率:\n%s", ledgerStr)
	}

	pivCF := ComputePivot(PivotRequest{Metric: "cashflow", RowDim: "category", ColDim: "year", ValueMode: "converted"}, ds)
	pivBytes, err := ExportPivotCSV(pivCF)
	if err != nil {
		t.Fatalf("ExportPivotCSV: %v", err)
	}
	pivStr := string(pivBytes)
	// Negative numeric net cashflow (-5000.00) must stay pure numeric (NOT prefixed with ')
	if !strings.Contains(pivStr, "-5000.00") || strings.Contains(pivStr, "'-5000.00") {
		t.Fatalf("expected negative numeric cell to remain pure numeric in pivot CSV:\n%s", pivStr)
	}
}

func TestLongTermDebtLiquidNetWorthAndMonthlyPlanMetrics(t *testing.T) {
	v := ArchiveVersion{ID: "v-lt", Year: 2026, VersionNo: 1, Status: StatusDraft, ReportCurrency: "CNY"}
	bals := []BalanceItem{
		{ID: "a1", AccountID: "acc-1", DisplayName: "现金与理财", ItemType: ItemTypeAsset, Category: CatCash, AmountMinor: 500000 * 100, Currency: "CNY", IncludeInTotal: true},
		{ID: "d1", AccountID: "acc-2", DisplayName: "信用卡账单", ItemType: ItemTypeLiability, Category: CatDebt, AmountMinor: 20000 * 100, Currency: "CNY", IncludeInTotal: true},
		{ID: "m1", AccountID: "acc-3", DisplayName: "30年房贷", ItemType: ItemTypeLiability, Category: CatLongTermDebt, AmountMinor: 2000000 * 100, Currency: "CNY", IncludeInTotal: true},
	}
	sum, _, _ := ComputeYearSummary(v, bals, nil, nil, nil, nil, nil)
	if sum.ShortTermLiabilitiesMinor != 20000*100 || sum.LongTermLiabilitiesMinor != 2000000*100 {
		t.Fatalf("expected short=20k long=2000k, got short=%d long=%d", sum.ShortTermLiabilitiesMinor, sum.LongTermLiabilitiesMinor)
	}
	if sum.LiquidNetWorthMinor != 480000*100 || sum.NetWorthMinor != -1520000*100 {
		t.Fatalf("expected liquid=+480k full=-1520k, got liquid=%d full=%d", sum.LiquidNetWorthMinor, sum.NetWorthMinor)
	}

	inc := int64(360000 * 100) // 30,000/mo
	liv := int64(120000 * 100) // 10,000/mo
	plan := NextYearPlan{
		ID:                      "p-mo",
		BaseYear:                2026,
		TargetYear:              2027,
		ReportCurrency:          "CNY",
		OpeningCashMinor:        220000 * 100, // 10 months of 22,000/mo core outflow
		ExpectedIncomeMinor:     &inc,
		LivingAndInsuranceMinor: &liv,
		RegularDebtServiceMinor: 144000 * 100, // 12,000/mo mortgage payment
		Scenarios:               []PlanScenario{{ID: "s1", Name: "基准", NewInvestmentMinor: 60000 * 100}},
	}
	calc := ComputePlan(plan, sum)
	if calc.MonthlyCoreOutflowMinor == nil || *calc.MonthlyCoreOutflowMinor != 22000*100 {
		t.Fatalf("expected MonthlyCoreOutflowMinor=2200000, got %v", calc.MonthlyCoreOutflowMinor)
	}
	if calc.MonthlySurplusMinor == nil || *calc.MonthlySurplusMinor != 8000*100 {
		t.Fatalf("expected MonthlySurplusMinor=800000, got %v", calc.MonthlySurplusMinor)
	}
	if calc.DebtServiceRatioPct == nil || *calc.DebtServiceRatioPct != 40.0 {
		t.Fatalf("expected DebtServiceRatioPct=40.0, got %v", calc.DebtServiceRatioPct)
	}
	if calc.OpeningCashRunwayMonths == nil || *calc.OpeningCashRunwayMonths != 10.0 {
		t.Fatalf("expected OpeningCashRunwayMonths=10.0, got %v", calc.OpeningCashRunwayMonths)
	}
}
