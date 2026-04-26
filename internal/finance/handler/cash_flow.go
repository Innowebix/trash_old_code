package handler

import (
	"context"
	"math/big"

	financev1 "github.com/innowebix/pkg/pb/finance/v1"
	"github.com/innowebix/pkg/auth"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"
)

func (s *FinanceServer) GetCashFlowStatement(ctx context.Context, req *financev1.CashFlowStatementRequest) (*financev1.CashFlowStatementResponse, error) {
	tenantID := auth.GetTenantID(ctx)
	if tenantID == "" {
		return nil, status.Error(codes.Unauthenticated, "tenant context missing")
	}

	rows, err := s.DB.QueryContext(ctx,
		`SELECT COALESCE(coa.cash_flow_category, 'Operating'),
		        SUM(jel.debit_amount) - SUM(jel.credit_amount) AS net_movement
		 FROM journal_entry_lines jel
		 JOIN chart_of_accounts coa ON jel.account_id = coa.id
		 JOIN journal_entries je ON jel.journal_entry_id = je.id
		 WHERE coa.tenant_id = $1
		   AND je.status = 'Posted'
		   AND coa.account_type = 'Asset'
		   AND coa.cash_flow_category IS NOT NULL
		   AND EXTRACT(year FROM je.entry_date) = (SELECT year FROM fiscal_years WHERE id = $2)
		   AND EXTRACT(month FROM je.entry_date) = $3
		 GROUP BY coa.cash_flow_category`,
		tenantID, req.FiscalYearId, req.PeriodNumber)
	if err != nil {
		return nil, status.Error(codes.Internal, "failed to query cash flow")
	}
	defer rows.Close()

	var lines []*financev1.CashFlowLine
	netCash := new(big.Rat)
	for rows.Next() {
		var category, amt string
		rows.Scan(&category, &amt)
		r, _ := new(big.Rat).SetString(amt)
		lines = append(lines, &financev1.CashFlowLine{
			Category:    category,
			Description: "Net " + category + " activities",
			Amount:      amt,
		})
		netCash.Add(netCash, r)
	}

	return &financev1.CashFlowStatementResponse{
		Lines:        lines,
		NetCashFlow:  ratToDecimalString(netCash),
	}, nil
}
