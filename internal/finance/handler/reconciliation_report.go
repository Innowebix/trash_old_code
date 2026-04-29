package handler

import (
	"context"

	financev1 "github.com/innowebix/pkg/pb/finance/v1"
	"github.com/innowebix/pkg/auth"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"
)

func (s *FinanceServer) GetReconciliationReport(ctx context.Context, req *financev1.GetReconciliationReportRequest) (*financev1.GetReconciliationReportResponse, error) {
	tenantID := auth.GetTenantID(ctx)
	if tenantID == "" {
		return nil, status.Error(codes.Unauthenticated, "tenant context missing")
	}

	asOfDate := req.AsOfDate
	if asOfDate == "" {
		asOfDate = "2099-12-31"
	}

	// Get bank account details
	var glAccountID, bankName, statementBalanceStr, currency string
	err := s.DB.QueryRowContext(ctx, `
		SELECT COALESCE(gl_account_id::text,''), bank_name, COALESCE(current_balance::text,'0'), COALESCE(currency_code,'USD')
		FROM bank_accounts WHERE id = $1 AND tenant_id = $2`,
		req.BankAccountId, tenantID).Scan(&glAccountID, &bankName, &statementBalanceStr, &currency)
	if err != nil {
		return nil, status.Error(codes.NotFound, "bank account not found")
	}

	// Get GL balance for the linked account
	var glBalanceStr string
	if glAccountID != "" {
		_ = s.DB.QueryRowContext(ctx, `
			SELECT COALESCE(SUM(COALESCE(period_debit,0) - COALESCE(period_credit,0)), 0)::text
			FROM account_balances
			WHERE tenant_id = $1 AND account_id = $2`,
			tenantID, glAccountID).Scan(&glBalanceStr)
	} else {
		glBalanceStr = "0"
	}

	// Get reconciled transactions (matched)
	matchedRows, _ := s.DB.QueryContext(ctx, `
		SELECT id, statement_id, transaction_date::text, description, amount::text, type, reference, reconciled, COALESCE(matched_entry_id::text,'')
		FROM bank_transactions
		WHERE tenant_id = $1 AND bank_account_id = $2 AND reconciled = true AND transaction_date <= $3`,
		tenantID, req.BankAccountId, asOfDate)
	var matched []*financev1.BankTransaction
	if matchedRows != nil {
		defer matchedRows.Close()
		for matchedRows.Next() {
			var t financev1.BankTransaction
			matchedRows.Scan(&t.Id, &t.StatementId, &t.TransactionDate, &t.Description, &t.Amount, &t.Type, &t.Reference, &t.Reconciled, &t.MatchedEntryId)
			matched = append(matched, &t)
		}
	}

	// Get unreconciled items (calling existing method)
	unrecResp, _ := s.GetUnreconciled(ctx, &financev1.GetUnreconciledRequest{BankAccountId: req.BankAccountId})
	var unmatchedStmt []*financev1.BankTransaction
	var unmatchedGL []string
	if unrecResp != nil {
		unmatchedStmt = unrecResp.UnmatchedStatement
		unmatchedGL = unrecResp.UnmatchedGlEntries
	}

	return &financev1.GetReconciliationReportResponse{
		Report: &financev1.ReconciliationReport{
			GlBalance:          glBalanceStr,
			StatementBalance:   statementBalanceStr,
			Matched:            matched,
			UnmatchedStatement: unmatchedStmt,
			UnmatchedGl:        unmatchedGL,
		},
	}, nil
}
