package handler

import (
	"context"
	"log"
	"math/big"
	"time"

	financev1 "github.com/innowebix/pkg/pb/finance/v1"
	"github.com/innowebix/pkg/auth"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"
)

func (s *FinanceServer) CloseYearEnd(ctx context.Context, req *financev1.CloseYearEndRequest) (*financev1.CloseYearEndResponse, error) {
	tenantID := auth.GetTenantID(ctx)
	if tenantID == "" {
		return nil, status.Error(codes.Unauthenticated, "tenant context missing")
	}

	// Find or create Retained Earnings account
	var retainedEarningsID string
	err := s.DB.QueryRowContext(ctx, `
		SELECT id FROM chart_of_accounts WHERE tenant_id = $1 AND is_closing_account = true LIMIT 1`,
		tenantID).Scan(&retainedEarningsID)
	if err != nil {
		err := s.DB.QueryRowContext(ctx, `
			INSERT INTO chart_of_accounts (tenant_id, account_code, account_name, account_type, normal_balance, is_closing_account)
			VALUES ($1, '3000', 'Retained Earnings', 'Equity', 'Credit', true)
			ON CONFLICT (tenant_id, account_code) DO UPDATE SET account_name = 'Retained Earnings'
			RETURNING id`, tenantID).Scan(&retainedEarningsID)
		if err != nil {
			log.Printf("CloseYearEnd retained earnings create error: %v", err)
			return nil, status.Error(codes.Internal, "could not create retained earnings account")
		}
	}
	if retainedEarningsID == "" {
		return nil, status.Error(codes.Internal, "retained earnings account ID is empty after creation")
	}

	// Calculate net income for the fiscal year
	var totalRevenueStr, totalExpenseStr string
	err = s.DB.QueryRowContext(ctx, `
		SELECT COALESCE(SUM(CASE WHEN coa.account_type IN ('Revenue','Other Income')
		                    THEN COALESCE(ab.period_credit,0) - COALESCE(ab.period_debit,0)
		                    ELSE 0 END), 0)::text,
		       COALESCE(SUM(CASE WHEN coa.account_type IN ('Expense','Other Expense')
		                    THEN COALESCE(ab.period_debit,0) - COALESCE(ab.period_credit,0)
		                    ELSE 0 END), 0)::text
		FROM account_balances ab
		JOIN chart_of_accounts coa ON ab.account_id = coa.id
		JOIN fiscal_years fy ON ab.fiscal_year = fy.year AND fy.tenant_id = coa.tenant_id
		WHERE coa.tenant_id = $1 AND fy.id = $2`,
		tenantID, req.FiscalYearId).Scan(&totalRevenueStr, &totalExpenseStr)
	if err != nil {
		log.Printf("CloseYearEnd net income query error: %v", err)
		return nil, status.Error(codes.Internal, "failed to compute net income")
	}

	totalRevenue, _ := new(big.Rat).SetString(totalRevenueStr)
	totalExpense, _ := new(big.Rat).SetString(totalExpenseStr)
	netIncome := new(big.Rat).Sub(totalRevenue, totalExpense)

	if netIncome.Sign() == 0 {
		return &financev1.CloseYearEndResponse{JournalEntryId: "", NetIncome: "0.0000"}, nil
	}

	// Begin transaction for closing entry
	tx, err := s.DB.BeginTx(ctx, nil)
	if err != nil {
		return nil, status.Error(codes.Internal, "failed to begin transaction")
	}
	defer tx.Rollback()

	entryDate := time.Now().Format("2006-01-02")
	var periodID string
	err = tx.QueryRowContext(ctx, `
		SELECT fp.id FROM fiscal_periods fp
		JOIN fiscal_years fy ON fp.fiscal_year_id = fy.id
		WHERE fy.tenant_id = $1 AND fp.is_open AND $2 BETWEEN fp.start_date AND fp.end_date`,
		tenantID, entryDate).Scan(&periodID)
	if err != nil {
		log.Printf("CloseYearEnd period query error: %v", err)
		return nil, status.Error(codes.FailedPrecondition, "no open period for today")
	}

	var entryNumber int64
	err = tx.QueryRowContext(ctx, `
		INSERT INTO tenant_sequences (tenant_id, sequence_name, current_value)
		VALUES ($1, 'journal_entry_number', 1)
		ON CONFLICT (tenant_id, sequence_name) DO UPDATE SET current_value = tenant_sequences.current_value + 1
		RETURNING current_value`, tenantID).Scan(&entryNumber)
	if err != nil {
		log.Printf("CloseYearEnd sequence error: %v", err)
		return nil, status.Error(codes.Internal, "failed to generate entry number")
	}

	var journalID string
	err = tx.QueryRowContext(ctx, `
		INSERT INTO journal_entries (tenant_id, entry_number, fiscal_period_id, entry_date, reference, description, source_type)
		VALUES ($1, $2, $3, $4, 'YE_CLOSE', 'Year‑end close to retained earnings', 'yearend')
		RETURNING id`,
		tenantID, entryNumber, periodID, entryDate).Scan(&journalID)
	if err != nil {
		log.Printf("CloseYearEnd journal insert error: %v", err)
		return nil, status.Error(codes.Internal, "failed to create journal entry")
	}

	netIncomeStr := ratToDecimalString(netIncome)

	if netIncome.Sign() > 0 {
		_, err = tx.ExecContext(ctx, `
			INSERT INTO journal_entry_lines (journal_entry_id, account_id, debit_amount, credit_amount, description)
			SELECT $1, coa.id, (COALESCE(ab.period_credit,0) - COALESCE(ab.period_debit,0)), 0, 'Revenue close'
			FROM account_balances ab
			JOIN chart_of_accounts coa ON ab.account_id = coa.id
			JOIN fiscal_years fy ON ab.fiscal_year = fy.year AND fy.tenant_id = coa.tenant_id
			WHERE coa.tenant_id = $2 AND fy.id = $3 AND coa.account_type IN ('Revenue','Other Income')`,
			journalID, tenantID, req.FiscalYearId)
		if err != nil {
			log.Printf("CloseYearEnd revenue close error: %v", err)
			return nil, status.Error(codes.Internal, "failed to close revenue")
		}

		_, err = tx.ExecContext(ctx, `
			INSERT INTO journal_entry_lines (journal_entry_id, account_id, debit_amount, credit_amount, description)
			SELECT $1, coa.id, 0, (COALESCE(ab.period_debit,0) - COALESCE(ab.period_credit,0)), 'Expense close'
			FROM account_balances ab
			JOIN chart_of_accounts coa ON ab.account_id = coa.id
			JOIN fiscal_years fy ON ab.fiscal_year = fy.year AND fy.tenant_id = coa.tenant_id
			WHERE coa.tenant_id = $2 AND fy.id = $3 AND coa.account_type IN ('Expense','Other Expense')`,
			journalID, tenantID, req.FiscalYearId)
		if err != nil {
			log.Printf("CloseYearEnd expense close error: %v", err)
			return nil, status.Error(codes.Internal, "failed to close expenses")
		}

		_, err = tx.ExecContext(ctx, `
			INSERT INTO journal_entry_lines (journal_entry_id, account_id, debit_amount, credit_amount, description)
			VALUES ($1, $2, 0, $3, 'Net income to retained earnings')`,
			journalID, retainedEarningsID, netIncomeStr)
		if err != nil {
			log.Printf("CloseYearEnd retained earnings line error: %v", err)
			return nil, status.Error(codes.Internal, "failed to create retained earnings line")
		}
	} else {
		// Net loss
		pos := new(big.Rat).Abs(netIncome)
		posStr := ratToDecimalString(pos)

		_, err = tx.ExecContext(ctx, `
			INSERT INTO journal_entry_lines (journal_entry_id, account_id, debit_amount, credit_amount, description)
			VALUES ($1, $2, $3, 0, 'Net loss to retained earnings')`,
			journalID, retainedEarningsID, posStr)
		if err != nil {
			log.Printf("CloseYearEnd net loss line error: %v (retainedEarningsID=%s)", err, retainedEarningsID)
			return nil, status.Error(codes.Internal, "failed to create net loss line")
		}

		_, err = tx.ExecContext(ctx, `
			INSERT INTO journal_entry_lines (journal_entry_id, account_id, debit_amount, credit_amount, description)
			SELECT $1, coa.id, 0, (COALESCE(ab.period_credit,0) - COALESCE(ab.period_debit,0)), 'Revenue close'
			FROM account_balances ab
			JOIN chart_of_accounts coa ON ab.account_id = coa.id
			JOIN fiscal_years fy ON ab.fiscal_year = fy.year AND fy.tenant_id = coa.tenant_id
			WHERE coa.tenant_id = $2 AND fy.id = $3 AND coa.account_type IN ('Revenue','Other Income')`,
			journalID, tenantID, req.FiscalYearId)
		if err != nil {
			log.Printf("CloseYearEnd revenue close (loss) error: %v", err)
			return nil, status.Error(codes.Internal, "failed to close revenue (loss)")
		}

		_, err = tx.ExecContext(ctx, `
			INSERT INTO journal_entry_lines (journal_entry_id, account_id, debit_amount, credit_amount, description)
			SELECT $1, coa.id, (COALESCE(ab.period_debit,0) - COALESCE(ab.period_credit,0)), 0, 'Expense close'
			FROM account_balances ab
			JOIN chart_of_accounts coa ON ab.account_id = coa.id
			JOIN fiscal_years fy ON ab.fiscal_year = fy.year AND fy.tenant_id = coa.tenant_id
			WHERE coa.tenant_id = $2 AND fy.id = $3 AND coa.account_type IN ('Expense','Other Expense')`,
			journalID, tenantID, req.FiscalYearId)
		if err != nil {
			log.Printf("CloseYearEnd expense close (loss) error: %v", err)
			return nil, status.Error(codes.Internal, "failed to close expenses (loss)")
		}
	}

	_, err = tx.ExecContext(ctx, `UPDATE journal_entries SET status = 'Posted', posted_at = now() WHERE id = $1`, journalID)
	if err != nil {
		log.Printf("CloseYearEnd post error: %v", err)
		return nil, status.Error(codes.Internal, "failed to mark posted")
	}

	_, err = tx.ExecContext(ctx, `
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
	if err != nil {
		log.Printf("CloseYearEnd balance update error: %v", err)
		return nil, status.Error(codes.Internal, "failed to update balances")
	}

	if err := tx.Commit(); err != nil {
		log.Printf("CloseYearEnd commit error: %v", err)
		return nil, status.Error(codes.Internal, "failed to commit year‑end close")
	}

	return &financev1.CloseYearEndResponse{JournalEntryId: journalID, NetIncome: netIncomeStr}, nil
}
