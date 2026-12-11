package review

import (
	"bytes"
	"encoding/csv"
	"fmt"
	"sort"
	"strconv"
	"strings"
)

var utf8BOM = []byte{0xEF, 0xBB, 0xBF}

// ExportLedgerCSV exports all balance and cashflow line items across datasets
// as UTF-8 BOM CSV suitable for direct opening and pivot tables in Excel.
func ExportLedgerCSV(datasets []YearDataset) ([]byte, error) {
	var buf bytes.Buffer
	buf.Write(utf8BOM)
	w := csv.NewWriter(&buf)

	header := []string{
		"年份",
		"版本",
		"状态",
		"记录类型",
		"估值日期",
		"确认日期",
		"平台",
		"账户",
		"项目名称",
		"类别",
		"市场",
		"原币金额",
		"币种",
		"汇率",
		"汇率日期",
		"汇率来源",
		"折算金额",
		"折算状态",
		"报告币种",
		"是否估算",
		"是否计入汇总",
		"沿用年份",
		"来源类型",
		"来源说明",
		"备注",
		"账户ID",
	}
	if err := w.Write(header); err != nil {
		return nil, err
	}

	// Sort datasets by year ascending for clean spreadsheet layout
	sorted := append([]YearDataset(nil), datasets...)
	sort.Slice(sorted, func(i, j int) bool {
		return sorted[i].Version.Year < sorted[j].Version.Year
	})

	for _, ds := range sorted {
		ver := ds.Version
		reportCurr := NormalizeCurrency(ver.ReportCurrency)
		resolvedBal := ResolveBalanceConversions(ver, ds.Balances, ds.FXRates)
		balances, _ := EffectiveIncludedBalances(resolvedBal)
		cashflows := ResolveCashflowConversions(ver, ds.Cashflows, ds.FXRates)

		statusLabel := "草稿"
		if ver.Status == StatusArchived {
			statusLabel = "已归档"
		}

		parentNameByID := make(map[string]string)
		for _, rawB := range ds.Balances {
			if rawB.ParentItemID == nil || *rawB.ParentItemID == "" {
				parentNameByID[rawB.ID] = rawB.DisplayName
			}
		}

		for _, b := range balances {
			recordType := "资产余额"
			if b.ItemType == ItemTypeLiability {
				recordType = "负债余额"
			}
			accountLabel := b.DisplayName
			if b.ParentItemID != nil && *b.ParentItemID != "" {
				if pName, ok := parentNameByID[*b.ParentItemID]; ok && pName != "" {
					accountLabel = pName
				}
			}
			rateStr := ""
			if b.FXRateMicro != nil {
				rateStr = FormatRateMicro(*b.FXRateMicro)
			}
			convStr := ""
			convStatus := "已折算"
			if b.ConvertedMinor != nil {
				convStr = FormatMinorPlain(*b.ConvertedMinor, reportCurr)
			} else if b.MissingFX {
				convStatus = "缺少汇率"
			}
			confirmedAt := ""
			if b.ConfirmedAt != nil {
				confirmedAt = *b.ConfirmedAt
			}
			carried := ""
			if b.CarriedFromYear != nil {
				carried = strconv.Itoa(*b.CarriedFromYear)
			}

			row := []string{
				strconv.Itoa(ver.Year),
				ver.DisplayLabel(),
				statusLabel,
				recordType,
				b.ValuationDate,
				confirmedAt,
				sanitizeCSVText(b.Platform),
				sanitizeCSVText(accountLabel),
				sanitizeCSVText(b.DisplayName),
				sanitizeCSVText(CategoryLabel(b.Category)),
				sanitizeCSVText(b.Market),
				FormatMinorPlain(b.AmountMinor, b.Currency),
				b.Currency,
				rateStr,
				b.FXRateDate,
				sanitizeCSVText(b.FXRateSource),
				convStr,
				convStatus,
				reportCurr,
				boolCN(b.IsEstimated),
				boolCN(b.IncludeInTotal),
				carried,
				sourceTypeCN(b.SourceType),
				sanitizeCSVText(b.SourceQuote),
				sanitizeCSVText(b.Note),
				b.AccountID,
			}
			if err := w.Write(row); err != nil {
				return nil, err
			}
		}

		for _, cf := range cashflows {
			recordType := "全年" + directionLabel(cf.Direction)
			rateStr := ""
			if cf.FXRateMicro != nil {
				rateStr = FormatRateMicro(*cf.FXRateMicro)
			}
			convStr := ""
			convStatus := "已折算"
			if cf.ConvertedMinor != nil {
				convStr = FormatMinorPlain(*cf.ConvertedMinor, reportCurr)
			} else if cf.MissingFX {
				convStatus = "缺少汇率"
			}

			row := []string{
				strconv.Itoa(ver.Year),
				ver.DisplayLabel(),
				statusLabel,
				recordType,
				"",
				"",
				directionLabel(cf.Direction),
				"",
				sanitizeCSVText(cf.Name),
				sanitizeCSVText(CategoryLabel(cf.Category)),
				"",
				FormatMinorPlain(cf.AmountMinor, cf.Currency),
				cf.Currency,
				rateStr,
				cf.FXRateDate,
				sanitizeCSVText(cf.FXRateSource),
				convStr,
				convStatus,
				reportCurr,
				boolCN(cf.IsEstimated),
				boolCN(cf.IncludeInTotal),
				"",
				sourceTypeCN(cf.SourceType),
				sanitizeCSVText(cf.SourceQuote),
				"",
				"",
			}
			if err := w.Write(row); err != nil {
				return nil, err
			}
		}
	}

	w.Flush()
	if err := w.Error(); err != nil {
		return nil, err
	}
	return buf.Bytes(), nil
}

// ExportPivotCSV exports the current computed PivotResult as a UTF-8 BOM CSV table.
func ExportPivotCSV(p PivotResult) ([]byte, error) {
	var buf bytes.Buffer
	buf.Write(utf8BOM)
	w := csv.NewWriter(&buf)

	rowHeader := dimLabelForMetricCN(p.Request.Metric, p.Request.RowDim)
	header := []string{rowHeader}
	for _, col := range p.Columns {
		header = append(header, col.Label)
	}
	if p.ShowRowTotals {
		header = append(header, fmt.Sprintf("行合计 (%s)", p.ReportCurrency))
	}
	header = append(header, "数据状态")
	if err := w.Write(header); err != nil {
		return nil, err
	}

	// Keep numeric cells pure numeric whenever fully converted so Excel can sum/chart directly.
	formatCell := func(c PivotCell, ok bool) string {
		if !ok || c.ItemCount == 0 {
			return ""
		}
		var parts []string
		if c.AmountMinor != nil {
			curr := c.Currency
			if curr == "" {
				curr = p.ReportCurrency
			}
			parts = append(parts, FormatMinorPlain(*c.AmountMinor, curr))
		}
		if c.HasMissingFX && len(c.Unconverted) > 0 {
			var currs []string
			for k := range c.Unconverted {
				currs = append(currs, k)
			}
			sort.Strings(currs)
			var unconv []string
			for _, k := range currs {
				unconv = append(unconv, fmt.Sprintf("%s %s(缺汇率)", FormatMinorPlain(c.Unconverted[k], k), k))
			}
			parts = append(parts, strings.Join(unconv, " + "))
		}
		return strings.Join(parts, " + ")
	}

	rowStatusNotes := func(cells map[string]PivotCell) string {
		hasEst, hasMiss := false, false
		for _, c := range cells {
			if c.HasEstimated {
				hasEst = true
			}
			if c.HasMissingFX {
				hasMiss = true
			}
		}
		var notes []string
		if hasEst {
			notes = append(notes, "含估算")
		}
		if hasMiss {
			notes = append(notes, "含缺汇率外币")
		}
		return strings.Join(notes, "；")
	}

	for _, row := range p.Rows {
		line := []string{sanitizeCSVText(row.Label)}
		for _, col := range p.Columns {
			c, ok := row.Cells[col.Key]
			line = append(line, formatCell(c, ok))
		}
		if p.ShowRowTotals {
			if row.RowTotal != nil {
				line = append(line, formatCell(*row.RowTotal, true))
			} else {
				line = append(line, "")
			}
		}
		line = append(line, rowStatusNotes(row.Cells))
		if err := w.Write(line); err != nil {
			return nil, err
		}
	}

	// Column totals row
	totalLine := []string{"列小计"}
	for _, col := range p.Columns {
		c, ok := p.ColTotals[col.Key]
		totalLine = append(totalLine, formatCell(c, ok))
	}
	if p.ShowRowTotals {
		if p.GrandTotal != nil {
			totalLine = append(totalLine, formatCell(*p.GrandTotal, true))
		} else {
			totalLine = append(totalLine, "")
		}
	}
	totalLine = append(totalLine, rowStatusNotes(p.ColTotals))
	if err := w.Write(totalLine); err != nil {
		return nil, err
	}

	if p.NoCrossYearNote != "" {
		if err := w.Write([]string{"说明", sanitizeCSVText(p.NoCrossYearNote)}); err != nil {
			return nil, err
		}
	}
	if p.MixedCurrencyNote != "" {
		if err := w.Write([]string{"币种说明", sanitizeCSVText(p.MixedCurrencyNote)}); err != nil {
			return nil, err
		}
	}
	if p.AllocationNote != "" {
		if err := w.Write([]string{"口径说明", sanitizeCSVText(p.AllocationNote)}); err != nil {
			return nil, err
		}
	}

	w.Flush()
	if err := w.Error(); err != nil {
		return nil, err
	}
	return buf.Bytes(), nil
}

func boolCN(v bool) string {
	if v {
		return "是"
	}
	return "否"
}

func sourceTypeCN(st string) string {
	switch st {
	case SourceManual:
		return "手工录入"
	case SourceAgent:
		return "对话整理"
	case SourceCarryOver:
		return "沿用上年"
	case SourceDerivedRemainder:
		return "自动余项"
	default:
		return st
	}
}

func dimLabelForMetricCN(metric, dim string) string {
	if metric == "cashflow" {
		switch dim {
		case "category":
			return "收支分类"
		case "account":
			return "项目名称"
		default:
			return "收支方向"
		}
	}
	return dimLabelCN(dim)
}

func dimLabelCN(dim string) string {
	switch dim {
	case "platform":
		return "平台"
	case "account":
		return "账户"
	case "category":
		return "类别"
	case "market":
		return "市场"
	case "year":
		return "年份"
	case "currency":
		return "币种"
	default:
		return dim
	}
}

// sanitizeCSVText neutralizes spreadsheet formula injection for free-form text cells
// without modifying numeric columns.
func sanitizeCSVText(s string) string {
	if s == "" {
		return ""
	}
	trimmed := strings.TrimLeft(s, " ")
	if trimmed == "" {
		return s
	}
	switch trimmed[0] {
	case '=', '+', '-', '@', '\t', '\r':
		return "'" + s
	default:
		return s
	}
}
