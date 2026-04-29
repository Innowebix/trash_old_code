package handler

import (
	"context"
	"math/big"

	financev1 "github.com/innowebix/pkg/pb/finance/v1"
	"github.com/innowebix/pkg/auth"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"
)

// GetComparativeIncomeStatement returns income statement for two periods side by side.
func (s *FinanceServer) GetComparativeIncomeStatement(ctx context.Context, req *financev1.ComparativeIncomeStatementRequest) (*financev1.ComparativeIncomeStatementResponse, error) {
	tenantID := auth.GetTenantID(ctx)
	if tenantID == "" {
		return nil, status.Error(codes.Unauthenticated, "tenant context missing")
	}

	current := s.fetchIncomeData(ctx, tenantID, req.FiscalYearId, req.PeriodNumber)
	prior := s.fetchIncomeData(ctx, tenantID, req.PriorFiscalYearId, req.PriorPeriodNumber)

	var revLines []*financev1.ComparativeIncomeStatementLine
	var expLines []*financev1.ComparativeIncomeStatementLine
	totalRevCurr, totalRevPrior := new(big.Rat), new(big.Rat)
	totalExpCurr, totalExpPrior := new(big.Rat), new(big.Rat)

	for _, item := range current.revenue {
		priorAmt := "0"
		if p, ok := prior.revenueMap[item.accountID]; ok {
			priorAmt = p
		}
		l := &financev1.ComparativeIncomeStatementLine{
			AccountId:   item.accountID, AccountCode: item.accountCode, AccountName: item.accountName,
			CurrentAmount: item.amount, PriorAmount: priorAmt,
			Variance: calcVariance(item.amount, priorAmt),
		}
		revLines = append(revLines, l)
		r, _ := new(big.Rat).SetString(item.amount)
		p, _ := new(big.Rat).SetString(priorAmt)
		totalRevCurr.Add(totalRevCurr, r)
		totalRevPrior.Add(totalRevPrior, p)
	}

	for _, item := range current.expenses {
		priorAmt := "0"
		if p, ok := prior.expenseMap[item.accountID]; ok {
			priorAmt = p
		}
		l := &financev1.ComparativeIncomeStatementLine{
			AccountId:   item.accountID, AccountCode: item.accountCode, AccountName: item.accountName,
			CurrentAmount: item.amount, PriorAmount: priorAmt,
			Variance: calcVariance(item.amount, priorAmt),
		}
		expLines = append(expLines, l)
		r, _ := new(big.Rat).SetString(item.amount)
		p, _ := new(big.Rat).SetString(priorAmt)
		totalExpCurr.Add(totalExpCurr, r)
		totalExpPrior.Add(totalExpPrior, p)
	}

	netCurr := new(big.Rat).Sub(totalRevCurr, totalExpCurr)
	netPrior := new(big.Rat).Sub(totalRevPrior, totalExpPrior)

	return &financev1.ComparativeIncomeStatementResponse{
		RevenueLines:        revLines,
		TotalRevenueCurrent: ratToDecimalString(totalRevCurr),
		TotalRevenuePrior:   ratToDecimalString(totalRevPrior),
		ExpenseLines:        expLines,
		TotalExpensesCurrent:ratToDecimalString(totalExpCurr),
		TotalExpensesPrior:  ratToDecimalString(totalExpPrior),
		NetIncomeCurrent:    ratToDecimalString(netCurr),
		NetIncomePrior:      ratToDecimalString(netPrior),
	}, nil
}

// GetComparativeBalanceSheet returns balance sheet for two periods side by side.
func (s *FinanceServer) GetComparativeBalanceSheet(ctx context.Context, req *financev1.ComparativeBalanceSheetRequest) (*financev1.ComparativeBalanceSheetResponse, error) {
	tenantID := auth.GetTenantID(ctx)
	if tenantID == "" {
		return nil, status.Error(codes.Unauthenticated, "tenant context missing")
	}

	currentBS := s.fetchBalanceData(ctx, tenantID, req.FiscalYearId, req.PeriodNumber)
	priorBS   := s.fetchBalanceData(ctx, tenantID, req.PriorFiscalYearId, req.PriorPeriodNumber)

	var assetLines, liabLines, equityLines []*financev1.ComparativeBalanceSheetLine
	totalAssetsCurr, totalAssetsPrior := new(big.Rat), new(big.Rat)
	totalLiabCurr, totalLiabPrior := new(big.Rat), new(big.Rat)
	totalEquityCurr, totalEquityPrior := new(big.Rat), new(big.Rat)

	for _, item := range currentBS.assets {
		priorAmt := "0"
		if p, ok := priorBS.assetMap[item.accountID]; ok { priorAmt = p }
		l := &financev1.ComparativeBalanceSheetLine{
			AccountId: item.accountID, AccountCode: item.accountCode, AccountName: item.accountName,
			CurrentAmount: item.amount, PriorAmount: priorAmt,
			Variance: calcVariance(item.amount, priorAmt),
		}
		assetLines = append(assetLines, l)
		r, _ := new(big.Rat).SetString(item.amount)
		p, _ := new(big.Rat).SetString(priorAmt)
		totalAssetsCurr.Add(totalAssetsCurr, r)
		totalAssetsPrior.Add(totalAssetsPrior, p)
	}

	for _, item := range currentBS.liabilities {
		priorAmt := "0"
		if p, ok := priorBS.liabilityMap[item.accountID]; ok { priorAmt = p }
		l := &financev1.ComparativeBalanceSheetLine{
			AccountId: item.accountID, AccountCode: item.accountCode, AccountName: item.accountName,
			CurrentAmount: item.amount, PriorAmount: priorAmt,
			Variance: calcVariance(item.amount, priorAmt),
		}
		liabLines = append(liabLines, l)
		r, _ := new(big.Rat).SetString(item.amount)
		p, _ := new(big.Rat).SetString(priorAmt)
		totalLiabCurr.Add(totalLiabCurr, r)
		totalLiabPrior.Add(totalLiabPrior, p)
	}

	for _, item := range currentBS.equity {
		priorAmt := "0"
		if p, ok := priorBS.equityMap[item.accountID]; ok { priorAmt = p }
		l := &financev1.ComparativeBalanceSheetLine{
			AccountId: item.accountID, AccountCode: item.accountCode, AccountName: item.accountName,
			CurrentAmount: item.amount, PriorAmount: priorAmt,
			Variance: calcVariance(item.amount, priorAmt),
		}
		equityLines = append(equityLines, l)
		r, _ := new(big.Rat).SetString(item.amount)
		p, _ := new(big.Rat).SetString(priorAmt)
		totalEquityCurr.Add(totalEquityCurr, r)
		totalEquityPrior.Add(totalEquityPrior, p)
	}

	return &financev1.ComparativeBalanceSheetResponse{
		AssetLines:          assetLines,
		TotalAssetsCurrent:  ratToDecimalString(totalAssetsCurr),
		TotalAssetsPrior:    ratToDecimalString(totalAssetsPrior),
		LiabilityLines:      liabLines,
		TotalLiabilitiesCurrent: ratToDecimalString(totalLiabCurr),
		TotalLiabilitiesPrior:   ratToDecimalString(totalLiabPrior),
		EquityLines:         equityLines,
		TotalEquityCurrent:  ratToDecimalString(totalEquityCurr),
		TotalEquityPrior:    ratToDecimalString(totalEquityPrior),
	}, nil
}

// Helper types and functions
type incomeSet struct {
	revenue, expenses []incomeData
	revenueMap, expenseMap map[string]string
}
type incomeData struct {
	accountID, accountCode, accountName, amount string
}

type balanceSet struct {
	assets, liabilities, equity []balanceData
	assetMap, liabilityMap, equityMap map[string]string
}
type balanceData struct {
	accountID, accountCode, accountName, amount string
}

func (s *FinanceServer) fetchIncomeData(ctx context.Context, tenantID, fiscalYearID string, periodNumber int32) incomeSet {
	var set incomeSet
	set.revenueMap = map[string]string{}
	set.expenseMap = map[string]string{}

	query := `SELECT coa.id, coa.account_code, coa.account_name,
	                 COALESCE(ab.period_credit, 0) - COALESCE(ab.period_debit, 0) AS amount
	          FROM chart_of_accounts coa
	          LEFT JOIN account_balances ab ON coa.id = ab.account_id AND ab.tenant_id = $1
	           AND ab.fiscal_year = (SELECT year FROM fiscal_years WHERE id = $2) AND ab.period_number = $3
	          WHERE coa.tenant_id = $1 AND coa.account_type IN ('Revenue','Other Income')`
	rows, _ := s.DB.QueryContext(ctx, query, tenantID, fiscalYearID, periodNumber)
	if rows != nil {
		defer rows.Close()
		for rows.Next() {
			var d incomeData
			rows.Scan(&d.accountID, &d.accountCode, &d.accountName, &d.amount)
			set.revenue = append(set.revenue, d)
			set.revenueMap[d.accountID] = d.amount
		}
	}

	query2 := `SELECT coa.id, coa.account_code, coa.account_name,
	                  COALESCE(ab.period_debit, 0) - COALESCE(ab.period_credit, 0) AS amount
	           FROM chart_of_accounts coa
	           LEFT JOIN account_balances ab ON coa.id = ab.account_id AND ab.tenant_id = $1
	            AND ab.fiscal_year = (SELECT year FROM fiscal_years WHERE id = $2) AND ab.period_number = $3
	           WHERE coa.tenant_id = $1 AND coa.account_type IN ('Expense','Other Expense')`
	rows2, _ := s.DB.QueryContext(ctx, query2, tenantID, fiscalYearID, periodNumber)
	if rows2 != nil {
		defer rows2.Close()
		for rows2.Next() {
			var d incomeData
			rows2.Scan(&d.accountID, &d.accountCode, &d.accountName, &d.amount)
			set.expenses = append(set.expenses, d)
			set.expenseMap[d.accountID] = d.amount
		}
	}
	return set
}

func (s *FinanceServer) fetchBalanceData(ctx context.Context, tenantID, fiscalYearID string, periodNumber int32) balanceSet {
	var set balanceSet
	set.assetMap = map[string]string{}
	set.liabilityMap = map[string]string{}
	set.equityMap = map[string]string{}

	assetsQ := `SELECT coa.id, coa.account_code, coa.account_name,
	                 (COALESCE(ab.opening_balance_debit,0)-COALESCE(ab.opening_balance_credit,0)) +
	                 (COALESCE(ab.period_debit,0)-COALESCE(ab.period_credit,0)) AS amount
	          FROM chart_of_accounts coa
	          LEFT JOIN account_balances ab ON coa.id = ab.account_id AND ab.tenant_id = $1
	           AND ab.fiscal_year = (SELECT year FROM fiscal_years WHERE id = $2) AND ab.period_number = $3
	          WHERE coa.tenant_id = $1 AND coa.account_type = 'Asset'`
	rows, _ := s.DB.QueryContext(ctx, assetsQ, tenantID, fiscalYearID, periodNumber)
	if rows != nil {
		defer rows.Close()
		for rows.Next() {
			var d balanceData
			rows.Scan(&d.accountID, &d.accountCode, &d.accountName, &d.amount)
			set.assets = append(set.assets, d)
			set.assetMap[d.accountID] = d.amount
		}
	}

	liabQ := `SELECT coa.id, coa.account_code, coa.account_name,
	                 (COALESCE(ab.opening_balance_credit,0)-COALESCE(ab.opening_balance_debit,0)) +
	                 (COALESCE(ab.period_credit,0)-COALESCE(ab.period_debit,0)) AS amount
	          FROM chart_of_accounts coa
	          LEFT JOIN account_balances ab ON coa.id = ab.account_id AND ab.tenant_id = $1
	           AND ab.fiscal_year = (SELECT year FROM fiscal_years WHERE id = $2) AND ab.period_number = $3
	          WHERE coa.tenant_id = $1 AND coa.account_type = 'Liability'`
	rows2, _ := s.DB.QueryContext(ctx, liabQ, tenantID, fiscalYearID, periodNumber)
	if rows2 != nil {
		defer rows2.Close()
		for rows2.Next() {
			var d balanceData
			rows2.Scan(&d.accountID, &d.accountCode, &d.accountName, &d.amount)
			set.liabilities = append(set.liabilities, d)
			set.liabilityMap[d.accountID] = d.amount
		}
	}

	equityQ := `SELECT coa.id, coa.account_code, coa.account_name,
	                 (COALESCE(ab.opening_balance_credit,0)-COALESCE(ab.opening_balance_debit,0)) +
	                 (COALESCE(ab.period_credit,0)-COALESCE(ab.period_debit,0)) AS amount
	          FROM chart_of_accounts coa
	          LEFT JOIN account_balances ab ON coa.id = ab.account_id AND ab.tenant_id = $1
	           AND ab.fiscal_year = (SELECT year FROM fiscal_years WHERE id = $2) AND ab.period_number = $3
	          WHERE coa.tenant_id = $1 AND coa.account_type = 'Equity'`
	rows3, _ := s.DB.QueryContext(ctx, equityQ, tenantID, fiscalYearID, periodNumber)
	if rows3 != nil {
		defer rows3.Close()
		for rows3.Next() {
			var d balanceData
			rows3.Scan(&d.accountID, &d.accountCode, &d.accountName, &d.amount)
			set.equity = append(set.equity, d)
			set.equityMap[d.accountID] = d.amount
		}
	}
	return set
}

func calcVariance(curr, prior string) string {
	c, _ := new(big.Rat).SetString(curr)
	p, _ := new(big.Rat).SetString(prior)
	v := new(big.Rat).Sub(c, p)
	return ratToDecimalString(v)
}
