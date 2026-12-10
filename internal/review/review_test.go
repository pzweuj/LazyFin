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
