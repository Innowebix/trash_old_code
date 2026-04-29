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

func (s *FinanceServer) RecognizeDeferredRevenue(ctx context.Context, req *financev1.RecognizeDeferredRevenueRequest) (*financev1.RecognizeDeferredRevenueResponse, error) {
	tenantID := auth.GetTenantID(ctx)
	if tenantID == "" {
		return nil, status.Error(codes.Unauthenticated, "tenant context missing")
	}

	tx, err := s.DB.BeginTx(ctx, nil)
	if err != nil {
		return nil, status.Error(codes.Internal, "failed to begin transaction")
	}
	defer tx.Rollback()

	// Find deferred invoice lines where the service period includes the current period
	rows, err := tx.QueryContext(ctx, `
		SELECT cil.id, cil.invoice_id, cil.account_id,
		       COALESCE(cil.quantity,0) * COALESCE(cil.unit_price,0) AS total_revenue,
		       COALESCE(cil.revenue_start_date, ci.invoice_date)::date,
		       COALESCE(cil.revenue_end_date, '2099-12-31')::date
		FROM customer_invoice_lines cil
		JOIN customer_invoices ci ON cil.invoice_id = ci.id
		WHERE ci.tenant_id = $1 AND cil.deferred_revenue = true
		  AND COALESCE(cil.revenue_start_date, ci.invoice_date) <= make_date($2, $3, 1)
		  AND COALESCE(cil.revenue_end_date, '2099-12-31') >= make_date($2, $3, 1)`,
		tenantID, req.PeriodYear, req.PeriodMonth)
	if err != nil {
		return nil, status.Error(codes.Internal, "failed to fetch deferred lines")
	}
	defer rows.Close()

	type deferredLine struct {
		id, invoiceID, accountID, totalRevenue, startDate, endDate string
	}
	var lineItems []deferredLine
	for rows.Next() {
		var l deferredLine
		rows.Scan(&l.id, &l.invoiceID, &l.accountID, &l.totalRevenue, &l.startDate, &l.endDate)
		lineItems = append(lineItems, l)
	}
	rows.Close()

	if len(lineItems) == 0 {
		if err := tx.Commit(); err != nil {
			return nil, status.Error(codes.Internal, "failed to commit")
		}
		return &financev1.RecognizeDeferredRevenueResponse{SchedulesProcessed: 0, JournalEntryId: ""}, nil
	}

	totalToRecognise := new(big.Rat)
	processed := 0
	for _, l := range lineItems {
		totalRev, _ := new(big.Rat).SetString(l.totalRevenue)
		start, _ := time.Parse("2006-01-02", l.startDate)
		end, _ := time.Parse("2006-01-02", l.endDate)
		totalMonths := monthsBetween(start, end) + 1
		if totalMonths <= 0 {
			totalMonths = 1
		}
		monthlyAmount := new(big.Rat).Quo(totalRev, big.NewRat(int64(totalMonths), 1))
		totalToRecognise.Add(totalToRecognise, monthlyAmount)

		// Insert schedule record (idempotent)
		_, _ = tx.ExecContext(ctx, `
			INSERT INTO deferred_revenue_schedules (tenant_id, invoice_line_id, period_year, period_month, amount_to_recognize)
			VALUES ($1, $2, $3, $4, $5)
			ON CONFLICT (invoice_line_id, period_year, period_month) DO NOTHING`,
			tenantID, l.id, req.PeriodYear, req.PeriodMonth, ratToDecimalString(monthlyAmount))
		processed++
	}

	if processed == 0 {
		if err := tx.Commit(); err != nil {
			return nil, status.Error(codes.Internal, "failed to commit")
		}
		return &financev1.RecognizeDeferredRevenueResponse{SchedulesProcessed: 0, JournalEntryId: ""}, nil
	}

	// Create journal entry: Debit Deferred Revenue (liability), Credit Revenue
	entryDate := time.Now().Format("2006-01-02")
	var periodID string
	_ = tx.QueryRowContext(ctx, `
		SELECT fp.id FROM fiscal_periods fp
		JOIN fiscal_years fy ON fp.fiscal_year_id = fy.id
		WHERE fy.tenant_id = $1 AND fp.is_open AND $2 BETWEEN fp.start_date AND fp.end_date`,
		tenantID, entryDate).Scan(&periodID)

	var entryNumber int64
	_ = tx.QueryRowContext(ctx, `
		INSERT INTO tenant_sequences (tenant_id, sequence_name, current_value)
		VALUES ($1, 'journal_entry_number', 1)
		ON CONFLICT (tenant_id, sequence_name) DO UPDATE SET current_value = tenant_sequences.current_value + 1
		RETURNING current_value`, tenantID).Scan(&entryNumber)

	var journalID string
	_ = tx.QueryRowContext(ctx, `
		INSERT INTO journal_entries (tenant_id, entry_number, fiscal_period_id, entry_date, reference, description, source_type)
		VALUES ($1, $2, $3, $4, 'DEFREV', 'Deferred revenue recognition', 'deferred_revenue')
		RETURNING id`,
		tenantID, entryNumber, periodID, entryDate).Scan(&journalID)

	// Find Deferred Revenue liability account
	var defRevAcctID string
	_ = tx.QueryRowContext(ctx, `
		SELECT id FROM chart_of_accounts WHERE tenant_id = $1 AND account_name ILIKE '%deferred%revenue%' AND account_type = 'Liability' LIMIT 1`,
		tenantID).Scan(&defRevAcctID)
	if defRevAcctID == "" {
		_ = tx.QueryRowContext(ctx, `
			INSERT INTO chart_of_accounts (tenant_id, account_code, account_name, account_type, normal_balance)
			VALUES ($1, '2201', 'Deferred Revenue', 'Liability', 'Credit')
			RETURNING id`, tenantID).Scan(&defRevAcctID)
	}

	revenueAcctID := lineItems[0].accountID

	// Debit Deferred Revenue, Credit Revenue
	recogniseStr := ratToDecimalString(totalToRecognise)
	_, _ = tx.ExecContext(ctx, `
		INSERT INTO journal_entry_lines (journal_entry_id, account_id, debit_amount, credit_amount, description)
		VALUES ($1, $2, $3, 0, 'Revenue recognition')`,
		journalID, defRevAcctID, recogniseStr)
	_, _ = tx.ExecContext(ctx, `
		INSERT INTO journal_entry_lines (journal_entry_id, account_id, debit_amount, credit_amount, description)
		VALUES ($1, $2, 0, $3, 'Revenue recognition')`,
		journalID, revenueAcctID, recogniseStr)

	_, _ = tx.ExecContext(ctx, `UPDATE journal_entries SET status = 'Posted', posted_at = now() WHERE id = $1`, journalID)

	_, _ = tx.ExecContext(ctx, `
		INSERT INTO account_balances (tenant_id, account_id, fiscal_year, period_number, period_debit, period_credit)
		SELECT je.tenant_id, jel.account_id, EXTRACT(year FROM je.entry_date)::int, EXTRACT(month FROM je.entry_date)::int,
		       SUM(jel.debit_amount), SUM(jel.credit_amount)
		FROM journal_entries je JOIN journal_entry_lines jel ON je.id = jel.journal_entry_id
		WHERE je.id = $1
		GROUP BY je.tenant_id, jel.account_id, EXTRACT(year FROM je.entry_date), EXTRACT(month FROM je.entry_date)
		ON CONFLICT (tenant_id, account_id, fiscal_year, period_number) DO UPDATE SET
			period_debit = account_balances.period_debit + EXCLUDED.period_debit,
			period_credit = account_balances.period_credit + EXCLUDED.period_credit`,
		journalID)

	if err := tx.Commit(); err != nil {
		return nil, status.Error(codes.Internal, "failed to commit deferred revenue recognition")
	}

	return &financev1.RecognizeDeferredRevenueResponse{
		SchedulesProcessed: int32(processed),
		JournalEntryId:     journalID,
	}, nil
}

func monthsBetween(start, end time.Time) int {
	return int(end.Sub(start).Hours() / (24 * 30.44))
}
