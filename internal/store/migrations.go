package store

type migration struct {
	version int
	name    string
	sql     string
}

var migrations = []migration{
	{
		version: 1,
		name:    "initial_schema",
		sql: `
CREATE TABLE IF NOT EXISTS accounts (
	id TEXT PRIMARY KEY,
	display_name TEXT NOT NULL,
	platform TEXT NOT NULL DEFAULT '',
	category TEXT NOT NULL DEFAULT 'other_asset',
	market TEXT NOT NULL DEFAULT '',
	default_currency TEXT NOT NULL DEFAULT 'CNY',
	archived INTEGER NOT NULL DEFAULT 0,
	created_at TEXT NOT NULL,
	updated_at TEXT NOT NULL
);

CREATE TABLE IF NOT EXISTS annual_archives (
	year INTEGER PRIMARY KEY,
	report_currency TEXT NOT NULL DEFAULT 'CNY',
	status TEXT NOT NULL DEFAULT 'draft',
	current_version_id TEXT NOT NULL,
	latest_archived_version_id TEXT,
	created_at TEXT NOT NULL,
	updated_at TEXT NOT NULL
);

CREATE TABLE IF NOT EXISTS archive_versions (
	id TEXT PRIMARY KEY,
	year INTEGER NOT NULL,
	version_no INTEGER NOT NULL,
	status TEXT NOT NULL DEFAULT 'draft',
	revision INTEGER NOT NULL DEFAULT 1,
	report_currency TEXT NOT NULL DEFAULT 'CNY',
	self_reported_savings_minor INTEGER,
	self_reported_savings_currency TEXT NOT NULL DEFAULT 'CNY',
	self_reported_savings_estimated INTEGER NOT NULL DEFAULT 0,
	self_reported_savings_source TEXT NOT NULL DEFAULT '',
	notes TEXT NOT NULL DEFAULT '',
	archived_at TEXT,
	created_at TEXT NOT NULL,
	updated_at TEXT NOT NULL,
	UNIQUE(year, version_no)
);
CREATE INDEX IF NOT EXISTS idx_archive_versions_year ON archive_versions(year, version_no);

CREATE TABLE IF NOT EXISTS balance_items (
	id TEXT PRIMARY KEY,
	version_id TEXT NOT NULL REFERENCES archive_versions(id) ON DELETE CASCADE,
	account_id TEXT NOT NULL REFERENCES accounts(id),
	parent_item_id TEXT REFERENCES balance_items(id) ON DELETE CASCADE,
	display_name TEXT NOT NULL,
	platform TEXT NOT NULL DEFAULT '',
	item_type TEXT NOT NULL DEFAULT 'asset',
	category TEXT NOT NULL DEFAULT 'other_asset',
	market TEXT NOT NULL DEFAULT '',
	amount_minor INTEGER NOT NULL,
	currency TEXT NOT NULL DEFAULT 'CNY',
	valuation_date TEXT NOT NULL,
	confirmed_at TEXT,
	carried_from_year INTEGER,
	is_estimated INTEGER NOT NULL DEFAULT 0,
	include_in_total INTEGER NOT NULL DEFAULT 1,
	is_unclassified INTEGER NOT NULL DEFAULT 0,
	source_type TEXT NOT NULL DEFAULT 'manual',
	source_quote TEXT NOT NULL DEFAULT '',
	frozen_fx_rate_micro INTEGER,
	frozen_converted_minor INTEGER,
	sort_order INTEGER NOT NULL DEFAULT 0,
	created_at TEXT NOT NULL,
	updated_at TEXT NOT NULL
);
CREATE INDEX IF NOT EXISTS idx_balance_items_version ON balance_items(version_id);
CREATE INDEX IF NOT EXISTS idx_balance_items_account ON balance_items(account_id);
CREATE INDEX IF NOT EXISTS idx_balance_items_parent ON balance_items(parent_item_id);

CREATE TABLE IF NOT EXISTS cashflow_items (
	id TEXT PRIMARY KEY,
	version_id TEXT NOT NULL REFERENCES archive_versions(id) ON DELETE CASCADE,
	direction TEXT NOT NULL DEFAULT 'expense',
	category TEXT NOT NULL DEFAULT 'living',
	name TEXT NOT NULL,
	parent_item_id TEXT REFERENCES cashflow_items(id) ON DELETE CASCADE,
	monthly_amount_minor INTEGER,
	months_covered INTEGER,
	amount_minor INTEGER NOT NULL,
	currency TEXT NOT NULL DEFAULT 'CNY',
	is_estimated INTEGER NOT NULL DEFAULT 0,
	include_in_total INTEGER NOT NULL DEFAULT 1,
	source_type TEXT NOT NULL DEFAULT 'manual',
	source_quote TEXT NOT NULL DEFAULT '',
	frozen_fx_rate_micro INTEGER,
	frozen_converted_minor INTEGER,
	created_at TEXT NOT NULL,
	updated_at TEXT NOT NULL
);
CREATE INDEX IF NOT EXISTS idx_cashflow_items_version ON cashflow_items(version_id);

CREATE TABLE IF NOT EXISTS fx_rates (
	id TEXT PRIMARY KEY,
	version_id TEXT NOT NULL REFERENCES archive_versions(id) ON DELETE CASCADE,
	from_currency TEXT NOT NULL,
	to_currency TEXT NOT NULL,
	rate_micro INTEGER NOT NULL,
	rate_date TEXT NOT NULL,
	source TEXT NOT NULL DEFAULT '',
	UNIQUE(version_id, from_currency, to_currency)
);
CREATE INDEX IF NOT EXISTS idx_fx_rates_version ON fx_rates(version_id);

CREATE TABLE IF NOT EXISTS next_year_plans (
	id TEXT PRIMARY KEY,
	base_year INTEGER NOT NULL UNIQUE,
	target_year INTEGER NOT NULL,
	base_version_id TEXT NOT NULL REFERENCES archive_versions(id),
	report_currency TEXT NOT NULL DEFAULT 'CNY',
	opening_cash_minor INTEGER NOT NULL DEFAULT 0,
	opening_cash_overridden INTEGER NOT NULL DEFAULT 0,
	expected_income_minor INTEGER,
	living_and_insurance_minor INTEGER,
	regular_debt_service_minor INTEGER NOT NULL DEFAULT 0,
	one_off_expense_minor INTEGER NOT NULL DEFAULT 0,
	income_stress_drop_minor INTEGER NOT NULL DEFAULT 0,
	selected_scenario_id TEXT,
	decision_reason TEXT NOT NULL DEFAULT '',
	agent_preference_note TEXT NOT NULL DEFAULT '',
	saved_at TEXT,
	created_at TEXT NOT NULL,
	updated_at TEXT NOT NULL
);
CREATE INDEX IF NOT EXISTS idx_plans_target_year ON next_year_plans(target_year);

CREATE TABLE IF NOT EXISTS plan_scenarios (
	id TEXT PRIMARY KEY,
	plan_id TEXT NOT NULL REFERENCES next_year_plans(id) ON DELETE CASCADE,
	preset_key TEXT NOT NULL DEFAULT 'custom',
	name TEXT NOT NULL,
	new_investment_minor INTEGER NOT NULL DEFAULT 0,
	extra_debt_repay_minor INTEGER NOT NULL DEFAULT 0,
	one_off_override_minor INTEGER,
	notes TEXT NOT NULL DEFAULT '',
	sort_order INTEGER NOT NULL DEFAULT 0
);
CREATE INDEX IF NOT EXISTS idx_plan_scenarios_plan ON plan_scenarios(plan_id);

CREATE TABLE IF NOT EXISTS chat_turns (
	id TEXT PRIMARY KEY,
	year INTEGER NOT NULL,
	user_message TEXT NOT NULL,
	assistant_reply TEXT NOT NULL,
	proposal_json TEXT NOT NULL DEFAULT '{}',
	status TEXT NOT NULL DEFAULT 'pending',
	created_at TEXT NOT NULL
);
CREATE INDEX IF NOT EXISTS idx_chat_turns_year ON chat_turns(year, created_at);

CREATE TABLE IF NOT EXISTS idempotency_keys (
	key TEXT PRIMARY KEY,
	endpoint TEXT NOT NULL,
	year INTEGER NOT NULL,
	response_json TEXT NOT NULL,
	created_at TEXT NOT NULL
);

CREATE TABLE IF NOT EXISTS app_settings (
	key TEXT PRIMARY KEY,
	value TEXT NOT NULL,
	updated_at TEXT NOT NULL
);
`,
	},
	{
		version: 2,
		name:    "single_user_auth",
		sql: `
CREATE TABLE IF NOT EXISTS users (
	id TEXT PRIMARY KEY,
	username TEXT NOT NULL UNIQUE,
	password_hash TEXT NOT NULL,
	created_at TEXT NOT NULL,
	updated_at TEXT NOT NULL
);

CREATE TABLE IF NOT EXISTS user_sessions (
	token_hash TEXT PRIMARY KEY,
	user_id TEXT NOT NULL REFERENCES users(id) ON DELETE CASCADE,
	expires_at TEXT NOT NULL,
	created_at TEXT NOT NULL
);
CREATE INDEX IF NOT EXISTS idx_user_sessions_user ON user_sessions(user_id);
CREATE INDEX IF NOT EXISTS idx_user_sessions_expires ON user_sessions(expires_at);
`,
	},
	{
		version: 3,
		name:    "archive_version_date_seq",
		sql: `
ALTER TABLE archive_versions ADD COLUMN archive_date TEXT NOT NULL DEFAULT '';
ALTER TABLE archive_versions ADD COLUMN daily_seq INTEGER NOT NULL DEFAULT 0;

WITH ranked AS (
	SELECT
		id,
		COALESCE(
			date(COALESCE(NULLIF(archived_at, ''), updated_at), 'localtime'),
			substr(COALESCE(NULLIF(archived_at, ''), updated_at), 1, 10)
		) AS arch_date,
		ROW_NUMBER() OVER (
			PARTITION BY year, COALESCE(
				date(COALESCE(NULLIF(archived_at, ''), updated_at), 'localtime'),
				substr(COALESCE(NULLIF(archived_at, ''), updated_at), 1, 10)
			)
			ORDER BY version_no ASC, id ASC
		) AS seq
	FROM archive_versions
	WHERE status = 'archived'
)
UPDATE archive_versions
SET archive_date = ranked.arch_date,
    daily_seq = ranked.seq
FROM ranked
WHERE archive_versions.id = ranked.id
  AND (archive_versions.archive_date = '' OR archive_versions.daily_seq <= 0);

CREATE UNIQUE INDEX IF NOT EXISTS idx_archive_versions_year_date_seq
ON archive_versions(year, archive_date, daily_seq)
WHERE status = 'archived' AND archive_date != '' AND daily_seq > 0;
`,
	},
	{
		version: 4,
		name:    "balance_item_note",
		sql: `
ALTER TABLE balance_items ADD COLUMN note TEXT NOT NULL DEFAULT '';
`,
	},
}
