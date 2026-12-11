export type ViewTab = 'review' | 'pivot' | 'plan';

export interface AuthState {
  authenticated: boolean;
  needs_setup: boolean;
  username?: string;
}

export type AgentRole = 'pro' | 'con' | 'decision';
export type AgentAPIType = 'chat' | 'responses';
export type ChatMode = 'team' | 'fast';

export interface RoleLLMStatus {
  role: AgentRole;
  name: string;
  stance: string;
  description: string;
  api_type: AgentAPIType;
  endpoint?: string;
  effective_endpoint?: string;
  endpoint_host?: string;
  model?: string;
  effective_model?: string;
  configured: boolean;
  inherited: boolean;
  is_cloud: boolean;
  has_api_key: boolean;
  api_key_masked?: string;
  system_prompt?: string;
  default_prompt: string;
}

export interface LLMStatus {
  configured: boolean;
  is_cloud: boolean;
  endpoint_host?: string;
  model?: string;
  timeout_seconds: number;
  agents: RoleLLMStatus[];
  data_scope_summary: string[];
}

export interface LLMTestResult {
  ok: boolean;
  role: AgentRole;
  api_type: AgentAPIType;
  latency_ms: number;
  message: string;
  model?: string;
}

export interface FetchedFXRate {
  from_currency: string;
  to_currency: string;
  rate_micro: number;
  rate_date: string;
  source: string;
}

export interface Account {
  id: string;
  display_name: string;
  platform: string;
  category: string;
  market: string;
  default_currency: string;
  archived: boolean;
}

export interface YearOverviewItem {
  year: number;
  status: 'draft' | 'archived';
  report_currency: string;
  version_no: number;
  archive_date?: string;
  daily_seq?: number;
  version_label: string;
  net_worth_minor?: number;
  liquid_net_worth_minor?: number;
  long_term_liabilities_minor?: number;
  is_partial: boolean;
  has_balances: boolean;
  updated_at: string;
  archived_at?: string;
}

export interface OverviewResponse {
  years: YearOverviewItem[];
  accounts: Account[];
  llm: LLMStatus;
  cloud_llm_consent_ack: boolean;
  current_year: number;
}

export interface AnnualArchive {
  year: number;
  report_currency: string;
  status: 'draft' | 'archived';
  current_version_id: string;
  latest_archived_version_id?: string;
  created_at: string;
  updated_at: string;
}

export interface ArchiveVersion {
  id: string;
  year: number;
  version_no: number;
  archive_date?: string;
  daily_seq?: number;
  version_label: string;
  status: 'draft' | 'archived';
  revision: number;
  report_currency: string;
  self_reported_savings_minor?: number;
  self_reported_savings_currency?: string;
  self_reported_savings_estimated: boolean;
  self_reported_savings_source?: string;
  notes?: string;
  archived_at?: string;
  created_at: string;
  updated_at: string;
}

export interface BalanceItem {
  id: string;
  version_id: string;
  account_id: string;
  parent_item_id?: string;
  display_name: string;
  platform: string;
  item_type: 'asset' | 'liability';
  category: string;
  market: string;
  amount_minor: number;
  currency: string;
  valuation_date: string;
  confirmed_at?: string;
  carried_from_year?: number;
  is_estimated: boolean;
  include_in_total: boolean;
  is_unclassified: boolean;
  source_type: string;
  source_quote: string;
  note?: string;
  converted_minor?: number;
  fx_rate_micro?: number;
  fx_rate_date?: string;
  fx_rate_source?: string;
  missing_fx: boolean;
}

export interface CashflowItem {
  id: string;
  version_id: string;
  direction: 'income' | 'expense' | 'allocation';
  category: string;
  name: string;
  parent_item_id?: string;
  monthly_amount_minor?: number;
  months_covered?: number;
  amount_minor: number;
  currency: string;
  is_estimated: boolean;
  include_in_total: boolean;
  source_type: string;
  source_quote: string;
  converted_minor?: number;
  fx_rate_micro?: number;
  fx_rate_date?: string;
  fx_rate_source?: string;
  missing_fx: boolean;
}

export interface FXRate {
  id: string;
  version_id: string;
  from_currency: string;
  to_currency: string;
  rate_micro: number;
  rate_date: string;
  source: string;
}

export interface DataWarning {
  code: string;
  severity: 'info' | 'warning';
  message: string;
  details?: string[];
}

export interface SavingsSummary {
  status: 'unknown' | 'self_reported' | 'derived' | 'both';
  self_reported_minor?: number;
  self_reported_currency?: string;
  self_reported_raw_minor?: number;
  self_reported_estimated: boolean;
  self_reported_source?: string;
  self_reported_missing_fx: boolean;
  derived_minor?: number;
  has_income: boolean;
  has_expense: boolean;
  derived_missing_side?: 'income' | 'expense';
  total_income_minor: number;
  total_expense_minor: number;
  total_allocation_minor: number;
  included_expense_names?: string[];
  derived_partial: boolean;
}

export interface YoYComparison {
  has_prior: boolean;
  prior_year?: number;
  prior_report_currency?: string;
  prior_version_no?: number;
  prior_version_label?: string;
  prior_date_range?: string;
  current_date_range?: string;
  prior_net_worth_minor?: number;
  comparable: boolean;
  scope_changed: boolean;
  delta_minor?: number;
  delta_percent?: number;
  raw_delta_minor?: number;
  raw_delta_percent?: number;
  incomparable_reason?: string;
  missing_prior_accounts?: string[];
  added_current_accounts?: string[];
  same_scope_delta_minor?: number;
  same_scope_delta_percent?: number;
  same_scope_account_count?: number;
}

export interface CategorySubtotal {
  category: string;
  label: string;
  item_type: string;
  total_minor: number;
  item_count: number;
  has_estimated: boolean;
  has_missing_fx: boolean;
}

export interface YearSummary {
  year: number;
  version_id: string;
  version_no: number;
  archive_date?: string;
  daily_seq?: number;
  version_label: string;
  status: 'draft' | 'archived';
  report_currency: string;
  total_assets_minor: number;
  total_liabilities_minor: number;
  short_term_liabilities_minor?: number;
  long_term_liabilities_minor?: number;
  net_worth_minor: number;
  liquid_net_worth_minor?: number;
  confirmed_cash_minor: number;
  total_cash_minor: number;
  has_balances: boolean;
  is_partial: boolean;
  missing_fx_currencies?: string[];
  estimated_count: number;
  unclassified_count: number;
  unconfirmed_carry_over_count: number;
  categories: CategorySubtotal[];
  savings: SavingsSummary;
  yoy: YoYComparison;
  warnings?: DataWarning[];
}

export interface PriorPlanComparison {
  plan_year: number;
  target_year: number;
  selected_scenario_name: string;
  decision_reason: string;
  saved_at?: string;
  planned_income_minor?: number;
  planned_living_expense_minor?: number;
  planned_regular_debt_minor: number;
  planned_one_off_minor: number;
  planned_total_expense_minor?: number;
  planned_stress_drop_minor: number;
  planned_new_investment_minor: number;
  planned_extra_debt_minor: number;
  planned_ending_cash_minor?: number;
  planned_stressed_ending_cash_minor?: number;
  actual_ending_cash_minor: number;
  actual_income_minor: number;
  actual_expense_minor: number;
  actual_allocation_minor: number;
  plan_currency: string;
  report_currency: string;
  currency_mismatch: boolean;
}

export interface YearDetailResponse {
  archive: AnnualArchive;
  version: ArchiveVersion;
  versions: ArchiveVersion[];
  balances: BalanceItem[];
  cashflows: CashflowItem[];
  fx_rates: FXRate[];
  summary: YearSummary;
  prior_plan_comparison?: PriorPlanComparison;
}

export interface CandidateBalanceOp {
  account_id?: string;
  item_id?: string;
  display_name: string;
  platform: string;
  item_type: 'asset' | 'liability';
  category: string;
  market: string;
  amount_minor: number;
  currency: string;
  valuation_date: string;
  is_estimated: boolean;
  source_quote: string;
  note?: string;
  children?: CandidateBalanceOp[];
}

export interface CandidateDeleteBalanceOp {
  item_id?: string;
  account_id?: string;
  display_name: string;
}

export interface CandidateOperation {
  op_id: string;
  kind:
    | 'upsert_balance'
    | 'delete_balance'
    | 'carry_over_remaining'
    | 'set_savings'
    | 'upsert_cashflow'
    | 'upsert_fx_rate'
    | 'set_plan_preference';
  selected: boolean;
  summary: string;
  source_quote: string;
  needs_fx_currency?: string;
  balance?: CandidateBalanceOp;
  delete_balance?: CandidateDeleteBalanceOp;
  carry_over_item_ids?: string[];
  savings?: {
    clear?: boolean;
    amount_minor?: number;
    currency?: string;
    is_estimated: boolean;
    source_quote?: string;
  };
  cashflow?: {
    direction: 'income' | 'expense' | 'allocation';
    category: string;
    name: string;
    monthly_amount_minor?: number;
    months_covered?: number;
    amount_minor: number;
    currency: string;
    is_estimated: boolean;
    source_type?: string;
    source_quote?: string;
  };
  cashflow_parent_name?: string;
  fx_rate?: {
    from_currency: string;
    to_currency: string;
    rate_micro: number;
    rate_date: string;
    source: string;
  };
  plan_preference?: {
    note: string;
    suggested_preset?: string;
    expected_income_minor?: number;
    living_expense_minor?: number;
  };
}

export interface ClarifyingQuestion {
  id: string;
  prompt: string;
  options?: string[];
}

export interface RoleMessage {
  role: AgentRole;
  name: string;
  stance: string;
  model: string;
  api_type: AgentAPIType;
  content: string;
  duration_ms: number;
  error?: string;
}

export interface TeamStreamEvent {
  type: 'role_start' | 'role_message';
  role?: AgentRole;
  name?: string;
  stance?: string;
  model?: string;
  api_type?: AgentAPIType;
  message?: RoleMessage;
}

export interface DraftProposal {
  version_id: string;
  expected_revision: number;
  assistant_reply: string;
  team_messages?: RoleMessage[];
  operations: CandidateOperation[];
  questions?: ClarifyingQuestion[];
  warnings?: string[];
}

export interface ChatTurn {
  id: string;
  year: number;
  user_message: string;
  assistant_reply: string;
  proposal: DraftProposal;
  status: string;
  created_at: string;
}

export interface PivotRequest {
  metric: 'asset' | 'liability' | 'net_worth' | 'cashflow';
  row_dim: 'platform' | 'account' | 'category' | 'market';
  col_dim: 'year' | 'category' | 'currency';
  value_mode: 'converted' | 'original';
  years?: number[];
  currencies?: string[];
  report_currency?: string;
}

export interface PivotDrillItem {
  id: string;
  year: number;
  kind: 'balance' | 'cashflow';
  display_name: string;
  platform: string;
  category: string;
  market: string;
  amount_minor: number;
  currency: string;
  converted_minor?: number;
  fx_rate_micro?: number;
  missing_fx: boolean;
  is_estimated: boolean;
  valuation_date?: string;
  carried_from?: number;
  source_quote?: string;
}

export interface PivotCell {
  col_key: string;
  amount_minor?: number;
  currency: string;
  item_count: number;
  has_estimated: boolean;
  has_missing_fx: boolean;
  unconverted?: Record<string, number>;
  items?: PivotDrillItem[];
}

export interface PivotResult {
  request: PivotRequest;
  report_currency: string;
  show_row_totals: boolean;
  multi_year_split_applied?: boolean;
  no_cross_year_note?: string;
  mixed_currency_note?: string;
  allocation_note?: string;
  columns: { key: string; label: string }[];
  rows: {
    key: string;
    label: string;
    cells: Record<string, PivotCell>;
    row_total?: PivotCell;
  }[];
  col_totals: Record<string, PivotCell>;
  grand_total?: PivotCell;
  warnings?: DataWarning[];
}

export interface PlanScenario {
  id: string;
  plan_id: string;
  preset_key: string;
  name: string;
  new_investment_minor: number;
  extra_debt_repay_minor: number;
  one_off_override_minor?: number;
  notes: string;
  sort_order: number;
}

export interface NextYearPlan {
  id: string;
  base_year: number;
  target_year: number;
  base_version_id: string;
  report_currency: string;
  opening_cash_minor: number;
  opening_cash_overridden: boolean;
  expected_income_minor?: number;
  living_and_insurance_minor?: number;
  regular_debt_service_minor: number;
  one_off_expense_minor: number;
  income_stress_drop_minor: number;
  selected_scenario_id?: string;
  decision_reason: string;
  agent_preference_note: string;
  saved_at?: string;
  scenarios: PlanScenario[];
}

export interface ScenarioCalculation {
  scenario: PlanScenario;
  effective_one_off_minor: number;
  pre_allocation_cash_minor?: number;
  projected_ending_cash_minor?: number;
  baseline_ending_cash_minor?: number;
  stress_impact_minor: number;
  debt_principal_reduced: number;
  debt_note?: string;
  cash_runway_months?: number;
  warnings?: string[];
}

export interface PlanCalculation {
  plan: NextYearPlan;
  base_year_status: string;
  base_version_no: number;
  base_version_label?: string;
  base_confirmed_cash_minor: number;
  has_liabilities: boolean;
  total_liabilities_minor: number;
  ready: boolean;
  missing_fields?: string[];
  warnings?: string[];
  effective_income_minor?: number;
  pre_allocation_cash_minor?: number;
  monthly_effective_income_minor?: number;
  monthly_living_minor?: number;
  monthly_regular_debt_minor?: number;
  monthly_core_outflow_minor?: number;
  monthly_surplus_minor?: number;
  debt_service_ratio_pct?: number;
  opening_cash_runway_months?: number;
  scenarios: ScenarioCalculation[];
}
