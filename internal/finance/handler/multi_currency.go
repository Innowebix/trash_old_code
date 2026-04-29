package handler

import (
	"context"
	"math/big"
	"time"

	financev1 "github.com/innowebix/pkg/pb/finance/v1"
	"github.com/innowebix/pkg/auth"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"
)

func (s *FinanceServer) CreateExchangeRate(ctx context.Context, req *financev1.CreateExchangeRateRequest) (*financev1.CreateExchangeRateResponse, error) {
	tenantID := auth.GetTenantID(ctx)
	if tenantID == "" {
		return nil, status.Error(codes.Unauthenticated, "tenant context missing")
	}
	var er financev1.ExchangeRate
	err := s.DB.QueryRowContext(ctx,
		`INSERT INTO exchange_rates (tenant_id, from_currency, to_currency, rate, rate_date, rate_type)
		 VALUES ($1, $2, $3, $4, $5, $6)
		 RETURNING id, tenant_id, from_currency, to_currency, rate::text, rate_date::text, rate_type`,
		tenantID, req.FromCurrency, req.ToCurrency, req.Rate, req.RateDate, req.RateType,
	).Scan(&er.Id, &er.TenantId, &er.FromCurrency, &er.ToCurrency, &er.Rate, &er.RateDate, &er.RateType)
	if err != nil {
		return nil, status.Error(codes.Internal, "failed to create exchange rate")
	}
	return &financev1.CreateExchangeRateResponse{ExchangeRate: &er}, nil
}

func (s *FinanceServer) RunRevaluation(ctx context.Context, req *financev1.RunRevaluationRequest) (*financev1.RunRevaluationResponse, error) {
	tenantID := auth.GetTenantID(ctx)
	if tenantID == "" {
		return nil, status.Error(codes.Unauthenticated, "tenant context missing")
	}

	tx, err := s.DB.BeginTx(ctx, nil)
	if err != nil {
		return nil, status.Error(codes.Internal, "failed to begin transaction")
	}
	defer tx.Rollback()

	// Find the functional currency of the primary legal entity
	var funcCurrency string
	_ = tx.QueryRowContext(ctx,
		`SELECT functional_currency FROM legal_entities WHERE tenant_id = $1 AND is_primary = true LIMIT 1`,
		tenantID).Scan(&funcCurrency)
	if funcCurrency == "" {
		funcCurrency = "USD"
	}

	// Fetch all open supplier invoices in foreign currencies
	supRows, err := tx.QueryContext(ctx,
		`SELECT si.id, si.total_amount::text, si.currency_code, si.original_exchange_rate
		 FROM supplier_invoices si
		 WHERE si.tenant_id = $1 AND si.currency_code != $2 AND si.status IN ('Approved', 'Partially Paid')`,
		tenantID, funcCurrency)
	if err != nil {
		return nil, status.Error(codes.Internal, "failed to query open AP invoices")
	}
	defer supRows.Close()

	type fxLine struct {
		docID, amount, currency, origRate string
		isAR                             bool
	}
	var fxItems []fxLine

	for supRows.Next() {
		var item fxLine
		supRows.Scan(&item.docID, &item.amount, &item.currency, &item.origRate)
		item.isAR = false
		fxItems = append(fxItems, item)
	}

	// Fetch all open customer invoices in foreign currencies
	custRows, err := tx.QueryContext(ctx,
		`SELECT ci.id, ci.total_amount::text, ci.currency_code, ci.original_exchange_rate
		 FROM customer_invoices ci
		 WHERE ci.tenant_id = $1 AND ci.currency_code != $2 AND ci.status IN ('Sent', 'Partially Paid')`,
		tenantID, funcCurrency)
	if err != nil {
		return nil, status.Error(codes.Internal, "failed to query open AR invoices")
	}
	defer custRows.Close()
	for custRows.Next() {
		var item fxLine
		custRows.Scan(&item.docID, &item.amount, &item.currency, &item.origRate)
		item.isAR = true
		fxItems = append(fxItems, item)
	}

	if len(fxItems) == 0 {
		if err := tx.Commit(); err != nil {
			return nil, status.Error(codes.Internal, "failed to commit")
		}
		return &financev1.RunRevaluationResponse{JournalEntryId: ""}, nil
	}

	// Compute total revaluation gain/loss
	totalGainLoss := new(big.Rat)
	periodEndDate := req.PeriodEndDate
	if periodEndDate == "" {
		periodEndDate = time.Now().Format("2006-01-02")
	}

	for _, item := range fxItems {
		// Get the period‑end rate for this currency pair
		var rateStr string
		err := tx.QueryRowContext(ctx,
			`SELECT rate::text FROM exchange_rates
			 WHERE tenant_id = $1 AND from_currency = $2 AND to_currency = $3 AND rate_type = 'PeriodEnd' AND rate_date = $4
			 ORDER BY created_at DESC LIMIT 1`,
			tenantID, item.currency, funcCurrency, periodEndDate).Scan(&rateStr)
		if err != nil {
			continue // no rate available, skip
		}
		periodEndRate, _ := new(big.Rat).SetString(rateStr)
		origRate, _ := new(big.Rat).SetString(item.origRate)
		amountFC, _ := new(big.Rat).SetString(item.amount)

		// Base currency amount at original rate = amount_FC * origRate
		baseAtOrig := new(big.Rat).Mul(amountFC, origRate)
		// Base currency amount at period‑end rate = amount_FC * periodEndRate
		baseAtPeriod := new(big.Rat).Mul(amountFC, periodEndRate)

		// For AR: increase in base value = gain. For AP: increase in base value = loss.
		gainLoss := new(big.Rat).Sub(baseAtPeriod, baseAtOrig)
		if !item.isAR {
			gainLoss.Neg(gainLoss)
		}
		totalGainLoss.Add(totalGainLoss, gainLoss)
	}

	if totalGainLoss.Sign() == 0 {
		if err := tx.Commit(); err != nil {
			return nil, status.Error(codes.Internal, "failed to commit")
		}
		return &financev1.RunRevaluationResponse{JournalEntryId: ""}, nil
	}

	// Create revaluation journal entry
	entryDate := time.Now().Format("2006-01-02")
	var periodID string
	err = tx.QueryRowContext(ctx,
		`SELECT fp.id FROM fiscal_periods fp
		 JOIN fiscal_years fy ON fp.fiscal_year_id = fy.id
		 WHERE fy.tenant_id = $1 AND fp.is_open AND $2 BETWEEN fp.start_date AND fp.end_date`,
		tenantID, entryDate).Scan(&periodID)
	if err != nil {
		return nil, status.Error(codes.FailedPrecondition, "no open period for today")
	}

	var entryNumber int64
	err = tx.QueryRowContext(ctx,
		`INSERT INTO tenant_sequences (tenant_id, sequence_name, current_value)
		 VALUES ($1, 'journal_entry_number', 1)
		 ON CONFLICT (tenant_id, sequence_name) DO UPDATE SET current_value = tenant_sequences.current_value + 1
		 RETURNING current_value`, tenantID).Scan(&entryNumber)
	if err != nil {
		return nil, status.Error(codes.Internal, "failed to generate entry number")
	}

	// Find accounts
	var unrealizedGLAcctID, arAcctID, apAcctID string
	_ = tx.QueryRowContext(ctx,
		`SELECT id FROM chart_of_accounts WHERE tenant_id = $1 AND account_name ILIKE '%unrealized%gain%loss%' LIMIT 1`,
		tenantID).Scan(&unrealizedGLAcctID)
	if unrealizedGLAcctID == "" {
		_ = tx.QueryRowContext(ctx,
			`SELECT id FROM chart_of_accounts WHERE tenant_id = $1 AND account_type = 'Expense' AND account_name ILIKE '%gain%loss%' LIMIT 1`,
			tenantID).Scan(&unrealizedGLAcctID)
	}
	if unrealizedGLAcctID == "" {
		// Create one automatically
		_ = tx.QueryRowContext(ctx,
			`INSERT INTO chart_of_accounts (tenant_id, account_code, account_name, account_type, normal_balance)
			 VALUES ($1, '9998', 'Unrealized Gain/Loss', 'Expense', 'Debit')
			 RETURNING id`, tenantID).Scan(&unrealizedGLAcctID)
	}

	_ = tx.QueryRowContext(ctx,
		`SELECT id FROM chart_of_accounts WHERE tenant_id = $1 AND account_type = 'Asset' AND is_control_account = true LIMIT 1`,
		tenantID).Scan(&arAcctID)
	_ = tx.QueryRowContext(ctx,
		`SELECT id FROM chart_of_accounts WHERE tenant_id = $1 AND account_type = 'Liability' AND is_control_account = true LIMIT 1`,
		tenantID).Scan(&apAcctID)

	var journalID string
	err = tx.QueryRowContext(ctx,
		`INSERT INTO journal_entries (tenant_id, entry_number, fiscal_period_id, entry_date, reference, description, source_type)
		 VALUES ($1, $2, $3, $4, 'REVAL', 'Currency revaluation', 'revaluation')
		 RETURNING id`,
		tenantID, entryNumber, periodID, entryDate).Scan(&journalID)
	if err != nil {
		return nil, status.Error(codes.Internal, "failed to create journal entry")
	}

	gainLossStr := ratToDecimalString(totalGainLoss)
	if totalGainLoss.Sign() > 0 {
		// Gain: Debit AR/AP, Credit Unrealized Gain
		_, _ = tx.ExecContext(ctx,
			`INSERT INTO journal_entry_lines (journal_entry_id, account_id, debit_amount, credit_amount, description)
			 VALUES ($1, $2, $3, 0, 'Revaluation gain')`,
			journalID, arAcctID, gainLossStr)
		_, _ = tx.ExecContext(ctx,
			`INSERT INTO journal_entry_lines (journal_entry_id, account_id, debit_amount, credit_amount, description)
			 VALUES ($1, $2, 0, $3, 'Revaluation gain')`,
			journalID, unrealizedGLAcctID, gainLossStr)
	} else {
		// Loss: Debit Unrealized Loss, Credit AR/AP
		pos := new(big.Rat).Abs(totalGainLoss)
		posStr := ratToDecimalString(pos)
		_, _ = tx.ExecContext(ctx,
			`INSERT INTO journal_entry_lines (journal_entry_id, account_id, debit_amount, credit_amount, description)
			 VALUES ($1, $2, $3, 0, 'Revaluation loss')`,
			journalID, unrealizedGLAcctID, posStr)
		_, _ = tx.ExecContext(ctx,
			`INSERT INTO journal_entry_lines (journal_entry_id, account_id, debit_amount, credit_amount, description)
			 VALUES ($1, $2, 0, $3, 'Revaluation loss')`,
			journalID, arAcctID, posStr)
	}

	_, _ = tx.ExecContext(ctx, `UPDATE journal_entries SET status = 'Posted', posted_at = now() WHERE id = $1`, journalID)

	// Insert pending reversal for the first day of the next period
	// Compute next period date
	revDate := time.Now().AddDate(0, 1, 1)
	revMonth := int(revDate.Month())
	revYear := revDate.Year()
	if revMonth > 12 {
		revMonth = 1
		revYear++
	}
	_, _ = tx.ExecContext(ctx,
		`INSERT INTO pending_reversals (tenant_id, revaluation_journal_entry_id, period_year, period_month, reversed)
		 VALUES ($1, $2, $3, $4, false)`,
		tenantID, journalID, revYear, revMonth)

	if err := tx.Commit(); err != nil {
		return nil, status.Error(codes.Internal, "failed to commit revaluation")
	}

	return &financev1.RunRevaluationResponse{JournalEntryId: journalID}, nil
}
