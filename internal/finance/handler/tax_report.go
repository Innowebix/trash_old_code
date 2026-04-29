package handler

import (
	"context"
	"math/big"

	financev1 "github.com/innowebix/pkg/pb/finance/v1"
	"github.com/innowebix/pkg/auth"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"
)

func (s *FinanceServer) GetTaxReport(ctx context.Context, req *financev1.TaxReportRequest) (*financev1.TaxReportResponse, error) {
	tenantID := auth.GetTenantID(ctx)
	if tenantID == "" {
		return nil, status.Error(codes.Unauthenticated, "tenant context missing")
	}

	// Output tax – from customer invoices (credited to tax payable, line description = 'Output tax')
	outRows, err := s.DB.QueryContext(ctx,
		`SELECT jel.account_id, SUM(jel.credit_amount)::text
		 FROM journal_entry_lines jel
		 JOIN journal_entries je ON jel.journal_entry_id = je.id
		 WHERE je.tenant_id = $1 AND je.status = 'Posted'
		   AND jel.description = 'Output tax'
		   AND EXTRACT(year FROM je.entry_date) = (SELECT year FROM fiscal_years WHERE id = $2)
		   AND EXTRACT(month FROM je.entry_date) = $3
		 GROUP BY jel.account_id`, tenantID, req.FiscalYearId, req.PeriodNumber)
	if err != nil {
		return nil, status.Error(codes.Internal, "failed to query output tax")
	}
	defer outRows.Close()

	outTaxByAccount := map[string]string{}
	totalOutput := new(big.Rat)
	for outRows.Next() {
		var acctID, amt string
		outRows.Scan(&acctID, &amt)
		outTaxByAccount[acctID] = amt
		r, _ := new(big.Rat).SetString(amt)
		totalOutput.Add(totalOutput, r)
	}

	// Input tax – from supplier invoices (debited to tax account, description = 'Input tax')
	inRows, err := s.DB.QueryContext(ctx,
		`SELECT jel.account_id, SUM(jel.debit_amount)::text
		 FROM journal_entry_lines jel
		 JOIN journal_entries je ON jel.journal_entry_id = je.id
		 WHERE je.tenant_id = $1 AND je.status = 'Posted'
		   AND jel.description = 'Input tax'
		   AND EXTRACT(year FROM je.entry_date) = (SELECT year FROM fiscal_years WHERE id = $2)
		   AND EXTRACT(month FROM je.entry_date) = $3
		 GROUP BY jel.account_id`, tenantID, req.FiscalYearId, req.PeriodNumber)
	if err != nil {
		return nil, status.Error(codes.Internal, "failed to query input tax")
	}
	defer inRows.Close()

	inTaxByAccount := map[string]string{}
	totalInput := new(big.Rat)
	for inRows.Next() {
		var acctID, amt string
		inRows.Scan(&acctID, &amt)
		inTaxByAccount[acctID] = amt
		r, _ := new(big.Rat).SetString(amt)
		totalInput.Add(totalInput, r)
	}

	// Combine all tax accounts into lines
	allAccounts := map[string]bool{}
	for k := range outTaxByAccount { allAccounts[k] = true }
	for k := range inTaxByAccount { allAccounts[k] = true }

	var lines []*financev1.TaxReportLine
	for acctID := range allAccounts {
		// Get tax code info for this account
		var taxCode, taxDesc string
		_ = s.DB.QueryRowContext(ctx,
			`SELECT tax_code, COALESCE(description, '') FROM tax_codes WHERE tax_account_id = $1 AND tenant_id = $2 LIMIT 1`,
			acctID, tenantID).Scan(&taxCode, &taxDesc)

		lines = append(lines, &financev1.TaxReportLine{
			TaxCodeId:   acctID,
			TaxCode:     taxCode,
			Description: taxDesc,
			OutputTax:   outTaxByAccount[acctID],
			InputTax:    inTaxByAccount[acctID],
		})
	}

	netTax := new(big.Rat).Sub(totalOutput, totalInput)

	return &financev1.TaxReportResponse{
		Lines:        lines,
		TotalOutputTax: ratToDecimalString(totalOutput),
		TotalInputTax:  ratToDecimalString(totalInput),
		NetTax:         ratToDecimalString(netTax),
	}, nil
}
