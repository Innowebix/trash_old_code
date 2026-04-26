package handler

import (
	"context"
	"math/big"

	financev1 "github.com/innowebix/pkg/pb/finance/v1"
	"github.com/innowebix/pkg/auth"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"
)

func (s *FinanceServer) GetIncomeStatement(ctx context.Context, req *financev1.IncomeStatementRequest) (*financev1.IncomeStatementResponse, error) {
	tenantID := auth.GetTenantID(ctx)
	if tenantID == "" {
		return nil, status.Error(codes.Unauthenticated, "tenant context missing")
	}

	revRows, err := s.DB.QueryContext(ctx,
		`SELECT coa.id, coa.account_code, coa.account_name,
		        COALESCE(ab.period_credit, 0) - COALESCE(ab.period_debit, 0) AS amount
		 FROM chart_of_accounts coa
		 LEFT JOIN account_balances ab ON coa.id = ab.account_id AND ab.tenant_id = $1 AND ab.fiscal_year = (SELECT year FROM fiscal_years WHERE id = $2) AND ab.period_number = $3
		 WHERE coa.tenant_id = $1 AND coa.account_type IN ('Revenue','Other Income')`,
		tenantID, req.FiscalYearId, req.PeriodNumber)
	if err != nil {
		return nil, status.Error(codes.Internal, "failed to query revenue")
	}
	defer revRows.Close()

	var revenueLines []*financev1.IncomeStatementLine
	totalRev := new(big.Rat)
	for revRows.Next() {
		var l financev1.IncomeStatementLine
		var amt string
		revRows.Scan(&l.AccountId, &l.AccountCode, &l.AccountName, &amt)
		l.Amount = amt
		r, _ := new(big.Rat).SetString(amt)
		totalRev.Add(totalRev, r)
		revenueLines = append(revenueLines, &l)
	}

	expRows, err := s.DB.QueryContext(ctx,
		`SELECT coa.id, coa.account_code, coa.account_name,
		        COALESCE(ab.period_debit, 0) - COALESCE(ab.period_credit, 0) AS amount
		 FROM chart_of_accounts coa
		 LEFT JOIN account_balances ab ON coa.id = ab.account_id AND ab.tenant_id = $1 AND ab.fiscal_year = (SELECT year FROM fiscal_years WHERE id = $2) AND ab.period_number = $3
		 WHERE coa.tenant_id = $1 AND coa.account_type IN ('Expense','Other Expense')`,
		tenantID, req.FiscalYearId, req.PeriodNumber)
	if err != nil {
		return nil, status.Error(codes.Internal, "failed to query expenses")
	}
	defer expRows.Close()

	var expenseLines []*financev1.IncomeStatementLine
	totalExp := new(big.Rat)
	for expRows.Next() {
		var l financev1.IncomeStatementLine
		var amt string
		expRows.Scan(&l.AccountId, &l.AccountCode, &l.AccountName, &amt)
		l.Amount = amt
		r, _ := new(big.Rat).SetString(amt)
		totalExp.Add(totalExp, r)
		expenseLines = append(expenseLines, &l)
	}

	netIncome := new(big.Rat).Sub(totalRev, totalExp)

	return &financev1.IncomeStatementResponse{
		RevenueLines:  revenueLines,
		TotalRevenue:  ratToDecimalString(totalRev),
		ExpenseLines:  expenseLines,
		TotalExpenses: ratToDecimalString(totalExp),
		NetIncome:     ratToDecimalString(netIncome),
	}, nil
}

func (s *FinanceServer) GetBalanceSheet(ctx context.Context, req *financev1.BalanceSheetRequest) (*financev1.BalanceSheetResponse, error) {
	tenantID := auth.GetTenantID(ctx)
	if tenantID == "" {
		return nil, status.Error(codes.Unauthenticated, "tenant context missing")
	}

	assetRows, err := s.DB.QueryContext(ctx,
		`SELECT coa.id, coa.account_code, coa.account_name,
		        (COALESCE(ab.opening_balance_debit, 0) - COALESCE(ab.opening_balance_credit, 0))
		        + (COALESCE(ab.period_debit, 0) - COALESCE(ab.period_credit, 0)) AS amount
		 FROM chart_of_accounts coa
		 LEFT JOIN account_balances ab ON coa.id = ab.account_id AND ab.tenant_id = $1 AND ab.fiscal_year = (SELECT year FROM fiscal_years WHERE id = $2) AND ab.period_number = $3
		 WHERE coa.tenant_id = $1 AND coa.account_type = 'Asset'`,
		tenantID, req.FiscalYearId, req.PeriodNumber)
	if err != nil {
		return nil, status.Error(codes.Internal, "failed to query assets")
	}
	defer assetRows.Close()

	var assetLines []*financev1.BalanceSheetLine
	totalAssets := new(big.Rat)
	for assetRows.Next() {
		var l financev1.BalanceSheetLine
		var amt string
		assetRows.Scan(&l.AccountId, &l.AccountCode, &l.AccountName, &amt)
		l.Amount = amt
		r, _ := new(big.Rat).SetString(amt)
		totalAssets.Add(totalAssets, r)
		assetLines = append(assetLines, &l)
	}

	liabRows, err := s.DB.QueryContext(ctx,
		`SELECT coa.id, coa.account_code, coa.account_name,
		        (COALESCE(ab.opening_balance_credit, 0) - COALESCE(ab.opening_balance_debit, 0))
		        + (COALESCE(ab.period_credit, 0) - COALESCE(ab.period_debit, 0)) AS amount
		 FROM chart_of_accounts coa
		 LEFT JOIN account_balances ab ON coa.id = ab.account_id AND ab.tenant_id = $1 AND ab.fiscal_year = (SELECT year FROM fiscal_years WHERE id = $2) AND ab.period_number = $3
		 WHERE coa.tenant_id = $1 AND coa.account_type = 'Liability'`,
		tenantID, req.FiscalYearId, req.PeriodNumber)
	if err != nil {
		return nil, status.Error(codes.Internal, "failed to query liabilities")
	}
	defer liabRows.Close()

	var liabilityLines []*financev1.BalanceSheetLine
	totalLiabilities := new(big.Rat)
	for liabRows.Next() {
		var l financev1.BalanceSheetLine
		var amt string
		liabRows.Scan(&l.AccountId, &l.AccountCode, &l.AccountName, &amt)
		l.Amount = amt
		r, _ := new(big.Rat).SetString(amt)
		totalLiabilities.Add(totalLiabilities, r)
		liabilityLines = append(liabilityLines, &l)
	}

	equityRows, err := s.DB.QueryContext(ctx,
		`SELECT coa.id, coa.account_code, coa.account_name,
		        (COALESCE(ab.opening_balance_credit, 0) - COALESCE(ab.opening_balance_debit, 0))
		        + (COALESCE(ab.period_credit, 0) - COALESCE(ab.period_debit, 0)) AS amount
		 FROM chart_of_accounts coa
		 LEFT JOIN account_balances ab ON coa.id = ab.account_id AND ab.tenant_id = $1 AND ab.fiscal_year = (SELECT year FROM fiscal_years WHERE id = $2) AND ab.period_number = $3
		 WHERE coa.tenant_id = $1 AND coa.account_type = 'Equity'`,
		tenantID, req.FiscalYearId, req.PeriodNumber)
	if err != nil {
		return nil, status.Error(codes.Internal, "failed to query equity")
	}
	defer equityRows.Close()

	var equityLines []*financev1.BalanceSheetLine
	totalEquity := new(big.Rat)
	for equityRows.Next() {
		var l financev1.BalanceSheetLine
		var amt string
		equityRows.Scan(&l.AccountId, &l.AccountCode, &l.AccountName, &amt)
		l.Amount = amt
		r, _ := new(big.Rat).SetString(amt)
		totalEquity.Add(totalEquity, r)
		equityLines = append(equityLines, &l)
	}

	// fetch net income for the period
	var revSumStr, expSumStr string
	_ = s.DB.QueryRowContext(ctx,
		`SELECT COALESCE(SUM(COALESCE(ab.period_credit, 0) - COALESCE(ab.period_debit, 0)), 0)::text
		 FROM chart_of_accounts coa
		 LEFT JOIN account_balances ab ON coa.id = ab.account_id AND ab.tenant_id = $1 AND ab.fiscal_year = (SELECT year FROM fiscal_years WHERE id = $2) AND ab.period_number = $3
		 WHERE coa.tenant_id = $1 AND coa.account_type IN ('Revenue','Other Income')`,
		tenantID, req.FiscalYearId, req.PeriodNumber).Scan(&revSumStr)

	_ = s.DB.QueryRowContext(ctx,
		`SELECT COALESCE(SUM(COALESCE(ab.period_debit, 0) - COALESCE(ab.period_credit, 0)), 0)::text
		 FROM chart_of_accounts coa
		 LEFT JOIN account_balances ab ON coa.id = ab.account_id AND ab.tenant_id = $1 AND ab.fiscal_year = (SELECT year FROM fiscal_years WHERE id = $2) AND ab.period_number = $3
		 WHERE coa.tenant_id = $1 AND coa.account_type IN ('Expense','Other Expense')`,
		tenantID, req.FiscalYearId, req.PeriodNumber).Scan(&expSumStr)

	revRat, _ := new(big.Rat).SetString(revSumStr)
	expRat, _ := new(big.Rat).SetString(expSumStr)
	netIncome := new(big.Rat).Sub(revRat, expRat)
	niStr := ratToDecimalString(netIncome)

	// Add net income as equity line
	equityLines = append(equityLines, &financev1.BalanceSheetLine{
		AccountCode: "NI",
		AccountName: "Net Income (Current Period)",
		Amount:      niStr,
	})
	totalEquity.Add(totalEquity, netIncome)

	totalLiabEquity := new(big.Rat).Add(totalLiabilities, totalEquity)

	return &financev1.BalanceSheetResponse{
		AssetLines:               assetLines,
		TotalAssets:              ratToDecimalString(totalAssets),
		LiabilityLines:           liabilityLines,
		TotalLiabilities:         ratToDecimalString(totalLiabilities),
		EquityLines:              equityLines,
		TotalEquity:              ratToDecimalString(totalEquity),
		TotalLiabilitiesAndEquity: ratToDecimalString(totalLiabEquity),
	}, nil
}
