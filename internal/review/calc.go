package review

import (
	"fmt"
	"sort"
	"strings"
)

// BuildFXMap maps "FROM->TO" to FXRate.
func BuildFXMap(rates []FXRate) map[string]FXRate {
	m := make(map[string]FXRate, len(rates))
	for _, r := range rates {
		key := NormalizeCurrency(r.FromCurrency) + "->" + NormalizeCurrency(r.ToCurrency)
		m[key] = r
	}
	return m
}

// ResolveBalanceConversions enriches BalanceItems with converted amounts, FX metadata, and missing-FX flags.
// For archived versions with frozen conversion values, frozen values are preserved as authoritative.
func ResolveBalanceConversions(version ArchiveVersion, items []BalanceItem, fxRates []FXRate) []BalanceItem {
	return ResolveBalanceConversionsTo(version, items, fxRates, version.ReportCurrency)
}

// ResolveBalanceConversionsTo converts BalanceItems to targetCurrency.
// Frozen conversion values are only reused when targetCurrency matches the archived version's own ReportCurrency.
func ResolveBalanceConversionsTo(version ArchiveVersion, items []BalanceItem, fxRates []FXRate, targetCurrency string) []BalanceItem {
	fxMap := BuildFXMap(fxRates)
	origReportCurr := NormalizeCurrency(version.ReportCurrency)
	reportCurr := NormalizeCurrency(targetCurrency)
	if reportCurr == "" {
		reportCurr = origReportCurr
	}
	canUseFrozen := version.Status == StatusArchived && reportCurr == origReportCurr
	out := make([]BalanceItem, len(items))

	for i, it := range items {
		it.Currency = NormalizeCurrency(it.Currency)
		it.ConvertedMinor = nil
		it.FXRateMicro = nil
		it.FXRateDate = ""
		it.FXRateSource = ""
		it.MissingFX = false

		if canUseFrozen && it.FrozenConvertedMinor != nil {
			val := *it.FrozenConvertedMinor
			it.ConvertedMinor = &val
			if it.FrozenFXRateMicro != nil {
				rate := *it.FrozenFXRateMicro
				it.FXRateMicro = &rate
			}
			if r, ok := fxMap[it.Currency+"->"+reportCurr]; ok {
				it.FXRateDate = r.RateDate
				it.FXRateSource = r.Source
			}
			out[i] = it
			continue
		}

		if it.Currency == reportCurr {
			val := it.AmountMinor
			one := RateScale
			it.ConvertedMinor = &val
			it.FXRateMicro = &one
			out[i] = it
			continue
		}

		if r, ok := fxMap[it.Currency+"->"+reportCurr]; ok && r.RateMicro > 0 {
			conv, err := ConvertMinor(it.AmountMinor, it.Currency, reportCurr, r.RateMicro)
			if err == nil {
				rate := r.RateMicro
				it.ConvertedMinor = &conv
				it.FXRateMicro = &rate
				it.FXRateDate = r.RateDate
				it.FXRateSource = r.Source
			} else {
				it.MissingFX = true
			}
		} else {
			it.MissingFX = true
		}
		out[i] = it
	}
	return out
}

// ResolveCashflowConversions enriches CashflowItems with converted amounts and FX metadata.
func ResolveCashflowConversions(version ArchiveVersion, items []CashflowItem, fxRates []FXRate) []CashflowItem {
	return ResolveCashflowConversionsTo(version, items, fxRates, version.ReportCurrency)
}

// ResolveCashflowConversionsTo converts CashflowItems to targetCurrency, only reusing frozen amounts when currency matches.
func ResolveCashflowConversionsTo(version ArchiveVersion, items []CashflowItem, fxRates []FXRate, targetCurrency string) []CashflowItem {
	fxMap := BuildFXMap(fxRates)
	origReportCurr := NormalizeCurrency(version.ReportCurrency)
	reportCurr := NormalizeCurrency(targetCurrency)
	if reportCurr == "" {
		reportCurr = origReportCurr
	}
	canUseFrozen := version.Status == StatusArchived && reportCurr == origReportCurr
	out := make([]CashflowItem, len(items))

	for i, it := range items {
		it.Currency = NormalizeCurrency(it.Currency)
		it.ConvertedMinor = nil
		it.FXRateMicro = nil
		it.FXRateDate = ""
		it.FXRateSource = ""
		it.MissingFX = false

		if canUseFrozen && it.FrozenConvertedMinor != nil {
			val := *it.FrozenConvertedMinor
			it.ConvertedMinor = &val
			if it.FrozenFXRateMicro != nil {
				rate := *it.FrozenFXRateMicro
				it.FXRateMicro = &rate
			}
			if r, ok := fxMap[it.Currency+"->"+reportCurr]; ok {
				it.FXRateDate = r.RateDate
				it.FXRateSource = r.Source
			}
			out[i] = it
			continue
		}

		if it.Currency == reportCurr {
			val := it.AmountMinor
			one := RateScale
			it.ConvertedMinor = &val
			it.FXRateMicro = &one
			out[i] = it
			continue
		}

		if r, ok := fxMap[it.Currency+"->"+reportCurr]; ok && r.RateMicro > 0 {
			conv, err := ConvertMinor(it.AmountMinor, it.Currency, reportCurr, r.RateMicro)
			if err == nil {
				rate := r.RateMicro
				it.ConvertedMinor = &conv
				it.FXRateMicro = &rate
				it.FXRateDate = r.RateDate
				it.FXRateSource = r.Source
			} else {
				it.MissingFX = true
			}
		} else {
			it.MissingFX = true
		}
		out[i] = it
	}
	return out
}

// EffectiveIncludedBalances returns which balance items participate in totals,
// enforcing parent-child anti-double-counting (if a parent has children, parent is excluded from totals)
// and collecting any parent-child overflow warnings.
func EffectiveIncludedBalances(items []BalanceItem) ([]BalanceItem, []DataWarning) {
	hasChildren := make(map[string]bool)
	childrenByParent := make(map[string][]BalanceItem)
	for _, it := range items {
		if it.ParentItemID != nil && *it.ParentItemID != "" {
			hasChildren[*it.ParentItemID] = true
			childrenByParent[*it.ParentItemID] = append(childrenByParent[*it.ParentItemID], it)
		}
	}

	var warnings []DataWarning
	out := make([]BalanceItem, len(items))
	for i, it := range items {
		if hasChildren[it.ID] {
			it.IncludeInTotal = false
			// Check if explicit children exceed parent stated total (same currency)
			var childSum int64
			sameCurr := true
			for _, ch := range childrenByParent[it.ID] {
				if NormalizeCurrency(ch.Currency) != NormalizeCurrency(it.Currency) {
					sameCurr = false
					break
				}
				if !ch.IsUnclassified {
					childSum += ch.AmountMinor
				}
			}
			if sameCurr && childSum > it.AmountMinor {
				warnings = append(warnings, DataWarning{
					Code:     "parent_child_overflow",
					Severity: "warning",
					Message:  fmt.Sprintf("「%s」分项之和（%s %s）超过所记总额（%s %s），已按分项汇总，请核对。", it.DisplayName, FormatMinorPlain(childSum, it.Currency), it.Currency, FormatMinorPlain(it.AmountMinor, it.Currency), it.Currency),
				})
			}
		}
		out[i] = it
	}
	return out, warnings
}

// ComputeYearSummary computes the complete Annual Review summary for a year snapshot,
// optionally compared against the nearest prior year's snapshot.
func ComputeYearSummary(
	version ArchiveVersion,
	rawBalances []BalanceItem,
	rawCashflows []CashflowItem,
	fxRates []FXRate,
	priorVersion *ArchiveVersion,
	priorRawBalances []BalanceItem,
	priorFXRates []FXRate,
) (YearSummary, []BalanceItem, []CashflowItem) {
	reportCurr := NormalizeCurrency(version.ReportCurrency)
	resolvedBalances := ResolveBalanceConversions(version, rawBalances, fxRates)
	balances, hierarchyWarnings := EffectiveIncludedBalances(resolvedBalances)
	cashflows := ResolveCashflowConversions(version, rawCashflows, fxRates)

	summary := YearSummary{
		Year:           version.Year,
		VersionID:      version.ID,
		VersionNo:      version.VersionNo,
		ArchiveDate:    version.ArchiveDate,
		DailySeq:       version.DailySeq,
		VersionLabel:   version.DisplayLabel(),
		Status:         version.Status,
		ReportCurrency: reportCurr,
		Categories:     make([]CategorySubtotal, 0),
		Warnings:       append([]DataWarning{}, hierarchyWarnings...),
	}

	missingFXSet := make(map[string]bool)
	catMap := make(map[string]*CategorySubtotal)

	for _, b := range balances {
		if !b.IncludeInTotal {
			continue
		}
		summary.HasBalances = true
		if b.IsEstimated {
			summary.EstimatedCount++
		}
		if b.IsUnclassified || b.Category == CatUnclassified {
			summary.UnclassifiedCount++
		}
		if b.CarriedFromYear != nil && b.ConfirmedAt == nil {
			summary.UnconfirmedCarryOverCount++
		}

		catKey := b.Category
		if catKey == "" {
			if b.ItemType == ItemTypeLiability {
				catKey = CatDebt
			} else {
				catKey = CatOtherAsset
			}
		}
		sub, ok := catMap[catKey]
		if !ok {
			sub = &CategorySubtotal{
				Category: catKey,
				Label:    CategoryLabel(catKey),
				ItemType: b.ItemType,
			}
			catMap[catKey] = sub
		}
		sub.ItemCount++
		if b.IsEstimated {
			sub.HasEstimated = true
		}

		if b.MissingFX || b.ConvertedMinor == nil {
			missingFXSet[b.Currency] = true
			sub.HasMissingFX = true
			continue
		}

		val := *b.ConvertedMinor
		sub.TotalMinor += val
		if b.ItemType == ItemTypeLiability {
			summary.TotalLiabilitiesMinor += val
		} else {
			summary.TotalAssetsMinor += val
			if b.Category == CatCash {
				summary.TotalCashMinor += val
				// Strictly distinguish confirmed cash from unconfirmed carry-over references
				if b.CarriedFromYear == nil || b.ConfirmedAt != nil {
					summary.ConfirmedCashMinor += val
				}
			}
		}
	}

	summary.NetWorthMinor = summary.TotalAssetsMinor - summary.TotalLiabilitiesMinor

	// Order categories nicely
	catOrder := []string{CatCash, CatStock, CatFund, CatOtherAsset, CatUnclassified, CatDebt}
	seenCat := make(map[string]bool)
	for _, k := range catOrder {
		if sub, ok := catMap[k]; ok {
			summary.Categories = append(summary.Categories, *sub)
			seenCat[k] = true
		}
	}
	var extraCats []string
	for k := range catMap {
		if !seenCat[k] {
			extraCats = append(extraCats, k)
		}
	}
	sort.Strings(extraCats)
	for _, k := range extraCats {
		summary.Categories = append(summary.Categories, *catMap[k])
	}

	// Savings summary
	fxMap := BuildFXMap(fxRates)
	savings := SavingsSummary{Status: "unknown"}

	hasSelfReported := version.SelfReportedSavingsMinor != nil
	if hasSelfReported {
		rawVal := *version.SelfReportedSavingsMinor
		selfCurr := NormalizeCurrency(version.SelfReportedSavingsCurrency)
		savings.SelfReportedRawMinor = &rawVal
		savings.SelfReportedCurrency = selfCurr
		savings.SelfReportedEstimated = version.SelfReportedSavingsEstimated
		savings.SelfReportedSource = version.SelfReportedSavingsSource

		if selfCurr == reportCurr {
			conv := rawVal
			savings.SelfReportedMinor = &conv
		} else if r, ok := fxMap[selfCurr+"->"+reportCurr]; ok && r.RateMicro > 0 {
			if conv, err := ConvertMinor(rawVal, selfCurr, reportCurr, r.RateMicro); err == nil {
				savings.SelfReportedMinor = &conv
			} else {
				savings.SelfReportedMissingFX = true
				missingFXSet[selfCurr] = true
			}
		} else {
			savings.SelfReportedMissingFX = true
			missingFXSet[selfCurr] = true
		}
	}

	for _, cf := range cashflows {
		if !cf.IncludeInTotal {
			continue
		}
		if cf.MissingFX || cf.ConvertedMinor == nil {
			missingFXSet[cf.Currency] = true
			if cf.Direction == DirIncome || cf.Direction == DirExpense {
				savings.DerivedPartial = true
			}
			continue
		}
		val := *cf.ConvertedMinor
		switch cf.Direction {
		case DirIncome:
			savings.TotalIncomeMinor += val
			savings.HasIncome = true
		case DirExpense:
			savings.TotalExpenseMinor += val
			savings.HasExpense = true
			name := cf.Name
			if name == "" {
				name = CategoryLabel(cf.Category)
			}
			savings.IncludedExpenseNames = append(savings.IncludedExpenseNames, name)
		case DirAllocation:
			savings.TotalAllocationMinor += val
		}
	}

	// Only derive annual savings when both income and expense sides are provided.
	// Entering only expenses (e.g., mortgage) without income must NOT show a misleading negative savings figure.
	hasDerivedSavings := false
	if savings.HasIncome && savings.HasExpense {
		derived := savings.TotalIncomeMinor - savings.TotalExpenseMinor
		savings.DerivedMinor = &derived
		hasDerivedSavings = true
	} else if savings.HasExpense && !savings.HasIncome {
		savings.DerivedMissingSide = "income"
	} else if savings.HasIncome && !savings.HasExpense {
		savings.DerivedMissingSide = "expense"
	}

	switch {
	case hasSelfReported && hasDerivedSavings:
		savings.Status = "both"
	case hasSelfReported:
		savings.Status = "self_reported"
	case hasDerivedSavings:
		savings.Status = "derived"
	default:
		savings.Status = "unknown"
	}
	summary.Savings = savings

	// Warnings & Partial flag
	if len(missingFXSet) > 0 {
		for c := range missingFXSet {
			summary.MissingFXCurrencies = append(summary.MissingFXCurrencies, c)
		}
		sort.Strings(summary.MissingFXCurrencies)
		summary.IsPartial = true
		summary.Warnings = append(summary.Warnings, DataWarning{
			Code:     "missing_fx",
			Severity: "warning",
			Message:  fmt.Sprintf("缺少 %s 折算 %s 的汇率，相关外币暂未计入汇总（当前净资产为已知部分）。", strings.Join(summary.MissingFXCurrencies, "、"), reportCurr),
			Details:  summary.MissingFXCurrencies,
		})
	}
	if summary.UnclassifiedCount > 0 {
		summary.IsPartial = true
		summary.Warnings = append(summary.Warnings, DataWarning{
			Code:     "unclassified_items",
			Severity: "info",
			Message:  fmt.Sprintf("有 %d 项「未分类」余项待补充细分，总额已计入净资产且未重复加总。", summary.UnclassifiedCount),
		})
	}
	if summary.UnconfirmedCarryOverCount > 0 {
		summary.IsPartial = true
		summary.Warnings = append(summary.Warnings, DataWarning{
			Code:     "unconfirmed_carry_over",
			Severity: "info",
			Message:  fmt.Sprintf("有 %d 项沿用上年参考余额尚未确认，可一键沿用或逐项更新。", summary.UnconfirmedCarryOverCount),
		})
	}

	// YoY Comparison
	if priorVersion != nil {
		priorResolved := ResolveBalanceConversions(*priorVersion, priorRawBalances, priorFXRates)
		priorBalances, _ := EffectiveIncludedBalances(priorResolved)
		summary.YoY = computeYoYComparison(version, balances, *priorVersion, priorBalances)
	}

	return summary, balances, cashflows
}

func dateRangeString(items []BalanceItem) string {
	var minD, maxD string
	for _, it := range items {
		if !it.IncludeInTotal || it.ValuationDate == "" {
			continue
		}
		if minD == "" || it.ValuationDate < minD {
			minD = it.ValuationDate
		}
		if maxD == "" || it.ValuationDate > maxD {
			maxD = it.ValuationDate
		}
	}
	if minD == "" {
		return ""
	}
	if minD == maxD {
		return minD
	}
	return minD + " ~ " + maxD
}

func computeYoYComparison(currVer ArchiveVersion, currBalances []BalanceItem, priorVer ArchiveVersion, priorBalances []BalanceItem) YoYComparison {
	yoy := YoYComparison{
		HasPrior:          true,
		PriorYear:         priorVer.Year,
		PriorVersionNo:    priorVer.VersionNo,
		PriorVersionLabel: priorVer.DisplayLabel(),
		PriorDateRange:    dateRangeString(priorBalances),
		CurrentDateRange:  dateRangeString(currBalances),
	}

	currCurr := NormalizeCurrency(currVer.ReportCurrency)
	priorCurr := NormalizeCurrency(priorVer.ReportCurrency)

	// Aggregate by account_id for scope comparability check
	currByAcc := make(map[string]int64)
	currAccName := make(map[string]string)
	var currTotal int64
	currMissingFX := false
	currHasItems := false

	for _, b := range currBalances {
		if !b.IncludeInTotal {
			continue
		}
		currHasItems = true
		if b.MissingFX || b.ConvertedMinor == nil {
			currMissingFX = true
			continue
		}
		signed := *b.ConvertedMinor
		if b.ItemType == ItemTypeLiability {
			signed = -signed
		}
		currTotal += signed
		currByAcc[b.AccountID] += signed
		if currAccName[b.AccountID] == "" {
			currAccName[b.AccountID] = b.DisplayName
		}
	}

	priorByAcc := make(map[string]int64)
	priorAccName := make(map[string]string)
	var priorTotal int64
	priorMissingFX := false
	priorHasItems := false

	for _, b := range priorBalances {
		if !b.IncludeInTotal {
			continue
		}
		priorHasItems = true
		if b.MissingFX || b.ConvertedMinor == nil {
			priorMissingFX = true
			continue
		}
		signed := *b.ConvertedMinor
		if b.ItemType == ItemTypeLiability {
			signed = -signed
		}
		priorTotal += signed
		priorByAcc[b.AccountID] += signed
		if priorAccName[b.AccountID] == "" {
			priorAccName[b.AccountID] = b.DisplayName
		}
	}

	if priorHasItems {
		pt := priorTotal
		yoy.PriorNetWorthMinor = &pt
	}

	if !currHasItems || !priorHasItems {
		yoy.Comparable = false
		yoy.IncomparableReason = "当前或对比年度尚无有效资产余额，暂不计算同比变化。"
		return yoy
	}

	if currCurr != priorCurr {
		yoy.Comparable = false
		yoy.IncomparableReason = fmt.Sprintf("报告币种不同（%d 年为 %s，%d 年为 %s），暂不给出可比增减。", priorVer.Year, priorCurr, currVer.Year, currCurr)
		return yoy
	}

	if currMissingFX || priorMissingFX {
		yoy.Comparable = false
		yoy.IncomparableReason = "存在缺少汇率的外币项目，折算资料不完整，暂停给出可比增减。"
		return yoy
	}

	// Report currencies match and FX is complete -> book-level delta is well-defined
	rawDelta := currTotal - priorTotal
	yoy.RawDeltaMinor = &rawDelta
	if priorTotal != 0 {
		rawPct := (float64(rawDelta) / float64(absInt64(priorTotal))) * 100.0
		yoy.RawDeltaPercent = &rawPct
	}

	// Check scope differences by stable AccountID
	var missingPrior []string
	var addedCurr []string
	var sameScopeCurr, sameScopePrior int64
	sameCount := 0

	for accID, priorVal := range priorByAcc {
		if currVal, ok := currByAcc[accID]; ok {
			sameScopeCurr += currVal
			sameScopePrior += priorVal
			sameCount++
		} else if priorVal != 0 {
			missingPrior = append(missingPrior, priorAccName[accID])
		}
	}
	for accID, currVal := range currByAcc {
		if _, ok := priorByAcc[accID]; !ok && currVal != 0 {
			addedCurr = append(addedCurr, currAccName[accID])
		}
	}
	sort.Strings(missingPrior)
	sort.Strings(addedCurr)

	if sameCount > 0 {
		ssd := sameScopeCurr - sameScopePrior
		yoy.SameScopeDeltaMinor = &ssd
		yoy.SameScopeAccountCount = sameCount
		if sameScopePrior != 0 {
			ssPct := (float64(ssd) / float64(absInt64(sameScopePrior))) * 100.0
			yoy.SameScopeDeltaPercent = &ssPct
		}
	}

	if len(missingPrior) > 0 || len(addedCurr) > 0 {
		yoy.Comparable = false
		yoy.ScopeChanged = true
		yoy.MissingPriorAccounts = missingPrior
		yoy.AddedCurrentAccounts = addedCurr
		var parts []string
		if len(missingPrior) > 0 {
			parts = append(parts, fmt.Sprintf("本年未见上年账户（%s）", strings.Join(missingPrior, "、")))
		}
		if len(addedCurr) > 0 {
			parts = append(parts, fmt.Sprintf("本年新增账户（%s）", strings.Join(addedCurr, "、")))
		}
		yoy.IncomparableReason = "账户清单较上年有变动（" + strings.Join(parts, "；") + "）；以下同时展示账面全口径变化与共同账户同口径变化。"
		return yoy
	}

	delta := currTotal - priorTotal
	yoy.Comparable = true
	yoy.DeltaMinor = &delta
	if priorTotal != 0 {
		pct := (float64(delta) / float64(absInt64(priorTotal))) * 100.0
		yoy.DeltaPercent = &pct
	}
	return yoy
}

func absInt64(v int64) int64 {
	if v < 0 {
		return -v
	}
	return v
}

// ComputePlan evaluates all next-year scenarios using the exact cashflow formula:
// projected_ending_cash = opening_cash + (expected_income - stress_drop) - living_and_insurance - regular_debt - one_off - new_investment - extra_debt_repay
func ComputePlan(plan NextYearPlan, baseSummary YearSummary) PlanCalculation {
	calc := PlanCalculation{
		Plan:                   plan,
		BaseYearStatus:         baseSummary.Status,
		BaseVersionNo:          baseSummary.VersionNo,
		BaseVersionLabel:       baseSummary.VersionLabel,
		BaseConfirmedCashMinor: baseSummary.ConfirmedCashMinor,
		HasLiabilities:         baseSummary.TotalLiabilitiesMinor > 0,
		TotalLiabilitiesMinor:  baseSummary.TotalLiabilitiesMinor,
		Ready:                  true,
	}

	if plan.ExpectedIncomeMinor == nil {
		calc.Ready = false
		calc.MissingFields = append(calc.MissingFields, "预计到手收入")
	}
	if plan.LivingAndInsuranceMinor == nil {
		calc.Ready = false
		calc.MissingFields = append(calc.MissingFields, "生活费及保费等现金支出")
	}

	var effIncome int64
	var preAlloc int64
	if calc.Ready {
		effIncome = *plan.ExpectedIncomeMinor - plan.IncomeStressDropMinor
		calc.EffectiveIncomeMinor = &effIncome
		preAlloc = plan.OpeningCashMinor + effIncome - *plan.LivingAndInsuranceMinor - plan.RegularDebtServiceMinor - plan.OneOffExpenseMinor
		calc.PreAllocationCashMinor = &preAlloc
	}

	calc.Scenarios = make([]ScenarioCalculation, len(plan.Scenarios))
	for i, sc := range plan.Scenarios {
		oneOff := plan.OneOffExpenseMinor
		if sc.OneOffOverrideMinor != nil {
			oneOff = *sc.OneOffOverrideMinor
		}
		scCalc := ScenarioCalculation{
			Scenario:             sc,
			EffectiveOneOffMinor: oneOff,
			StressImpactMinor:    -plan.IncomeStressDropMinor,
			DebtPrincipalReduced: sc.ExtraDebtRepayMinor,
		}
		if sc.ExtraDebtRepayMinor > 0 {
			scCalc.DebtNote = "仅反映现金流出与本金减少；未来月供或利息节省需具体还款规则支持。"
		}
		if calc.Ready {
			scPreAlloc := plan.OpeningCashMinor + effIncome - *plan.LivingAndInsuranceMinor - plan.RegularDebtServiceMinor - oneOff
			ending := scPreAlloc - sc.NewInvestmentMinor - sc.ExtraDebtRepayMinor
			baseEnding := plan.OpeningCashMinor + *plan.ExpectedIncomeMinor - *plan.LivingAndInsuranceMinor - plan.RegularDebtServiceMinor - oneOff - sc.NewInvestmentMinor - sc.ExtraDebtRepayMinor
			scCalc.PreAllocationCashMinor = &scPreAlloc
			scCalc.ProjectedEndingCashMinor = &ending
			scCalc.BaselineEndingCashMinor = &baseEnding
		}
		calc.Scenarios[i] = scCalc
	}

	return calc
}

// ComputePriorPlanComparison builds a side-by-side summary comparing a plan saved in a prior year
// targeting `actualSummary.Year` against the current year's actual results.
func ComputePriorPlanComparison(priorPlan NextYearPlan, priorBaseSummary YearSummary, actualSummary YearSummary) *PriorPlanComparison {
	if priorPlan.SelectedScenarioID == nil || *priorPlan.SelectedScenarioID == "" {
		return nil
	}
	planCalc := ComputePlan(priorPlan, priorBaseSummary)
	var chosen *ScenarioCalculation
	for i := range planCalc.Scenarios {
		if planCalc.Scenarios[i].Scenario.ID == *priorPlan.SelectedScenarioID {
			chosen = &planCalc.Scenarios[i]
			break
		}
	}
	if chosen == nil {
		return nil
	}
	savedAt := ""
	if priorPlan.SavedAt != nil {
		savedAt = *priorPlan.SavedAt
	}
	planCurr := NormalizeCurrency(priorPlan.ReportCurrency)
	actualCurr := NormalizeCurrency(actualSummary.ReportCurrency)

	var plannedTotalExp *int64
	if priorPlan.LivingAndInsuranceMinor != nil {
		tot := *priorPlan.LivingAndInsuranceMinor + priorPlan.RegularDebtServiceMinor + chosen.EffectiveOneOffMinor
		plannedTotalExp = &tot
	}

	// Compare actual ending cash against the unstressed baseline projection by default,
	// while preserving the stressed projection separately if a stress assumption was saved.
	baselineCash := chosen.BaselineEndingCashMinor
	if baselineCash == nil {
		baselineCash = chosen.ProjectedEndingCashMinor
	}
	var stressedCash *int64
	if priorPlan.IncomeStressDropMinor > 0 {
		stressedCash = chosen.ProjectedEndingCashMinor
	}

	actualCash := actualSummary.ConfirmedCashMinor
	if actualCash == 0 && actualSummary.TotalCashMinor > 0 {
		actualCash = actualSummary.TotalCashMinor
	}

	return &PriorPlanComparison{
		PlanYear:                       priorPlan.BaseYear,
		TargetYear:                     priorPlan.TargetYear,
		SelectedScenarioName:           chosen.Scenario.Name,
		DecisionReason:                 priorPlan.DecisionReason,
		SavedAt:                        savedAt,
		PlannedIncomeMinor:             priorPlan.ExpectedIncomeMinor,
		PlannedLivingExpenseMinor:      priorPlan.LivingAndInsuranceMinor,
		PlannedRegularDebtMinor:        priorPlan.RegularDebtServiceMinor,
		PlannedOneOffMinor:             chosen.EffectiveOneOffMinor,
		PlannedTotalExpenseMinor:       plannedTotalExp,
		PlannedStressDropMinor:         priorPlan.IncomeStressDropMinor,
		PlannedNewInvestmentMinor:      chosen.Scenario.NewInvestmentMinor,
		PlannedExtraDebtMinor:          chosen.Scenario.ExtraDebtRepayMinor,
		PlannedEndingCashMinor:         baselineCash,
		PlannedStressedEndingCashMinor: stressedCash,
		ActualEndingCashMinor:          actualCash,
		ActualIncomeMinor:              actualSummary.Savings.TotalIncomeMinor,
		ActualExpenseMinor:             actualSummary.Savings.TotalExpenseMinor,
		ActualAllocationMinor:          actualSummary.Savings.TotalAllocationMinor,
		PlanCurrency:                   planCurr,
		ReportCurrency:                 actualCurr,
		CurrencyMismatch:               planCurr != actualCurr,
	}
}
