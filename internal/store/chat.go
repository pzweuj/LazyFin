package store

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"strings"

	"lazyfin/internal/review"
)

// ChatTurn records one dialogue exchange and its candidate draft proposal.
type ChatTurn struct {
	ID             string          `json:"id"`
	Year           int             `json:"year"`
	UserMessage    string          `json:"user_message"`
	AssistantReply string          `json:"assistant_reply"`
	ProposalJSON   json.RawMessage `json:"proposal"`
	Status         string          `json:"status"` // pending | confirmed | dismissed
	CreatedAt      string          `json:"created_at"`
}

// CandidateOperation represents a single validated, user-editable operation ready for atomic batch confirmation.
type CandidateOperation struct {
	OpID             string                   `json:"op_id"`
	Kind             string                   `json:"kind"` // upsert_balance | delete_balance | carry_over_remaining | set_savings | upsert_cashflow | upsert_fx_rate | set_plan_preference
	Selected         bool                     `json:"selected"`
	Summary          string                   `json:"summary"`
	SourceQuote      string                   `json:"source_quote"`
	NeedsFXCurrency  string                   `json:"needs_fx_currency,omitempty"`
	Balance          *CandidateBalanceOp      `json:"balance,omitempty"`
	DeleteBalance    *CandidateDeleteBalanceOp `json:"delete_balance,omitempty"`
	CarryOverItemIDs []string                 `json:"carry_over_item_ids,omitempty"`
	Savings          *SavingsUpdateInput      `json:"savings,omitempty"`
	Cashflow         *CashflowUpsertInput     `json:"cashflow,omitempty"`
	CashflowParentName string                 `json:"cashflow_parent_name,omitempty"`
	FXRate           *FXRateInput             `json:"fx_rate,omitempty"`
	PlanPreference   *CandidatePlanPrefOp     `json:"plan_preference,omitempty"`
}

// CandidateDeleteBalanceOp describes removing a closed account or paid-off debt from the current year snapshot.
type CandidateDeleteBalanceOp struct {
	ItemID      string `json:"item_id,omitempty"`
	AccountID   string `json:"account_id,omitempty"`
	DisplayName string `json:"display_name"`
}

// CandidateBalanceOp describes a balance upsert with optional nested breakdown children.
type CandidateBalanceOp struct {
	AccountID     string               `json:"account_id,omitempty"`
	ItemID        string               `json:"item_id,omitempty"`
	DisplayName   string               `json:"display_name"`
	Platform      string               `json:"platform"`
	ItemType      string               `json:"item_type"`
	Category      string               `json:"category"`
	Market        string               `json:"market"`
	AmountMinor   int64                `json:"amount_minor"`
	Currency      string               `json:"currency"`
	ValuationDate string               `json:"valuation_date"`
	IsEstimated   bool                 `json:"is_estimated"`
	SourceQuote   string               `json:"source_quote"`
	Note          string               `json:"note,omitempty"`
	Children      []CandidateBalanceOp `json:"children,omitempty"`
}

// CandidatePlanPrefOp stores a planning preference extracted during annual review chat.
type CandidatePlanPrefOp struct {
	Note                 string `json:"note"`
	SuggestedPreset      string `json:"suggested_preset,omitempty"`
	ExpectedIncomeMinor  *int64 `json:"expected_income_minor,omitempty"`
	LivingExpenseMinor   *int64 `json:"living_expense_minor,omitempty"`
}

// ConfirmRequest commits selected candidate operations atomically with optimistic locking & idempotency.
type ConfirmRequest struct {
	VersionID        string               `json:"version_id"`
	ExpectedRevision int                  `json:"expected_revision"`
	IdempotencyKey   string               `json:"idempotency_key"`
	TurnID           string               `json:"turn_id,omitempty"`
	Operations       []CandidateOperation `json:"operations"`
}

// ConfirmResponse reports the result of an idempotent confirmation commit.
type ConfirmResponse struct {
	AppliedCount int                `json:"applied_count"`
	Duplicate    bool               `json:"duplicate"`
	Detail       YearDetailResponse `json:"detail"`
}

// ListChatTurns lists dialogue history for a year.
func (s *Store) ListChatTurns(ctx context.Context, year int) ([]ChatTurn, error) {
	s.mu.RLock()
	defer s.mu.RUnlock()

	rows, err := s.db.QueryContext(ctx, `
		SELECT id, year, user_message, assistant_reply, proposal_json, status, created_at
		FROM chat_turns WHERE year = ? ORDER BY created_at ASC
	`, year)
	if err != nil {
		return nil, err
	}
	defer rows.Close()

	out := make([]ChatTurn, 0)
	for rows.Next() {
		var t ChatTurn
		var propStr string
		if err := rows.Scan(&t.ID, &t.Year, &t.UserMessage, &t.AssistantReply, &propStr, &t.Status, &t.CreatedAt); err != nil {
			return nil, err
		}
		if propStr == "" {
			propStr = "{}"
		}
		t.ProposalJSON = json.RawMessage(propStr)
		out = append(out, t)
	}
	return out, rows.Err()
}

// SaveChatTurn persists a dialogue exchange for the year.
func (s *Store) SaveChatTurn(ctx context.Context, year int, userMsg, assistantReply string, proposal any) (ChatTurn, error) {
	s.mu.Lock()
	defer s.mu.Unlock()

	propBytes, err := json.Marshal(proposal)
	if err != nil {
		propBytes = []byte("{}")
	}
	turn := ChatTurn{
		ID:             newID(),
		Year:           year,
		UserMessage:    userMsg,
		AssistantReply: assistantReply,
		ProposalJSON:   json.RawMessage(propBytes),
		Status:         "pending",
		CreatedAt:      nowISO(),
	}
	_, err = s.db.ExecContext(ctx, `
		INSERT INTO chat_turns(id, year, user_message, assistant_reply, proposal_json, status, created_at)
		VALUES(?, ?, ?, ?, ?, ?, ?)
	`, turn.ID, turn.Year, turn.UserMessage, turn.AssistantReply, string(propBytes), turn.Status, turn.CreatedAt)
	return turn, err
}

// DismissChatTurn marks a pending chat proposal turn as dismissed so it does not reappear on reload.
func (s *Store) DismissChatTurn(ctx context.Context, year int, turnID string) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	res, err := s.db.ExecContext(ctx, `
		UPDATE chat_turns SET status = 'dismissed'
		WHERE id = ? AND year = ? AND status = 'pending'
	`, turnID, year)
	if err != nil {
		return err
	}
	if n, _ := res.RowsAffected(); n == 0 {
		// Verify whether turn exists at all (idempotent if already dismissed/confirmed)
		var exists int
		if err := s.db.QueryRowContext(ctx, `SELECT 1 FROM chat_turns WHERE id = ? AND year = ?`, turnID, year).Scan(&exists); err != nil {
			if errors.Is(err, sql.ErrNoRows) {
				return ErrNotFound
			}
			return err
		}
	}
	return nil
}

// ConfirmProposal applies a batch of candidate operations atomically with idempotency and revision check.
func (s *Store) ConfirmProposal(ctx context.Context, year int, req ConfirmRequest) (ConfirmResponse, error) {
	if strings.TrimSpace(req.IdempotencyKey) == "" {
		return ConfirmResponse{}, fmt.Errorf("%w: idempotency_key is required", ErrInvalidOperation)
	}

	s.mu.Lock()
	// Check idempotency key first (scoped to year to prevent cross-year replay)
	var cachedResp string
	var cachedYear int
	err := s.db.QueryRowContext(ctx, `SELECT year, response_json FROM idempotency_keys WHERE key = ?`, req.IdempotencyKey).Scan(&cachedYear, &cachedResp)
	if err == nil {
		s.mu.Unlock()
		if cachedYear != year {
			return ConfirmResponse{}, fmt.Errorf("%w: idempotency key already used for another year", ErrInvalidOperation)
		}
		var resp ConfirmResponse
		if unErr := json.Unmarshal([]byte(cachedResp), &resp); unErr == nil {
			resp.Duplicate = true
			// Refresh latest detail view while keeping duplicate=true
			if fresh, fErr := s.GetYearDetail(ctx, year, ""); fErr == nil {
				resp.Detail = fresh
			}
			return resp, nil
		}
	} else if !errors.Is(err, sql.ErrNoRows) {
		s.mu.Unlock()
		return ConfirmResponse{}, err
	}

	selectedCount := 0
	for _, op := range req.Operations {
		if op.Selected {
			selectedCount++
		}
	}
	if selectedCount == 0 {
		s.mu.Unlock()
		return ConfirmResponse{}, fmt.Errorf("%w: 请至少勾选一项候选修改", ErrInvalidOperation)
	}

	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		s.mu.Unlock()
		return ConfirmResponse{}, err
	}

	arch, err := getArchiveTx(ctx, tx, year)
	if err != nil {
		_ = tx.Rollback()
		s.mu.Unlock()
		return ConfirmResponse{}, err
	}
	curVer, err := getVersionTx(ctx, tx, arch.CurrentVersionID)
	if err != nil {
		_ = tx.Rollback()
		s.mu.Unlock()
		return ConfirmResponse{}, err
	}

	// Optimistic version/revision check (prevents stale draft overwriting newer edits)
	if req.VersionID != "" && req.VersionID != curVer.ID {
		_ = tx.Rollback()
		s.mu.Unlock()
		return ConfirmResponse{}, ErrVersionConflict
	}
	if req.ExpectedRevision > 0 && req.ExpectedRevision != curVer.Revision {
		_ = tx.Rollback()
		s.mu.Unlock()
		return ConfirmResponse{}, ErrVersionConflict
	}

	ver, forkMaps, err := s.ensureEditableDraftTx(ctx, tx, year)
	if err != nil {
		_ = tx.Rollback()
		s.mu.Unlock()
		return ConfirmResponse{}, err
	}

	now := s.nowISO()
	today := s.todayDate()
	applied := 0

	// Apply operations in deterministic dependency order:
	// 1. FX rates -> 2. Balances (deletes, upserts, carry-over) -> 3. Savings & Cashflows (parents before sub-items) -> 4. Plan preferences
	orderedOps := orderCandidateOperations(req.Operations)
	cashflowIDByName := make(map[string]string)

	for _, op := range orderedOps {
		if !op.Selected {
			continue
		}
		switch op.Kind {
		case "upsert_balance":
			if op.Balance == nil {
				continue
			}
			cb := *op.Balance
			cb.ItemID = forkMaps.remapBalanceID(cb.ItemID)
			if len(cb.Children) > 0 {
				children := make([]CandidateBalanceOp, len(cb.Children))
				for i, ch := range cb.Children {
					ch.ItemID = forkMaps.remapBalanceID(ch.ItemID)
					children[i] = ch
				}
				cb.Children = children
			}
			if err := applyCandidateBalanceTx(ctx, tx, ver.ID, cb, op.SourceQuote, now, today); err != nil {
				_ = tx.Rollback()
				s.mu.Unlock()
				return ConfirmResponse{}, err
			}
			applied++

		case "delete_balance":
			if op.DeleteBalance == nil {
				continue
			}
			del := *op.DeleteBalance
			del.ItemID = forkMaps.remapBalanceID(del.ItemID)
			if err := applyCandidateDeleteBalanceTx(ctx, tx, ver.ID, del, now); err != nil {
				_ = tx.Rollback()
				s.mu.Unlock()
				return ConfirmResponse{}, err
			}
			applied++

		case "carry_over_remaining":
			ids := op.CarryOverItemIDs
			if len(ids) > 0 && forkMaps.Forked {
				remapped := make([]string, len(ids))
				for i, id := range ids {
					remapped[i] = forkMaps.remapBalanceID(id)
				}
				ids = remapped
			}
			if err := confirmCarryOverTx(ctx, tx, ver.ID, ids, now); err != nil {
				_ = tx.Rollback()
				s.mu.Unlock()
				return ConfirmResponse{}, err
			}
			applied++

		case "set_savings":
			if op.Savings == nil {
				continue
			}
			sav := *op.Savings
			if sav.SourceQuote == "" {
				sav.SourceQuote = op.SourceQuote
			}
			if err := updateSelfReportedSavingsTx(ctx, tx, ver, sav, now); err != nil {
				_ = tx.Rollback()
				s.mu.Unlock()
				return ConfirmResponse{}, err
			}
			applied++

		case "upsert_cashflow":
			if op.Cashflow == nil {
				continue
			}
			cf := *op.Cashflow
			cf.ID = forkMaps.remapCashflowID(cf.ID)
			cf.ParentItemID = forkMaps.remapCashflowIDPtr(cf.ParentItemID)
			if cf.SourceType == "" {
				cf.SourceType = review.SourceAgent
			}
			if cf.SourceQuote == "" {
				cf.SourceQuote = op.SourceQuote
			}
			// Resolve parent "其中项" reference by name if provided
			if (cf.ParentItemID == nil || *cf.ParentItemID == "") && strings.TrimSpace(op.CashflowParentName) != "" {
				pKey := strings.ToLower(strings.TrimSpace(op.CashflowParentName))
				if pid, ok := cashflowIDByName[pKey]; ok {
					cf.ParentItemID = &pid
				} else {
					var existingParentID string
					if err := tx.QueryRowContext(ctx, `
						SELECT id FROM cashflow_items
						WHERE version_id = ? AND direction = ? AND lower(trim(name)) = ?
						LIMIT 1
					`, ver.ID, cf.Direction, pKey).Scan(&existingParentID); err == nil && existingParentID != "" {
						cf.ParentItemID = &existingParentID
					}
				}
			}
			cfID, err := upsertCashflowItemTx(ctx, tx, ver.ID, cf, now)
			if err != nil {
				_ = tx.Rollback()
				s.mu.Unlock()
				return ConfirmResponse{}, err
			}
			cashflowIDByName[strings.ToLower(strings.TrimSpace(cf.Name))] = cfID
			applied++

		case "upsert_fx_rate":
			if op.FXRate == nil {
				continue
			}
			if err := upsertFXRateTx(ctx, tx, ver, *op.FXRate, today); err != nil {
				_ = tx.Rollback()
				s.mu.Unlock()
				return ConfirmResponse{}, err
			}
			applied++

		case "set_plan_preference":
			if op.PlanPreference == nil {
				continue
			}
			if err := applyPlanPreferenceTx(ctx, tx, ver, *op.PlanPreference, now); err != nil {
				_ = tx.Rollback()
				s.mu.Unlock()
				return ConfirmResponse{}, err
			}
			applied++
		}
	}

	if err := bumpVersionRevisionTx(ctx, tx, ver.ID, now); err != nil {
		_ = tx.Rollback()
		s.mu.Unlock()
		return ConfirmResponse{}, err
	}

	if req.TurnID != "" {
		_, _ = tx.ExecContext(ctx, `UPDATE chat_turns SET status = 'confirmed' WHERE id = ? AND year = ?`, req.TurnID, year)
		// Only auto-resolve earlier pending turns that had NO operations (i.e., clarifying-only turns),
		// preserving any earlier pending turns whose independent candidate operations haven't been confirmed yet.
		rows, qErr := tx.QueryContext(ctx, `
			SELECT id, proposal_json FROM chat_turns
			WHERE year = ? AND status = 'pending' AND id != ?
			  AND created_at <= (SELECT created_at FROM chat_turns WHERE id = ?)
		`, year, req.TurnID, req.TurnID)
		if qErr == nil {
			var clarifyOnlyIDs []string
			for rows.Next() {
				var tid, pJSON string
				if err := rows.Scan(&tid, &pJSON); err == nil {
					var stub struct {
						Operations []json.RawMessage `json:"operations"`
					}
					if json.Unmarshal([]byte(pJSON), &stub) == nil && len(stub.Operations) == 0 {
						clarifyOnlyIDs = append(clarifyOnlyIDs, tid)
					}
				}
			}
			_ = rows.Close()
			for _, tid := range clarifyOnlyIDs {
				_, _ = tx.ExecContext(ctx, `UPDATE chat_turns SET status = 'confirmed' WHERE id = ?`, tid)
			}
		}
	}

	stubResp := ConfirmResponse{AppliedCount: applied, Duplicate: false}
	respBytes, _ := json.Marshal(stubResp)
	if _, err := tx.ExecContext(ctx, `
		INSERT INTO idempotency_keys(key, endpoint, year, response_json, created_at)
		VALUES(?, 'confirm', ?, ?, ?)
	`, req.IdempotencyKey, year, string(respBytes), now); err != nil {
		_ = tx.Rollback()
		s.mu.Unlock()
		return ConfirmResponse{}, err
	}

	if err := tx.Commit(); err != nil {
		s.mu.Unlock()
		return ConfirmResponse{}, err
	}
	s.mu.Unlock()

	detail, err := s.GetYearDetail(ctx, year, "")
	if err != nil {
		return ConfirmResponse{}, err
	}
	return ConfirmResponse{
		AppliedCount: applied,
		Duplicate:    false,
		Detail:       detail,
	}, nil
}

func applyCandidateBalanceTx(ctx context.Context, tx *sql.Tx, versionID string, cb CandidateBalanceOp, fallbackQuote, now, today string) error {
	quote := cb.SourceQuote
	if quote == "" {
		quote = fallbackQuote
	}
	hasChildren := len(cb.Children) > 0
	incParent := !hasChildren

	var existingParentPtr *string
	if cb.ItemID != "" && !hasChildren {
		var pID sql.NullString
		if err := tx.QueryRowContext(ctx, `SELECT parent_item_id FROM balance_items WHERE id = ? AND version_id = ?`, cb.ItemID, versionID).Scan(&pID); err == nil && pID.Valid && strings.TrimSpace(pID.String) != "" {
			ps := strings.TrimSpace(pID.String)
			existingParentPtr = &ps
		}
	}

	parentIn := BalanceUpsertInput{
		ID:             cb.ItemID,
		AccountID:      cb.AccountID,
		ParentItemID:   existingParentPtr,
		DisplayName:    cb.DisplayName,
		Platform:       cb.Platform,
		ItemType:       cb.ItemType,
		Category:       cb.Category,
		Market:         cb.Market,
		AmountMinor:    cb.AmountMinor,
		Currency:       cb.Currency,
		ValuationDate:  cb.ValuationDate,
		IsEstimated:    cb.IsEstimated,
		IncludeInTotal: &incParent,
		SourceType:     review.SourceAgent,
		SourceQuote:    quote,
		Note:           cb.Note,
		Confirmed:      true,
	}
	parentID, err := upsertBalanceItemTx(ctx, tx, versionID, parentIn, now, today)
	if err != nil {
		return err
	}

	if hasChildren {
		// Fetch parent's account_id so children link to the same stable parent container account or their own sub-name
		var parentAccID string
		_ = tx.QueryRowContext(ctx, `SELECT account_id FROM balance_items WHERE id = ?`, parentID).Scan(&parentAccID)

		for _, ch := range cb.Children {
			chQuote := ch.SourceQuote
			if chQuote == "" {
				chQuote = quote
			}
			chPlatform := ch.Platform
			if chPlatform == "" {
				chPlatform = cb.Platform
			}
			chCurr := ch.Currency
			if chCurr == "" {
				chCurr = cb.Currency
			}
			chDate := ch.ValuationDate
			if chDate == "" {
				chDate = cb.ValuationDate
			}
			chType := ch.ItemType
			if chType == "" {
				chType = cb.ItemType
			}
			inc := true
			pRef := parentID
			childIn := BalanceUpsertInput{
				ID:             ch.ItemID,
				AccountID:      parentAccID,
				ParentItemID:   &pRef,
				DisplayName:    ch.DisplayName,
				Platform:       chPlatform,
				ItemType:       chType,
				Category:       ch.Category,
				Market:         ch.Market,
				AmountMinor:    ch.AmountMinor,
				Currency:       chCurr,
				ValuationDate:  chDate,
				IsEstimated:    ch.IsEstimated || cb.IsEstimated,
				IncludeInTotal: &inc,
				SourceType:     review.SourceAgent,
				SourceQuote:    chQuote,
				Note:           ch.Note,
				Confirmed:      true,
			}
			if _, err := upsertBalanceItemTx(ctx, tx, versionID, childIn, now, today); err != nil {
				return err
			}
		}
		if err := reconcileParentTx(ctx, tx, versionID, parentID, now); err != nil {
			return err
		}
	}
	return nil
}

func orderCandidateOperations(ops []CandidateOperation) []CandidateOperation {
	rank := func(op CandidateOperation) int {
		switch op.Kind {
		case "upsert_fx_rate":
			return 1
		case "delete_balance":
			return 2
		case "upsert_balance":
			return 3
		case "carry_over_remaining":
			return 4
		case "set_savings":
			return 5
		case "upsert_cashflow":
			if strings.TrimSpace(op.CashflowParentName) != "" || (op.Cashflow != nil && op.Cashflow.ParentItemID != nil && *op.Cashflow.ParentItemID != "") {
				return 7 // apply cashflow sub-items after their parent rows
			}
			return 6
		case "set_plan_preference":
			return 8
		default:
			return 9
		}
	}
	out := make([]CandidateOperation, len(ops))
	copy(out, ops)
	// Stable insertion sort preserves relative order within the same rank
	for i := 1; i < len(out); i++ {
		cur := out[i]
		rCur := rank(cur)
		j := i - 1
		for j >= 0 && rank(out[j]) > rCur {
			out[j+1] = out[j]
			j--
		}
		out[j+1] = cur
	}
	return out
}

func applyCandidateDeleteBalanceTx(ctx context.Context, tx *sql.Tx, versionID string, del CandidateDeleteBalanceOp, now string) error {
	targetID := strings.TrimSpace(del.ItemID)
	var parentID sql.NullString
	if targetID != "" {
		if err := tx.QueryRowContext(ctx, `SELECT parent_item_id FROM balance_items WHERE id = ? AND version_id = ?`, targetID, versionID).Scan(&parentID); err != nil {
			if errors.Is(err, sql.ErrNoRows) {
				targetID = ""
			} else {
				return err
			}
		}
	}
	if targetID == "" && strings.TrimSpace(del.AccountID) != "" {
		_ = tx.QueryRowContext(ctx, `
			SELECT id, parent_item_id FROM balance_items
			WHERE version_id = ? AND account_id = ? AND parent_item_id IS NULL
			LIMIT 1
		`, versionID, strings.TrimSpace(del.AccountID)).Scan(&targetID, &parentID)
	}
	if targetID == "" && strings.TrimSpace(del.DisplayName) != "" {
		_ = tx.QueryRowContext(ctx, `
			SELECT id, parent_item_id FROM balance_items
			WHERE version_id = ? AND lower(trim(display_name)) = lower(trim(?))
			LIMIT 1
		`, versionID, strings.TrimSpace(del.DisplayName)).Scan(&targetID, &parentID)
	}
	if targetID == "" {
		return nil
	}
	if _, err := tx.ExecContext(ctx, `DELETE FROM balance_items WHERE id = ? AND version_id = ?`, targetID, versionID); err != nil {
		return err
	}
	if parentID.Valid && parentID.String != "" {
		return reconcileParentTx(ctx, tx, versionID, parentID.String, now)
	}
	return nil
}

func applyPlanPreferenceTx(ctx context.Context, tx *sql.Tx, ver review.ArchiveVersion, pref CandidatePlanPrefOp, now string) error {
	bals, err := listBalancesTx(ctx, tx, ver.ID)
	if err != nil {
		return err
	}
	cfs, err := listCashflowsTx(ctx, tx, ver.ID)
	if err != nil {
		return err
	}
	fxs, err := listFXRatesTx(ctx, tx, ver.ID)
	if err != nil {
		return err
	}
	baseSum, _, resolvedCFs := review.ComputeYearSummary(ver, bals, cfs, fxs, nil, nil, nil)

	plan, err := getPlanByBaseYearQuery(ctx, tx, ver.Year)
	if errors.Is(err, ErrNotFound) {
		plan, err = createDefaultPlanTx(ctx, tx, ver, baseSum, resolvedCFs, pref.Note)
		if err != nil {
			return err
		}
	} else if err != nil {
		return err
	} else {
		newNote := pref.Note
		if plan.AgentPreferenceNote != "" && newNote != "" && !strings.Contains(plan.AgentPreferenceNote, newNote) {
			newNote = plan.AgentPreferenceNote + "；" + newNote
		}
		if newNote == "" {
			newNote = plan.AgentPreferenceNote
		}
		opening := plan.OpeningCashMinor
		if !plan.OpeningCashOverridden && plan.SavedAt == nil {
			opening = effectiveOpeningCash(baseSum)
		}
		_, err = tx.ExecContext(ctx, `
			UPDATE next_year_plans SET agent_preference_note = ?, opening_cash_minor = ?, updated_at = ? WHERE id = ?
		`, newNote, opening, now, plan.ID)
		if err != nil {
			return err
		}
	}

	if pref.ExpectedIncomeMinor != nil && *pref.ExpectedIncomeMinor >= 0 {
		if _, err := tx.ExecContext(ctx, `UPDATE next_year_plans SET expected_income_minor = ?, updated_at = ? WHERE id = ?`, *pref.ExpectedIncomeMinor, now, plan.ID); err != nil {
			return err
		}
	}
	if pref.LivingExpenseMinor != nil && *pref.LivingExpenseMinor >= 0 {
		if _, err := tx.ExecContext(ctx, `UPDATE next_year_plans SET living_and_insurance_minor = ?, updated_at = ? WHERE id = ?`, *pref.LivingExpenseMinor, now, plan.ID); err != nil {
			return err
		}
	}
	// Apply suggested_preset automatically when the user hasn't manually chosen/saved a scenario yet
	preset := strings.TrimSpace(pref.SuggestedPreset)
	if preset != "" && plan.SavedAt == nil && plan.SelectedScenarioID == nil {
		for _, sc := range plan.Scenarios {
			if sc.PresetKey == preset {
				if _, err := tx.ExecContext(ctx, `UPDATE next_year_plans SET selected_scenario_id = ?, updated_at = ? WHERE id = ?`, sc.ID, now, plan.ID); err != nil {
					return err
				}
				break
			}
		}
	}
	return nil
}

// GetSetting retrieves a non-secret application setting.
func (s *Store) GetSetting(ctx context.Context, key string) (string, error) {
	s.mu.RLock()
	defer s.mu.RUnlock()
	var val string
	err := s.db.QueryRowContext(ctx, `SELECT value FROM app_settings WHERE key = ?`, key).Scan(&val)
	if errors.Is(err, sql.ErrNoRows) {
		return "", nil
	}
	return val, err
}

// SetSetting upserts a non-secret application setting.
func (s *Store) SetSetting(ctx context.Context, key, value string) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	_, err := s.db.ExecContext(ctx, `
		INSERT INTO app_settings(key, value, updated_at) VALUES(?, ?, ?)
		ON CONFLICT(key) DO UPDATE SET value = excluded.value, updated_at = excluded.updated_at
	`, key, value, nowISO())
	return err
}
