package review

import (
	"fmt"
	"sort"
	"strconv"
	"strings"
)

// ComputePivot aggregates one or more annual datasets into a configurable pivot matrix.
// Uses the exact same FX conversion and parent-child anti-double-counting logic as ComputeYearSummary.
func ComputePivot(req PivotRequest, datasets []YearDataset) PivotResult {
	if req.Metric == "" {
		req.Metric = "asset"
	}
	if req.RowDim == "" {
		req.RowDim = "platform"
	}
	if req.ColDim == "" {
		req.ColDim = "category"
	}
	if req.ValueMode == "" {
		req.ValueMode = "converted"
	}

	reportCurr := NormalizeCurrency(req.ReportCurrency)
	if req.ReportCurrency == "" && len(datasets) > 0 {
		reportCurr = NormalizeCurrency(datasets[len(datasets)-1].Version.ReportCurrency)
	}

	yearFilter := make(map[int]bool, len(req.Years))
	for _, y := range req.Years {
		yearFilter[y] = true
	}
	currFilter := make(map[string]bool, len(req.Currencies))
	for _, c := range req.Currencies {
		currFilter[NormalizeCurrency(c)] = true
	}

	isBalanceMetric := req.Metric == "asset" || req.Metric == "liability" || req.Metric == "net_worth"
	showRowTotals := true
	noCrossYearNote := ""
	multiYearSplitApplied := false

	// Count distinct years and distinct report currencies actually included after yearFilter
	includedYearSet := make(map[int]bool)
	includedReportCurrSet := make(map[string]bool)
	for _, ds := range datasets {
		if len(yearFilter) > 0 && !yearFilter[ds.Version.Year] {
			continue
		}
		includedYearSet[ds.Version.Year] = true
		includedReportCurrSet[NormalizeCurrency(ds.Version.ReportCurrency)] = true
	}
	multiYear := len(includedYearSet) > 1
	mixedReportCurrencies := req.ReportCurrency == "" && req.ValueMode == "converted" && len(includedReportCurrSet) > 1
	mixedCurrencyNote := ""

	// Spec rule: "跨年看余额时，每年独立小计，关闭跨年份余额总和。"
	if req.ColDim == "year" && isBalanceMetric {
		showRowTotals = false
		noCrossYearNote = "跨年查看时点余额时，各年度独立小计，不进行跨年份余额横向加总。"
	}
	// Hard financial invariant: NEVER sum point-in-time balances across multiple years into the same cell!
	if isBalanceMetric && req.ColDim != "year" && multiYear {
		multiYearSplitApplied = true
		showRowTotals = false
		noCrossYearNote = "当前选中了多个年度，时点余额不可跨年叠加，已自动按年度分列并关闭横向加总。"
	}
	// Hard financial invariant: NEVER sum heterogeneous report currencies across years when no unified target currency is specified!
	if mixedReportCurrencies {
		showRowTotals = false
		var currs []string
		for c := range includedReportCurrSet {
			currs = append(currs, c)
		}
		sort.Strings(currs)
		mixedCurrencyNote = fmt.Sprintf("所选年度采用了不同的报告币种（%s），已按各自币种分列并关闭跨币种横向加总；如需统一折算，请在上方指定目标报告币种。", strings.Join(currs, "、"))
	}
	// Spec rule: "原币视图按币种分栏" -> cannot sum heterogeneous currencies across columns into a single row total.
	if req.ValueMode == "original" && req.ColDim == "currency" {
		showRowTotals = false
	}

	type accum struct {
		hasAmount    bool
		amountMinor  int64
		currency     string
		itemCount    int
		hasEstimated bool
		hasMissingFX bool
		unconverted  map[string]int64
		items        []PivotDrillItem
	}

	addToAccum := func(a *accum, amt *int64, rawMinor int64, rawCurr string, dispCurr string, isEst bool, missingFX bool, drill PivotDrillItem) {
		a.itemCount++
		if isEst {
			a.hasEstimated = true
		}
		if a.currency == "" {
			a.currency = dispCurr
		}
		if missingFX || amt == nil {
			a.hasMissingFX = true
			if a.unconverted == nil {
				a.unconverted = make(map[string]int64)
			}
			a.unconverted[rawCurr] += rawMinor
		} else {
			a.hasAmount = true
			a.amountMinor += *amt
		}
		a.items = append(a.items, drill)
	}

	toPivotCell := func(colKey string, a *accum) PivotCell {
		c := PivotCell{
			ColKey:       colKey,
			Currency:     a.currency,
			ItemCount:    a.itemCount,
			HasEstimated: a.hasEstimated,
			HasMissingFX: a.hasMissingFX,
			Unconverted:  a.unconverted,
			Items:        a.items,
		}
		if a.hasAmount {
			v := a.amountMinor
			c.AmountMinor = &v
		}
		return c
	}

	colLabels := make(map[string]string)
	rowLabels := make(map[string]string)
	grid := make(map[string]map[string]*accum)
	rowTotals := make(map[string]*accum)
	colTotals := make(map[string]*accum)
	grandTotal := &accum{currency: reportCurr}
	missingFXSet := make(map[string]bool)
	hasCashflowAllocation := false

	ensureCell := func(rk, ck, dispCurr string) *accum {
		if grid[rk] == nil {
			grid[rk] = make(map[string]*accum)
		}
		if grid[rk][ck] == nil {
			grid[rk][ck] = &accum{currency: dispCurr}
		}
		return grid[rk][ck]
	}

	for _, ds := range datasets {
		if len(yearFilter) > 0 && !yearFilter[ds.Version.Year] {
			continue
		}
		ver := ds.Version
		targetCurr := NormalizeCurrency(ver.ReportCurrency)
		if req.ReportCurrency != "" {
			targetCurr = reportCurr
		}
		if isBalanceMetric {
			// Map parent account display names so child breakdown items sharing parent's AccountID
			// roll up cleanly under the parent account's readable name (never overwritten by "未分类余项").
			parentNameByID := make(map[string]string)
			for _, rawB := range ds.Balances {
				if rawB.ParentItemID == nil || *rawB.ParentItemID == "" {
					parentNameByID[rawB.ID] = rawB.DisplayName
				}
			}

			resolved := ResolveBalanceConversionsTo(ver, ds.Balances, ds.FXRates, targetCurr)
			balances, _ := EffectiveIncludedBalances(resolved)
			for _, b := range balances {
				if !b.IncludeInTotal {
					continue
				}
				if req.Metric == "asset" && b.ItemType != ItemTypeAsset {
					continue
				}
				if req.Metric == "liability" && b.ItemType != ItemTypeLiability {
					continue
				}
				if len(currFilter) > 0 && !currFilter[b.Currency] {
					continue
				}

				sign := int64(1)
				if req.Metric == "net_worth" && b.ItemType == ItemTypeLiability {
					sign = -1
				}

				rk, rLabel := balanceDimKey(req.RowDim, b, parentNameByID)
				ck, cLabel := balanceColKey(req.ColDim, ver.Year, b)
				if multiYearSplitApplied {
					yrStr := strconv.Itoa(ver.Year)
					ck = yrStr + "::" + ck
					cLabel = yrStr + " · " + cLabel
				}
				if req.ValueMode == "original" && req.ColDim != "currency" {
					// Keep original currency segregated in column key if multiple currencies exist
					ck = ck + "|" + b.Currency
					cLabel = cLabel + " (" + b.Currency + ")"
				} else if mixedReportCurrencies {
					// Keep distinct annual report currencies explicitly segregated and labeled
					if !multiYearSplitApplied && req.ColDim != "year" {
						ck = ck + "|" + targetCurr
					}
					cLabel = cLabel + " (" + targetCurr + ")"
				}

				// Avoid overwriting a clean account label with a derived remainder label
				if _, exists := rowLabels[rk]; !exists || !b.IsUnclassified {
					rowLabels[rk] = rLabel
				}
				colLabels[ck] = cLabel

				var valPtr *int64
				dispCurr := targetCurr
				missingFX := false
				if req.ValueMode == "original" {
					v := b.AmountMinor * sign
					valPtr = &v
					dispCurr = b.Currency
				} else {
					if b.MissingFX || b.ConvertedMinor == nil {
						missingFX = true
						missingFXSet[b.Currency] = true
					} else {
						v := (*b.ConvertedMinor) * sign
						valPtr = &v
					}
				}

				drill := PivotDrillItem{
					ID:             b.ID,
					Year:           ver.Year,
					Kind:           "balance",
					DisplayName:    b.DisplayName,
					Platform:       b.Platform,
					Category:       b.Category,
					Market:         b.Market,
					AmountMinor:    b.AmountMinor * sign,
					Currency:       b.Currency,
					ConvertedMinor: nil,
					FXRateMicro:    b.FXRateMicro,
					MissingFX:      b.MissingFX,
					IsEstimated:    b.IsEstimated,
					ValuationDate:  b.ValuationDate,
					CarriedFrom:    b.CarriedFromYear,
					SourceQuote:    b.SourceQuote,
				}
				if b.ConvertedMinor != nil {
					cv := (*b.ConvertedMinor) * sign
					drill.ConvertedMinor = &cv
				}

				cell := ensureCell(rk, ck, dispCurr)
				addToAccum(cell, valPtr, b.AmountMinor*sign, b.Currency, dispCurr, b.IsEstimated, missingFX, drill)

				if colTotals[ck] == nil {
					colTotals[ck] = &accum{currency: dispCurr}
				}
				addToAccum(colTotals[ck], valPtr, b.AmountMinor*sign, b.Currency, dispCurr, b.IsEstimated, missingFX, drill)

				if showRowTotals && req.ValueMode == "converted" {
					if rowTotals[rk] == nil {
						rowTotals[rk] = &accum{currency: reportCurr}
					}
					addToAccum(rowTotals[rk], valPtr, b.AmountMinor*sign, b.Currency, reportCurr, b.IsEstimated, missingFX, drill)
					addToAccum(grandTotal, valPtr, b.AmountMinor*sign, b.Currency, reportCurr, b.IsEstimated, missingFX, drill)
				}
			}
		} else {
			// Cashflow metric
			cashflows := ResolveCashflowConversionsTo(ver, ds.Cashflows, ds.FXRates, targetCurr)
			for _, cf := range cashflows {
				if !cf.IncludeInTotal {
					continue
				}
				if len(currFilter) > 0 && !currFilter[cf.Currency] {
					continue
				}
				sign := int64(1)
				if cf.Direction == DirExpense {
					sign = -1
				}
				isAllocation := cf.Direction == DirAllocation
				if isAllocation {
					hasCashflowAllocation = true
				}

				rk, rLabel := cashflowRowKey(req.RowDim, cf)
				ck, cLabel := cashflowColKey(req.ColDim, ver.Year, cf)
				if req.ValueMode == "original" && req.ColDim != "currency" {
					ck = ck + "|" + cf.Currency
					cLabel = cLabel + " (" + cf.Currency + ")"
				} else if mixedReportCurrencies {
					if req.ColDim != "year" {
						ck = ck + "|" + targetCurr
					}
					cLabel = cLabel + " (" + targetCurr + ")"
				}

				rowLabels[rk] = rLabel
				colLabels[ck] = cLabel

				var valPtr *int64
				dispCurr := targetCurr
				missingFX := false
				if req.ValueMode == "original" {
					v := cf.AmountMinor * sign
					valPtr = &v
					dispCurr = cf.Currency
				} else {
					if cf.MissingFX || cf.ConvertedMinor == nil {
						missingFX = true
						missingFXSet[cf.Currency] = true
					} else {
						v := (*cf.ConvertedMinor) * sign
						valPtr = &v
					}
				}

				drill := PivotDrillItem{
					ID:          cf.ID,
					Year:        ver.Year,
					Kind:        "cashflow",
					DisplayName: cf.Name,
					Platform:    directionLabel(cf.Direction),
					Category:    cf.Category,
					AmountMinor: cf.AmountMinor * sign,
					Currency:    cf.Currency,
					FXRateMicro: cf.FXRateMicro,
					MissingFX:   cf.MissingFX,
					IsEstimated: cf.IsEstimated,
					SourceQuote: cf.SourceQuote,
				}
				if cf.ConvertedMinor != nil {
					cv := (*cf.ConvertedMinor) * sign
					drill.ConvertedMinor = &cv
				}

				cell := ensureCell(rk, ck, dispCurr)
				addToAccum(cell, valPtr, cf.AmountMinor*sign, cf.Currency, dispCurr, cf.IsEstimated, missingFX, drill)

				// Capital allocations (buying investments / early debt principal repayment) are asset reclassifications,
				// NOT income or operating expenses — keep them out of net cashflow column/grand totals so totals remain meaningful.
				if !isAllocation {
					if colTotals[ck] == nil {
						colTotals[ck] = &accum{currency: dispCurr}
					}
					addToAccum(colTotals[ck], valPtr, cf.AmountMinor*sign, cf.Currency, dispCurr, cf.IsEstimated, missingFX, drill)
				}

				if showRowTotals && req.ValueMode == "converted" {
					if rowTotals[rk] == nil {
						rowTotals[rk] = &accum{currency: reportCurr}
					}
					addToAccum(rowTotals[rk], valPtr, cf.AmountMinor*sign, cf.Currency, reportCurr, cf.IsEstimated, missingFX, drill)
					if !isAllocation {
						addToAccum(grandTotal, valPtr, cf.AmountMinor*sign, cf.Currency, reportCurr, cf.IsEstimated, missingFX, drill)
					}
				}
			}
		}
	}

	// Build sorted columns
	colKeys := make([]string, 0, len(colLabels))
	for ck := range colLabels {
		colKeys = append(colKeys, ck)
	}
	sortPivotKeys(colKeys, req.ColDim)

	columns := make([]PivotColumn, len(colKeys))
	for i, ck := range colKeys {
		columns[i] = PivotColumn{Key: ck, Label: colLabels[ck]}
	}

	// Build sorted rows
	rowKeys := make([]string, 0, len(rowLabels))
	for rk := range rowLabels {
		rowKeys = append(rowKeys, rk)
	}
	sortPivotKeys(rowKeys, req.RowDim)

	rows := make([]PivotRow, len(rowKeys))
	for i, rk := range rowKeys {
		cellMap := make(map[string]PivotCell, len(colKeys))
		for _, ck := range colKeys {
			if a := grid[rk][ck]; a != nil {
				cellMap[ck] = toPivotCell(ck, a)
			}
		}
		var rt *PivotCell
		if showRowTotals && req.ValueMode == "converted" && rowTotals[rk] != nil {
			c := toPivotCell("_total", rowTotals[rk])
			rt = &c
		}
		rows[i] = PivotRow{
			Key:      rk,
			Label:    rowLabels[rk],
			Cells:    cellMap,
			RowTotal: rt,
		}
	}

	colTotalMap := make(map[string]PivotCell, len(colKeys))
	for _, ck := range colKeys {
		if a := colTotals[ck]; a != nil {
			colTotalMap[ck] = toPivotCell(ck, a)
		}
	}

	var gt *PivotCell
	if showRowTotals && req.ValueMode == "converted" && grandTotal.itemCount > 0 {
		c := toPivotCell("_grand_total", grandTotal)
		gt = &c
	}

	var warnings []DataWarning
	if len(missingFXSet) > 0 {
		var currs []string
		for c := range missingFXSet {
			currs = append(currs, c)
		}
		sort.Strings(currs)
		warnings = append(warnings, DataWarning{
			Code:     "missing_fx",
			Severity: "warning",
			Message:  fmt.Sprintf("透视中存在未折算外币（%s），未折算部分已单独保留原币并标识缺口。", strings.Join(currs, "、")),
			Details:  currs,
		})
	}

	allocationNote := ""
	if hasCashflowAllocation {
		allocationNote = "资金调配（买入投资/提前还本）属于资产形态转换，已单行展示，不混入列小计与净收支总计。"
	}

	return PivotResult{
		Request:               req,
		ReportCurrency:        reportCurr,
		ShowRowTotals:         showRowTotals && req.ValueMode == "converted",
		MultiYearSplitApplied: multiYearSplitApplied,
		NoCrossYearNote:       noCrossYearNote,
		MixedCurrencyNote:     mixedCurrencyNote,
		AllocationNote:        allocationNote,
		Columns:               columns,
		Rows:                  rows,
		ColTotals:             colTotalMap,
		GrandTotal:            gt,
		Warnings:              warnings,
	}
}

func balanceDimKey(dim string, b BalanceItem, parentNameByID map[string]string) (string, string) {
	switch dim {
	case "platform":
		p := strings.TrimSpace(b.Platform)
		if p == "" {
			return "_none", "未填平台"
		}
		return p, p
	case "account":
		if b.ParentItemID != nil && *b.ParentItemID != "" {
			if pName, ok := parentNameByID[*b.ParentItemID]; ok && strings.TrimSpace(pName) != "" {
				return b.AccountID, pName
			}
		}
		return b.AccountID, b.DisplayName
	case "market":
		m := strings.TrimSpace(b.Market)
		if m == "" {
			return "_none", "未指定市场"
		}
		return m, m
	case "category":
		c := b.Category
		if c == "" {
			c = CatOtherAsset
		}
		return c, CategoryLabel(c)
	default:
		p := strings.TrimSpace(b.Platform)
		if p == "" {
			return "_none", "未填平台"
		}
		return p, p
	}
}

func balanceColKey(dim string, year int, b BalanceItem) (string, string) {
	switch dim {
	case "year":
		s := strconv.Itoa(year)
		return s, s + " 年"
	case "currency":
		return b.Currency, b.Currency
	case "category":
		c := b.Category
		if c == "" {
			c = CatOtherAsset
		}
		return c, CategoryLabel(c)
	default:
		c := b.Category
		if c == "" {
			c = CatOtherAsset
		}
		return c, CategoryLabel(c)
	}
}

func directionLabel(dir string) string {
	switch dir {
	case DirIncome:
		return "收入"
	case DirExpense:
		return "支出"
	case DirAllocation:
		return "资金调配"
	default:
		return dir
	}
}

func cashflowRowKey(dim string, cf CashflowItem) (string, string) {
	switch dim {
	case "category":
		return cf.Direction + ":" + cf.Category, CategoryLabel(cf.Category)
	case "account":
		if cf.Name != "" {
			return cf.Direction + ":" + cf.Name, cf.Name
		}
		return cf.Direction + ":" + cf.Category, CategoryLabel(cf.Category)
	default:
		return cf.Direction, directionLabel(cf.Direction)
	}
}

func cashflowColKey(dim string, year int, cf CashflowItem) (string, string) {
	switch dim {
	case "year":
		s := strconv.Itoa(year)
		return s, s + " 年"
	case "currency":
		return cf.Currency, cf.Currency
	case "category":
		return cf.Direction + ":" + cf.Category, CategoryLabel(cf.Category)
	default:
		return cf.Direction, directionLabel(cf.Direction)
	}
}

var categoryRank = map[string]int{
	CatCash:         1,
	CatStock:        2,
	CatFund:         3,
	CatOtherAsset:   4,
	CatUnclassified: 5,
	CatDebt:         6,
	CatLongTermDebt: 7,
}

var directionRank = map[string]int{
	DirIncome:     1,
	DirExpense:    2,
	DirAllocation: 3,
}

func sortPivotKeys(keys []string, dim string) {
	sort.Slice(keys, func(i, j int) bool {
		a, b := keys[i], keys[j]
		// Handle multi-year auto-split keys formatted as "YYYY::subkey"
		if strings.Contains(a, "::") && strings.Contains(b, "::") {
			ap := strings.SplitN(a, "::", 2)
			bp := strings.SplitN(b, "::", 2)
			ya, erra := strconv.Atoi(ap[0])
			yb, errb := strconv.Atoi(bp[0])
			if erra == nil && errb == nil && ya != yb {
				return ya < yb
			}
			a, b = ap[1], bp[1]
		}
		aBase := strings.Split(a, "|")[0]
		bBase := strings.Split(b, "|")[0]
		// Handle cashflow semantic direction ordering (income -> expense -> allocation)
		aDir := strings.SplitN(aBase, ":", 2)[0]
		bDir := strings.SplitN(bBase, ":", 2)[0]
		if ra, oka := directionRank[aDir]; oka {
			if rb, okb := directionRank[bDir]; okb && ra != rb {
				return ra < rb
			}
		}
		if dim == "category" {
			ra, oka := categoryRank[aBase]
			rb, okb := categoryRank[bBase]
			if oka && okb && ra != rb {
				return ra < rb
			}
		}
		if dim == "year" {
			ya, erra := strconv.Atoi(aBase)
			yb, errb := strconv.Atoi(bBase)
			if erra == nil && errb == nil && ya != yb {
				return ya < yb
			}
		}
		if a == "_none" {
			return false
		}
		if b == "_none" {
			return true
		}
		return a < b
	})
}
