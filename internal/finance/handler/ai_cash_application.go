package handler

import (
	"context"
	"fmt"
	"math"
	"math/big"
	"strconv"
	"time"

	financev1 "github.com/innowebix/pkg/pb/finance/v1"
	"github.com/innowebix/pkg/auth"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"
)

func (s *FinanceServer) SuggestCashApplication(ctx context.Context, req *financev1.SuggestCashApplicationRequest) (*financev1.SuggestCashApplicationResponse, error) {
	tenantID := auth.GetTenantID(ctx)
	if tenantID == "" {
		return nil, status.Error(codes.Unauthenticated, "tenant context missing")
	}

	var customerID, receiptAmountStr, receiptStatus string
	err := s.DB.QueryRowContext(ctx, `
		SELECT customer_id, amount::text, status FROM receipts WHERE id = $1 AND tenant_id = $2`,
		req.ReceiptId, tenantID).Scan(&customerID, &receiptAmountStr, &receiptStatus)
	if err != nil {
		return nil, status.Error(codes.NotFound, "receipt not found")
	}
	if receiptStatus == "Fully Allocated" {
		return nil, status.Error(codes.FailedPrecondition, "receipt already fully allocated")
	}
	receiptAmt, _ := new(big.Rat).SetString(receiptAmountStr)

	rows, err := s.DB.QueryContext(ctx, `
		SELECT ci.id, ci.invoice_number, c.customer_name,
		       ci.total_amount::text,
		       (ci.total_amount - COALESCE(paid.total_paid, 0))::text AS outstanding
		FROM customer_invoices ci
		JOIN customers c ON ci.customer_id = c.id
		LEFT JOIN LATERAL (
			SELECT SUM(ra.amount_applied) AS total_paid
			FROM receipt_allocations ra
			WHERE ra.invoice_id = ci.id
		) paid ON true
		WHERE ci.customer_id = $1 AND ci.status IN ('Sent','Partially Paid')
		      AND (ci.total_amount - COALESCE(paid.total_paid, 0)) > 0
		ORDER BY ci.invoice_date`, customerID)
	if err != nil {
		return nil, status.Error(codes.Internal, "failed to query open invoices")
	}
	defer rows.Close()

	var matches []*financev1.CashApplicationMatch
	for rows.Next() {
		var invID, invNum, custName, invAmtStr, outstandingStr string
		rows.Scan(&invID, &invNum, &custName, &invAmtStr, &outstandingStr)

		score := calculateMatchScore(receiptAmt, invAmtStr, outstandingStr)
		reason := "Amount + customer match"
		if score > 95 {
			reason = "Exact amount match"
		} else if score > 70 {
			reason = "Close amount match"
		}

		matches = append(matches, &financev1.CashApplicationMatch{
			InvoiceId:         invID,
			InvoiceNumber:     invNum,
			CustomerName:      custName,
			InvoiceAmount:     invAmtStr,
			OutstandingAmount: outstandingStr,
			MatchScore:        fmt.Sprintf("%.1f", score),
			Reason:            reason,
		})
	}

	for i := 0; i < len(matches)-1; i++ {
		for j := i + 1; j < len(matches); j++ {
			si, _ := strconv.ParseFloat(matches[i].MatchScore, 64)
			sj, _ := strconv.ParseFloat(matches[j].MatchScore, 64)
			if sj > si {
				matches[i], matches[j] = matches[j], matches[i]
			}
		}
	}

	return &financev1.SuggestCashApplicationResponse{
		ReceiptId:     req.ReceiptId,
		ReceiptAmount: receiptAmountStr,
		Matches:       matches,
	}, nil
}

func (s *FinanceServer) AutoApplyCash(ctx context.Context, req *financev1.AutoApplyCashRequest) (*financev1.AutoApplyCashResponse, error) {
	tenantID := auth.GetTenantID(ctx)
	if tenantID == "" {
		return nil, status.Error(codes.Unauthenticated, "tenant context missing")
	}

	var receiptStatus string
	err := s.DB.QueryRowContext(ctx, `
		SELECT status FROM receipts WHERE id = $1 AND tenant_id = $2`,
		req.ReceiptId, tenantID).Scan(&receiptStatus)
	if err != nil {
		return nil, status.Error(codes.NotFound, "receipt not found")
	}
	if receiptStatus == "Fully Allocated" {
		return nil, status.Error(codes.FailedPrecondition, "receipt already fully allocated")
	}

	alloc := &financev1.ReceiptAllocation{
		InvoiceId:      req.InvoiceId,
		AmountApplied:  req.Amount,
		DiscountTaken:  "0",
		WriteOffAmount: "0",
	}
	postReq := &financev1.PostReceiptRequest{
		ReceiptId:   req.ReceiptId,
		Allocations: []*financev1.ReceiptAllocation{alloc},
	}

	resp, err := s.PostReceipt(ctx, postReq)
	if err != nil {
		return nil, err
	}

	return &financev1.AutoApplyCashResponse{
		JournalEntryId: resp.JournalEntryId,
	}, nil
}

func calculateMatchScore(receiptAmt *big.Rat, invAmtStr, outstandingStr string) float64 {
	invAmt, _ := new(big.Rat).SetString(invAmtStr)
	outstanding, _ := new(big.Rat).SetString(outstandingStr)

	diff := new(big.Rat).Sub(receiptAmt, outstanding)
	diff.Abs(diff)
	ratio, _ := diff.Float64()
	invF, _ := invAmt.Float64()
	if invF == 0 {
		return 0
	}
	proximity := 100.0 * (1.0 - math.Min(ratio/invF, 1.0))

	// Add a small random noise (simulating AI) for ties
	noise := 3.0 * (float64(time.Now().UnixNano()%1000) / 1000.0)
	proximity += noise
	if proximity > 100 {
		proximity = 100
	}
	if proximity < 0 {
		proximity = 0
	}
	return proximity
}
