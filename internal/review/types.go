package review

import (
	"fmt"
	"strings"
)

// Domain constants
const (
	StatusDraft    = "draft"
	StatusArchived = "archived"

	ItemTypeAsset     = "asset"
	ItemTypeLiability = "liability"

	CatCash         = "cash"
	CatStock        = "stock"
	CatFund         = "fund"
	CatOtherAsset   = "other_asset"
	CatDebt         = "debt"
	CatLongTermDebt = "long_term_debt"
	CatUnclassified = "unclassified"

	DirIncome     = "income"
	DirExpense    = "expense"
	DirAllocation = "allocation"

	SourceManual           = "manual"
	SourceAgent            = "agent"
	SourceCarryOver        = "carry_over"
	SourceDerivedRemainder = "derived_remainder"

	PlanPresetBaseline   = "baseline"
	PlanPresetMoreCash   = "more_cash"
	PlanPresetMoreInvest = "more_invest"
	PlanPresetEarlyRepay = "early_repay"
	PlanPresetCustom     = "custom"
)

// IsLiabilityCategory reports whether a balance category belongs to liabilities.
func IsLiabilityCategory(cat string) bool {
	return cat == CatDebt || cat == CatLongTermDebt
}

// CategoryLabel returns the Chinese display label for an asset/liability/cashflow category.
func CategoryLabel(cat string) string {
	switch cat {
	case CatCash:
		return "现金"
	case CatStock:
		return "股票"
	case CatFund:
		return "基金"
	case CatOtherAsset:
		return "其他资产"
	case CatDebt:
		return "短期/其他负债"
	case CatLongTermDebt:
		return "长期房贷/按揭"
	case CatUnclassified:
		return "未分类"
	case "salary":
		return "工资薪金"
	case "bonus":
		return "奖金分红"
	case "other_income":
		return "其他收入"
	case "living":
		return "生活开支"
	case "insurance":
		return "保费"
	case "mortgage":
		return "房贷/月供"
	case "travel":
		return "旅行/大额消费"
	case "other_expense":
		return "其他支出"
	case "investment_transfer":
		return "投资调配"
	case "debt_repayment":
		return "提前还本"
	default:
		if cat == "" {
			return "未分类"
		}
		return cat
	}
}

// Account represents a stable cross-year financial account whose display name may change over time.
type Account struct {
	ID              string `json:"id"`
	DisplayName     string `json:"display_name"`
	Platform        string `json:"platform"`
	Category        string `json:"category"`
	Market          string `json:"market"`
	DefaultCurrency string `json:"default_currency"`
	Archived        bool   `json:"archived"`
	CreatedAt       string `json:"created_at"`
	UpdatedAt       string `json:"updated_at"`
}

// AnnualArchive represents a single year's financial review archive.
type AnnualArchive struct {
	Year                    int     `json:"year"`
	ReportCurrency          string  `json:"report_currency"`
	Status                  string  `json:"status"`
	CurrentVersionID        string  `json:"current_version_id"`
	LatestArchivedVersionID *string `json:"latest_archived_version_id,omitempty"`
	CreatedAt               string  `json:"created_at"`
	UpdatedAt               string  `json:"updated_at"`
}

// ArchiveVersion represents a versioned snapshot (mutable draft or immutable archived version).
type ArchiveVersion struct {
	ID                           string  `json:"id"`
	Year                         int     `json:"year"`
	VersionNo                    int     `json:"version_no"`
	ArchiveDate                  string  `json:"archive_date,omitempty"`
	DailySeq                     int     `json:"daily_seq,omitempty"`
	VersionLabel                 string  `json:"version_label"`
	Status                       string  `json:"status"`
	Revision                     int     `json:"revision"`
	ReportCurrency               string  `json:"report_currency"`
	SelfReportedSavingsMinor     *int64  `json:"self_reported_savings_minor,omitempty"`
	SelfReportedSavingsCurrency  string  `json:"self_reported_savings_currency,omitempty"`
	SelfReportedSavingsEstimated bool    `json:"self_reported_savings_estimated"`
	SelfReportedSavingsSource    string  `json:"self_reported_savings_source,omitempty"`
	Notes                        string  `json:"notes,omitempty"`
	ArchivedAt                   *string `json:"archived_at,omitempty"`
	CreatedAt                    string  `json:"created_at"`
	UpdatedAt                    string  `json:"updated_at"`
}

// FormatVersionLabel builds the canonical human-readable version identifier.
// Archived versions use "YYYY-MM-DD 第N版"; drafts use "草稿" (initial) or "修订草稿" (post-archive).
func FormatVersionLabel(status, archiveDate string, dailySeq, versionNo int, archivedAt *string) string {
	if status == StatusArchived {
		dateStr := strings.TrimSpace(archiveDate)
		if dateStr == "" && archivedAt != nil && len(strings.TrimSpace(*archivedAt)) >= 10 {
			dateStr = strings.TrimSpace(*archivedAt)[:10]
		}
		if dateStr != "" {
			seq := dailySeq
			if seq <= 0 {
				seq = 1
			}
			return fmt.Sprintf("%s 第%d版", dateStr, seq)
		}
		if versionNo > 0 {
			return fmt.Sprintf("v%d", versionNo)
		}
		return "已归档"
	}
	if versionNo > 1 {
		return "修订草稿"
	}
	return "草稿"
}

// DisplayLabel returns VersionLabel if already set, otherwise computes it from version fields.
func (v ArchiveVersion) DisplayLabel() string {
	if strings.TrimSpace(v.VersionLabel) != "" {
		return v.VersionLabel
	}
	return FormatVersionLabel(v.Status, v.ArchiveDate, v.DailySeq, v.VersionNo, v.ArchivedAt)
}

// BalanceItem represents a point-in-time asset or liability balance entry.
type BalanceItem struct {
	ID                   string  `json:"id"`
	VersionID            string  `json:"version_id"`
	AccountID            string  `json:"account_id"`
	ParentItemID         *string `json:"parent_item_id,omitempty"`
	DisplayName          string  `json:"display_name"`
	Platform             string  `json:"platform"`
	ItemType             string  `json:"item_type"` // asset | liability
	Category             string  `json:"category"`  // cash | stock | fund | other_asset | debt | unclassified
	Market               string  `json:"market"`
	AmountMinor          int64   `json:"amount_minor"`
	Currency             string  `json:"currency"`
	ValuationDate        string  `json:"valuation_date"`
	ConfirmedAt          *string `json:"confirmed_at,omitempty"`
	CarriedFromYear      *int    `json:"carried_from_year,omitempty"`
	IsEstimated          bool    `json:"is_estimated"`
	IncludeInTotal       bool    `json:"include_in_total"`
	IsUnclassified       bool    `json:"is_unclassified"`
	SourceType           string  `json:"source_type"`
	SourceQuote          string  `json:"source_quote"`
	Note                 string  `json:"note"`
	FrozenFXRateMicro    *int64  `json:"frozen_fx_rate_micro,omitempty"`
	FrozenConvertedMinor *int64  `json:"frozen_converted_minor,omitempty"`
	SortOrder            int     `json:"sort_order"`
	CreatedAt            string  `json:"created_at"`
	UpdatedAt            string  `json:"updated_at"`

	// Computed presentation fields (not persisted directly as truth except frozen fields)
	ConvertedMinor *int64 `json:"converted_minor,omitempty"`
	FXRateMicro    *int64 `json:"fx_rate_micro,omitempty"`
	FXRateDate     string `json:"fx_rate_date,omitempty"`
	FXRateSource   string `json:"fx_rate_source,omitempty"`
	MissingFX      bool   `json:"missing_fx"`
}

// CashflowItem represents an annual period income, expense, or capital allocation item.
type CashflowItem struct {
	ID                   string  `json:"id"`
	VersionID            string  `json:"version_id"`
	Direction            string  `json:"direction"` // income | expense | allocation
	Category             string  `json:"category"`
	Name                 string  `json:"name"`
	ParentItemID         *string `json:"parent_item_id,omitempty"`
	MonthlyAmountMinor   *int64  `json:"monthly_amount_minor,omitempty"`
	MonthsCovered        *int    `json:"months_covered,omitempty"`
	AmountMinor          int64   `json:"amount_minor"`
	Currency             string  `json:"currency"`
	IsEstimated          bool    `json:"is_estimated"`
	IncludeInTotal       bool    `json:"include_in_total"`
	SourceType           string  `json:"source_type"`
	SourceQuote          string  `json:"source_quote"`
	FrozenFXRateMicro    *int64  `json:"frozen_fx_rate_micro,omitempty"`
	FrozenConvertedMinor *int64  `json:"frozen_converted_minor,omitempty"`
	CreatedAt            string  `json:"created_at"`
	UpdatedAt            string  `json:"updated_at"`

	// Computed presentation fields
	ConvertedMinor *int64 `json:"converted_minor,omitempty"`
	FXRateMicro    *int64 `json:"fx_rate_micro,omitempty"`
	FXRateDate     string `json:"fx_rate_date,omitempty"`
	FXRateSource   string `json:"fx_rate_source,omitempty"`
	MissingFX      bool   `json:"missing_fx"`
}

// FXRate stores an exchange rate for converting FromCurrency -> ToCurrency within a snapshot version.
type FXRate struct {
	ID           string `json:"id"`
	VersionID    string `json:"version_id"`
	FromCurrency string `json:"from_currency"`
	ToCurrency   string `json:"to_currency"`
	RateMicro    int64  `json:"rate_micro"`
	RateDate     string `json:"rate_date"`
	Source       string `json:"source"`
}

// DataWarning describes a missing FX rate, unclassified remainder, or scope discrepancy affecting totals.
type DataWarning struct {
	Code     string   `json:"code"`
	Severity string   `json:"severity"` // info | warning
	Message  string   `json:"message"`
	Details  []string `json:"details,omitempty"`
}

// SavingsSummary encapsulates both self-reported savings and cashflow-derived savings.
type SavingsSummary struct {
	Status                string   `json:"status"` // unknown | self_reported | derived | both
	SelfReportedMinor     *int64   `json:"self_reported_minor,omitempty"`
	SelfReportedCurrency  string   `json:"self_reported_currency,omitempty"`
	SelfReportedRawMinor  *int64   `json:"self_reported_raw_minor,omitempty"`
	SelfReportedEstimated bool     `json:"self_reported_estimated"`
	SelfReportedSource    string   `json:"self_reported_source,omitempty"`
	SelfReportedMissingFX bool     `json:"self_reported_missing_fx"`
	DerivedMinor          *int64   `json:"derived_minor,omitempty"`
	HasIncome             bool     `json:"has_income"`
	HasExpense            bool     `json:"has_expense"`
	DerivedMissingSide    string   `json:"derived_missing_side,omitempty"` // income | expense
	TotalIncomeMinor      int64    `json:"total_income_minor"`
	TotalExpenseMinor     int64    `json:"total_expense_minor"`
	TotalAllocationMinor  int64    `json:"total_allocation_minor"`
	IncludedExpenseNames  []string `json:"included_expense_names,omitempty"`
	DerivedPartial        bool     `json:"derived_partial"`
}

// YoYComparison captures comparable net worth change between current and nearest prior archive.
type YoYComparison struct {
	HasPrior               bool     `json:"has_prior"`
	PriorYear             int      `json:"prior_year,omitempty"`
	PriorReportCurrency   string   `json:"prior_report_currency,omitempty"`
	PriorVersionNo        int      `json:"prior_version_no,omitempty"`
	PriorVersionLabel      string   `json:"prior_version_label,omitempty"`
	PriorDateRange         string   `json:"prior_date_range,omitempty"`
	CurrentDateRange       string   `json:"current_date_range,omitempty"`
	PriorNetWorthMinor     *int64   `json:"prior_net_worth_minor,omitempty"`
	Comparable            bool     `json:"comparable"`
	ScopeChanged          bool     `json:"scope_changed"`
	DeltaMinor            *int64   `json:"delta_minor,omitempty"`
	DeltaPercent          *float64 `json:"delta_percent,omitempty"`
	RawDeltaMinor         *int64   `json:"raw_delta_minor,omitempty"`
	RawDeltaPercent       *float64 `json:"raw_delta_percent,omitempty"`
	IncomparableReason    string   `json:"incomparable_reason,omitempty"`
	MissingPriorAccounts  []string `json:"missing_prior_accounts,omitempty"`
	AddedCurrentAccounts  []string `json:"added_current_accounts,omitempty"`
	SameScopeDeltaMinor   *int64   `json:"same_scope_delta_minor,omitempty"`
	SameScopeDeltaPercent *float64 `json:"same_scope_delta_percent,omitempty"`
	SameScopeAccountCount int      `json:"same_scope_account_count,omitempty"`
}

// CategorySubtotal summarizes balances by category.
type CategorySubtotal struct {
	Category      string `json:"category"`
	Label         string `json:"label"`
	ItemType      string `json:"item_type"`
	TotalMinor    int64  `json:"total_minor"`
	ItemCount     int    `json:"item_count"`
	HasEstimated  bool   `json:"has_estimated"`
	HasMissingFX  bool   `json:"has_missing_fx"`
}

// YearSummary is the aggregated view shown on the Annual Review page.
type YearSummary struct {
	Year                      int                `json:"year"`
	VersionID                 string             `json:"version_id"`
	VersionNo                 int                `json:"version_no"`
	ArchiveDate               string             `json:"archive_date,omitempty"`
	DailySeq                  int                `json:"daily_seq,omitempty"`
	VersionLabel              string             `json:"version_label"`
	Status                    string             `json:"status"`
	ReportCurrency            string             `json:"report_currency"`
	TotalAssetsMinor          int64              `json:"total_assets_minor"`
	TotalLiabilitiesMinor     int64              `json:"total_liabilities_minor"`
	ShortTermLiabilitiesMinor int64              `json:"short_term_liabilities_minor"`
	LongTermLiabilitiesMinor  int64              `json:"long_term_liabilities_minor"`
	NetWorthMinor             int64              `json:"net_worth_minor"`
	LiquidNetWorthMinor       int64              `json:"liquid_net_worth_minor"`
	ConfirmedCashMinor        int64              `json:"confirmed_cash_minor"`
	TotalCashMinor            int64              `json:"total_cash_minor"`
	HasBalances               bool               `json:"has_balances"`
	IsPartial                 bool               `json:"is_partial"`
	MissingFXCurrencies       []string           `json:"missing_fx_currencies,omitempty"`
	EstimatedCount            int                `json:"estimated_count"`
	UnclassifiedCount         int                `json:"unclassified_count"`
	UnconfirmedCarryOverCount int                `json:"unconfirmed_carry_over_count"`
	Categories                []CategorySubtotal `json:"categories"`
	Savings                   SavingsSummary     `json:"savings"`
	YoY                       YoYComparison      `json:"yoy"`
	Warnings                  []DataWarning      `json:"warnings,omitempty"`
}

// YearDataset bundles all persisted data of a single year's snapshot for summary, pivot, and export.
type YearDataset struct {
	Archive   AnnualArchive  `json:"archive"`
	Version   ArchiveVersion `json:"version"`
	Balances  []BalanceItem  `json:"balances"`
	Cashflows []CashflowItem `json:"cashflows"`
	FXRates   []FXRate       `json:"fx_rates"`
}

// YearOverviewItem is a compact item for the sidebar and welcome screen.
type YearOverviewItem struct {
	Year            int    `json:"year"`
	Status          string `json:"status"`
	ReportCurrency  string `json:"report_currency"`
	VersionNo       int    `json:"version_no"`
	ArchiveDate     string `json:"archive_date,omitempty"`
	DailySeq        int    `json:"daily_seq,omitempty"`
	VersionLabel             string `json:"version_label"`
	NetWorthMinor            *int64 `json:"net_worth_minor,omitempty"`
	LiquidNetWorthMinor      *int64 `json:"liquid_net_worth_minor,omitempty"`
	LongTermLiabilitiesMinor int64  `json:"long_term_liabilities_minor,omitempty"`
	IsPartial                bool   `json:"is_partial"`
	HasBalances     bool   `json:"has_balances"`
	UpdatedAt       string `json:"updated_at"`
	ArchivedAt      string `json:"archived_at,omitempty"`
}

// NextYearPlan stores budget assumptions and the user's chosen next-year strategy.
type NextYearPlan struct {
	ID                      string         `json:"id"`
	BaseYear                int            `json:"base_year"`
	TargetYear              int            `json:"target_year"`
	BaseVersionID           string         `json:"base_version_id"`
	ReportCurrency          string         `json:"report_currency"`
	OpeningCashMinor        int64          `json:"opening_cash_minor"`
	OpeningCashOverridden   bool           `json:"opening_cash_overridden"`
	ExpectedIncomeMinor     *int64         `json:"expected_income_minor,omitempty"`
	LivingAndInsuranceMinor *int64         `json:"living_and_insurance_minor,omitempty"`
	RegularDebtServiceMinor int64          `json:"regular_debt_service_minor"`
	OneOffExpenseMinor      int64          `json:"one_off_expense_minor"`
	IncomeStressDropMinor   int64          `json:"income_stress_drop_minor"`
	SelectedScenarioID      *string        `json:"selected_scenario_id,omitempty"`
	DecisionReason          string         `json:"decision_reason"`
	AgentPreferenceNote     string         `json:"agent_preference_note"`
	SavedAt                 *string        `json:"saved_at,omitempty"`
	CreatedAt               string         `json:"created_at"`
	UpdatedAt               string         `json:"updated_at"`
	Scenarios               []PlanScenario `json:"scenarios"`
}

// PlanScenario represents one candidate capital-allocation strategy row.
type PlanScenario struct {
	ID                  string `json:"id"`
	PlanID              string `json:"plan_id"`
	PresetKey           string `json:"preset_key"`
	Name                string `json:"name"`
	NewInvestmentMinor  int64  `json:"new_investment_minor"`
	ExtraDebtRepayMinor int64  `json:"extra_debt_repay_minor"`
	OneOffOverrideMinor *int64 `json:"one_off_override_minor,omitempty"`
	Notes               string `json:"notes"`
	SortOrder           int    `json:"sort_order"`
}

// ScenarioCalculation holds computed cash outcomes for one scenario.
type ScenarioCalculation struct {
	Scenario                 PlanScenario `json:"scenario"`
	EffectiveOneOffMinor     int64        `json:"effective_one_off_minor"`
	PreAllocationCashMinor   *int64       `json:"pre_allocation_cash_minor,omitempty"`
	ProjectedEndingCashMinor *int64       `json:"projected_ending_cash_minor,omitempty"`
	BaselineEndingCashMinor  *int64       `json:"baseline_ending_cash_minor,omitempty"`
	StressImpactMinor        int64    `json:"stress_impact_minor"`
	DebtPrincipalReduced     int64    `json:"debt_principal_reduced"`
	DebtNote                 string   `json:"debt_note,omitempty"`
	CashRunwayMonths         *float64 `json:"cash_runway_months,omitempty"`
	Warnings                 []string `json:"warnings,omitempty"`
}

// PlanCalculation is the full computed output for the Next-Year Plan page.
type PlanCalculation struct {
	Plan                   NextYearPlan          `json:"plan"`
	BaseYearStatus         string                `json:"base_year_status"`
	BaseVersionNo          int                   `json:"base_version_no"`
	BaseVersionLabel       string                `json:"base_version_label,omitempty"`
	BaseConfirmedCashMinor int64                 `json:"base_confirmed_cash_minor"`
	HasLiabilities         bool                  `json:"has_liabilities"`
	TotalLiabilitiesMinor  int64                 `json:"total_liabilities_minor"`
	Ready                  bool                  `json:"ready"`
	MissingFields          []string              `json:"missing_fields,omitempty"`
	Warnings                    []string              `json:"warnings,omitempty"`
	EffectiveIncomeMinor        *int64                `json:"effective_income_minor,omitempty"`
	PreAllocationCashMinor      *int64                `json:"pre_allocation_cash_minor,omitempty"`
	MonthlyEffectiveIncomeMinor *int64                `json:"monthly_effective_income_minor,omitempty"`
	MonthlyLivingMinor          *int64                `json:"monthly_living_minor,omitempty"`
	MonthlyRegularDebtMinor     int64                 `json:"monthly_regular_debt_minor"`
	MonthlyCoreOutflowMinor     *int64                `json:"monthly_core_outflow_minor,omitempty"`
	MonthlySurplusMinor         *int64                `json:"monthly_surplus_minor,omitempty"`
	DebtServiceRatioPct         *float64              `json:"debt_service_ratio_pct,omitempty"`
	OpeningCashRunwayMonths     *float64              `json:"opening_cash_runway_months,omitempty"`
	Scenarios                   []ScenarioCalculation `json:"scenarios"`
}

// PriorPlanComparison compares a plan made in a previous year for the current year against current actuals.
type PriorPlanComparison struct {
	PlanYear                  int    `json:"plan_year"`
	TargetYear                int    `json:"target_year"`
	SelectedScenarioName      string `json:"selected_scenario_name"`
	DecisionReason            string `json:"decision_reason"`
	SavedAt                   string `json:"saved_at,omitempty"`
	PlannedIncomeMinor             *int64 `json:"planned_income_minor,omitempty"`
	PlannedLivingExpenseMinor      *int64 `json:"planned_living_expense_minor,omitempty"`
	PlannedRegularDebtMinor        int64  `json:"planned_regular_debt_minor"`
	PlannedOneOffMinor             int64  `json:"planned_one_off_minor"`
	PlannedTotalExpenseMinor       *int64 `json:"planned_total_expense_minor,omitempty"`
	PlannedStressDropMinor         int64  `json:"planned_stress_drop_minor"`
	PlannedNewInvestmentMinor      int64  `json:"planned_new_investment_minor"`
	PlannedExtraDebtMinor          int64  `json:"planned_extra_debt_minor"`
	PlannedEndingCashMinor         *int64 `json:"planned_ending_cash_minor,omitempty"`
	PlannedStressedEndingCashMinor *int64 `json:"planned_stressed_ending_cash_minor,omitempty"`
	ActualEndingCashMinor          int64  `json:"actual_ending_cash_minor"`
	ActualIncomeMinor              int64  `json:"actual_income_minor"`
	ActualExpenseMinor             int64  `json:"actual_expense_minor"`
	ActualAllocationMinor          int64  `json:"actual_allocation_minor"`
	PlanCurrency                   string `json:"plan_currency"`
	ReportCurrency                 string `json:"report_currency"`
	CurrencyMismatch               bool   `json:"currency_mismatch"`
}

// PivotRequest configures how the pivot table aggregates data.
type PivotRequest struct {
	Metric         string   `json:"metric"`          // asset | liability | net_worth | cashflow
	RowDim         string   `json:"row_dim"`         // platform | account | category | market
	ColDim         string   `json:"col_dim"`         // year | category | currency
	ValueMode      string   `json:"value_mode"`      // converted | original
	Years          []int    `json:"years,omitempty"`
	Currencies     []string `json:"currencies,omitempty"`
	ReportCurrency string   `json:"report_currency,omitempty"`
}

// PivotDrillItem is a concise reference to an underlying item inside a pivot cell.
type PivotDrillItem struct {
	ID             string `json:"id"`
	Year           int    `json:"year"`
	Kind           string `json:"kind"` // balance | cashflow
	DisplayName    string `json:"display_name"`
	Platform       string `json:"platform"`
	Category       string `json:"category"`
	Market         string `json:"market"`
	AmountMinor    int64  `json:"amount_minor"`
	Currency       string `json:"currency"`
	ConvertedMinor *int64 `json:"converted_minor,omitempty"`
	FXRateMicro    *int64 `json:"fx_rate_micro,omitempty"`
	MissingFX      bool   `json:"missing_fx"`
	IsEstimated    bool   `json:"is_estimated"`
	ValuationDate  string `json:"valuation_date,omitempty"`
	CarriedFrom    *int   `json:"carried_from,omitempty"`
	SourceQuote    string `json:"source_quote,omitempty"`
}

// PivotCell holds the aggregated value and drilldown items for a row×column intersection.
type PivotCell struct {
	ColKey       string           `json:"col_key"`
	AmountMinor  *int64           `json:"amount_minor,omitempty"`
	Currency     string           `json:"currency"`
	ItemCount    int              `json:"item_count"`
	HasEstimated bool             `json:"has_estimated"`
	HasMissingFX bool             `json:"has_missing_fx"`
	Unconverted  map[string]int64 `json:"unconverted,omitempty"` // currency -> minor units when missing FX
	Items        []PivotDrillItem `json:"items,omitempty"`
}

// PivotColumn describes a column header in the pivot table.
type PivotColumn struct {
	Key   string `json:"key"`
	Label string `json:"label"`
}

// PivotRow describes one row in the pivot table.
type PivotRow struct {
	Key         string               `json:"key"`
	Label       string               `json:"label"`
	Cells       map[string]PivotCell `json:"cells"`
	RowTotal    *PivotCell           `json:"row_total,omitempty"` // nil when cross-year balance sum is disabled
}

// PivotResult is the complete pivot table response.
type PivotResult struct {
	Request         PivotRequest         `json:"request"`
	ReportCurrency  string               `json:"report_currency"`
	ShowRowTotals         bool                 `json:"show_row_totals"`
	MultiYearSplitApplied bool                 `json:"multi_year_split_applied,omitempty"`
	NoCrossYearNote       string               `json:"no_cross_year_note,omitempty"`
	MixedCurrencyNote     string               `json:"mixed_currency_note,omitempty"`
	AllocationNote        string               `json:"allocation_note,omitempty"`
	Columns         []PivotColumn        `json:"columns"`
	Rows            []PivotRow           `json:"rows"`
	ColTotals       map[string]PivotCell `json:"col_totals"`
	GrandTotal      *PivotCell           `json:"grand_total,omitempty"`
	Warnings        []DataWarning        `json:"warnings,omitempty"`
}
