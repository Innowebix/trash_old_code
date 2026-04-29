package handler

import (
	"context"
	"encoding/json"
	"math/big"

	financev1 "github.com/innowebix/pkg/pb/finance/v1"
	"github.com/innowebix/pkg/auth"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"
)

func (s *FinanceServer) GetTrialBalanceByDimension(ctx context.Context, req *financev1.TrialBalanceByDimensionRequest) (*financev1.TrialBalanceByDimensionResponse, error) {
	tenantID := auth.GetTenantID(ctx)
	if tenantID == "" {
		return nil, status.Error(codes.Unauthenticated, "tenant context missing")
	}

	// Build JSONB filter object from request keys/values
	filter := make(map[string]interface{})
	if req.Filters != nil {
		for _, f := range req.Filters {
			filter[f.Key] = f.Value
		}
	}
	filterJSON, _ := json.Marshal(filter)

	// Aggregate journal entry lines by account for the given period and dimension filter
	rows, err := s.DB.QueryContext(ctx, `
		SELECT jel.account_id, coa.account_code, coa.account_name,
		       SUM(jel.debit_amount)::text, SUM(jel.credit_amount)::text
		FROM journal_entry_lines jel
		JOIN journal_entries je ON jel.journal_entry_id = je.id
		JOIN chart_of_accounts coa ON jel.account_id = coa.id
		WHERE je.tenant_id = $1 AND je.status = 'Posted'
		  AND EXTRACT(year FROM je.entry_date) = (SELECT year FROM fiscal_years WHERE id = $2)
		  AND EXTRACT(month FROM je.entry_date) = $3
		  AND jel.dimensions @> $4::jsonb
		GROUP BY jel.account_id, coa.account_code, coa.account_name
		ORDER BY coa.account_code`,
		tenantID, req.FiscalYearId, req.PeriodNumber, string(filterJSON))
	if err != nil {
		return nil, status.Error(codes.Internal, "failed to query dimension trial balance")
	}
	defer rows.Close()

	var lines []*financev1.TrialBalanceLine
	totalDebit := new(big.Rat)
	totalCredit := new(big.Rat)

	for rows.Next() {
		var l financev1.TrialBalanceLine
		var dr, cr string
		rows.Scan(&l.AccountId, &l.AccountCode, &l.AccountName, &dr, &cr)
		l.PeriodDebit = dr
		l.PeriodCredit = cr
		l.OpeningDebit = "0"
		l.OpeningCredit = "0"
		dRat, _ := new(big.Rat).SetString(dr)
		cRat, _ := new(big.Rat).SetString(cr)
		l.ClosingDebit = dr
		l.ClosingCredit = cr
		totalDebit.Add(totalDebit, dRat)
		totalCredit.Add(totalCredit, cRat)
		lines = append(lines, &l)
	}

	return &financev1.TrialBalanceByDimensionResponse{
		Lines:       lines,
		TotalDebit:  ratToDecimalString(totalDebit),
		TotalCredit: ratToDecimalString(totalCredit),
	}, nil
}
