package store

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"strings"

	"lazyfin/internal/review"
)

func planCustomizedKey(baseYear int) string {
	return fmt.Sprintf("plan_customized_%d", baseYear)
}

// PlanUpdateInput captures user modifications to next-year budget assumptions and scenarios.
type PlanUpdateInput struct {
	OpeningCashMinor        *int64                `json:"opening_cash_minor,omitempty"`
	OpeningCashOverridden   *bool                 `json:"opening_cash_overridden,omitempty"`
	ExpectedIncomeMinor     *int64                `json:"expected_income_minor,omitempty"`
	ClearExpectedIncome     bool                  `json:"clear_expected_income,omitempty"`
	LivingAndInsuranceMinor *int64                `json:"living_and_insurance_minor,omitempty"`
	ClearLivingExpense      bool                  `json:"clear_living_expense,omitempty"`
	RegularDebtServiceMinor *int64                `json:"regular_debt_service_minor,omitempty"`
	OneOffExpenseMinor      *int64                `json:"one_off_expense_minor,omitempty"`
	IncomeStressDropMinor   *int64                `json:"income_stress_drop_minor,omitempty"`
	SelectedScenarioID      *string               `json:"selected_scenario_id,omitempty"`
	ClearSelectedScenario   bool                  `json:"clear_selected_scenario,omitempty"`
	DecisionReason          *string               `json:"decision_reason,omitempty"`
	AgentPreferenceNote     *string               `json:"agent_preference_note,omitempty"`
	MarkSaved               bool                  `json:"mark_saved,omitempty"`
	SyncOpeningCashFromBase bool                  `json:"sync_opening_cash_from_base,omitempty"`
	Scenarios               []review.PlanScenario `json:"scenarios,omitempty"`
}

// GetPlanIfExists returns a read-only computed plan if one has already been created for baseYear,
// returning (nil, nil) if none exists yet (without side-effect creation).
func (s *Store) GetPlanIfExists(ctx context.Context, baseYear int) (*review.PlanCalculation, error) {
	s.mu.RLock()
	defer s.mu.RUnlock()

	plan, err := s.getPlanByBaseYearLocked(ctx, baseYear)
	if err != nil {
		if errors.Is(err, ErrNotFound) {
			return nil, nil
		}
		return nil, err
	}
	arch, err := s.getArchiveLocked(ctx, baseYear)
	if err != nil {
		return nil, err
	}
	ds, err := s.loadDatasetLocked(ctx, arch, arch.CurrentVersionID)
	if err != nil {
		return nil, err
	}
	baseSum, _, _ := review.ComputeYearSummary(ds.Version, ds.Balances, ds.Cashflows, ds.FXRates, nil, nil, nil)
	calc := review.ComputePlan(plan, baseSum)
	return &calc, nil
}

// GetOrCreatePlan loads the next-year plan for baseYear (creating defaults if none exists)
// and computes live scenario projections.
func (s *Store) GetOrCreatePlan(ctx context.Context, baseYear int) (review.PlanCalculation, error) {
	s.mu.Lock()
	arch, err := s.getArchiveLocked(ctx, baseYear)
	if err != nil {
		s.mu.Unlock()
		return review.PlanCalculation{}, err
	}
	ds, err := s.loadDatasetLocked(ctx, arch, arch.CurrentVersionID)
	if err != nil {
		s.mu.Unlock()
		return review.PlanCalculation{}, err
	}
	baseSum, _, resolvedCFs := review.ComputeYearSummary(ds.Version, ds.Balances, ds.Cashflows, ds.FXRates, nil, nil, nil)
	livingDefault, debtDefault := derivePlanExpenseDefaults(resolvedCFs)
	openingDefault := effectiveOpeningCash(baseSum)

	plan, err := s.getPlanByBaseYearLocked(ctx, baseYear)
	if errors.Is(err, ErrNotFound) {
		tx, err := s.db.BeginTx(ctx, nil)
		if err != nil {
			s.mu.Unlock()
			return review.PlanCalculation{}, err
		}
		plan, err = createDefaultPlanTx(ctx, tx, ds.Version, baseSum, resolvedCFs, "")
		if err != nil {
			_ = tx.Rollback()
			s.mu.Unlock()
			return review.PlanCalculation{}, err
		}
		if err := tx.Commit(); err != nil {
			s.mu.Unlock()
			return review.PlanCalculation{}, err
		}
	} else if err != nil {
		s.mu.Unlock()
		return review.PlanCalculation{}, err
	} else {
		var custVal string
		customized := s.db.QueryRowContext(ctx, `SELECT value FROM app_settings WHERE key = ?`, planCustomizedKey(baseYear)).Scan(&custVal) == nil && custVal == "1"

		// If plan hasn't been saved yet, keep unsupplied defaults aligned with the latest base snapshot.
		needUpdate := false
		if !plan.OpeningCashOverridden && plan.SavedAt == nil && (plan.OpeningCashMinor != openingDefault || plan.BaseVersionID != ds.Version.ID || plan.ReportCurrency != ds.Version.ReportCurrency) {
			plan.OpeningCashMinor = openingDefault
			plan.BaseVersionID = ds.Version.ID
			plan.ReportCurrency = ds.Version.ReportCurrency
			needUpdate = true
		}
		if plan.SavedAt == nil && !customized && plan.ExpectedIncomeMinor == nil && baseSum.Savings.TotalIncomeMinor > 0 {
			v := baseSum.Savings.TotalIncomeMinor
			plan.ExpectedIncomeMinor = &v
			needUpdate = true
		}
		if plan.SavedAt == nil && !customized && plan.LivingAndInsuranceMinor == nil && livingDefault != nil {
			v := *livingDefault
			plan.LivingAndInsuranceMinor = &v
			needUpdate = true
		}
		if plan.SavedAt == nil && !customized && plan.RegularDebtServiceMinor == 0 && debtDefault > 0 {
			plan.RegularDebtServiceMinor = debtDefault
			needUpdate = true
		}
		if needUpdate {
			now := s.nowISO()
			var expInc, livExp any
			if plan.ExpectedIncomeMinor != nil {
				expInc = *plan.ExpectedIncomeMinor
			}
			if plan.LivingAndInsuranceMinor != nil {
				livExp = *plan.LivingAndInsuranceMinor
			}
			_, _ = s.db.ExecContext(ctx, `
				UPDATE next_year_plans
				SET opening_cash_minor = ?, base_version_id = ?, report_currency = ?,
				    expected_income_minor = ?, living_and_insurance_minor = ?, regular_debt_service_minor = ?,
				    updated_at = ?
				WHERE id = ?
			`, plan.OpeningCashMinor, plan.BaseVersionID, plan.ReportCurrency,
				expInc, livExp, plan.RegularDebtServiceMinor, now, plan.ID)
		}
		// Regenerate default scenarios if wiped (e.g. after report currency change on an unsaved plan)
		if len(plan.Scenarios) == 0 {
			tx, txErr := s.db.BeginTx(ctx, nil)
			if txErr == nil {
				defaults := buildDefaultScenarios(plan.ID, ds.Version.ReportCurrency, baseSum, plan.ExpectedIncomeMinor, plan.LivingAndInsuranceMinor, plan.RegularDebtServiceMinor)
				ok := true
				for _, sc := range defaults {
					if _, iErr := tx.ExecContext(ctx, `
						INSERT INTO plan_scenarios(id, plan_id, preset_key, name, new_investment_minor, extra_debt_repay_minor, notes, sort_order)
						VALUES(?, ?, ?, ?, ?, ?, ?, ?)
					`, sc.ID, sc.PlanID, sc.PresetKey, sc.Name, sc.NewInvestmentMinor, sc.ExtraDebtRepayMinor, sc.Notes, sc.SortOrder); iErr != nil {
						ok = false
						break
					}
				}
				if ok && tx.Commit() == nil {
					plan.Scenarios = defaults
				} else {
					_ = tx.Rollback()
				}
			}
		} else if plan.SavedAt == nil && !customized && baseSum.TotalLiabilitiesMinor > 0 && !hasPreset(plan.Scenarios, review.PlanPresetEarlyRepay) {
			// If base year now has liabilities and user has not customized/saved scenarios yet, offer early_repay once
			sc := review.PlanScenario{
				ID:                  newID(),
				PlanID:              plan.ID,
				PresetKey:           review.PlanPresetEarlyRepay,
				Name:                "提前还款",
				NewInvestmentMinor:  0,
				ExtraDebtRepayMinor: defaultExtraRepayMinor(ds.Version.ReportCurrency, baseSum.TotalLiabilitiesMinor),
				Notes:               "优先降低负债本金，保留安全现金缓冲",
				SortOrder:           len(plan.Scenarios),
			}
			if _, err := s.db.ExecContext(ctx, `
				INSERT INTO plan_scenarios(id, plan_id, preset_key, name, new_investment_minor, extra_debt_repay_minor, notes, sort_order)
				VALUES(?, ?, ?, ?, ?, ?, ?, ?)
			`, sc.ID, sc.PlanID, sc.PresetKey, sc.Name, sc.NewInvestmentMinor, sc.ExtraDebtRepayMinor, sc.Notes, sc.SortOrder); err == nil {
				plan.Scenarios = append(plan.Scenarios, sc)
			}
		}
	}
	s.mu.Unlock()

	return review.ComputePlan(plan, baseSum), nil
}

// UpdatePlan persists edits to assumptions, scenarios, stress test, and user's selected plan + reason.
func (s *Store) UpdatePlan(ctx context.Context, baseYear int, in PlanUpdateInput) (review.PlanCalculation, error) {
	// Ensure plan exists first
	if _, err := s.GetOrCreatePlan(ctx, baseYear); err != nil {
		return review.PlanCalculation{}, err
	}

	s.mu.Lock()
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		s.mu.Unlock()
		return review.PlanCalculation{}, err
	}

	arch, err := getArchiveTx(ctx, tx, baseYear)
	if err != nil {
		_ = tx.Rollback()
		s.mu.Unlock()
		return review.PlanCalculation{}, err
	}
	ver, err := getVersionTx(ctx, tx, arch.CurrentVersionID)
	if err != nil {
		_ = tx.Rollback()
		s.mu.Unlock()
		return review.PlanCalculation{}, err
	}
	bals, err := listBalancesTx(ctx, tx, ver.ID)
	if err != nil {
		_ = tx.Rollback()
		s.mu.Unlock()
		return review.PlanCalculation{}, err
	}
	cfs, err := listCashflowsTx(ctx, tx, ver.ID)
	if err != nil {
		_ = tx.Rollback()
		s.mu.Unlock()
		return review.PlanCalculation{}, err
	}
	fxs, err := listFXRatesTx(ctx, tx, ver.ID)
	if err != nil {
		_ = tx.Rollback()
		s.mu.Unlock()
		return review.PlanCalculation{}, err
	}
	baseSum, _, _ := review.ComputeYearSummary(ver, bals, cfs, fxs, nil, nil, nil)

	plan, err := getPlanByBaseYearQuery(ctx, tx, baseYear)
	if err != nil {
		_ = tx.Rollback()
		s.mu.Unlock()
		return review.PlanCalculation{}, err
	}

	// Non-negative validation on plan budget & scenario outflows
	if in.ExpectedIncomeMinor != nil && *in.ExpectedIncomeMinor < 0 {
		_ = tx.Rollback()
		s.mu.Unlock()
		return review.PlanCalculation{}, fmt.Errorf("%w: 预计收入不能为负数", ErrInvalidOperation)
	}
	if in.LivingAndInsuranceMinor != nil && *in.LivingAndInsuranceMinor < 0 {
		_ = tx.Rollback()
		s.mu.Unlock()
		return review.PlanCalculation{}, fmt.Errorf("%w: 生活及保费支出不能为负数", ErrInvalidOperation)
	}
	if in.RegularDebtServiceMinor != nil && *in.RegularDebtServiceMinor < 0 {
		_ = tx.Rollback()
		s.mu.Unlock()
		return review.PlanCalculation{}, fmt.Errorf("%w: 常规还贷不能为负数", ErrInvalidOperation)
	}
	if in.OneOffExpenseMinor != nil && *in.OneOffExpenseMinor < 0 {
		_ = tx.Rollback()
		s.mu.Unlock()
		return review.PlanCalculation{}, fmt.Errorf("%w: 一次性支出不能为负数", ErrInvalidOperation)
	}
	if in.IncomeStressDropMinor != nil && *in.IncomeStressDropMinor < 0 {
		_ = tx.Rollback()
		s.mu.Unlock()
		return review.PlanCalculation{}, fmt.Errorf("%w: 压力减收金额不能为负数", ErrInvalidOperation)
	}
	for _, sc := range in.Scenarios {
		if sc.NewInvestmentMinor < 0 || sc.ExtraDebtRepayMinor < 0 {
			_ = tx.Rollback()
			s.mu.Unlock()
			return review.PlanCalculation{}, fmt.Errorf("%w: 方案的新增投资与额外还本不能为负数", ErrInvalidOperation)
		}
		if sc.OneOffOverrideMinor != nil && *sc.OneOffOverrideMinor < 0 {
			_ = tx.Rollback()
			s.mu.Unlock()
			return review.PlanCalculation{}, fmt.Errorf("%w: 方案的一次性支出覆盖不能为负数", ErrInvalidOperation)
		}
	}

	now := s.nowISO()
	if in.SyncOpeningCashFromBase {
		plan.OpeningCashMinor = effectiveOpeningCash(baseSum)
		plan.OpeningCashOverridden = false
		plan.BaseVersionID = ver.ID
	}
	if in.OpeningCashMinor != nil {
		plan.OpeningCashMinor = *in.OpeningCashMinor
		if in.OpeningCashOverridden != nil {
			plan.OpeningCashOverridden = *in.OpeningCashOverridden
		} else {
			plan.OpeningCashOverridden = true
		}
	}
	if in.ClearExpectedIncome {
		plan.ExpectedIncomeMinor = nil
	} else if in.ExpectedIncomeMinor != nil {
		v := *in.ExpectedIncomeMinor
		plan.ExpectedIncomeMinor = &v
	}
	if in.ClearLivingExpense {
		plan.LivingAndInsuranceMinor = nil
	} else if in.LivingAndInsuranceMinor != nil {
		v := *in.LivingAndInsuranceMinor
		plan.LivingAndInsuranceMinor = &v
	}
	if in.RegularDebtServiceMinor != nil {
		plan.RegularDebtServiceMinor = *in.RegularDebtServiceMinor
	}
	if in.OneOffExpenseMinor != nil {
		plan.OneOffExpenseMinor = *in.OneOffExpenseMinor
	}
	if in.IncomeStressDropMinor != nil {
		plan.IncomeStressDropMinor = *in.IncomeStressDropMinor
	}
	if in.ClearSelectedScenario {
		plan.SelectedScenarioID = nil
	} else if in.SelectedScenarioID != nil {
		sid := strings.TrimSpace(*in.SelectedScenarioID)
		if sid == "" {
			plan.SelectedScenarioID = nil
		} else {
			plan.SelectedScenarioID = &sid
		}
	}
	if in.DecisionReason != nil {
		plan.DecisionReason = *in.DecisionReason
	}
	if in.AgentPreferenceNote != nil {
		plan.AgentPreferenceNote = *in.AgentPreferenceNote
	}
	if in.MarkSaved {
		saved := now
		plan.SavedAt = &saved
		plan.BaseVersionID = ver.ID
	}

	if len(in.Scenarios) > 0 {
		if _, err := tx.ExecContext(ctx, `DELETE FROM plan_scenarios WHERE plan_id = ?`, plan.ID); err != nil {
			_ = tx.Rollback()
			s.mu.Unlock()
			return review.PlanCalculation{}, err
		}
		updatedScenarios := make([]review.PlanScenario, 0, len(in.Scenarios))
		idRemap := make(map[string]string, len(in.Scenarios))
		for idx, sc := range in.Scenarios {
			origID := strings.TrimSpace(sc.ID)
			scID := origID
			if scID == "" || strings.HasPrefix(scID, "tmp-") {
				scID = newID()
			}
			if origID != "" {
				idRemap[origID] = scID
			}
			preset := sc.PresetKey
			if preset == "" {
				preset = review.PlanPresetCustom
			}
			name := strings.TrimSpace(sc.Name)
			if name == "" {
				name = "自定义方案"
			}
			var oneOff any = nil
			if sc.OneOffOverrideMinor != nil {
				oneOff = *sc.OneOffOverrideMinor
			}
			if _, err := tx.ExecContext(ctx, `
				INSERT INTO plan_scenarios(id, plan_id, preset_key, name, new_investment_minor, extra_debt_repay_minor, one_off_override_minor, notes, sort_order)
				VALUES(?, ?, ?, ?, ?, ?, ?, ?, ?)
			`, scID, plan.ID, preset, name, sc.NewInvestmentMinor, sc.ExtraDebtRepayMinor, oneOff, sc.Notes, idx); err != nil {
				_ = tx.Rollback()
				s.mu.Unlock()
				return review.PlanCalculation{}, err
			}
			sc.ID = scID
			sc.PlanID = plan.ID
			sc.PresetKey = preset
			sc.Name = name
			sc.SortOrder = idx
			updatedScenarios = append(updatedScenarios, sc)
		}
		plan.Scenarios = updatedScenarios
		if plan.SelectedScenarioID != nil {
			if remapped, ok := idRemap[*plan.SelectedScenarioID]; ok {
				plan.SelectedScenarioID = &remapped
			}
		}
	}

	// Ensure selected_scenario_id always refers to an existing scenario of this plan (never dangling)
	if plan.SelectedScenarioID != nil {
		valid := false
		for _, sc := range plan.Scenarios {
			if sc.ID == *plan.SelectedScenarioID {
				valid = true
				break
			}
		}
		if !valid {
			plan.SelectedScenarioID = nil
		}
	}

	var expInc, livExp, selID, savedAt any
	if plan.ExpectedIncomeMinor != nil {
		expInc = *plan.ExpectedIncomeMinor
	}
	if plan.LivingAndInsuranceMinor != nil {
		livExp = *plan.LivingAndInsuranceMinor
	}
	if plan.SelectedScenarioID != nil {
		selID = *plan.SelectedScenarioID
	}
	if plan.SavedAt != nil {
		savedAt = *plan.SavedAt
	}

	if _, err := tx.ExecContext(ctx, `
		UPDATE next_year_plans
		SET base_version_id = ?, opening_cash_minor = ?, opening_cash_overridden = ?,
		    expected_income_minor = ?, living_and_insurance_minor = ?,
		    regular_debt_service_minor = ?, one_off_expense_minor = ?, income_stress_drop_minor = ?,
		    selected_scenario_id = ?, decision_reason = ?, agent_preference_note = ?,
		    saved_at = ?, updated_at = ?
		WHERE id = ?
	`, plan.BaseVersionID, plan.OpeningCashMinor, boolToInt(plan.OpeningCashOverridden),
		expInc, livExp, plan.RegularDebtServiceMinor, plan.OneOffExpenseMinor, plan.IncomeStressDropMinor,
		selID, plan.DecisionReason, plan.AgentPreferenceNote, savedAt, now, plan.ID); err != nil {
		_ = tx.Rollback()
		s.mu.Unlock()
		return review.PlanCalculation{}, err
	}

	// Mark plan as user-customized when user edits assumptions or scenarios (not pure opening-cash sync)
	if !in.SyncOpeningCashFromBase || in.ExpectedIncomeMinor != nil || in.ClearExpectedIncome ||
		in.LivingAndInsuranceMinor != nil || in.ClearLivingExpense || len(in.Scenarios) > 0 || in.MarkSaved {
		_, _ = tx.ExecContext(ctx, `
			INSERT INTO app_settings(key, value, updated_at) VALUES(?, '1', ?)
			ON CONFLICT(key) DO UPDATE SET value = '1', updated_at = excluded.updated_at
		`, planCustomizedKey(baseYear), now)
	}

	if err := tx.Commit(); err != nil {
		s.mu.Unlock()
		return review.PlanCalculation{}, err
	}
	s.mu.Unlock()

	return review.ComputePlan(plan, baseSum), nil
}

func effectiveOpeningCash(baseSum review.YearSummary) int64 {
	if baseSum.ConfirmedCashMinor > 0 {
		return baseSum.ConfirmedCashMinor
	}
	return baseSum.TotalCashMinor
}

// derivePlanExpenseDefaults separates recurring living/insurance expenses from regular mortgage/debt service
// and excludes one-off travel/big purchases so mortgage payments are never double-counted in next-year plans.
func derivePlanExpenseDefaults(cashflows []review.CashflowItem) (livingAndInsurance *int64, regularDebt int64) {
	var livingSum int64
	hasLiving := false
	for _, cf := range cashflows {
		if !cf.IncludeInTotal || cf.Direction != review.DirExpense || cf.MissingFX || cf.ConvertedMinor == nil {
			continue
		}
		val := *cf.ConvertedMinor
		switch cf.Category {
		case "mortgage":
			regularDebt += val
		case "travel":
			// One-off big spending from last year is not assumed recurring automatically.
		default:
			livingSum += val
			hasLiving = true
		}
	}
	if hasLiving {
		livingAndInsurance = &livingSum
	}
	return livingAndInsurance, regularDebt
}

func defaultInvestMinor(currency string, baseSum review.YearSummary, expIncome, livExp *int64, regDebt int64) int64 {
	if baseSum.Savings.TotalAllocationMinor > 0 {
		return baseSum.Savings.TotalAllocationMinor
	}
	digits := review.CurrencyMinorDigits(currency)
	unit := int64(1)
	for i := 0; i < digits; i++ {
		unit *= 10
	}
	if expIncome != nil && livExp != nil {
		surplus := *expIncome - *livExp - regDebt
		if surplus > 0 {
			// ~30% of annual surplus, rounded cleanly
			step := 1000 * unit
			if digits == 0 {
				step = 10000
			}
			est := ((surplus * 3) / 10 / step) * step
			if est > 0 {
				return est
			}
		}
	}
	switch review.NormalizeCurrency(currency) {
	case "JPY", "KRW":
		return 1_000_000
	case "USD", "EUR", "GBP", "SGD", "AUD", "CAD", "CHF":
		return 10_000 * unit
	default:
		return 60_000 * unit
	}
}

func defaultExtraRepayMinor(currency string, totalLiabilitiesMinor int64) int64 {
	digits := review.CurrencyMinorDigits(currency)
	unit := int64(1)
	for i := 0; i < digits; i++ {
		unit *= 10
	}
	var capAmt int64
	switch review.NormalizeCurrency(currency) {
	case "JPY", "KRW":
		capAmt = 1_000_000
	case "USD", "EUR", "GBP", "SGD", "AUD", "CAD", "CHF":
		capAmt = 10_000 * unit
	default:
		capAmt = 50_000 * unit
	}
	return minInt64(totalLiabilitiesMinor, capAmt)
}

func createDefaultPlanTx(ctx context.Context, tx *sql.Tx, ver review.ArchiveVersion, baseSum review.YearSummary, resolvedCFs []review.CashflowItem, prefNote string) (review.NextYearPlan, error) {
	now := nowISO()
	planID := newID()
	livingDefault, debtDefault := derivePlanExpenseDefaults(resolvedCFs)
	plan := review.NextYearPlan{
		ID:                      planID,
		BaseYear:                ver.Year,
		TargetYear:              ver.Year + 1,
		BaseVersionID:           ver.ID,
		ReportCurrency:          ver.ReportCurrency,
		OpeningCashMinor:        effectiveOpeningCash(baseSum),
		RegularDebtServiceMinor: debtDefault,
		AgentPreferenceNote:     prefNote,
		CreatedAt:               now,
		UpdatedAt:               now,
	}

	// Pre-populate income/expense estimates cleanly split by category
	if baseSum.Savings.TotalIncomeMinor > 0 {
		v := baseSum.Savings.TotalIncomeMinor
		plan.ExpectedIncomeMinor = &v
	}
	if livingDefault != nil {
		v := *livingDefault
		plan.LivingAndInsuranceMinor = &v
	}

	var expInc, livExp any
	if plan.ExpectedIncomeMinor != nil {
		expInc = *plan.ExpectedIncomeMinor
	}
	if plan.LivingAndInsuranceMinor != nil {
		livExp = *plan.LivingAndInsuranceMinor
	}

	if _, err := tx.ExecContext(ctx, `
		INSERT INTO next_year_plans(
			id, base_year, target_year, base_version_id, report_currency,
			opening_cash_minor, opening_cash_overridden, expected_income_minor, living_and_insurance_minor,
			regular_debt_service_minor, one_off_expense_minor, income_stress_drop_minor,
			decision_reason, agent_preference_note, created_at, updated_at
		) VALUES(?, ?, ?, ?, ?, ?, 0, ?, ?, ?, 0, 0, '', ?, ?, ?)
	`, plan.ID, plan.BaseYear, plan.TargetYear, plan.BaseVersionID, plan.ReportCurrency,
		plan.OpeningCashMinor, expInc, livExp, plan.RegularDebtServiceMinor, plan.AgentPreferenceNote, now, now); err != nil {
		return review.NextYearPlan{}, err
	}

	// Sensible currency-aware default investment amounts
	scenarios := buildDefaultScenarios(planID, ver.ReportCurrency, baseSum, plan.ExpectedIncomeMinor, plan.LivingAndInsuranceMinor, plan.RegularDebtServiceMinor)

	for _, sc := range scenarios {
		if _, err := tx.ExecContext(ctx, `
			INSERT INTO plan_scenarios(id, plan_id, preset_key, name, new_investment_minor, extra_debt_repay_minor, notes, sort_order)
			VALUES(?, ?, ?, ?, ?, ?, ?, ?)
		`, sc.ID, sc.PlanID, sc.PresetKey, sc.Name, sc.NewInvestmentMinor, sc.ExtraDebtRepayMinor, sc.Notes, sc.SortOrder); err != nil {
			return review.NextYearPlan{}, err
		}
	}
	plan.Scenarios = scenarios
	return plan, nil
}

func buildDefaultScenarios(planID, currency string, baseSum review.YearSummary, expIncome, livExp *int64, regDebt int64) []review.PlanScenario {
	baseInvest := defaultInvestMinor(currency, baseSum, expIncome, livExp, regDebt)
	lowInvest := baseInvest / 3
	highInvest := (baseInvest * 3) / 2

	scenarios := []review.PlanScenario{
		{
			ID:                 newID(),
			PlanID:             planID,
			PresetKey:          review.PlanPresetBaseline,
			Name:               "按现有计划",
			NewInvestmentMinor: baseInvest,
			Notes:              "维持当前定投或配置节奏",
			SortOrder:          0,
		},
		{
			ID:                 newID(),
			PlanID:             planID,
			PresetKey:          review.PlanPresetMoreCash,
			Name:               "增加现金储备",
			NewInvestmentMinor: lowInvest,
			Notes:              "放缓新增投资，优先抬高安全现金垫",
			SortOrder:          1,
		},
		{
			ID:                 newID(),
			PlanID:             planID,
			PresetKey:          review.PlanPresetMoreInvest,
			Name:               "增加长期投资",
			NewInvestmentMinor: highInvest,
			Notes:              "将更多新增结余投入长期资产",
			SortOrder:          2,
		},
	}

	if baseSum.TotalLiabilitiesMinor > 0 {
		scenarios = append(scenarios, review.PlanScenario{
			ID:                  newID(),
			PlanID:              planID,
			PresetKey:           review.PlanPresetEarlyRepay,
			Name:                "提前还款",
			NewInvestmentMinor:  baseInvest,
			ExtraDebtRepayMinor: defaultExtraRepayMinor(currency, baseSum.TotalLiabilitiesMinor),
			Notes:               "在保持部分配置的同时提前归还贷款本金",
			SortOrder:           3,
		})
	}
	return scenarios
}

func (s *Store) getPlanByBaseYearLocked(ctx context.Context, baseYear int) (review.NextYearPlan, error) {
	return getPlanByBaseYearQuery(ctx, s.db, baseYear)
}

func getPlanByBaseYearQuery(ctx context.Context, q queryRower, baseYear int) (review.NextYearPlan, error) {
	var p review.NextYearPlan
	var openOver int
	var expInc, livExp sql.NullInt64
	var selID, savedAt sql.NullString
	err := q.QueryRowContext(ctx, `
		SELECT id, base_year, target_year, base_version_id, report_currency,
		       opening_cash_minor, opening_cash_overridden, expected_income_minor, living_and_insurance_minor,
		       regular_debt_service_minor, one_off_expense_minor, income_stress_drop_minor,
		       selected_scenario_id, decision_reason, agent_preference_note, saved_at, created_at, updated_at
		FROM next_year_plans WHERE base_year = ?
	`, baseYear).Scan(
		&p.ID, &p.BaseYear, &p.TargetYear, &p.BaseVersionID, &p.ReportCurrency,
		&p.OpeningCashMinor, &openOver, &expInc, &livExp,
		&p.RegularDebtServiceMinor, &p.OneOffExpenseMinor, &p.IncomeStressDropMinor,
		&selID, &p.DecisionReason, &p.AgentPreferenceNote, &savedAt, &p.CreatedAt, &p.UpdatedAt,
	)
	if err != nil {
		if errors.Is(err, sql.ErrNoRows) {
			return p, ErrNotFound
		}
		return p, err
	}
	p.OpeningCashOverridden = openOver != 0
	if expInc.Valid {
		v := expInc.Int64
		p.ExpectedIncomeMinor = &v
	}
	if livExp.Valid {
		v := livExp.Int64
		p.LivingAndInsuranceMinor = &v
	}
	if selID.Valid {
		v := selID.String
		p.SelectedScenarioID = &v
	}
	if savedAt.Valid {
		v := savedAt.String
		p.SavedAt = &v
	}
	scenarios, err := listScenariosQuery(ctx, q, p.ID)
	if err != nil {
		return p, err
	}
	p.Scenarios = scenarios
	return p, nil
}

func (s *Store) getPlanByTargetYearLocked(ctx context.Context, targetYear int) (*review.NextYearPlan, error) {
	var baseYear int
	err := s.db.QueryRowContext(ctx, `
		SELECT base_year FROM next_year_plans
		WHERE target_year = ? AND selected_scenario_id IS NOT NULL
		ORDER BY base_year DESC LIMIT 1
	`, targetYear).Scan(&baseYear)
	if err != nil {
		if errors.Is(err, sql.ErrNoRows) {
			return nil, nil
		}
		return nil, err
	}
	p, err := s.getPlanByBaseYearLocked(ctx, baseYear)
	if err != nil {
		return nil, err
	}
	return &p, nil
}

func listScenariosQuery(ctx context.Context, q queryRower, planID string) ([]review.PlanScenario, error) {
	rows, err := q.QueryContext(ctx, `
		SELECT id, plan_id, preset_key, name, new_investment_minor, extra_debt_repay_minor, one_off_override_minor, notes, sort_order
		FROM plan_scenarios WHERE plan_id = ? ORDER BY sort_order ASC, id ASC
	`, planID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()

	out := make([]review.PlanScenario, 0)
	for rows.Next() {
		var sc review.PlanScenario
		var oneOff sql.NullInt64
		if err := rows.Scan(&sc.ID, &sc.PlanID, &sc.PresetKey, &sc.Name, &sc.NewInvestmentMinor, &sc.ExtraDebtRepayMinor, &oneOff, &sc.Notes, &sc.SortOrder); err != nil {
			return nil, err
		}
		if oneOff.Valid {
			v := oneOff.Int64
			sc.OneOffOverrideMinor = &v
		}
		out = append(out, sc)
	}
	return out, rows.Err()
}

func hasPreset(list []review.PlanScenario, key string) bool {
	for _, s := range list {
		if s.PresetKey == key {
			return true
		}
	}
	return false
}

func minInt64(a, b int64) int64 {
	if a < b {
		return a
	}
	return b
}
