package handler

import (
	"context"
	"math/big"

	financev1 "github.com/innowebix/pkg/pb/finance/v1"
	"github.com/innowebix/pkg/auth"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"
)

func (s *FinanceServer) GetCashFlowIndirect(ctx context.Context, req *financev1.CashFlowIndirectRequest) (*financev1.CashFlowIndirectResponse, error) {
	tenantID := auth.GetTenantID(ctx)
	if tenantID == "" {
		return nil, status.Error(codes.Unauthenticated, "tenant context missing")
	}

	// Net Income – reuse income statement logic
	incResp, err := s.GetIncomeStatement(ctx, &financev1.IncomeStatementRequest{
		FiscalYearId:  req.FiscalYearId,
		PeriodNumber:  req.PeriodNumber,
	})
	if err != nil {
		return nil, err
	}
	netIncome, _ := new(big.Rat).SetString(incResp.NetIncome)

	// Depreciation expense (account_type = 'Expense' and account_name ILIKE '%depreciation%')
	var deprAmt string
	_ = s.DB.QueryRowContext(ctx,
		`SELECT COALESCE(SUM(COALESCE(ab.period_debit,0) - COALESCE(ab.period_credit,0)), 0)::text
		 FROM account_balances ab
		 JOIN chart_of_accounts coa ON ab.account_id = coa.id
		 WHERE coa.tenant_id = $1
		   AND coa.account_name ILIKE '%depreciation%'
		   AND ab.fiscal_year = (SELECT year FROM fiscal_years WHERE id = $2)
		   AND ab.period_number = $3`,
		tenantID, req.FiscalYearId, req.PeriodNumber).Scan(&deprAmt)
	deprRat, _ := new(big.Rat).SetString(deprAmt)

	// Change in Accounts Receivable (AR control account)
	currentAR := fetchControlAccountBalance(ctx, s, tenantID, req.FiscalYearId, req.PeriodNumber, "Asset", "receivable")
	priorAR := fetchControlAccountBalance(ctx, s, tenantID, req.FiscalYearId, req.PeriodNumber-1, "Asset", "receivable")
	if req.PeriodNumber == 1 {
		priorAR = "0"
	}
	arCurr, _ := new(big.Rat).SetString(currentAR)
	arPrior, _ := new(big.Rat).SetString(priorAR)
	changeAR := new(big.Rat).Sub(arCurr, arPrior) // increase = cash outflow, so we'll subtract later

	// Change in Accounts Payable (AP control account)
	currentAP := fetchControlAccountBalance(ctx, s, tenantID, req.FiscalYearId, req.PeriodNumber, "Liability", "payable")
	priorAP := fetchControlAccountBalance(ctx, s, tenantID, req.FiscalYearId, req.PeriodNumber-1, "Liability", "payable")
	if req.PeriodNumber == 1 {
		priorAP = "0"
	}
	apCurr, _ := new(big.Rat).SetString(currentAP)
	apPrior, _ := new(big.Rat).SetString(priorAP)
	changeAP := new(big.Rat).Sub(apCurr, apPrior) // increase = cash inflow, so we'll add later

	// Operating cash flow = Net Income + Depreciation – Increase in AR + Increase in AP
	opCash := new(big.Rat).Add(netIncome, deprRat)
	opCash.Sub(opCash, changeAR) // subtract increase in AR (asset)
	opCash.Add(opCash, changeAP) // add increase in AP (liability)

	var lines []*financev1.CashFlowIndirectLine
	lines = append(lines, &financev1.CashFlowIndirectLine{Category: "Operating", LineItem: "Net Income", Amount: ratToDecimalString(netIncome)})
	lines = append(lines, &financev1.CashFlowIndirectLine{Category: "Operating", LineItem: "Depreciation", Amount: ratToDecimalString(deprRat)})
	lines = append(lines, &financev1.CashFlowIndirectLine{Category: "Operating", LineItem: "Change in AR", Amount: ratToDecimalString(new(big.Rat).Neg(changeAR))}) // show as negative of change in asset
	lines = append(lines, &financev1.CashFlowIndirectLine{Category: "Operating", LineItem: "Change in AP", Amount: ratToDecimalString(changeAP)})
	lines = append(lines, &financev1.CashFlowIndirectLine{Category: "Operating", LineItem: "Net Cash Flow from Operating", Amount: ratToDecimalString(opCash)})

	return &financev1.CashFlowIndirectResponse{
		Lines:        lines,
		NetCashFlow:  ratToDecimalString(opCash),
	}, nil
}

func fetchControlAccountBalance(ctx context.Context, s *FinanceServer, tenantID, fiscalYearID string, periodNumber int32, accountType, nameLike string) string {
	var bal string
	_ = s.DB.QueryRowContext(ctx,
		`SELECT COALESCE(SUM(
			(COALESCE(ab.opening_balance_debit,0)-COALESCE(ab.opening_balance_credit,0)) +
			(COALESCE(ab.period_debit,0)-COALESCE(ab.period_credit,0))), 0)::text
		 FROM account_balances ab
		 JOIN chart_of_accounts coa ON ab.account_id = coa.id
		 WHERE coa.tenant_id = $1
		   AND coa.account_type = $2
		   AND coa.account_name ILIKE '%' || $3 || '%'
		   AND ab.fiscal_year = (SELECT year FROM fiscal_years WHERE id = $4)
		   AND ab.period_number = $5`,
		tenantID, accountType, nameLike, fiscalYearID, periodNumber).Scan(&bal)
	return bal
}
