package store

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"math"
	"strings"

	"lazyfin/internal/review"
)

// YearDetailResponse bundles everything needed to render the Annual Review page for a year.
type YearDetailResponse struct {
	Archive             review.AnnualArchive        `json:"archive"`
	Version             review.ArchiveVersion       `json:"version"`
	Versions            []review.ArchiveVersion     `json:"versions"`
	Balances            []review.BalanceItem        `json:"balances"`
	Cashflows           []review.CashflowItem       `json:"cashflows"`
	FXRates             []review.FXRate             `json:"fx_rates"`
	Summary             review.YearSummary          `json:"summary"`
	PriorPlanComparison *review.PriorPlanComparison `json:"prior_plan_comparison,omitempty"`
}

// BalanceUpsertInput represents a manual or agent balance item creation/update.
type BalanceUpsertInput struct {
	ID              string  `json:"id,omitempty"`
	AccountID       string  `json:"account_id,omitempty"`
	ParentItemID    *string `json:"parent_item_id,omitempty"`
	DisplayName     string  `json:"display_name"`
	Platform        string  `json:"platform"`
	ItemType        string  `json:"item_type"`
	Category        string  `json:"category"`
	Market          string  `json:"market"`
	AmountMinor     int64   `json:"amount_minor"`
	Currency        string  `json:"currency"`
	ValuationDate   string  `json:"valuation_date"`
	CarriedFromYear *int    `json:"carried_from_year,omitempty"`
	IsEstimated     bool    `json:"is_estimated"`
	IncludeInTotal  *bool   `json:"include_in_total,omitempty"`
	IsUnclassified  bool    `json:"is_unclassified"`
	SourceType      string  `json:"source_type,omitempty"`
	SourceQuote     string  `json:"source_quote,omitempty"`
	Note            string  `json:"note,omitempty"`
	Confirmed       bool    `json:"confirmed"`
}

// CashflowUpsertInput represents a cashflow item creation/update.
type CashflowUpsertInput struct {
	ID                 string  `json:"id,omitempty"`
	Direction          string  `json:"direction"`
	Category           string  `json:"category"`
	Name               string  `json:"name"`
	ParentItemID       *string `json:"parent_item_id,omitempty"`
	MonthlyAmountMinor *int64  `json:"monthly_amount_minor,omitempty"`
	MonthsCovered      *int    `json:"months_covered,omitempty"`
	AmountMinor        int64   `json:"amount_minor"`
	Currency           string  `json:"currency"`
	IsEstimated        bool    `json:"is_estimated"`
	IncludeInTotal     *bool   `json:"include_in_total,omitempty"`
	SourceType         string  `json:"source_type,omitempty"`
	SourceQuote        string  `json:"source_quote,omitempty"`
}

// FXRateInput represents an exchange rate entry.
type FXRateInput struct {
	FromCurrency string `json:"from_currency"`
	ToCurrency   string `json:"to_currency"`
	RateMicro    int64  `json:"rate_micro"`
	RateDate     string `json:"rate_date"`
	Source       string `json:"source"`
}

// SavingsUpdateInput updates self-reported annual savings.
type SavingsUpdateInput struct {
	Clear       bool   `json:"clear"`
	AmountMinor *int64 `json:"amount_minor,omitempty"`
	Currency    string `json:"currency,omitempty"`
	IsEstimated bool   `json:"is_estimated"`
	SourceQuote string `json:"source_quote,omitempty"`
}

// ListYearOverviews returns a summary list of all existing annual archives ordered by year descending.
func (s *Store) ListYearOverviews(ctx context.Context) ([]review.YearOverviewItem, error) {
	s.mu.RLock()
	defer s.mu.RUnlock()

	rows, err := s.db.QueryContext(ctx, `
		SELECT year, report_currency, status, current_version_id, latest_archived_version_id, created_at, updated_at
		FROM annual_archives
		ORDER BY year DESC
	`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()

	var archives []review.AnnualArchive
	for rows.Next() {
		var a review.AnnualArchive
		var latestArch sql.NullString
		if err := rows.Scan(&a.Year, &a.ReportCurrency, &a.Status, &a.CurrentVersionID, &latestArch, &a.CreatedAt, &a.UpdatedAt); err != nil {
			return nil, err
		}
		if latestArch.Valid {
			v := latestArch.String
			a.LatestArchivedVersionID = &v
		}
		archives = append(archives, a)
	}
	if err := rows.Err(); err != nil {
		return nil, err
	}

	out := make([]review.YearOverviewItem, 0, len(archives))
	for _, a := range archives {
		ver, err := s.getVersionLocked(ctx, a.CurrentVersionID)
		if err != nil {
			return nil, err
		}
		bals, err := s.listBalancesLocked(ctx, ver.ID)
		if err != nil {
			return nil, err
		}
		cfs, err := s.listCashflowsLocked(ctx, ver.ID)
		if err != nil {
			return nil, err
		}
		fxs, err := s.listFXRatesLocked(ctx, ver.ID)
		if err != nil {
			return nil, err
		}
		sum, _, _ := review.ComputeYearSummary(ver, bals, cfs, fxs, nil, nil, nil)
		item := review.YearOverviewItem{
			Year:           a.Year,
			Status:         a.Status,
			ReportCurrency: ver.ReportCurrency,
			VersionNo:      ver.VersionNo,
			ArchiveDate:    ver.ArchiveDate,
			DailySeq:       ver.DailySeq,
			VersionLabel:   ver.DisplayLabel(),
			IsPartial:      sum.IsPartial,
			HasBalances:    sum.HasBalances,
			UpdatedAt:      ver.UpdatedAt,
		}
		if sum.HasBalances {
			nw := sum.NetWorthMinor
			lnw := sum.LiquidNetWorthMinor
			item.NetWorthMinor = &nw
			item.LiquidNetWorthMinor = &lnw
			item.LongTermLiabilitiesMinor = sum.LongTermLiabilitiesMinor
		}
		if ver.ArchivedAt != nil {
			item.ArchivedAt = *ver.ArchivedAt
		}
		out = append(out, item)
	}
	return out, nil
}

// ListAccounts returns all known accounts.
func (s *Store) ListAccounts(ctx context.Context) ([]review.Account, error) {
	s.mu.RLock()
	defer s.mu.RUnlock()
	return s.listAccountsLocked(ctx)
}

func (s *Store) listAccountsLocked(ctx context.Context) ([]review.Account, error) {
	rows, err := s.db.QueryContext(ctx, `
		SELECT id, display_name, platform, category, market, default_currency, archived, created_at, updated_at
		FROM accounts
		ORDER BY platform, display_name
	`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()

	out := make([]review.Account, 0)
	for rows.Next() {
		var a review.Account
		var arch int
		if err := rows.Scan(&a.ID, &a.DisplayName, &a.Platform, &a.Category, &a.Market, &a.DefaultCurrency, &arch, &a.CreatedAt, &a.UpdatedAt); err != nil {
			return nil, err
		}
		a.Archived = arch != 0
		out = append(out, a)
	}
	return out, rows.Err()
}

// ListAllDatasets returns current datasets for all years (or filtered years) for pivot & export.
func (s *Store) ListAllDatasets(ctx context.Context, years []int) ([]review.YearDataset, error) {
	s.mu.RLock()
	defer s.mu.RUnlock()

	yearSet := make(map[int]bool, len(years))
	for _, y := range years {
		yearSet[y] = true
	}

	rows, err := s.db.QueryContext(ctx, `
		SELECT year, report_currency, status, current_version_id, latest_archived_version_id, created_at, updated_at
		FROM annual_archives
		ORDER BY year ASC
	`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()

	var archives []review.AnnualArchive
	for rows.Next() {
		var a review.AnnualArchive
		var latestArch sql.NullString
		if err := rows.Scan(&a.Year, &a.ReportCurrency, &a.Status, &a.CurrentVersionID, &latestArch, &a.CreatedAt, &a.UpdatedAt); err != nil {
			return nil, err
		}
		if latestArch.Valid {
			v := latestArch.String
			a.LatestArchivedVersionID = &v
		}
		if len(yearSet) == 0 || yearSet[a.Year] {
			archives = append(archives, a)
		}
	}
	if err := rows.Err(); err != nil {
		return nil, err
	}

	datasets := make([]review.YearDataset, 0, len(archives))
	for _, a := range archives {
		ds, err := s.loadDatasetLocked(ctx, a, a.CurrentVersionID)
		if err != nil {
			return nil, err
		}
		datasets = append(datasets, ds)
	}
	return datasets, nil
}

// EnsureYearArchive creates a new annual archive for `year` if it doesn't exist,
// carrying over reference balances from the nearest prior year (supporting skipped years).
func (s *Store) EnsureYearArchive(ctx context.Context, year int, reportCurrency string) (YearDetailResponse, error) {
	if year < 1990 || year > 2100 {
		return YearDetailResponse{}, fmt.Errorf("%w: invalid year %d", ErrInvalidOperation, year)
	}
	reportCurr := review.NormalizeCurrency(reportCurrency)

	s.mu.Lock()
	var existing bool
	var tmpYear int
	err := s.db.QueryRowContext(ctx, `SELECT year FROM annual_archives WHERE year = ?`, year).Scan(&tmpYear)
	if err == nil {
		existing = true
	} else if !errors.Is(err, sql.ErrNoRows) {
		s.mu.Unlock()
		return YearDetailResponse{}, err
	}

	if !existing {
		tx, err := s.db.BeginTx(ctx, nil)
		if err != nil {
			s.mu.Unlock()
			return YearDetailResponse{}, err
		}
		now := s.nowISO()
		verID := newID()

		if _, err := tx.ExecContext(ctx, `
			INSERT INTO annual_archives(year, report_currency, status, current_version_id, created_at, updated_at)
			VALUES(?, ?, 'draft', ?, ?, ?)
		`, year, reportCurr, verID, now, now); err != nil {
			_ = tx.Rollback()
			s.mu.Unlock()
			return YearDetailResponse{}, err
		}

		if _, err := tx.ExecContext(ctx, `
			INSERT INTO archive_versions(id, year, version_no, status, revision, report_currency, created_at, updated_at)
			VALUES(?, ?, 1, 'draft', 1, ?, ?, ?)
		`, verID, year, reportCurr, now, now); err != nil {
			_ = tx.Rollback()
			s.mu.Unlock()
			return YearDetailResponse{}, err
		}

		// Find nearest prior year (allows skipped years like 2024 -> 2026)
		var priorYear int
		var priorCurVer string
		var priorArchVer sql.NullString
		err = tx.QueryRowContext(ctx, `
			SELECT year, current_version_id, latest_archived_version_id
			FROM annual_archives
			WHERE year < ?
			ORDER BY year DESC
			LIMIT 1
		`, year).Scan(&priorYear, &priorCurVer, &priorArchVer)
		if err == nil {
			srcVerID := priorCurVer
			if priorArchVer.Valid && priorArchVer.String != "" {
				srcVerID = priorArchVer.String
			}
			if err := carryOverBalancesTx(ctx, tx, srcVerID, priorYear, verID, now); err != nil {
				_ = tx.Rollback()
				s.mu.Unlock()
				return YearDetailResponse{}, err
			}
		} else if !errors.Is(err, sql.ErrNoRows) {
			_ = tx.Rollback()
			s.mu.Unlock()
			return YearDetailResponse{}, err
		}

		if err := tx.Commit(); err != nil {
			s.mu.Unlock()
			return YearDetailResponse{}, err
		}
	}
	s.mu.Unlock()

	return s.GetYearDetail(ctx, year, "")
}

func carryOverBalancesTx(ctx context.Context, tx *sql.Tx, srcVerID string, priorYear int, dstVerID string, now string) error {
	rows, err := tx.QueryContext(ctx, `
		SELECT id, account_id, parent_item_id, display_name, platform, item_type, category, market,
		       amount_minor, currency, valuation_date, is_estimated, include_in_total, is_unclassified,
		       source_quote, note, sort_order
		FROM balance_items
		WHERE version_id = ?
		ORDER BY CASE WHEN parent_item_id IS NULL THEN 0 ELSE 1 END, sort_order, created_at
	`, srcVerID)
	if err != nil {
		return err
	}
	defer rows.Close()

	type rowData struct {
		oldID          string
		accountID      string
		parentID       sql.NullString
		displayName    string
		platform       string
		itemType       string
		category       string
		market         string
		amountMinor    int64
		currency       string
		valuationDate  string
		isEstimated    int
		includeInTotal int
		isUnclassified int
		sourceQuote    string
		note           string
		sortOrder      int
	}
	var items []rowData
	for rows.Next() {
		var r rowData
		if err := rows.Scan(&r.oldID, &r.accountID, &r.parentID, &r.displayName, &r.platform, &r.itemType,
			&r.category, &r.market, &r.amountMinor, &r.currency, &r.valuationDate, &r.isEstimated,
			&r.includeInTotal, &r.isUnclassified, &r.sourceQuote, &r.note, &r.sortOrder); err != nil {
			return err
		}
		items = append(items, r)
	}
	if err := rows.Err(); err != nil {
		return err
	}

	idMap := make(map[string]string, len(items))
	for _, it := range items {
		idMap[it.oldID] = newID()
	}

	for _, it := range items {
		nid := idMap[it.oldID]
		var newParent any = nil
		if it.parentID.Valid && it.parentID.String != "" {
			if mapped, ok := idMap[it.parentID.String]; ok {
				newParent = mapped
			}
		}
		quote := fmt.Sprintf("参考 %d 年档案（原估值日 %s）", priorYear, it.valuationDate)
		if _, err := tx.ExecContext(ctx, `
			INSERT INTO balance_items(
				id, version_id, account_id, parent_item_id, display_name, platform, item_type, category, market,
				amount_minor, currency, valuation_date, confirmed_at, carried_from_year, is_estimated,
				include_in_total, is_unclassified, source_type, source_quote, note, sort_order, created_at, updated_at
			) VALUES(?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, NULL, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)
		`, nid, dstVerID, it.accountID, newParent, it.displayName, it.platform, it.itemType, it.category, it.market,
			it.amountMinor, it.currency, it.valuationDate, priorYear, it.isEstimated,
			it.includeInTotal, it.isUnclassified, review.SourceCarryOver, quote, it.note, it.sortOrder, now, now); err != nil {
			return err
		}
	}
	return nil
}

// GetYearDetail returns the full dataset, computed summary, version history, and prior plan comparison.
func (s *Store) GetYearDetail(ctx context.Context, year int, versionID string) (YearDetailResponse, error) {
	s.mu.RLock()
	defer s.mu.RUnlock()

	archive, err := s.getArchiveLocked(ctx, year)
	if err != nil {
		return YearDetailResponse{}, err
	}
	targetVerID := versionID
	if targetVerID == "" {
		targetVerID = archive.CurrentVersionID
	}

	ds, err := s.loadDatasetLocked(ctx, archive, targetVerID)
	if err != nil {
		return YearDetailResponse{}, err
	}
	if ds.Version.Year != year {
		return YearDetailResponse{}, ErrNotFound
	}
	versions, err := s.listVersionsLocked(ctx, year)
	if err != nil {
		return YearDetailResponse{}, err
	}

	// Nearest prior year for YoY comparison
	var priorVer *review.ArchiveVersion
	var priorBals []review.BalanceItem
	var priorFX []review.FXRate
	var pYear int
	var pCurVer string
	var pArchVer sql.NullString
	err = s.db.QueryRowContext(ctx, `
		SELECT year, current_version_id, latest_archived_version_id
		FROM annual_archives
		WHERE year < ?
		ORDER BY year DESC
		LIMIT 1
	`, year).Scan(&pYear, &pCurVer, &pArchVer)
	if err == nil {
		pvID := pCurVer
		if pArchVer.Valid && pArchVer.String != "" {
			pvID = pArchVer.String
		}
		pv, err1 := s.getVersionLocked(ctx, pvID)
		pb, err2 := s.listBalancesLocked(ctx, pvID)
		pf, err3 := s.listFXRatesLocked(ctx, pvID)
		if err1 == nil && err2 == nil && err3 == nil {
			priorVer = &pv
			priorBals = pb
			priorFX = pf
		}
	}

	summary, resolvedBals, resolvedCFs := review.ComputeYearSummary(
		ds.Version, ds.Balances, ds.Cashflows, ds.FXRates,
		priorVer, priorBals, priorFX,
	)

	// Check if a previous year had a saved plan targeting this year
	var priorPlanComp *review.PriorPlanComparison
	if priorPlan, err := s.getPlanByTargetYearLocked(ctx, year); err == nil && priorPlan != nil {
		if baseArch, err := s.getArchiveLocked(ctx, priorPlan.BaseYear); err == nil {
			if baseDS, err := s.loadDatasetLocked(ctx, baseArch, priorPlan.BaseVersionID); err == nil {
				baseSum, _, _ := review.ComputeYearSummary(baseDS.Version, baseDS.Balances, baseDS.Cashflows, baseDS.FXRates, nil, nil, nil)
				priorPlanComp = review.ComputePriorPlanComparison(*priorPlan, baseSum, summary)
			}
		}
	}

	return YearDetailResponse{
		Archive:             archive,
		Version:             ds.Version,
		Versions:            versions,
		Balances:            resolvedBals,
		Cashflows:           resolvedCFs,
		FXRates:             ds.FXRates,
		Summary:             summary,
		PriorPlanComparison: priorPlanComp,
	}, nil
}

// ArchiveYear freezes FX conversions and marks the current draft version as archived.
func (s *Store) ArchiveYear(ctx context.Context, year int) (YearDetailResponse, error) {
	s.mu.Lock()
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		s.mu.Unlock()
		return YearDetailResponse{}, err
	}

	archive, err := getArchiveTx(ctx, tx, year)
	if err != nil {
		_ = tx.Rollback()
		s.mu.Unlock()
		return YearDetailResponse{}, err
	}
	ver, err := getVersionTx(ctx, tx, archive.CurrentVersionID)
	if err != nil {
		_ = tx.Rollback()
		s.mu.Unlock()
		return YearDetailResponse{}, err
	}
	if ver.Status == review.StatusArchived {
		_ = tx.Rollback()
		s.mu.Unlock()
		return s.GetYearDetail(ctx, year, ver.ID)
	}

	bals, err := listBalancesTx(ctx, tx, ver.ID)
	if err != nil {
		_ = tx.Rollback()
		s.mu.Unlock()
		return YearDetailResponse{}, err
	}
	cfs, err := listCashflowsTx(ctx, tx, ver.ID)
	if err != nil {
		_ = tx.Rollback()
		s.mu.Unlock()
		return YearDetailResponse{}, err
	}
	fxs, err := listFXRatesTx(ctx, tx, ver.ID)
	if err != nil {
		_ = tx.Rollback()
		s.mu.Unlock()
		return YearDetailResponse{}, err
	}

	// Compute live conversions and freeze them onto rows so archived reports are reproducible forever.
	resolvedBals := review.ResolveBalanceConversions(ver, bals, fxs)
	resolvedCFs := review.ResolveCashflowConversions(ver, cfs, fxs)
	now := s.nowISO()
	archDate := s.todayDate()

	var maxDailySeq int
	if err := tx.QueryRowContext(ctx, `
		SELECT COALESCE(MAX(daily_seq), 0)
		FROM archive_versions
		WHERE year = ? AND status = 'archived' AND archive_date = ?
	`, year, archDate).Scan(&maxDailySeq); err != nil {
		_ = tx.Rollback()
		s.mu.Unlock()
		return YearDetailResponse{}, err
	}
	dailySeq := maxDailySeq + 1

	for _, b := range resolvedBals {
		var fxRate any = nil
		var conv any = nil
		if b.FXRateMicro != nil {
			fxRate = *b.FXRateMicro
		}
		if b.ConvertedMinor != nil {
			conv = *b.ConvertedMinor
		}
		if _, err := tx.ExecContext(ctx, `
			UPDATE balance_items SET frozen_fx_rate_micro = ?, frozen_converted_minor = ?, updated_at = ?
			WHERE id = ?
		`, fxRate, conv, now, b.ID); err != nil {
			_ = tx.Rollback()
			s.mu.Unlock()
			return YearDetailResponse{}, err
		}
	}

	for _, cf := range resolvedCFs {
		var fxRate any = nil
		var conv any = nil
		if cf.FXRateMicro != nil {
			fxRate = *cf.FXRateMicro
		}
		if cf.ConvertedMinor != nil {
			conv = *cf.ConvertedMinor
		}
		if _, err := tx.ExecContext(ctx, `
			UPDATE cashflow_items SET frozen_fx_rate_micro = ?, frozen_converted_minor = ?, updated_at = ?
			WHERE id = ?
		`, fxRate, conv, now, cf.ID); err != nil {
			_ = tx.Rollback()
			s.mu.Unlock()
			return YearDetailResponse{}, err
		}
	}

	if _, err := tx.ExecContext(ctx, `
		UPDATE archive_versions
		SET status = 'archived', archive_date = ?, daily_seq = ?, archived_at = ?, updated_at = ?
		WHERE id = ?
	`, archDate, dailySeq, now, now, ver.ID); err != nil {
		_ = tx.Rollback()
		s.mu.Unlock()
		return YearDetailResponse{}, err
	}

	if _, err := tx.ExecContext(ctx, `
		UPDATE annual_archives SET status = 'archived', latest_archived_version_id = ?, updated_at = ?
		WHERE year = ?
	`, ver.ID, now, year); err != nil {
		_ = tx.Rollback()
		s.mu.Unlock()
		return YearDetailResponse{}, err
	}

	if err := tx.Commit(); err != nil {
		s.mu.Unlock()
		return YearDetailResponse{}, err
	}
	s.mu.Unlock()

	return s.GetYearDetail(ctx, year, ver.ID)
}

// UnarchiveYear reverts the current archived version back into an editable draft state and clears frozen conversions.
func (s *Store) UnarchiveYear(ctx context.Context, year int) (YearDetailResponse, error) {
	s.mu.Lock()
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		s.mu.Unlock()
		return YearDetailResponse{}, err
	}

	archive, err := getArchiveTx(ctx, tx, year)
	if err != nil {
		_ = tx.Rollback()
		s.mu.Unlock()
		return YearDetailResponse{}, err
	}
	ver, err := getVersionTx(ctx, tx, archive.CurrentVersionID)
	if err != nil {
		_ = tx.Rollback()
		s.mu.Unlock()
		return YearDetailResponse{}, err
	}
	if ver.Status == review.StatusDraft {
		_ = tx.Rollback()
		s.mu.Unlock()
		return s.GetYearDetail(ctx, year, ver.ID)
	}

	now := s.nowISO()

	if _, err := tx.ExecContext(ctx, `
		UPDATE balance_items
		SET frozen_fx_rate_micro = NULL, frozen_converted_minor = NULL, updated_at = ?
		WHERE version_id = ?
	`, now, ver.ID); err != nil {
		_ = tx.Rollback()
		s.mu.Unlock()
		return YearDetailResponse{}, err
	}

	if _, err := tx.ExecContext(ctx, `
		UPDATE cashflow_items
		SET frozen_fx_rate_micro = NULL, frozen_converted_minor = NULL, updated_at = ?
		WHERE version_id = ?
	`, now, ver.ID); err != nil {
		_ = tx.Rollback()
		s.mu.Unlock()
		return YearDetailResponse{}, err
	}

	if _, err := tx.ExecContext(ctx, `
		UPDATE archive_versions
		SET status = 'draft', archive_date = '', daily_seq = 0, archived_at = NULL, updated_at = ?
		WHERE id = ?
	`, now, ver.ID); err != nil {
		_ = tx.Rollback()
		s.mu.Unlock()
		return YearDetailResponse{}, err
	}

	var prevArchID sql.NullString
	err = tx.QueryRowContext(ctx, `
		SELECT id FROM archive_versions
		WHERE year = ? AND status = 'archived' AND id != ?
		ORDER BY version_no DESC
		LIMIT 1
	`, year, ver.ID).Scan(&prevArchID)
	if err != nil && !errors.Is(err, sql.ErrNoRows) {
		_ = tx.Rollback()
		s.mu.Unlock()
		return YearDetailResponse{}, err
	}

	var latestArch any = nil
	if prevArchID.Valid && strings.TrimSpace(prevArchID.String) != "" {
		latestArch = prevArchID.String
	}
	if _, err := tx.ExecContext(ctx, `
		UPDATE annual_archives
		SET status = 'draft', latest_archived_version_id = ?, updated_at = ?
		WHERE year = ?
	`, latestArch, now, year); err != nil {
		_ = tx.Rollback()
		s.mu.Unlock()
		return YearDetailResponse{}, err
	}

	if err := tx.Commit(); err != nil {
		s.mu.Unlock()
		return YearDetailResponse{}, err
	}
	s.mu.Unlock()

	return s.GetYearDetail(ctx, year, ver.ID)
}

type draftForkMaps struct {
	Forked      bool
	BalanceIDs  map[string]string
	CashflowIDs map[string]string
}

func (m draftForkMaps) remapBalanceID(id string) string {
	id = strings.TrimSpace(id)
	if id == "" || !m.Forked {
		return id
	}
	if mapped, ok := m.BalanceIDs[id]; ok {
		return mapped
	}
	return id
}

func (m draftForkMaps) remapBalanceIDPtr(id *string) *string {
	if id == nil {
		return nil
	}
	v := m.remapBalanceID(*id)
	return &v
}

func (m draftForkMaps) remapCashflowID(id string) string {
	id = strings.TrimSpace(id)
	if id == "" || !m.Forked {
		return id
	}
	if mapped, ok := m.CashflowIDs[id]; ok {
		return mapped
	}
	return id
}

func (m draftForkMaps) remapCashflowIDPtr(id *string) *string {
	if id == nil {
		return nil
	}
	v := m.remapCashflowID(*id)
	return &v
}

// ensureEditableDraftTx returns an editable draft ArchiveVersion for `year`.
// If the current version is archived, it clones it into a brand-new draft version (version_no + 1)
// so historical archived versions remain immutable and viewable, and returns old->new ID maps so
// the triggering edit/delete operates on the cloned draft rows seamlessly.
func (s *Store) ensureEditableDraftTx(ctx context.Context, tx *sql.Tx, year int) (review.ArchiveVersion, draftForkMaps, error) {
	arch, err := getArchiveTx(ctx, tx, year)
	if err != nil {
		return review.ArchiveVersion{}, draftForkMaps{}, err
	}
	ver, err := getVersionTx(ctx, tx, arch.CurrentVersionID)
	if err != nil {
		return review.ArchiveVersion{}, draftForkMaps{}, err
	}
	if ver.Status == review.StatusDraft {
		return ver, draftForkMaps{}, nil
	}

	// Fork a new draft version from the archived snapshot
	now := s.nowISO()
	newVerID := newID()
	var maxVerNo int
	if err := tx.QueryRowContext(ctx, `SELECT COALESCE(MAX(version_no), 0) FROM archive_versions WHERE year = ?`, year).Scan(&maxVerNo); err != nil {
		return review.ArchiveVersion{}, draftForkMaps{}, err
	}
	newVerNo := maxVerNo + 1

	var selfSav any = nil
	if ver.SelfReportedSavingsMinor != nil {
		selfSav = *ver.SelfReportedSavingsMinor
	}
	if _, err := tx.ExecContext(ctx, `
		INSERT INTO archive_versions(
			id, year, version_no, archive_date, daily_seq, status, revision, report_currency,
			self_reported_savings_minor, self_reported_savings_currency,
			self_reported_savings_estimated, self_reported_savings_source,
			notes, archived_at, created_at, updated_at
		) VALUES(?, ?, ?, '', 0, 'draft', 1, ?, ?, ?, ?, ?, ?, NULL, ?, ?)
	`, newVerID, year, newVerNo, ver.ReportCurrency, selfSav, ver.SelfReportedSavingsCurrency,
		boolToInt(ver.SelfReportedSavingsEstimated), ver.SelfReportedSavingsSource, ver.Notes, now, now); err != nil {
		return review.ArchiveVersion{}, draftForkMaps{}, err
	}

	// Clone balances (remapping parent IDs, clearing frozen FX)
	bals, err := listBalancesTx(ctx, tx, ver.ID)
	if err != nil {
		return review.ArchiveVersion{}, draftForkMaps{}, err
	}
	balIDMap := make(map[string]string, len(bals))
	for _, b := range bals {
		balIDMap[b.ID] = newID()
	}
	// Insert parents first, then children
	for pass := 0; pass < 2; pass++ {
		for _, b := range bals {
			isChild := b.ParentItemID != nil && *b.ParentItemID != ""
			if (pass == 0 && isChild) || (pass == 1 && !isChild) {
				continue
			}
			var mappedParent any = nil
			if isChild {
				if mp, ok := balIDMap[*b.ParentItemID]; ok {
					mappedParent = mp
				}
			}
			var confAt any = nil
			if b.ConfirmedAt != nil {
				confAt = *b.ConfirmedAt
			}
			var carried any = nil
			if b.CarriedFromYear != nil {
				carried = *b.CarriedFromYear
			}
			if _, err := tx.ExecContext(ctx, `
				INSERT INTO balance_items(
					id, version_id, account_id, parent_item_id, display_name, platform, item_type, category, market,
					amount_minor, currency, valuation_date, confirmed_at, carried_from_year, is_estimated,
					include_in_total, is_unclassified, source_type, source_quote, note, sort_order, created_at, updated_at
				) VALUES(?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)
			`, balIDMap[b.ID], newVerID, b.AccountID, mappedParent, b.DisplayName, b.Platform, b.ItemType, b.Category, b.Market,
				b.AmountMinor, b.Currency, b.ValuationDate, confAt, carried, boolToInt(b.IsEstimated),
				boolToInt(b.IncludeInTotal), boolToInt(b.IsUnclassified), b.SourceType, b.SourceQuote, b.Note, b.SortOrder, now, now); err != nil {
				return review.ArchiveVersion{}, draftForkMaps{}, err
			}
		}
	}

	// Clone cashflows
	cfs, err := listCashflowsTx(ctx, tx, ver.ID)
	if err != nil {
		return review.ArchiveVersion{}, draftForkMaps{}, err
	}
	cfIDMap := make(map[string]string, len(cfs))
	for _, cf := range cfs {
		cfIDMap[cf.ID] = newID()
	}
	for pass := 0; pass < 2; pass++ {
		for _, cf := range cfs {
			isChild := cf.ParentItemID != nil && *cf.ParentItemID != ""
			if (pass == 0 && isChild) || (pass == 1 && !isChild) {
				continue
			}
			var mappedParent any = nil
			if isChild {
				if mp, ok := cfIDMap[*cf.ParentItemID]; ok {
					mappedParent = mp
				}
			}
			var monthly any = nil
			if cf.MonthlyAmountMinor != nil {
				monthly = *cf.MonthlyAmountMinor
			}
			var months any = nil
			if cf.MonthsCovered != nil {
				months = *cf.MonthsCovered
			}
			if _, err := tx.ExecContext(ctx, `
				INSERT INTO cashflow_items(
					id, version_id, direction, category, name, parent_item_id,
					monthly_amount_minor, months_covered, amount_minor, currency,
					is_estimated, include_in_total, source_type, source_quote, created_at, updated_at
				) VALUES(?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)
			`, cfIDMap[cf.ID], newVerID, cf.Direction, cf.Category, cf.Name, mappedParent,
				monthly, months, cf.AmountMinor, cf.Currency,
				boolToInt(cf.IsEstimated), boolToInt(cf.IncludeInTotal), cf.SourceType, cf.SourceQuote, now, now); err != nil {
				return review.ArchiveVersion{}, draftForkMaps{}, err
			}
		}
	}

	// Clone FX rates
	fxs, err := listFXRatesTx(ctx, tx, ver.ID)
	if err != nil {
		return review.ArchiveVersion{}, draftForkMaps{}, err
	}
	for _, fx := range fxs {
		if _, err := tx.ExecContext(ctx, `
			INSERT INTO fx_rates(id, version_id, from_currency, to_currency, rate_micro, rate_date, source)
			VALUES(?, ?, ?, ?, ?, ?, ?)
		`, newID(), newVerID, fx.FromCurrency, fx.ToCurrency, fx.RateMicro, fx.RateDate, fx.Source); err != nil {
			return review.ArchiveVersion{}, draftForkMaps{}, err
		}
	}

	if _, err := tx.ExecContext(ctx, `
		UPDATE annual_archives SET current_version_id = ?, status = 'draft', updated_at = ?
		WHERE year = ?
	`, newVerID, now, year); err != nil {
		return review.ArchiveVersion{}, draftForkMaps{}, err
	}

	newVer, err := getVersionTx(ctx, tx, newVerID)
	if err != nil {
		return review.ArchiveVersion{}, draftForkMaps{}, err
	}
	return newVer, draftForkMaps{
		Forked:      true,
		BalanceIDs:  balIDMap,
		CashflowIDs: cfIDMap,
	}, nil
}

func bumpVersionRevisionTx(ctx context.Context, tx *sql.Tx, versionID string, now string) error {
	_, err := tx.ExecContext(ctx, `
		UPDATE archive_versions SET revision = revision + 1, updated_at = ? WHERE id = ?
	`, now, versionID)
	return err
}

// UpsertBalanceItem creates or updates a balance item in the year's editable draft.
func (s *Store) UpsertBalanceItem(ctx context.Context, year int, in BalanceUpsertInput) (YearDetailResponse, error) {
	s.mu.Lock()
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		s.mu.Unlock()
		return YearDetailResponse{}, err
	}
	ver, forkMaps, err := s.ensureEditableDraftTx(ctx, tx, year)
	if err != nil {
		_ = tx.Rollback()
		s.mu.Unlock()
		return YearDetailResponse{}, err
	}
	in.ID = forkMaps.remapBalanceID(in.ID)
	in.ParentItemID = forkMaps.remapBalanceIDPtr(in.ParentItemID)
	now := s.nowISO()
	if _, err := upsertBalanceItemTx(ctx, tx, ver.ID, in, now, s.todayDate()); err != nil {
		_ = tx.Rollback()
		s.mu.Unlock()
		return YearDetailResponse{}, err
	}
	if err := bumpVersionRevisionTx(ctx, tx, ver.ID, now); err != nil {
		_ = tx.Rollback()
		s.mu.Unlock()
		return YearDetailResponse{}, err
	}
	if err := tx.Commit(); err != nil {
		s.mu.Unlock()
		return YearDetailResponse{}, err
	}
	s.mu.Unlock()
	return s.GetYearDetail(ctx, year, "")
}

func upsertBalanceItemTx(ctx context.Context, tx *sql.Tx, versionID string, in BalanceUpsertInput, now, today string) (string, error) {
	displayName := strings.TrimSpace(in.DisplayName)
	if displayName == "" {
		return "", fmt.Errorf("%w: display_name is required", ErrInvalidOperation)
	}
	if in.AmountMinor < 0 {
		return "", fmt.Errorf("%w: 资产或负债余额不能为负数（负债请直接填正数本金）", ErrInvalidOperation)
	}
	platform := strings.TrimSpace(in.Platform)
	cat := strings.TrimSpace(in.Category)
	if cat == "mortgage" {
		cat = review.CatLongTermDebt
	}
	itemType := in.ItemType
	if review.IsLiabilityCategory(cat) {
		itemType = review.ItemTypeLiability
	} else if itemType != review.ItemTypeLiability {
		itemType = review.ItemTypeAsset
	}
	if cat == "" {
		if itemType == review.ItemTypeLiability {
			cat = review.CatDebt
		} else {
			cat = review.CatOtherAsset
		}
	}
	if itemType == review.ItemTypeLiability && !review.IsLiabilityCategory(cat) {
		cat = review.CatDebt
	}
	curr := review.NormalizeCurrency(in.Currency)
	valDate := strings.TrimSpace(in.ValuationDate)
	if valDate == "" {
		valDate = today
		if valDate == "" {
			valDate = todayDate()
		}
	}
	srcType := in.SourceType
	if srcType == "" {
		srcType = review.SourceManual
	}
	include := true
	if in.IncludeInTotal != nil {
		include = *in.IncludeInTotal
	}
	market := strings.TrimSpace(in.Market)

	var parentVal any = nil
	var parentIDStr string
	var parentAccFromDB string
	if in.ParentItemID != nil && strings.TrimSpace(*in.ParentItemID) != "" {
		parentIDStr = strings.TrimSpace(*in.ParentItemID)
		var parentGrand sql.NullString
		var parentType string
		if err := tx.QueryRowContext(ctx, `
			SELECT account_id, parent_item_id, item_type FROM balance_items WHERE id = ? AND version_id = ?
		`, parentIDStr, versionID).Scan(&parentAccFromDB, &parentGrand, &parentType); err != nil {
			if errors.Is(err, sql.ErrNoRows) {
				return "", fmt.Errorf("%w: 指定的父项不存在或不属于当前版本", ErrInvalidOperation)
			}
			return "", err
		}
		if parentGrand.Valid && strings.TrimSpace(parentGrand.String) != "" {
			return "", fmt.Errorf("%w: 资产拆分仅支持两层父子结构", ErrInvalidOperation)
		}
		if parentType != itemType {
			return "", fmt.Errorf("%w: 子项与父项的资产/负债类型必须一致", ErrInvalidOperation)
		}
		parentVal = parentIDStr
	}

	// Resolve or create stable AccountID
	accID := strings.TrimSpace(in.AccountID)
	if accID == "" && in.ID != "" {
		// Check existing balance item's account_id
		var existingAcc string
		if err := tx.QueryRowContext(ctx, `SELECT account_id FROM balance_items WHERE id = ? AND version_id = ?`, in.ID, versionID).Scan(&existingAcc); err == nil {
			accID = existingAcc
		}
	}
	if accID == "" && parentAccFromDB != "" {
		// Child breakdown items inherit parent's stable AccountID so manual splits match AI splits
		// and preserve cross-year YoY account identity.
		accID = parentAccFromDB
	}
	if accID == "" {
		// Try matching existing account by (display_name, platform) case-insensitively
		var matchedAcc string
		err := tx.QueryRowContext(ctx, `
			SELECT id FROM accounts
			WHERE lower(trim(display_name)) = lower(trim(?)) AND lower(trim(platform)) = lower(trim(?))
			LIMIT 1
		`, displayName, platform).Scan(&matchedAcc)
		if err == nil {
			accID = matchedAcc
		} else {
			accID = newID()
			if _, err := tx.ExecContext(ctx, `
				INSERT INTO accounts(id, display_name, platform, category, market, default_currency, archived, created_at, updated_at)
				VALUES(?, ?, ?, ?, ?, ?, 0, ?, ?)
			`, accID, displayName, platform, cat, market, curr, now, now); err != nil {
				return "", err
			}
		}
	} else {
		// Ensure account exists and update latest metadata (preserving stable account_id!)
		var exists int
		if err := tx.QueryRowContext(ctx, `SELECT 1 FROM accounts WHERE id = ?`, accID).Scan(&exists); err != nil {
			if _, err := tx.ExecContext(ctx, `
				INSERT INTO accounts(id, display_name, platform, category, market, default_currency, archived, created_at, updated_at)
				VALUES(?, ?, ?, ?, ?, ?, 0, ?, ?)
			`, accID, displayName, platform, cat, market, curr, now, now); err != nil {
				return "", err
			}
		} else if parentIDStr == "" {
			_, _ = tx.ExecContext(ctx, `
				UPDATE accounts SET display_name = ?, platform = ?, category = ?, market = ?, default_currency = ?, updated_at = ?
				WHERE id = ?
			`, displayName, platform, cat, market, curr, now, accID)
		}
	}

	// If no explicit item ID provided, check if an item for this account already exists in this version
	// (at the same parent level) to prevent duplicate entries when mentioning an account again.
	itemID := strings.TrimSpace(in.ID)
	if itemID == "" {
		var existingID string
		var qErr error
		if parentIDStr == "" {
			qErr = tx.QueryRowContext(ctx, `
				SELECT id FROM balance_items
				WHERE version_id = ? AND account_id = ? AND parent_item_id IS NULL
				LIMIT 1
			`, versionID, accID).Scan(&existingID)
		} else {
			qErr = tx.QueryRowContext(ctx, `
				SELECT id FROM balance_items
				WHERE version_id = ? AND parent_item_id = ? AND lower(trim(display_name)) = lower(trim(?)) AND source_type != ?
				LIMIT 1
			`, versionID, parentIDStr, displayName, review.SourceDerivedRemainder).Scan(&existingID)
		}
		if qErr == nil && existingID != "" {
			itemID = existingID
		}
	}
	if itemID != "" && parentIDStr != "" && itemID == parentIDStr {
		return "", fmt.Errorf("%w: 余额项不能以自身作为父项", ErrInvalidOperation)
	}

	var oldParentID string
	if itemID != "" {
		var prevParent sql.NullString
		if err := tx.QueryRowContext(ctx, `SELECT parent_item_id FROM balance_items WHERE id = ? AND version_id = ?`, itemID, versionID).Scan(&prevParent); err == nil && prevParent.Valid {
			oldParentID = strings.TrimSpace(prevParent.String)
		}
	}

	var confirmedAt any = nil
	if in.Confirmed || srcType == review.SourceManual || srcType == review.SourceAgent {
		confirmedAt = now
	}
	var carried any = nil
	if in.CarriedFromYear != nil {
		carried = *in.CarriedFromYear
	}

	note := strings.TrimSpace(in.Note)
	if itemID == "" {
		itemID = newID()
		if _, err := tx.ExecContext(ctx, `
			INSERT INTO balance_items(
				id, version_id, account_id, parent_item_id, display_name, platform, item_type, category, market,
				amount_minor, currency, valuation_date, confirmed_at, carried_from_year, is_estimated,
				include_in_total, is_unclassified, source_type, source_quote, note, sort_order, created_at, updated_at
			) VALUES(?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, 0, ?, ?)
		`, itemID, versionID, accID, parentVal, displayName, platform, itemType, cat, market,
			in.AmountMinor, curr, valDate, confirmedAt, carried, boolToInt(in.IsEstimated),
			boolToInt(include), boolToInt(in.IsUnclassified), srcType, in.SourceQuote, note, now, now); err != nil {
			return "", err
		}
	} else {
		// If updating a previously carried-over item manually/via agent with a new value, clear carried_from_year unless explicitly set
		if _, err := tx.ExecContext(ctx, `
			UPDATE balance_items
			SET account_id = ?, parent_item_id = ?, display_name = ?, platform = ?, item_type = ?, category = ?, market = ?,
			    amount_minor = ?, currency = ?, valuation_date = ?, confirmed_at = ?, carried_from_year = ?,
			    is_estimated = ?, include_in_total = ?, is_unclassified = ?, source_type = ?, source_quote = ?, note = ?, updated_at = ?
			WHERE id = ? AND version_id = ?
		`, accID, parentVal, displayName, platform, itemType, cat, market,
			in.AmountMinor, curr, valDate, confirmedAt, carried,
			boolToInt(in.IsEstimated), boolToInt(include), boolToInt(in.IsUnclassified), srcType, in.SourceQuote, note, now,
			itemID, versionID); err != nil {
			return "", err
		}
	}

	// Reconcile old parent if parent link changed
	if oldParentID != "" && oldParentID != parentIDStr {
		if err := reconcileParentTx(ctx, tx, versionID, oldParentID, now); err != nil {
			return "", err
		}
	}
	// Reconcile parent-child remainder if this item is a child OR is a parent with children
	if parentIDStr != "" {
		if err := reconcileParentTx(ctx, tx, versionID, parentIDStr, now); err != nil {
			return "", err
		}
	} else {
		if err := reconcileParentTx(ctx, tx, versionID, itemID, now); err != nil {
			return "", err
		}
	}

	return itemID, nil
}

// reconcileParentTx ensures parent items with explicit children do not double-count,
// and maintains a derived_remainder ("未分类") child for any unallocated difference.
func reconcileParentTx(ctx context.Context, tx *sql.Tx, versionID, parentID, now string) error {
	var parent review.BalanceItem
	var pInclude, pEst, pUnclass int
	var pParent sql.NullString
	var pConf sql.NullString
	var pCarried sql.NullInt64
	err := tx.QueryRowContext(ctx, `
		SELECT id, account_id, parent_item_id, display_name, platform, item_type, category, market,
		       amount_minor, currency, valuation_date, confirmed_at, carried_from_year, is_estimated,
		       include_in_total, is_unclassified, source_type, source_quote
		FROM balance_items
		WHERE id = ? AND version_id = ?
	`, parentID, versionID).Scan(
		&parent.ID, &parent.AccountID, &pParent, &parent.DisplayName, &parent.Platform, &parent.ItemType,
		&parent.Category, &parent.Market, &parent.AmountMinor, &parent.Currency, &parent.ValuationDate,
		&pConf, &pCarried, &pEst, &pInclude, &pUnclass, &parent.SourceType, &parent.SourceQuote,
	)
	if err != nil {
		if errors.Is(err, sql.ErrNoRows) {
			return nil
		}
		return err
	}

	rows, err := tx.QueryContext(ctx, `
		SELECT id, amount_minor, currency, source_type, include_in_total, item_type
		FROM balance_items
		WHERE version_id = ? AND parent_item_id = ?
	`, versionID, parentID)
	if err != nil {
		return err
	}
	defer rows.Close()

	var explicitSum int64
	explicitCount := 0
	sameCurrency := true
	var remainderID string
	for rows.Next() {
		var cid, ccurr, csrc, ctype string
		var camt int64
		var cinc int
		if err := rows.Scan(&cid, &camt, &ccurr, &csrc, &cinc, &ctype); err != nil {
			return err
		}
		if csrc == review.SourceDerivedRemainder {
			remainderID = cid
			continue
		}
		explicitCount++
		if cinc == 0 || ctype != parent.ItemType {
			continue
		}
		if review.NormalizeCurrency(ccurr) != review.NormalizeCurrency(parent.Currency) {
			sameCurrency = false
		}
		explicitSum += camt
	}
	if err := rows.Err(); err != nil {
		return err
	}

	if explicitCount == 0 {
		if remainderID != "" {
			if _, err := tx.ExecContext(ctx, `DELETE FROM balance_items WHERE id = ?`, remainderID); err != nil {
				return err
			}
		}
		if pInclude == 0 {
			if _, err := tx.ExecContext(ctx, `UPDATE balance_items SET include_in_total = 1, updated_at = ? WHERE id = ?`, now, parentID); err != nil {
				return err
			}
		}
		return nil
	}

	// Parent has explicit children -> exclude parent from totals to prevent double-counting
	if _, err := tx.ExecContext(ctx, `UPDATE balance_items SET include_in_total = 0, updated_at = ? WHERE id = ?`, now, parentID); err != nil {
		return err
	}

	if !sameCurrency {
		if remainderID != "" {
			_, _ = tx.ExecContext(ctx, `DELETE FROM balance_items WHERE id = ?`, remainderID)
		}
		return nil
	}

	rem := parent.AmountMinor - explicitSum
	if rem > 0 {
		remName := parent.DisplayName + " · 未分类余项"
		quote := fmt.Sprintf("总额 %s 扣除已拆分分项后的未分类余项，可后续补充明细", review.FormatMinorPlain(parent.AmountMinor, parent.Currency))
		var remConf any = nil
		if pConf.Valid && strings.TrimSpace(pConf.String) != "" {
			remConf = pConf.String
		} else if !pCarried.Valid {
			remConf = now
		}
		var remCarried any = nil
		if pCarried.Valid {
			remCarried = pCarried.Int64
		}
		if remainderID == "" {
			_, err := tx.ExecContext(ctx, `
				INSERT INTO balance_items(
					id, version_id, account_id, parent_item_id, display_name, platform, item_type, category, market,
					amount_minor, currency, valuation_date, confirmed_at, carried_from_year, is_estimated,
					include_in_total, is_unclassified, source_type, source_quote, sort_order, created_at, updated_at
				) VALUES(?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, 1, 1, ?, ?, 999, ?, ?)
			`, newID(), versionID, parent.AccountID, parentID, remName, parent.Platform, parent.ItemType,
				review.CatUnclassified, parent.Market, rem, parent.Currency, parent.ValuationDate,
				remConf, remCarried, pEst, review.SourceDerivedRemainder, quote, now, now)
			return err
		}
		_, err := tx.ExecContext(ctx, `
			UPDATE balance_items
			SET display_name = ?, amount_minor = ?, currency = ?, valuation_date = ?, confirmed_at = ?, carried_from_year = ?, source_quote = ?, updated_at = ?
			WHERE id = ?
		`, remName, rem, parent.Currency, parent.ValuationDate, remConf, remCarried, quote, now, remainderID)
		return err
	}

	if remainderID != "" {
		_, err := tx.ExecContext(ctx, `DELETE FROM balance_items WHERE id = ?`, remainderID)
		return err
	}
	return nil
}

// UpdateBalanceNote updates only the editable note on a balance item (forking a draft if archived)
// without altering confirmation status, valuation date, amount, or source provenance.
func (s *Store) UpdateBalanceNote(ctx context.Context, year int, itemID string, note string) (YearDetailResponse, error) {
	s.mu.Lock()
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		s.mu.Unlock()
		return YearDetailResponse{}, err
	}
	ver, forkMaps, err := s.ensureEditableDraftTx(ctx, tx, year)
	if err != nil {
		_ = tx.Rollback()
		s.mu.Unlock()
		return YearDetailResponse{}, err
	}
	itemID = forkMaps.remapBalanceID(strings.TrimSpace(itemID))
	now := s.nowISO()
	res, err := tx.ExecContext(ctx, `
		UPDATE balance_items
		SET note = ?, updated_at = ?
		WHERE id = ? AND version_id = ?
	`, strings.TrimSpace(note), now, itemID, ver.ID)
	if err != nil {
		_ = tx.Rollback()
		s.mu.Unlock()
		return YearDetailResponse{}, err
	}
	if n, _ := res.RowsAffected(); n == 0 {
		_ = tx.Rollback()
		s.mu.Unlock()
		return YearDetailResponse{}, ErrNotFound
	}
	if err := bumpVersionRevisionTx(ctx, tx, ver.ID, now); err != nil {
		_ = tx.Rollback()
		s.mu.Unlock()
		return YearDetailResponse{}, err
	}
	if err := tx.Commit(); err != nil {
		s.mu.Unlock()
		return YearDetailResponse{}, err
	}
	s.mu.Unlock()
	return s.GetYearDetail(ctx, year, "")
}

// DeleteBalanceItem deletes a balance item (and reconciles its parent if it was a child).
func (s *Store) DeleteBalanceItem(ctx context.Context, year int, itemID string) (YearDetailResponse, error) {
	s.mu.Lock()
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		s.mu.Unlock()
		return YearDetailResponse{}, err
	}
	ver, forkMaps, err := s.ensureEditableDraftTx(ctx, tx, year)
	if err != nil {
		_ = tx.Rollback()
		s.mu.Unlock()
		return YearDetailResponse{}, err
	}
	itemID = forkMaps.remapBalanceID(itemID)
	var parentID sql.NullString
	err = tx.QueryRowContext(ctx, `SELECT parent_item_id FROM balance_items WHERE id = ? AND version_id = ?`, itemID, ver.ID).Scan(&parentID)
	if err != nil {
		_ = tx.Rollback()
		s.mu.Unlock()
		if errors.Is(err, sql.ErrNoRows) {
			return YearDetailResponse{}, ErrNotFound
		}
		return YearDetailResponse{}, err
	}

	if _, err := tx.ExecContext(ctx, `DELETE FROM balance_items WHERE id = ? AND version_id = ?`, itemID, ver.ID); err != nil {
		_ = tx.Rollback()
		s.mu.Unlock()
		return YearDetailResponse{}, err
	}
	now := s.nowISO()
	if parentID.Valid && parentID.String != "" {
		if err := reconcileParentTx(ctx, tx, ver.ID, parentID.String, now); err != nil {
			_ = tx.Rollback()
			s.mu.Unlock()
			return YearDetailResponse{}, err
		}
	}
	if err := bumpVersionRevisionTx(ctx, tx, ver.ID, now); err != nil {
		_ = tx.Rollback()
		s.mu.Unlock()
		return YearDetailResponse{}, err
	}
	if err := tx.Commit(); err != nil {
		s.mu.Unlock()
		return YearDetailResponse{}, err
	}
	s.mu.Unlock()
	return s.GetYearDetail(ctx, year, "")
}

// ConfirmCarryOverItems confirms specified carry-over items (or all unconfirmed carry-over items if itemIDs is empty),
// setting confirmed_at = now while preserving their original valuation_date and carried_from_year badge.
func (s *Store) ConfirmCarryOverItems(ctx context.Context, year int, itemIDs []string) (YearDetailResponse, error) {
	s.mu.Lock()
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		s.mu.Unlock()
		return YearDetailResponse{}, err
	}
	ver, forkMaps, err := s.ensureEditableDraftTx(ctx, tx, year)
	if err != nil {
		_ = tx.Rollback()
		s.mu.Unlock()
		return YearDetailResponse{}, err
	}
	if len(itemIDs) > 0 && forkMaps.Forked {
		remapped := make([]string, len(itemIDs))
		for i, id := range itemIDs {
			remapped[i] = forkMaps.remapBalanceID(id)
		}
		itemIDs = remapped
	}
	now := s.nowISO()
	if err := confirmCarryOverTx(ctx, tx, ver.ID, itemIDs, now); err != nil {
		_ = tx.Rollback()
		s.mu.Unlock()
		return YearDetailResponse{}, err
	}
	if err := bumpVersionRevisionTx(ctx, tx, ver.ID, now); err != nil {
		_ = tx.Rollback()
		s.mu.Unlock()
		return YearDetailResponse{}, err
	}
	if err := tx.Commit(); err != nil {
		s.mu.Unlock()
		return YearDetailResponse{}, err
	}
	s.mu.Unlock()
	return s.GetYearDetail(ctx, year, "")
}

func confirmCarryOverTx(ctx context.Context, tx *sql.Tx, versionID string, itemIDs []string, now string) error {
	if len(itemIDs) == 0 {
		_, err := tx.ExecContext(ctx, `
			UPDATE balance_items
			SET confirmed_at = ?, updated_at = ?
			WHERE version_id = ? AND carried_from_year IS NOT NULL AND confirmed_at IS NULL
		`, now, now, versionID)
		return err
	}
	for _, id := range itemIDs {
		if _, err := tx.ExecContext(ctx, `
			UPDATE balance_items
			SET confirmed_at = ?, updated_at = ?
			WHERE version_id = ? AND (id = ? OR account_id = ?)
		`, now, now, versionID, id, id); err != nil {
			return err
		}
	}
	return nil
}

// UpsertCashflowItem creates or updates an annual cashflow item.
func (s *Store) UpsertCashflowItem(ctx context.Context, year int, in CashflowUpsertInput) (YearDetailResponse, error) {
	s.mu.Lock()
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		s.mu.Unlock()
		return YearDetailResponse{}, err
	}
	ver, forkMaps, err := s.ensureEditableDraftTx(ctx, tx, year)
	if err != nil {
		_ = tx.Rollback()
		s.mu.Unlock()
		return YearDetailResponse{}, err
	}
	in.ID = forkMaps.remapCashflowID(in.ID)
	in.ParentItemID = forkMaps.remapCashflowIDPtr(in.ParentItemID)
	now := s.nowISO()
	if _, err := upsertCashflowItemTx(ctx, tx, ver.ID, in, now); err != nil {
		_ = tx.Rollback()
		s.mu.Unlock()
		return YearDetailResponse{}, err
	}
	if err := bumpVersionRevisionTx(ctx, tx, ver.ID, now); err != nil {
		_ = tx.Rollback()
		s.mu.Unlock()
		return YearDetailResponse{}, err
	}
	if err := tx.Commit(); err != nil {
		s.mu.Unlock()
		return YearDetailResponse{}, err
	}
	s.mu.Unlock()
	return s.GetYearDetail(ctx, year, "")
}

func upsertCashflowItemTx(ctx context.Context, tx *sql.Tx, versionID string, in CashflowUpsertInput, now string) (string, error) {
	name := strings.TrimSpace(in.Name)
	if name == "" {
		name = review.CategoryLabel(in.Category)
	}
	dir := in.Direction
	if dir != review.DirIncome && dir != review.DirExpense && dir != review.DirAllocation {
		dir = review.DirExpense
	}
	cat := strings.TrimSpace(in.Category)
	if cat == "" {
		if dir == review.DirIncome {
			cat = "salary"
		} else if dir == review.DirAllocation {
			cat = "investment_transfer"
		} else {
			cat = "living"
		}
	}
	curr := review.NormalizeCurrency(in.Currency)
	amount := in.AmountMinor
	if amount < 0 {
		return "", fmt.Errorf("%w: 收支金额不能为负数", ErrInvalidOperation)
	}
	var monthly any = nil
	var months any = nil
	if in.MonthlyAmountMinor != nil && in.MonthsCovered != nil {
		if *in.MonthlyAmountMinor < 0 {
			return "", fmt.Errorf("%w: 月度金额不能为负数", ErrInvalidOperation)
		}
		if *in.MonthsCovered < 1 || *in.MonthsCovered > 24 {
			return "", fmt.Errorf("%w: 覆盖月数需在 1-24 之间", ErrInvalidOperation)
		}
		mc := int64(*in.MonthsCovered)
		if mc > 0 && *in.MonthlyAmountMinor > math.MaxInt64/mc {
			return "", fmt.Errorf("%w: 年化金额超出计算范围", ErrInvalidOperation)
		}
		monthly = *in.MonthlyAmountMinor
		months = *in.MonthsCovered
		amount = (*in.MonthlyAmountMinor) * mc
	}

	var parentVal any = nil
	var parentIDStr string
	include := true
	if in.ParentItemID != nil && strings.TrimSpace(*in.ParentItemID) != "" {
		parentIDStr = strings.TrimSpace(*in.ParentItemID)
		var parentGrand sql.NullString
		if err := tx.QueryRowContext(ctx, `
			SELECT parent_item_id FROM cashflow_items WHERE id = ? AND version_id = ?
		`, parentIDStr, versionID).Scan(&parentGrand); err != nil {
			if errors.Is(err, sql.ErrNoRows) {
				return "", fmt.Errorf("%w: 指定的父级收支项不存在或不属于当前版本", ErrInvalidOperation)
			}
			return "", err
		}
		if parentGrand.Valid && strings.TrimSpace(parentGrand.String) != "" {
			return "", fmt.Errorf("%w: 收支其中项仅支持两层结构", ErrInvalidOperation)
		}
		parentVal = parentIDStr
		// Sub-items ("其中项", e.g., insurance already inside total living expense) default to include_in_total = false!
		include = false
	}
	if in.IncludeInTotal != nil {
		include = *in.IncludeInTotal
	}
	srcType := in.SourceType
	if srcType == "" {
		srcType = review.SourceManual
	}

	itemID := strings.TrimSpace(in.ID)
	if itemID == "" {
		// Prevent duplicate by matching (direction, lower(name)) in same version
		var existingID string
		if err := tx.QueryRowContext(ctx, `
			SELECT id FROM cashflow_items
			WHERE version_id = ? AND direction = ? AND lower(trim(name)) = lower(trim(?))
			LIMIT 1
		`, versionID, dir, name).Scan(&existingID); err == nil {
			itemID = existingID
		}
	}
	if itemID != "" && parentIDStr != "" && itemID == parentIDStr {
		return "", fmt.Errorf("%w: 收支项不能以自身作为父项", ErrInvalidOperation)
	}

	if itemID == "" {
		itemID = newID()
		if _, err := tx.ExecContext(ctx, `
			INSERT INTO cashflow_items(
				id, version_id, direction, category, name, parent_item_id,
				monthly_amount_minor, months_covered, amount_minor, currency,
				is_estimated, include_in_total, source_type, source_quote, created_at, updated_at
			) VALUES(?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)
		`, itemID, versionID, dir, cat, name, parentVal, monthly, months, amount, curr,
			boolToInt(in.IsEstimated), boolToInt(include), srcType, in.SourceQuote, now, now); err != nil {
			return "", err
		}
	} else {
		if _, err := tx.ExecContext(ctx, `
			UPDATE cashflow_items
			SET direction = ?, category = ?, name = ?, parent_item_id = ?,
			    monthly_amount_minor = ?, months_covered = ?, amount_minor = ?, currency = ?,
			    is_estimated = ?, include_in_total = ?, source_type = ?, source_quote = ?, updated_at = ?
			WHERE id = ? AND version_id = ?
		`, dir, cat, name, parentVal, monthly, months, amount, curr,
			boolToInt(in.IsEstimated), boolToInt(include), srcType, in.SourceQuote, now, itemID, versionID); err != nil {
			return "", err
		}
	}
	return itemID, nil
}

// DeleteCashflowItem removes a cashflow row from the year's editable draft.
func (s *Store) DeleteCashflowItem(ctx context.Context, year int, itemID string) (YearDetailResponse, error) {
	s.mu.Lock()
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		s.mu.Unlock()
		return YearDetailResponse{}, err
	}
	ver, forkMaps, err := s.ensureEditableDraftTx(ctx, tx, year)
	if err != nil {
		_ = tx.Rollback()
		s.mu.Unlock()
		return YearDetailResponse{}, err
	}
	itemID = forkMaps.remapCashflowID(itemID)
	res, err := tx.ExecContext(ctx, `DELETE FROM cashflow_items WHERE id = ? AND version_id = ?`, itemID, ver.ID)
	if err != nil {
		_ = tx.Rollback()
		s.mu.Unlock()
		return YearDetailResponse{}, err
	}
	affected, _ := res.RowsAffected()
	if affected == 0 {
		_ = tx.Rollback()
		s.mu.Unlock()
		return YearDetailResponse{}, ErrNotFound
	}
	now := s.nowISO()
	if err := bumpVersionRevisionTx(ctx, tx, ver.ID, now); err != nil {
		_ = tx.Rollback()
		s.mu.Unlock()
		return YearDetailResponse{}, err
	}
	if err := tx.Commit(); err != nil {
		s.mu.Unlock()
		return YearDetailResponse{}, err
	}
	s.mu.Unlock()
	return s.GetYearDetail(ctx, year, "")
}

// CopyPriorRecurringCashflows copies recurring cashflows (excluding one-off travel expenses)
// from the nearest prior year into the current year's editable draft as estimated reference items.
func (s *Store) CopyPriorRecurringCashflows(ctx context.Context, year int) (YearDetailResponse, int, error) {
	s.mu.Lock()
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		s.mu.Unlock()
		return YearDetailResponse{}, 0, err
	}

	var priorYear int
	var priorCurVer string
	var priorArchVer sql.NullString
	err = tx.QueryRowContext(ctx, `
		SELECT year, current_version_id, latest_archived_version_id
		FROM annual_archives
		WHERE year < ?
		ORDER BY year DESC
		LIMIT 1
	`, year).Scan(&priorYear, &priorCurVer, &priorArchVer)
	if err != nil {
		_ = tx.Rollback()
		s.mu.Unlock()
		if errors.Is(err, sql.ErrNoRows) {
			return YearDetailResponse{}, 0, fmt.Errorf("%w: 没有可参考的上年档案", ErrInvalidOperation)
		}
		return YearDetailResponse{}, 0, err
	}
	srcVerID := priorCurVer
	if priorArchVer.Valid && priorArchVer.String != "" {
		srcVerID = priorArchVer.String
	}

	priorCFs, err := listCashflowsTx(ctx, tx, srcVerID)
	if err != nil {
		_ = tx.Rollback()
		s.mu.Unlock()
		return YearDetailResponse{}, 0, err
	}

	ver, _, err := s.ensureEditableDraftTx(ctx, tx, year)
	if err != nil {
		_ = tx.Rollback()
		s.mu.Unlock()
		return YearDetailResponse{}, 0, err
	}

	existingCFs, err := listCashflowsTx(ctx, tx, ver.ID)
	if err != nil {
		_ = tx.Rollback()
		s.mu.Unlock()
		return YearDetailResponse{}, 0, err
	}
	existingKeys := make(map[string]bool, len(existingCFs))
	for _, c := range existingCFs {
		existingKeys[c.Direction+"|"+strings.ToLower(strings.TrimSpace(c.Name))] = true
	}

	now := s.nowISO()
	copied := 0
	idMap := make(map[string]string)

	for pass := 0; pass < 2; pass++ {
		for _, cf := range priorCFs {
			if cf.Category == "travel" {
				continue // Skip one-off travel/big purchases
			}
			isChild := cf.ParentItemID != nil && *cf.ParentItemID != ""
			if (pass == 0 && isChild) || (pass == 1 && !isChild) {
				continue
			}
			key := cf.Direction + "|" + strings.ToLower(strings.TrimSpace(cf.Name))
			if existingKeys[key] {
				continue
			}
			var parentRef *string
			if isChild {
				if mp, ok := idMap[*cf.ParentItemID]; ok {
					parentRef = &mp
				} else {
					continue
				}
			}
			inc := cf.IncludeInTotal
			quote := fmt.Sprintf("参考 %d 年固定收支带入，请按今年实际微调", priorYear)
			newCFID, err := upsertCashflowItemTx(ctx, tx, ver.ID, CashflowUpsertInput{
				Direction:          cf.Direction,
				Category:           cf.Category,
				Name:               cf.Name,
				ParentItemID:       parentRef,
				MonthlyAmountMinor: cf.MonthlyAmountMinor,
				MonthsCovered:      cf.MonthsCovered,
				AmountMinor:        cf.AmountMinor,
				Currency:           cf.Currency,
				IsEstimated:        true,
				IncludeInTotal:     &inc,
				SourceType:         review.SourceCarryOver,
				SourceQuote:        quote,
			}, now)
			if err != nil {
				_ = tx.Rollback()
				s.mu.Unlock()
				return YearDetailResponse{}, 0, err
			}
			idMap[cf.ID] = newCFID
			existingKeys[key] = true
			copied++
		}
	}

	if copied > 0 {
		if err := bumpVersionRevisionTx(ctx, tx, ver.ID, now); err != nil {
			_ = tx.Rollback()
			s.mu.Unlock()
			return YearDetailResponse{}, 0, err
		}
	}
	if err := tx.Commit(); err != nil {
		s.mu.Unlock()
		return YearDetailResponse{}, 0, err
	}
	s.mu.Unlock()
	det, err := s.GetYearDetail(ctx, year, "")
	return det, copied, err
}

// UpsertFXRate sets or updates an exchange rate on the year's editable draft.
func (s *Store) UpsertFXRate(ctx context.Context, year int, in FXRateInput) (YearDetailResponse, error) {
	return s.UpsertFXRates(ctx, year, []FXRateInput{in})
}

// UpsertFXRates atomically sets or updates one or more exchange rates on the year's editable draft.
func (s *Store) UpsertFXRates(ctx context.Context, year int, rates []FXRateInput) (YearDetailResponse, error) {
	if len(rates) == 0 {
		return s.GetYearDetail(ctx, year, "")
	}
	s.mu.Lock()
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		s.mu.Unlock()
		return YearDetailResponse{}, err
	}
	ver, _, err := s.ensureEditableDraftTx(ctx, tx, year)
	if err != nil {
		_ = tx.Rollback()
		s.mu.Unlock()
		return YearDetailResponse{}, err
	}
	today := s.todayDate()
	for _, in := range rates {
		if err := upsertFXRateTx(ctx, tx, ver, in, today); err != nil {
			_ = tx.Rollback()
			s.mu.Unlock()
			return YearDetailResponse{}, err
		}
	}
	now := s.nowISO()
	if err := bumpVersionRevisionTx(ctx, tx, ver.ID, now); err != nil {
		_ = tx.Rollback()
		s.mu.Unlock()
		return YearDetailResponse{}, err
	}
	if err := tx.Commit(); err != nil {
		s.mu.Unlock()
		return YearDetailResponse{}, err
	}
	s.mu.Unlock()
	return s.GetYearDetail(ctx, year, "")
}

func upsertFXRateTx(ctx context.Context, tx *sql.Tx, ver review.ArchiveVersion, in FXRateInput, today string) error {
	from := review.NormalizeCurrency(in.FromCurrency)
	to := in.ToCurrency
	if strings.TrimSpace(to) == "" {
		to = ver.ReportCurrency
	}
	to = review.NormalizeCurrency(to)
	if from == to {
		return fmt.Errorf("%w: from and to currencies are identical", ErrInvalidOperation)
	}
	if in.RateMicro <= 0 {
		return fmt.Errorf("%w: rate must be positive", ErrInvalidOperation)
	}
	rateDate := strings.TrimSpace(in.RateDate)
	if rateDate == "" {
		rateDate = today
		if rateDate == "" {
			rateDate = todayDate()
		}
	}
	src := strings.TrimSpace(in.Source)
	if src == "" {
		src = "手工录入"
	}

	_, err := tx.ExecContext(ctx, `
		INSERT INTO fx_rates(id, version_id, from_currency, to_currency, rate_micro, rate_date, source)
		VALUES(?, ?, ?, ?, ?, ?, ?)
		ON CONFLICT(version_id, from_currency, to_currency)
		DO UPDATE SET rate_micro = excluded.rate_micro, rate_date = excluded.rate_date, source = excluded.source
	`, newID(), ver.ID, from, to, in.RateMicro, rateDate, src)
	return err
}

// DeleteFXRate deletes an FX rate from the year's editable draft.
func (s *Store) DeleteFXRate(ctx context.Context, year int, fromCurr string) (YearDetailResponse, error) {
	s.mu.Lock()
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		s.mu.Unlock()
		return YearDetailResponse{}, err
	}
	ver, _, err := s.ensureEditableDraftTx(ctx, tx, year)
	if err != nil {
		_ = tx.Rollback()
		s.mu.Unlock()
		return YearDetailResponse{}, err
	}
	from := review.NormalizeCurrency(fromCurr)
	to := review.NormalizeCurrency(ver.ReportCurrency)
	_, err = tx.ExecContext(ctx, `DELETE FROM fx_rates WHERE version_id = ? AND from_currency = ? AND to_currency = ?`, ver.ID, from, to)
	if err != nil {
		_ = tx.Rollback()
		s.mu.Unlock()
		return YearDetailResponse{}, err
	}
	now := s.nowISO()
	if err := bumpVersionRevisionTx(ctx, tx, ver.ID, now); err != nil {
		_ = tx.Rollback()
		s.mu.Unlock()
		return YearDetailResponse{}, err
	}
	if err := tx.Commit(); err != nil {
		s.mu.Unlock()
		return YearDetailResponse{}, err
	}
	s.mu.Unlock()
	return s.GetYearDetail(ctx, year, "")
}

// UpdateSelfReportedSavings sets or clears the user's self-reported annual savings.
func (s *Store) UpdateSelfReportedSavings(ctx context.Context, year int, in SavingsUpdateInput) (YearDetailResponse, error) {
	s.mu.Lock()
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		s.mu.Unlock()
		return YearDetailResponse{}, err
	}
	ver, _, err := s.ensureEditableDraftTx(ctx, tx, year)
	if err != nil {
		_ = tx.Rollback()
		s.mu.Unlock()
		return YearDetailResponse{}, err
	}
	now := s.nowISO()
	if err := updateSelfReportedSavingsTx(ctx, tx, ver, in, now); err != nil {
		_ = tx.Rollback()
		s.mu.Unlock()
		return YearDetailResponse{}, err
	}
	if err := bumpVersionRevisionTx(ctx, tx, ver.ID, now); err != nil {
		_ = tx.Rollback()
		s.mu.Unlock()
		return YearDetailResponse{}, err
	}
	if err := tx.Commit(); err != nil {
		s.mu.Unlock()
		return YearDetailResponse{}, err
	}
	s.mu.Unlock()
	return s.GetYearDetail(ctx, year, "")
}

func updateSelfReportedSavingsTx(ctx context.Context, tx *sql.Tx, ver review.ArchiveVersion, in SavingsUpdateInput, now string) error {
	if in.Clear || in.AmountMinor == nil {
		_, err := tx.ExecContext(ctx, `
			UPDATE archive_versions
			SET self_reported_savings_minor = NULL, self_reported_savings_estimated = 0,
			    self_reported_savings_source = '', updated_at = ?
			WHERE id = ?
		`, now, ver.ID)
		return err
	}
	curr := in.Currency
	if strings.TrimSpace(curr) == "" {
		curr = ver.ReportCurrency
	}
	curr = review.NormalizeCurrency(curr)
	_, err := tx.ExecContext(ctx, `
		UPDATE archive_versions
		SET self_reported_savings_minor = ?, self_reported_savings_currency = ?,
		    self_reported_savings_estimated = ?, self_reported_savings_source = ?, updated_at = ?
		WHERE id = ?
	`, *in.AmountMinor, curr, boolToInt(in.IsEstimated), in.SourceQuote, now, ver.ID)
	return err
}

// UpdateVersionNotes updates free-form review notes on the year's editable draft.
func (s *Store) UpdateVersionNotes(ctx context.Context, year int, notes string) (YearDetailResponse, error) {
	s.mu.Lock()
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		s.mu.Unlock()
		return YearDetailResponse{}, err
	}
	ver, _, err := s.ensureEditableDraftTx(ctx, tx, year)
	if err != nil {
		_ = tx.Rollback()
		s.mu.Unlock()
		return YearDetailResponse{}, err
	}
	now := s.nowISO()
	if _, err := tx.ExecContext(ctx, `UPDATE archive_versions SET notes = ?, updated_at = ? WHERE id = ?`, notes, now, ver.ID); err != nil {
		_ = tx.Rollback()
		s.mu.Unlock()
		return YearDetailResponse{}, err
	}
	if err := bumpVersionRevisionTx(ctx, tx, ver.ID, now); err != nil {
		_ = tx.Rollback()
		s.mu.Unlock()
		return YearDetailResponse{}, err
	}
	if err := tx.Commit(); err != nil {
		s.mu.Unlock()
		return YearDetailResponse{}, err
	}
	s.mu.Unlock()
	return s.GetYearDetail(ctx, year, "")
}

// UpdateYearReportCurrency changes the report currency of a year's editable draft version.
func (s *Store) UpdateYearReportCurrency(ctx context.Context, year int, reportCurrency string) (YearDetailResponse, error) {
	curr := review.NormalizeCurrency(reportCurrency)
	if curr == "" {
		return YearDetailResponse{}, fmt.Errorf("%w: report_currency is required", ErrInvalidOperation)
	}

	s.mu.Lock()
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		s.mu.Unlock()
		return YearDetailResponse{}, err
	}
	ver, _, err := s.ensureEditableDraftTx(ctx, tx, year)
	if err != nil {
		_ = tx.Rollback()
		s.mu.Unlock()
		return YearDetailResponse{}, err
	}
	now := s.nowISO()
	if _, err := tx.ExecContext(ctx, `UPDATE archive_versions SET report_currency = ?, updated_at = ? WHERE id = ?`, curr, now, ver.ID); err != nil {
		_ = tx.Rollback()
		s.mu.Unlock()
		return YearDetailResponse{}, err
	}
	if _, err := tx.ExecContext(ctx, `UPDATE annual_archives SET report_currency = ?, updated_at = ? WHERE year = ?`, curr, now, year); err != nil {
		_ = tx.Rollback()
		s.mu.Unlock()
		return YearDetailResponse{}, err
	}
	// If currency actually changed, reset unsaved next-year plan numeric values & scenarios
	// so old currency minor units are never re-labeled under the new currency!
	if curr != review.NormalizeCurrency(ver.ReportCurrency) {
		var unsavedPlanID string
		if err := tx.QueryRowContext(ctx, `SELECT id FROM next_year_plans WHERE base_year = ? AND saved_at IS NULL`, year).Scan(&unsavedPlanID); err == nil && unsavedPlanID != "" {
			_, _ = tx.ExecContext(ctx, `
				UPDATE next_year_plans
				SET report_currency = ?, opening_cash_minor = 0, opening_cash_overridden = 0,
				    expected_income_minor = NULL, living_and_insurance_minor = NULL,
				    regular_debt_service_minor = 0, one_off_expense_minor = 0, income_stress_drop_minor = 0,
				    selected_scenario_id = NULL, updated_at = ?
				WHERE id = ?
			`, curr, now, unsavedPlanID)
			_, _ = tx.ExecContext(ctx, `DELETE FROM plan_scenarios WHERE plan_id = ?`, unsavedPlanID)
			_, _ = tx.ExecContext(ctx, `DELETE FROM app_settings WHERE key = ?`, planCustomizedKey(year))
		}
	}
	if err := bumpVersionRevisionTx(ctx, tx, ver.ID, now); err != nil {
		_ = tx.Rollback()
		s.mu.Unlock()
		return YearDetailResponse{}, err
	}
	if err := tx.Commit(); err != nil {
		s.mu.Unlock()
		return YearDetailResponse{}, err
	}
	s.mu.Unlock()
	return s.GetYearDetail(ctx, year, "")
}

// DiscardDraftVersion deletes an unarchived post-archive draft (v2+) and reverts to latest_archived_version_id.
func (s *Store) DiscardDraftVersion(ctx context.Context, year int) (YearDetailResponse, error) {
	s.mu.Lock()
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		s.mu.Unlock()
		return YearDetailResponse{}, err
	}
	arch, err := getArchiveTx(ctx, tx, year)
	if err != nil {
		_ = tx.Rollback()
		s.mu.Unlock()
		return YearDetailResponse{}, err
	}
	ver, err := getVersionTx(ctx, tx, arch.CurrentVersionID)
	if err != nil {
		_ = tx.Rollback()
		s.mu.Unlock()
		return YearDetailResponse{}, err
	}
	if ver.Status != review.StatusDraft || arch.LatestArchivedVersionID == nil || *arch.LatestArchivedVersionID == "" || *arch.LatestArchivedVersionID == ver.ID {
		_ = tx.Rollback()
		s.mu.Unlock()
		return YearDetailResponse{}, fmt.Errorf("%w: 当前没有可放弃的修订草稿版本", ErrInvalidOperation)
	}
	fallbackVerID := *arch.LatestArchivedVersionID
	fallbackVer, err := getVersionTx(ctx, tx, fallbackVerID)
	if err != nil {
		_ = tx.Rollback()
		s.mu.Unlock()
		return YearDetailResponse{}, err
	}
	now := s.nowISO()
	// Re-point any plan referencing the discarded draft back to the archived version first (FK constraint)
	if _, err := tx.ExecContext(ctx, `UPDATE next_year_plans SET base_version_id = ?, updated_at = ? WHERE base_version_id = ?`, fallbackVerID, now, ver.ID); err != nil {
		_ = tx.Rollback()
		s.mu.Unlock()
		return YearDetailResponse{}, err
	}
	if review.NormalizeCurrency(fallbackVer.ReportCurrency) != review.NormalizeCurrency(ver.ReportCurrency) {
		var unsavedPlanID string
		if err := tx.QueryRowContext(ctx, `SELECT id FROM next_year_plans WHERE base_year = ? AND saved_at IS NULL`, year).Scan(&unsavedPlanID); err == nil && unsavedPlanID != "" {
			_, _ = tx.ExecContext(ctx, `
				UPDATE next_year_plans
				SET report_currency = ?, opening_cash_minor = 0, opening_cash_overridden = 0,
				    expected_income_minor = NULL, living_and_insurance_minor = NULL,
				    regular_debt_service_minor = 0, one_off_expense_minor = 0, income_stress_drop_minor = 0,
				    selected_scenario_id = NULL, updated_at = ?
				WHERE id = ?
			`, fallbackVer.ReportCurrency, now, unsavedPlanID)
			_, _ = tx.ExecContext(ctx, `DELETE FROM plan_scenarios WHERE plan_id = ?`, unsavedPlanID)
			_, _ = tx.ExecContext(ctx, `DELETE FROM app_settings WHERE key = ?`, planCustomizedKey(year))
		}
	}
	if _, err := tx.ExecContext(ctx, `UPDATE annual_archives SET current_version_id = ?, report_currency = ?, status = 'archived', updated_at = ? WHERE year = ?`,
		fallbackVerID, fallbackVer.ReportCurrency, now, year); err != nil {
		_ = tx.Rollback()
		s.mu.Unlock()
		return YearDetailResponse{}, err
	}
	if _, err := tx.ExecContext(ctx, `DELETE FROM archive_versions WHERE id = ?`, ver.ID); err != nil {
		_ = tx.Rollback()
		s.mu.Unlock()
		return YearDetailResponse{}, err
	}
	if err := tx.Commit(); err != nil {
		s.mu.Unlock()
		return YearDetailResponse{}, err
	}
	s.mu.Unlock()
	return s.GetYearDetail(ctx, year, fallbackVerID)
}

// DeleteYearArchive permanently deletes an entire annual archive along with its versions, plans, and chat turns.
func (s *Store) DeleteYearArchive(ctx context.Context, year int) error {
	s.mu.Lock()
	defer s.mu.Unlock()

	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	if _, err := getArchiveTx(ctx, tx, year); err != nil {
		_ = tx.Rollback()
		return err
	}
	if _, err := tx.ExecContext(ctx, `DELETE FROM next_year_plans WHERE base_year = ?`, year); err != nil {
		_ = tx.Rollback()
		return err
	}
	_, _ = tx.ExecContext(ctx, `DELETE FROM app_settings WHERE key = ?`, planCustomizedKey(year))
	if _, err := tx.ExecContext(ctx, `DELETE FROM chat_turns WHERE year = ?`, year); err != nil {
		_ = tx.Rollback()
		return err
	}
	if _, err := tx.ExecContext(ctx, `DELETE FROM idempotency_keys WHERE year = ?`, year); err != nil {
		_ = tx.Rollback()
		return err
	}
	if _, err := tx.ExecContext(ctx, `DELETE FROM archive_versions WHERE year = ?`, year); err != nil {
		_ = tx.Rollback()
		return err
	}
	if _, err := tx.ExecContext(ctx, `DELETE FROM annual_archives WHERE year = ?`, year); err != nil {
		_ = tx.Rollback()
		return err
	}
	return tx.Commit()
}

// --- Internal query helpers ---

func (s *Store) getArchiveLocked(ctx context.Context, year int) (review.AnnualArchive, error) {
	return getArchiveQuery(ctx, s.db, year)
}

func getArchiveTx(ctx context.Context, tx *sql.Tx, year int) (review.AnnualArchive, error) {
	return getArchiveQuery(ctx, tx, year)
}

type queryRower interface {
	QueryRowContext(ctx context.Context, query string, args ...any) *sql.Row
	QueryContext(ctx context.Context, query string, args ...any) (*sql.Rows, error)
}

func getArchiveQuery(ctx context.Context, q queryRower, year int) (review.AnnualArchive, error) {
	var a review.AnnualArchive
	var latestArch sql.NullString
	err := q.QueryRowContext(ctx, `
		SELECT year, report_currency, status, current_version_id, latest_archived_version_id, created_at, updated_at
		FROM annual_archives WHERE year = ?
	`, year).Scan(&a.Year, &a.ReportCurrency, &a.Status, &a.CurrentVersionID, &latestArch, &a.CreatedAt, &a.UpdatedAt)
	if err != nil {
		if errors.Is(err, sql.ErrNoRows) {
			return a, ErrNotFound
		}
		return a, err
	}
	if latestArch.Valid {
		v := latestArch.String
		a.LatestArchivedVersionID = &v
	}
	return a, nil
}

func (s *Store) getVersionLocked(ctx context.Context, versionID string) (review.ArchiveVersion, error) {
	return getVersionQuery(ctx, s.db, versionID)
}

func getVersionTx(ctx context.Context, tx *sql.Tx, versionID string) (review.ArchiveVersion, error) {
	return getVersionQuery(ctx, tx, versionID)
}

func getVersionQuery(ctx context.Context, q queryRower, versionID string) (review.ArchiveVersion, error) {
	var v review.ArchiveVersion
	var selfSav sql.NullInt64
	var selfEst int
	var archAt sql.NullString
	err := q.QueryRowContext(ctx, `
		SELECT id, year, version_no, archive_date, daily_seq, status, revision, report_currency,
		       self_reported_savings_minor, self_reported_savings_currency,
		       self_reported_savings_estimated, self_reported_savings_source,
		       notes, archived_at, created_at, updated_at
		FROM archive_versions WHERE id = ?
	`, versionID).Scan(
		&v.ID, &v.Year, &v.VersionNo, &v.ArchiveDate, &v.DailySeq, &v.Status, &v.Revision, &v.ReportCurrency,
		&selfSav, &v.SelfReportedSavingsCurrency, &selfEst, &v.SelfReportedSavingsSource,
		&v.Notes, &archAt, &v.CreatedAt, &v.UpdatedAt,
	)
	if err != nil {
		if errors.Is(err, sql.ErrNoRows) {
			return v, ErrNotFound
		}
		return v, err
	}
	if selfSav.Valid {
		val := selfSav.Int64
		v.SelfReportedSavingsMinor = &val
	}
	v.SelfReportedSavingsEstimated = selfEst != 0
	if archAt.Valid {
		s := archAt.String
		v.ArchivedAt = &s
	}
	v.VersionLabel = v.DisplayLabel()
	return v, nil
}

func (s *Store) listVersionsLocked(ctx context.Context, year int) ([]review.ArchiveVersion, error) {
	rows, err := s.db.QueryContext(ctx, `
		SELECT id, year, version_no, archive_date, daily_seq, status, revision, report_currency,
		       self_reported_savings_minor, self_reported_savings_currency,
		       self_reported_savings_estimated, self_reported_savings_source,
		       notes, archived_at, created_at, updated_at
		FROM archive_versions WHERE year = ? ORDER BY version_no DESC
	`, year)
	if err != nil {
		return nil, err
	}
	defer rows.Close()

	out := make([]review.ArchiveVersion, 0)
	for rows.Next() {
		var v review.ArchiveVersion
		var selfSav sql.NullInt64
		var selfEst int
		var archAt sql.NullString
		if err := rows.Scan(
			&v.ID, &v.Year, &v.VersionNo, &v.ArchiveDate, &v.DailySeq, &v.Status, &v.Revision, &v.ReportCurrency,
			&selfSav, &v.SelfReportedSavingsCurrency, &selfEst, &v.SelfReportedSavingsSource,
			&v.Notes, &archAt, &v.CreatedAt, &v.UpdatedAt,
		); err != nil {
			return nil, err
		}
		if selfSav.Valid {
			val := selfSav.Int64
			v.SelfReportedSavingsMinor = &val
		}
		v.SelfReportedSavingsEstimated = selfEst != 0
		if archAt.Valid {
			s := archAt.String
			v.ArchivedAt = &s
		}
		v.VersionLabel = v.DisplayLabel()
		out = append(out, v)
	}
	return out, rows.Err()
}

func (s *Store) listBalancesLocked(ctx context.Context, versionID string) ([]review.BalanceItem, error) {
	return listBalancesQuery(ctx, s.db, versionID)
}

func listBalancesTx(ctx context.Context, tx *sql.Tx, versionID string) ([]review.BalanceItem, error) {
	return listBalancesQuery(ctx, tx, versionID)
}

func listBalancesQuery(ctx context.Context, q queryRower, versionID string) ([]review.BalanceItem, error) {
	rows, err := q.QueryContext(ctx, `
		SELECT id, version_id, account_id, parent_item_id, display_name, platform, item_type, category, market,
		       amount_minor, currency, valuation_date, confirmed_at, carried_from_year, is_estimated,
		       include_in_total, is_unclassified, source_type, source_quote, note,
		       frozen_fx_rate_micro, frozen_converted_minor, sort_order, created_at, updated_at
		FROM balance_items
		WHERE version_id = ?
		ORDER BY item_type ASC, sort_order ASC, created_at ASC
	`, versionID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()

	out := make([]review.BalanceItem, 0)
	for rows.Next() {
		var b review.BalanceItem
		var parentID, confAt sql.NullString
		var carried, frozenFX, frozenConv sql.NullInt64
		var isEst, incTotal, isUnclass int
		if err := rows.Scan(
			&b.ID, &b.VersionID, &b.AccountID, &parentID, &b.DisplayName, &b.Platform, &b.ItemType, &b.Category, &b.Market,
			&b.AmountMinor, &b.Currency, &b.ValuationDate, &confAt, &carried, &isEst,
			&incTotal, &isUnclass, &b.SourceType, &b.SourceQuote, &b.Note,
			&frozenFX, &frozenConv, &b.SortOrder, &b.CreatedAt, &b.UpdatedAt,
		); err != nil {
			return nil, err
		}
		if parentID.Valid {
			p := parentID.String
			b.ParentItemID = &p
		}
		if confAt.Valid {
			c := confAt.String
			b.ConfirmedAt = &c
		}
		if carried.Valid {
			cy := int(carried.Int64)
			b.CarriedFromYear = &cy
		}
		if frozenFX.Valid {
			f := frozenFX.Int64
			b.FrozenFXRateMicro = &f
		}
		if frozenConv.Valid {
			fc := frozenConv.Int64
			b.FrozenConvertedMinor = &fc
		}
		b.IsEstimated = isEst != 0
		b.IncludeInTotal = incTotal != 0
		b.IsUnclassified = isUnclass != 0
		out = append(out, b)
	}
	return out, rows.Err()
}

func (s *Store) listCashflowsLocked(ctx context.Context, versionID string) ([]review.CashflowItem, error) {
	return listCashflowsQuery(ctx, s.db, versionID)
}

func listCashflowsTx(ctx context.Context, tx *sql.Tx, versionID string) ([]review.CashflowItem, error) {
	return listCashflowsQuery(ctx, tx, versionID)
}

func listCashflowsQuery(ctx context.Context, q queryRower, versionID string) ([]review.CashflowItem, error) {
	rows, err := q.QueryContext(ctx, `
		SELECT id, version_id, direction, category, name, parent_item_id,
		       monthly_amount_minor, months_covered, amount_minor, currency,
		       is_estimated, include_in_total, source_type, source_quote,
		       frozen_fx_rate_micro, frozen_converted_minor, created_at, updated_at
		FROM cashflow_items
		WHERE version_id = ?
		ORDER BY direction ASC, created_at ASC
	`, versionID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()

	out := make([]review.CashflowItem, 0)
	for rows.Next() {
		var cf review.CashflowItem
		var parentID sql.NullString
		var monthly, months, frozenFX, frozenConv sql.NullInt64
		var isEst, incTotal int
		if err := rows.Scan(
			&cf.ID, &cf.VersionID, &cf.Direction, &cf.Category, &cf.Name, &parentID,
			&monthly, &months, &cf.AmountMinor, &cf.Currency,
			&isEst, &incTotal, &cf.SourceType, &cf.SourceQuote,
			&frozenFX, &frozenConv, &cf.CreatedAt, &cf.UpdatedAt,
		); err != nil {
			return nil, err
		}
		if parentID.Valid {
			p := parentID.String
			cf.ParentItemID = &p
		}
		if monthly.Valid {
			m := monthly.Int64
			cf.MonthlyAmountMinor = &m
		}
		if months.Valid {
			mc := int(months.Int64)
			cf.MonthsCovered = &mc
		}
		if frozenFX.Valid {
			f := frozenFX.Int64
			cf.FrozenFXRateMicro = &f
		}
		if frozenConv.Valid {
			fc := frozenConv.Int64
			cf.FrozenConvertedMinor = &fc
		}
		cf.IsEstimated = isEst != 0
		cf.IncludeInTotal = incTotal != 0
		out = append(out, cf)
	}
	return out, rows.Err()
}

func (s *Store) listFXRatesLocked(ctx context.Context, versionID string) ([]review.FXRate, error) {
	return listFXRatesQuery(ctx, s.db, versionID)
}

func listFXRatesTx(ctx context.Context, tx *sql.Tx, versionID string) ([]review.FXRate, error) {
	return listFXRatesQuery(ctx, tx, versionID)
}

func listFXRatesQuery(ctx context.Context, q queryRower, versionID string) ([]review.FXRate, error) {
	rows, err := q.QueryContext(ctx, `
		SELECT id, version_id, from_currency, to_currency, rate_micro, rate_date, source
		FROM fx_rates
		WHERE version_id = ?
		ORDER BY from_currency ASC
	`, versionID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()

	out := make([]review.FXRate, 0)
	for rows.Next() {
		var r review.FXRate
		if err := rows.Scan(&r.ID, &r.VersionID, &r.FromCurrency, &r.ToCurrency, &r.RateMicro, &r.RateDate, &r.Source); err != nil {
			return nil, err
		}
		out = append(out, r)
	}
	return out, rows.Err()
}

func (s *Store) loadDatasetLocked(ctx context.Context, arch review.AnnualArchive, versionID string) (review.YearDataset, error) {
	ver, err := s.getVersionLocked(ctx, versionID)
	if err != nil {
		return review.YearDataset{}, err
	}
	bals, err := s.listBalancesLocked(ctx, ver.ID)
	if err != nil {
		return review.YearDataset{}, err
	}
	cfs, err := s.listCashflowsLocked(ctx, ver.ID)
	if err != nil {
		return review.YearDataset{}, err
	}
	fxs, err := s.listFXRatesLocked(ctx, ver.ID)
	if err != nil {
		return review.YearDataset{}, err
	}
	return review.YearDataset{
		Archive:   arch,
		Version:   ver,
		Balances:  bals,
		Cashflows: cfs,
		FXRates:   fxs,
	}, nil
}
