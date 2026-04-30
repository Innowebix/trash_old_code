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

func (s *FinanceServer) CreateIntercompanyLoan(ctx context.Context, req *financev1.CreateIntercompanyLoanRequest) (*financev1.CreateIntercompanyLoanResponse, error) {
	tenantID := auth.GetTenantID(ctx)
	if tenantID == "" {
		return nil, status.Error(codes.Unauthenticated, "tenant context missing")
	}

	var loan financev1.IntercompanyLoan
	err := s.DB.QueryRowContext(ctx, `
		INSERT INTO intercompany_loans (tenant_id, loan_number, lender_legal_entity, borrower_legal_entity, principal_amount, interest_rate, start_date, maturity_date)
		VALUES ($1, $2, $3, $4, $5, $6, $7, NULLIF($8,'')::date)
		RETURNING id, tenant_id, loan_number, lender_legal_entity, borrower_legal_entity, principal_amount::text, interest_rate::text, start_date::text, COALESCE(maturity_date::text,''), interest_accrued::text, COALESCE(last_interest_accrual_date::text,''), status, repayment_amount::text`,
		tenantID, req.LoanNumber, req.LenderLegalEntity, req.BorrowerLegalEntity, req.PrincipalAmount, req.InterestRate, req.StartDate, req.MaturityDate,
	).Scan(&loan.Id, &loan.TenantId, &loan.LoanNumber, &loan.LenderLegalEntity, &loan.BorrowerLegalEntity, &loan.PrincipalAmount, &loan.InterestRate, &loan.StartDate, &loan.MaturityDate, &loan.InterestAccrued, &loan.LastInterestAccrualDate, &loan.Status, &loan.RepaymentAmount)
	if err != nil {
		log.Printf("CreateIntercompanyLoan error: %v", err)
		return nil, status.Errorf(codes.Internal, "failed to create intercompany loan: %v", err)
	}
	return &financev1.CreateIntercompanyLoanResponse{Loan: &loan}, nil
}

func (s *FinanceServer) AccrueLoanInterest(ctx context.Context, req *financev1.AccrueLoanInterestRequest) (*financev1.AccrueLoanInterestResponse, error) {
	tenantID := auth.GetTenantID(ctx)
	if tenantID == "" {
		return nil, status.Error(codes.Unauthenticated, "tenant context missing")
	}

	tx, err := s.DB.BeginTx(ctx, nil)
	if err != nil {
		return nil, status.Error(codes.Internal, "failed to begin transaction")
	}
	defer tx.Rollback()

	var loanID, principalStr, rateStr, startDateStr, accruedStr, lastAccrualStr, loanStatus string
	var maturityDateStr string
	err = tx.QueryRowContext(ctx, `
		SELECT id, principal_amount::text, interest_rate::text, start_date::text, COALESCE(maturity_date::text,'') AS maturity_date, interest_accrued::text, COALESCE(last_interest_accrual_date::text,'') AS last_interest_accrual_date, status
		FROM intercompany_loans WHERE id = $1 AND tenant_id = $2 FOR UPDATE`,
		req.LoanId, tenantID).Scan(&loanID, &principalStr, &rateStr, &startDateStr, &maturityDateStr, &accruedStr, &lastAccrualStr, &loanStatus)
	if err != nil {
		log.Printf("AccrueLoanInterest fetch error: %v", err)
		return nil, status.Error(codes.NotFound, "loan not found")
	}
	if loanStatus != "Active" {
		return nil, status.Error(codes.FailedPrecondition, "loan is not active")
	}

	principal, _ := new(big.Rat).SetString(principalStr)
	rate, _ := new(big.Rat).SetString(rateStr)
	monthlyRate := new(big.Rat).Quo(rate, big.NewRat(1200, 1))
	interest := new(big.Rat).Mul(principal, monthlyRate)

	accrued, _ := new(big.Rat).SetString(accruedStr)
	newAccrued := new(big.Rat).Add(accrued, interest)
	newAccruedStr := newAccrued.FloatString(4)
	accrualDate := time.Date(int(req.PeriodYear), time.Month(req.PeriodMonth), 1, 0, 0, 0, 0, time.UTC).Format("2006-01-02")

	_, _ = tx.ExecContext(ctx, `
		UPDATE intercompany_loans SET interest_accrued = $1, last_interest_accrual_date = $2 WHERE id = $3`,
		newAccruedStr, accrualDate, req.LoanId)

	entryDate := time.Now().Format("2006-01-02")
	var periodID string
	err = tx.QueryRowContext(ctx, `
		SELECT fp.id FROM fiscal_periods fp
		JOIN fiscal_years fy ON fp.fiscal_year_id = fy.id
		WHERE fy.tenant_id = $1 AND fp.is_open AND $2 BETWEEN fp.start_date AND fp.end_date`,
		tenantID, entryDate).Scan(&periodID)
	if err != nil {
		log.Printf("AccrueLoanInterest period error: %v", err)
		return nil, status.Error(codes.FailedPrecondition, "no open period for today")
	}

	var entryNumber int64
	_ = tx.QueryRowContext(ctx, `
		INSERT INTO tenant_sequences (tenant_id, sequence_name, current_value)
		VALUES ($1, 'journal_entry_number', 1)
		ON CONFLICT (tenant_id, sequence_name) DO UPDATE SET current_value = tenant_sequences.current_value + 1
		RETURNING current_value`, tenantID).Scan(&entryNumber)

	var journalID string
	_ = tx.QueryRowContext(ctx, `
		INSERT INTO journal_entries (tenant_id, entry_number, fiscal_period_id, entry_date, reference, description, source_type)
		VALUES ($1, $2, $3, $4, $5, $6, 'intercompany_loan_interest')
		RETURNING id`,
		tenantID, entryNumber, periodID, entryDate, req.LoanId, "Intercompany loan interest accrual").Scan(&journalID)

	var interestExpenseAcctID, icInterestPayableAcctID string
	_ = tx.QueryRowContext(ctx, `SELECT id FROM chart_of_accounts WHERE tenant_id = $1 AND account_name ILIKE '%interest%expense%' LIMIT 1`, tenantID).Scan(&interestExpenseAcctID)
	if interestExpenseAcctID == "" {
		_ = tx.QueryRowContext(ctx, `INSERT INTO chart_of_accounts (tenant_id, account_code, account_name, account_type, normal_balance) VALUES ($1, '9000', 'Interest Expense', 'Expense', 'Debit') RETURNING id`, tenantID).Scan(&interestExpenseAcctID)
	}
	_ = tx.QueryRowContext(ctx, `SELECT id FROM chart_of_accounts WHERE tenant_id = $1 AND account_name ILIKE '%intercompany%payable%' LIMIT 1`, tenantID).Scan(&icInterestPayableAcctID)
	if icInterestPayableAcctID == "" {
		_ = tx.QueryRowContext(ctx, `INSERT INTO chart_of_accounts (tenant_id, account_code, account_name, account_type, normal_balance) VALUES ($1, '2300', 'Intercompany Interest Payable', 'Liability', 'Credit') RETURNING id`, tenantID).Scan(&icInterestPayableAcctID)
	}

	interestStr := interest.FloatString(4)
	_, _ = tx.ExecContext(ctx, `
		INSERT INTO journal_entry_lines (journal_entry_id, account_id, debit_amount, credit_amount, description)
		VALUES ($1, $2, $3, 0, 'Interest expense')`,
		journalID, interestExpenseAcctID, interestStr)
	_, _ = tx.ExecContext(ctx, `
		INSERT INTO journal_entry_lines (journal_entry_id, account_id, debit_amount, credit_amount, description)
		VALUES ($1, $2, 0, $3, 'Interest payable')`,
		journalID, icInterestPayableAcctID, interestStr)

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
		log.Printf("AccrueLoanInterest commit error: %v", err)
		return nil, status.Error(codes.Internal, "failed to commit interest accrual")
	}
	return &financev1.AccrueLoanInterestResponse{
		JournalEntryId: journalID,
		InterestAmount: interestStr,
	}, nil
}

func (s *FinanceServer) RepayLoan(ctx context.Context, req *financev1.RepayLoanRequest) (*financev1.RepayLoanResponse, error) {
	tenantID := auth.GetTenantID(ctx)
	if tenantID == "" {
		return nil, status.Error(codes.Unauthenticated, "tenant context missing")
	}

	tx, err := s.DB.BeginTx(ctx, nil)
	if err != nil {
		return nil, status.Error(codes.Internal, "failed to begin transaction")
	}
	defer tx.Rollback()

	var loanID, principalStr, accruedStr, loanStatus string
	err = tx.QueryRowContext(ctx, `
		SELECT id, principal_amount::text, interest_accrued::text, status
		FROM intercompany_loans WHERE id = $1 AND tenant_id = $2 FOR UPDATE`,
		req.LoanId, tenantID).Scan(&loanID, &principalStr, &accruedStr, &loanStatus)
	if err != nil {
		log.Printf("RepayLoan fetch error: %v", err)
		return nil, status.Error(codes.NotFound, "loan not found")
	}
	if loanStatus == "Repaid" {
		return nil, status.Error(codes.FailedPrecondition, "loan already repaid")
	}

	_, _ = tx.ExecContext(ctx, `UPDATE intercompany_loans SET status = 'Repaid' WHERE id = $1`, req.LoanId)

	entryDate := time.Now().Format("2006-01-02")
	var periodID string
	err = tx.QueryRowContext(ctx, `
		SELECT fp.id FROM fiscal_periods fp
		JOIN fiscal_years fy ON fp.fiscal_year_id = fy.id
		WHERE fy.tenant_id = $1 AND fp.is_open AND $2 BETWEEN fp.start_date AND fp.end_date`,
		tenantID, entryDate).Scan(&periodID)
	if err != nil {
		log.Printf("RepayLoan period error: %v", err)
		return nil, status.Error(codes.FailedPrecondition, "no open period for today")
	}

	var entryNumber int64
	_ = tx.QueryRowContext(ctx, `
		INSERT INTO tenant_sequences (tenant_id, sequence_name, current_value)
		VALUES ($1, 'journal_entry_number', 1)
		ON CONFLICT (tenant_id, sequence_name) DO UPDATE SET current_value = tenant_sequences.current_value + 1
		RETURNING current_value`, tenantID).Scan(&entryNumber)

	var journalID string
	_ = tx.QueryRowContext(ctx, `
		INSERT INTO journal_entries (tenant_id, entry_number, fiscal_period_id, entry_date, reference, description, source_type)
		VALUES ($1, $2, $3, $4, $5, $6, 'intercompany_loan_repayment')
		RETURNING id`,
		tenantID, entryNumber, periodID, entryDate, req.LoanId, "Intercompany loan repayment").Scan(&journalID)

	var icLoanAcctID, cashAcctID string
	_ = tx.QueryRowContext(ctx, `SELECT id FROM chart_of_accounts WHERE tenant_id = $1 AND account_name ILIKE '%intercompany%loan%' LIMIT 1`, tenantID).Scan(&icLoanAcctID)
	if icLoanAcctID == "" {
		_ = tx.QueryRowContext(ctx, `INSERT INTO chart_of_accounts (tenant_id, account_code, account_name, account_type, normal_balance) VALUES ($1, '2400', 'Intercompany Loan', 'Liability', 'Credit') RETURNING id`, tenantID).Scan(&icLoanAcctID)
	}
	_ = tx.QueryRowContext(ctx, `SELECT id FROM chart_of_accounts WHERE tenant_id = $1 AND account_name ILIKE '%cash%' LIMIT 1`, tenantID).Scan(&cashAcctID)

	_, _ = tx.ExecContext(ctx, `
		INSERT INTO journal_entry_lines (journal_entry_id, account_id, debit_amount, credit_amount, description)
		VALUES ($1, $2, $3, 0, 'Loan repayment')`,
		journalID, icLoanAcctID, req.Amount)
	_, _ = tx.ExecContext(ctx, `
		INSERT INTO journal_entry_lines (journal_entry_id, account_id, debit_amount, credit_amount, description)
		VALUES ($1, $2, 0, $3, 'Loan repayment')`,
		journalID, cashAcctID, req.Amount)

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
		log.Printf("RepayLoan commit error: %v", err)
		return nil, status.Error(codes.Internal, "failed to commit loan repayment")
	}
	return &financev1.RepayLoanResponse{JournalEntryId: journalID}, nil
}
