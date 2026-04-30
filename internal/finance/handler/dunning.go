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

func (s *FinanceServer) GenerateDunningLetters(ctx context.Context, req *financev1.GenerateDunningLettersRequest) (*financev1.GenerateDunningLettersResponse, error) {
	tenantID := auth.GetTenantID(ctx)
	if tenantID == "" {
		return nil, status.Error(codes.Unauthenticated, "tenant context missing")
	}

	threshold := req.OverdueDaysThreshold
	if threshold <= 0 {
		threshold = 30
	}

	rows, err := s.DB.QueryContext(ctx, `
		SELECT c.id, c.customer_name, ci.id, ci.invoice_number, ci.invoice_date::text, ci.due_date::text,
		       ci.total_amount::text
		FROM customer_invoices ci
		JOIN customers c ON ci.customer_id = c.id
		WHERE ci.tenant_id = $1 AND ci.status != 'Paid'
		  AND ci.due_date < CURRENT_DATE - $2::int
		ORDER BY c.id, ci.due_date`, tenantID, threshold)
	if err != nil {
		return nil, status.Error(codes.Internal, "failed to query overdue invoices")
	}
	defer rows.Close()

	customerMap := make(map[string]*financev1.DunningLetter)
	for rows.Next() {
		var custID, custName, invID, invNum, invDate, dueDate, totalStr string
		rows.Scan(&custID, &custName, &invID, &invNum, &invDate, &dueDate, &totalStr)
		due, _ := time.Parse("2006-01-02", dueDate)
		daysOverdue := int(time.Since(due).Hours() / 24)

		letter, ok := customerMap[custID]
		if !ok {
			letter = &financev1.DunningLetter{
				CustomerId:   custID,
				CustomerName: custName,
			}
			customerMap[custID] = letter
		}
		letter.OverdueInvoices = append(letter.OverdueInvoices, &financev1.OverdueInvoice{
			InvoiceId:        invID,
			InvoiceNumber:    invNum,
			InvoiceDate:      invDate,
			DueDate:          dueDate,
			OutstandingAmount: totalStr,
			DaysOverdue:      int32(daysOverdue),
		})
		total, _ := new(big.Rat).SetString(letter.TotalOverdue)
		addAmt, _ := new(big.Rat).SetString(totalStr)
		total.Add(total, addAmt)
		letter.TotalOverdue = ratToDecimalString(total)
	}

	var letters []*financev1.DunningLetter
	for _, l := range customerMap {
		letters = append(letters, l)
	}
	return &financev1.GenerateDunningLettersResponse{Letters: letters}, nil
}
