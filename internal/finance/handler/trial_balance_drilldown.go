package handler

import (
	"context"
	"math/big"

	financev1 "github.com/innowebix/pkg/pb/finance/v1"
	"github.com/innowebix/pkg/auth"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"
)

func (s *FinanceServer) GetTrialBalanceDrillDown(ctx context.Context, req *financev1.TrialBalanceDrillDownRequest) (*financev1.TrialBalanceDrillDownResponse, error) {
	tenantID := auth.GetTenantID(ctx)
	if tenantID == "" {
		return nil, status.Error(codes.Unauthenticated, "tenant context missing")
	}

	// Verify account exists and get its details
	var accountCode, accountName string
	err := s.DB.QueryRowContext(ctx,
		`SELECT account_code, account_name FROM chart_of_accounts WHERE id = $1 AND tenant_id = $2`,
		req.AccountId, tenantID).Scan(&accountCode, &accountName)
	if err != nil {
		return nil, status.Error(codes.NotFound, "account not found")
	}

	// Fetch all journal entry lines that affect this account in the given period
	rows, err := s.DB.QueryContext(ctx,
		`SELECT jel.journal_entry_id, je.entry_number, je.entry_date::text, je.reference, je.description,
		        jel.debit_amount::text, jel.credit_amount::text
		 FROM journal_entry_lines jel
		 JOIN journal_entries je ON jel.journal_entry_id = je.id
		 WHERE jel.account_id = $1 AND je.tenant_id = $2
		   AND je.status = 'Posted'
		   AND EXTRACT(year FROM je.entry_date) = (SELECT year FROM fiscal_years WHERE id = $3)
		   AND EXTRACT(month FROM je.entry_date) = $4
		 ORDER BY je.entry_date, je.entry_number`,
		req.AccountId, tenantID, req.FiscalYearId, req.PeriodNumber)
	if err != nil {
		return nil, status.Error(codes.Internal, "failed to fetch drill‑down lines")
	}
	defer rows.Close()

	var lines []*financev1.DrillDownJournalLine
	totalDebit := new(big.Rat)
	totalCredit := new(big.Rat)

	for rows.Next() {
		var l financev1.DrillDownJournalLine
		var debitStr, creditStr string
		rows.Scan(&l.JournalEntryId, &l.EntryNumber, &l.EntryDate, &l.Reference, &l.Description, &debitStr, &creditStr)
		l.DebitAmount = debitStr
		l.CreditAmount = creditStr
		lines = append(lines, &l)

		d, _ := new(big.Rat).SetString(debitStr)
		c, _ := new(big.Rat).SetString(creditStr)
		totalDebit.Add(totalDebit, d)
		totalCredit.Add(totalCredit, c)
	}

	netMovement := new(big.Rat).Sub(totalDebit, totalCredit)

	return &financev1.TrialBalanceDrillDownResponse{
		AccountId:    req.AccountId,
		AccountCode:  accountCode,
		AccountName:  accountName,
		Lines:        lines,
		TotalDebit:   ratToDecimalString(totalDebit),
		TotalCredit:  ratToDecimalString(totalCredit),
		NetMovement:  ratToDecimalString(netMovement),
	}, nil
}
