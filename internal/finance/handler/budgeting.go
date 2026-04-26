package handler

import (
	"context"
	"fmt"
	"log"
	"math/big"

	financev1 "github.com/innowebix/pkg/pb/finance/v1"
	"github.com/innowebix/pkg/auth"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"
)

func (s *FinanceServer) CreateBudget(ctx context.Context, req *financev1.CreateBudgetRequest) (*financev1.CreateBudgetResponse, error) {
	tenantID := auth.GetTenantID(ctx)
	if tenantID == "" {
		return nil, status.Error(codes.Unauthenticated, "tenant context missing")
	}

	tx, err := s.DB.BeginTx(ctx, nil)
	if err != nil {
		return nil, status.Error(codes.Internal, "failed to begin transaction")
	}
	defer tx.Rollback()

	var budgetID string
	err = tx.QueryRowContext(ctx,
		`INSERT INTO budgets (tenant_id, name, fiscal_year, budget_type, dimension_value)
		 VALUES ($1, $2, $3, $4, '{}')
		 RETURNING id`,
		tenantID, req.Name, req.FiscalYear, req.BudgetType).Scan(&budgetID)
	if err != nil {
		return nil, status.Error(codes.Internal, "failed to create budget header")
	}

	for _, line := range req.Lines {
		periods := line.PeriodAmounts
		if len(periods) != 12 {
			return nil, status.Error(codes.InvalidArgument, "exactly 12 period amounts required")
		}
		_, err := tx.ExecContext(ctx,
			`INSERT INTO budget_lines (budget_id, account_id, period_1_amount, period_2_amount, period_3_amount, period_4_amount,
			 period_5_amount, period_6_amount, period_7_amount, period_8_amount, period_9_amount, period_10_amount, period_11_amount, period_12_amount)
			 VALUES ($1, $2, $3, $4, $5, $6, $7, $8, $9, $10, $11, $12, $13, $14)`,
			budgetID, line.AccountId,
			periods[0], periods[1], periods[2], periods[3], periods[4], periods[5],
			periods[6], periods[7], periods[8], periods[9], periods[10], periods[11],
		)
		if err != nil {
			log.Printf("failed to insert budget line: %v", err)
			return nil, status.Error(codes.Internal, "failed to insert budget line")
		}
	}

	if err := tx.Commit(); err != nil {
		return nil, status.Error(codes.Internal, "failed to commit budget")
	}

	return &financev1.CreateBudgetResponse{BudgetId: budgetID}, nil
}

func (s *FinanceServer) GetBudgetVsActual(ctx context.Context, req *financev1.BudgetVsActualRequest) (*financev1.BudgetVsActualResponse, error) {
	tenantID := auth.GetTenantID(ctx)
	if tenantID == "" {
		return nil, status.Error(codes.Unauthenticated, "tenant context missing")
	}

	// Get fiscal year from budget
	var fiscalYear int32
	err := s.DB.QueryRowContext(ctx, `SELECT fiscal_year FROM budgets WHERE id = $1 AND tenant_id = $2`, req.BudgetId, tenantID).Scan(&fiscalYear)
	if err != nil {
		return nil, status.Error(codes.NotFound, "budget not found")
	}

	periodCol := fmt.Sprintf("period_%d_amount", req.PeriodNumber)
	query := fmt.Sprintf(`
		SELECT bl.account_id, coa.account_code, coa.account_name,
		       bl.%s AS budget_amt,
		       COALESCE(ab.period_debit, 0) - COALESCE(ab.period_credit, 0) AS actual_amt
		FROM budget_lines bl
		JOIN chart_of_accounts coa ON bl.account_id = coa.id
		LEFT JOIN account_balances ab ON coa.id = ab.account_id AND ab.tenant_id = $1 AND ab.fiscal_year = $2 AND ab.period_number = $3
		WHERE bl.budget_id = $4`, periodCol)

	rows, err := s.DB.QueryContext(ctx, query, tenantID, fiscalYear, req.PeriodNumber, req.BudgetId)
	if err != nil {
		return nil, status.Error(codes.Internal, "failed to query budget vs actual")
	}
	defer rows.Close()

	var lines []*financev1.BudgetVsActualLine
	for rows.Next() {
		var l financev1.BudgetVsActualLine
		var budgetAmt, actualAmt string
		rows.Scan(&l.AccountId, &l.AccountCode, &l.AccountName, &budgetAmt, &actualAmt)
		l.BudgetAmount = budgetAmt
		l.ActualAmount = actualAmt
		b, _ := new(big.Rat).SetString(budgetAmt)
		a, _ := new(big.Rat).SetString(actualAmt)
		v := new(big.Rat).Sub(b, a)
		l.Variance = ratToDecimalString(v)
		lines = append(lines, &l)
	}

	return &financev1.BudgetVsActualResponse{Lines: lines}, nil
}
