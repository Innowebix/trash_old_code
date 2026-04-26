package handler

import (
	"context"
	"math/big"
	"time"

	financev1 "github.com/innowebix/pkg/pb/finance/v1"
	"github.com/innowebix/pkg/auth"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"
)

func (s *FinanceServer) GetCustomerStatement(ctx context.Context, req *financev1.CustomerStatementRequest) (*financev1.CustomerStatementResponse, error) {
	tenantID := auth.GetTenantID(ctx)
	if tenantID == "" {
		return nil, status.Error(codes.Unauthenticated, "tenant context missing")
	}

	asOfDate := req.AsOfDate
	if asOfDate == "" {
		asOfDate = time.Now().Format("2006-01-02")
	}

	// Get customer name
	var customerName string
	_ = s.DB.QueryRowContext(ctx, `SELECT customer_name FROM customers WHERE id = $1 AND tenant_id = $2`, req.CustomerId, tenantID).Scan(&customerName)

	// Fetch invoices (debits) and receipts (credits) for this customer
	rows, err := s.DB.QueryContext(ctx, `
		SELECT ci.invoice_date::text, 'Invoice' AS doc_type, ci.invoice_number AS reference,
		       ci.total_amount::text AS debit, 0::text AS credit
		FROM customer_invoices ci
		WHERE ci.customer_id = $1 AND ci.tenant_id = $2 AND ci.invoice_date <= $3
		UNION ALL
		SELECT r.receipt_date::text, 'Payment' AS doc_type, r.reference AS reference,
		       0::text AS debit, r.amount::text AS credit
		FROM receipts r
		WHERE r.customer_id = $1 AND r.tenant_id = $2 AND r.receipt_date <= $3
		ORDER BY 1
	`, req.CustomerId, tenantID, asOfDate)
	if err != nil {
		return nil, status.Error(codes.Internal, "failed to fetch statement lines")
	}
	defer rows.Close()

	var lines []*financev1.CustomerStatementLine
	runningBalance := new(big.Rat)
	totalOutstanding := new(big.Rat)
	for rows.Next() {
		var l financev1.CustomerStatementLine
		var debitStr, creditStr string
		rows.Scan(&l.Date, &l.DocumentType, &l.Reference, &debitStr, &creditStr)
		l.Debit = debitStr
		l.Credit = creditStr

		d, _ := new(big.Rat).SetString(debitStr)
		c, _ := new(big.Rat).SetString(creditStr)
		runningBalance.Add(runningBalance, d)
		runningBalance.Sub(runningBalance, c)
		l.Balance = ratToDecimalString(runningBalance)

		lines = append(lines, &l)
	}
	totalOutstanding = runningBalance

	return &financev1.CustomerStatementResponse{
		CustomerName:   customerName,
		Lines:          lines,
		TotalOutstanding: ratToDecimalString(totalOutstanding),
	}, nil
}
