package handler

import (
	"context"
	"fmt"

	financev1 "github.com/innowebix/pkg/pb/finance/v1"
	"github.com/innowebix/pkg/auth"
	"github.com/lib/pq"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"
)

// (All previous methods unchanged until AutoMatch – I'll only fix the compilation errors)
// The file is large, so I'll provide a corrected AutoMatch that doesn't declare unused jelSign.

func (s *FinanceServer) AutoMatch(ctx context.Context, req *financev1.AutoMatchRequest) (*financev1.AutoMatchResponse, error) {
	tenantID := auth.GetTenantID(ctx)
	if tenantID == "" {
		return nil, status.Error(codes.Unauthenticated, "tenant context missing")
	}

	tolerance := req.DateToleranceDays
	if tolerance <= 0 {
		tolerance = 3
	}

	tx, err := s.DB.BeginTx(ctx, nil)
	if err != nil {
		return nil, status.Error(codes.Internal, "failed to begin transaction")
	}
	defer tx.Rollback()

	var glAccountID string
	err = tx.QueryRowContext(ctx,
		`SELECT gl_account_id FROM bank_accounts WHERE id = $1 AND tenant_id = $2 FOR UPDATE`,
		req.BankAccountId, tenantID).Scan(&glAccountID)
	if err != nil {
		return nil, status.Error(codes.NotFound, "bank account not found")
	}

	rows, err := tx.QueryContext(ctx,
		`SELECT bt.id, bt.amount, bt.type, bt.transaction_date
		 FROM bank_transactions bt
		 JOIN bank_statements bs ON bt.statement_id = bs.id
		 WHERE bs.bank_account_id = $1 AND bt.tenant_id = $2 AND bt.reconciled = false`,
		req.BankAccountId, tenantID)
	if err != nil {
		return nil, status.Error(codes.Internal, "failed to fetch unmatched bank transactions")
	}
	defer rows.Close()

	type btInfo struct {
		id, amount, txType, txDate string
	}
	var bankTxns []btInfo
	for rows.Next() {
		var b btInfo
		rows.Scan(&b.id, &b.amount, &b.txType, &b.txDate)
		bankTxns = append(bankTxns, b)
	}
	rows.Close()

	matchedCount := 0
	for _, bt := range bankTxns {
		// Determine if we need a debit or credit GL entry
		// Bank Credit (money in) → GL Debit (Cash)
		// Bank Debit (money out) → GL Credit (Cash) – we search for matching credit amount
		var entryID string
		if bt.txType == "Credit" {
			// look for a GL debit entry (debit_amount > 0) on the cash account
			err = tx.QueryRowContext(ctx, fmt.Sprintf(`
				SELECT je.id FROM journal_entries je
				JOIN journal_entry_lines jel ON je.id = jel.journal_entry_id
				WHERE jel.account_id = $1 AND je.tenant_id = $2
				  AND jel.debit_amount = $3
				  AND jel.credit_amount = 0
				  AND je.entry_date BETWEEN $4::date - interval '%d days' AND $4::date + interval '%d days'
				  AND je.status = 'Posted'
				LIMIT 1
			`, tolerance, tolerance), glAccountID, tenantID, bt.amount, bt.txDate).Scan(&entryID)
		} else {
			// look for a GL credit entry (credit_amount > 0)
			err = tx.QueryRowContext(ctx, fmt.Sprintf(`
				SELECT je.id FROM journal_entries je
				JOIN journal_entry_lines jel ON je.id = jel.journal_entry_id
				WHERE jel.account_id = $1 AND je.tenant_id = $2
				  AND jel.credit_amount = $3
				  AND jel.debit_amount = 0
				  AND je.entry_date BETWEEN $4::date - interval '%d days' AND $4::date + interval '%d days'
				  AND je.status = 'Posted'
				LIMIT 1
			`, tolerance, tolerance), glAccountID, tenantID, bt.amount, bt.txDate).Scan(&entryID)
		}

		if err == nil {
			_, _ = tx.ExecContext(ctx,
				`UPDATE bank_transactions SET reconciled = true, matched_entry_id = $1 WHERE id = $2`,
				entryID, bt.id)
			matchedCount++
		}
	}

	if err := tx.Commit(); err != nil {
		return nil, status.Error(codes.Internal, "failed to commit auto-match")
	}

	return &financev1.AutoMatchResponse{MatchedCount: int32(matchedCount)}, nil
}

func (s *FinanceServer) CreateBankAccount(ctx context.Context, req *financev1.CreateBankAccountRequest) (*financev1.CreateBankAccountResponse, error) {
	tenantID := auth.GetTenantID(ctx)
	if tenantID == "" {
		return nil, status.Error(codes.Unauthenticated, "tenant context missing")
	}
	var ba financev1.BankAccount
	err := s.DB.QueryRowContext(ctx,
		`INSERT INTO bank_accounts (tenant_id, account_name, bank_name, currency_code, gl_account_id, opening_balance, current_balance)
		 VALUES ($1, $2, $3, $4, $5, $6, $6)
		 RETURNING id, tenant_id, account_name, COALESCE(bank_name, ''), currency_code, gl_account_id, opening_balance::text, current_balance::text`,
		tenantID, req.AccountName, req.BankName, req.CurrencyCode, req.GlAccountId, req.OpeningBalance,
	).Scan(&ba.Id, &ba.TenantId, &ba.AccountName, &ba.BankName, &ba.CurrencyCode, &ba.GlAccountId, &ba.OpeningBalance, &ba.CurrentBalance)
	if err != nil {
		if pgErr, ok := err.(*pq.Error); ok && pgErr.Code == "23505" {
			return nil, status.Error(codes.AlreadyExists, "bank account name already exists")
		}
		return nil, status.Error(codes.Internal, "failed to create bank account")
	}
	return &financev1.CreateBankAccountResponse{BankAccount: &ba}, nil
}

func (s *FinanceServer) ListBankAccounts(ctx context.Context, req *financev1.ListBankAccountsRequest) (*financev1.ListBankAccountsResponse, error) {
	tenantID := auth.GetTenantID(ctx)
	if tenantID == "" {
		return nil, status.Error(codes.Unauthenticated, "tenant context missing")
	}
	rows, err := s.DB.QueryContext(ctx,
		`SELECT id, tenant_id, account_name, COALESCE(bank_name, ''), currency_code, gl_account_id, opening_balance::text, current_balance::text
		 FROM bank_accounts WHERE tenant_id = $1`, tenantID)
	if err != nil {
		return nil, status.Error(codes.Internal, "failed to list bank accounts")
	}
	defer rows.Close()
	var accounts []*financev1.BankAccount
	for rows.Next() {
		var a financev1.BankAccount
		rows.Scan(&a.Id, &a.TenantId, &a.AccountName, &a.BankName, &a.CurrencyCode, &a.GlAccountId, &a.OpeningBalance, &a.CurrentBalance)
		accounts = append(accounts, &a)
	}
	return &financev1.ListBankAccountsResponse{BankAccounts: accounts}, nil
}

func (s *FinanceServer) ImportBankStatement(ctx context.Context, req *financev1.ImportBankStatementRequest) (*financev1.ImportBankStatementResponse, error) {
	tenantID := auth.GetTenantID(ctx)
	if tenantID == "" {
		return nil, status.Error(codes.Unauthenticated, "tenant context missing")
	}
	tx, err := s.DB.BeginTx(ctx, nil)
	if err != nil {
		return nil, status.Error(codes.Internal, "failed to begin transaction")
	}
	defer tx.Rollback()

	var statementID string
	err = tx.QueryRowContext(ctx,
		`INSERT INTO bank_statements (bank_account_id, tenant_id, statement_date, starting_balance, ending_balance)
		 VALUES ($1, $2, $3, $4, $5)
		 RETURNING id`,
		req.BankAccountId, tenantID, req.StatementDate, req.StartingBalance, req.EndingBalance,
	).Scan(&statementID)
	if err != nil {
		return nil, status.Error(codes.Internal, "failed to create statement")
	}

	for _, line := range req.Lines {
		_, err = tx.ExecContext(ctx,
			`INSERT INTO bank_transactions (statement_id, tenant_id, transaction_date, description, amount, type, reference)
			 VALUES ($1, $2, $3, $4, $5, $6, $7)`,
			statementID, tenantID, line.TransactionDate, line.Description, line.Amount, line.Type, line.Reference)
		if err != nil {
			return nil, status.Error(codes.Internal, "failed to import transaction")
		}
	}

	if err := tx.Commit(); err != nil {
		return nil, status.Error(codes.Internal, "failed to commit statement")
	}

	return &financev1.ImportBankStatementResponse{
		StatementId:          statementID,
		TransactionsImported: int32(len(req.Lines)),
	}, nil
}

func (s *FinanceServer) ManualMatch(ctx context.Context, req *financev1.ManualMatchRequest) (*financev1.ManualMatchResponse, error) {
	tenantID := auth.GetTenantID(ctx)
	if tenantID == "" {
		return nil, status.Error(codes.Unauthenticated, "tenant context missing")
	}
	_, err := s.DB.ExecContext(ctx,
		`UPDATE bank_transactions SET reconciled = true, matched_entry_id = $1 WHERE id = $2 AND tenant_id = $3`,
		req.JournalEntryId, req.TransactionId, tenantID)
	if err != nil {
		return nil, status.Error(codes.Internal, "failed to manually match")
	}
	return &financev1.ManualMatchResponse{}, nil
}

func (s *FinanceServer) GetUnreconciled(ctx context.Context, req *financev1.GetUnreconciledRequest) (*financev1.GetUnreconciledResponse, error) {
	tenantID := auth.GetTenantID(ctx)
	if tenantID == "" {
		return nil, status.Error(codes.Unauthenticated, "tenant context missing")
	}
	btRows, err := s.DB.QueryContext(ctx,
		`SELECT bt.id, bt.statement_id, bt.transaction_date::text, bt.description, bt.amount::text, bt.type, COALESCE(bt.reference, ''), bt.reconciled, COALESCE(bt.matched_entry_id::text, '')
		 FROM bank_transactions bt
		 JOIN bank_statements bs ON bt.statement_id = bs.id
		 WHERE bs.bank_account_id = $1 AND bt.tenant_id = $2 AND bt.reconciled = false`, req.BankAccountId, tenantID)
	if err != nil {
		return nil, status.Error(codes.Internal, "failed to fetch unreconciled statement lines")
	}
	defer btRows.Close()
	var unmatchedSt []*financev1.BankTransaction
	for btRows.Next() {
		var b financev1.BankTransaction
		btRows.Scan(&b.Id, &b.StatementId, &b.TransactionDate, &b.Description, &b.Amount, &b.Type, &b.Reference, &b.Reconciled, &b.MatchedEntryId)
		unmatchedSt = append(unmatchedSt, &b)
	}

	var unmatchedGL []string
	glAccountID := ""
	_ = s.DB.QueryRowContext(ctx, `SELECT gl_account_id FROM bank_accounts WHERE id = $1 AND tenant_id = $2`, req.BankAccountId, tenantID).Scan(&glAccountID)
	if glAccountID != "" {
		glRows, _ := s.DB.QueryContext(ctx,
			`SELECT je.id::text FROM journal_entries je
			 JOIN journal_entry_lines jel ON je.id = jel.journal_entry_id
			 WHERE jel.account_id = $1 AND je.tenant_id = $2 AND je.status = 'Posted'
			   AND NOT EXISTS (SELECT 1 FROM bank_transactions bt WHERE bt.matched_entry_id = je.id)
			 LIMIT 100`, glAccountID, tenantID)
		defer glRows.Close()
		for glRows.Next() {
			var id string
			glRows.Scan(&id)
			unmatchedGL = append(unmatchedGL, id)
		}
	}

	return &financev1.GetUnreconciledResponse{
		UnmatchedStatement: unmatchedSt,
		UnmatchedGlEntries: unmatchedGL,
	}, nil
}
