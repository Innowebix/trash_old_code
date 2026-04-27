package handler

import (
	"context"
	"fmt"
	"strings"

	financev1 "github.com/innowebix/pkg/pb/finance/v1"
	"github.com/innowebix/pkg/auth"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"
)

func (s *FinanceServer) ExportPaymentFile(ctx context.Context, req *financev1.ExportPaymentFileRequest) (*financev1.ExportPaymentFileResponse, error) {
	tenantID := auth.GetTenantID(ctx)
	if tenantID == "" {
		return nil, status.Error(codes.Unauthenticated, "tenant context missing")
	}

	// Verify the batch exists and is processed
	var paymentDate, paymentMethod, bankAccountID string
	var totalAmount float64
	err := s.DB.QueryRowContext(ctx,
		`SELECT payment_date::text, payment_method, COALESCE(bank_account_id::text,''), total_amount
		 FROM payment_batches WHERE id = $1 AND tenant_id = $2 AND status = 'Processed'`,
		req.BatchId, tenantID).Scan(&paymentDate, &paymentMethod, &bankAccountID, &totalAmount)
	if err != nil {
		return nil, status.Error(codes.NotFound, "processed payment batch not found")
	}

	// Fetch bank account details if available
	var bankName, routingNumber string
	if bankAccountID != "" {
		_ = s.DB.QueryRowContext(ctx,
			`SELECT bank_name, COALESCE(routing_number, '') FROM bank_accounts WHERE id = $1 AND tenant_id = $2`,
			bankAccountID, tenantID).Scan(&bankName, &routingNumber)
	}

	// Fetch payment lines with supplier details
	rows, err := s.DB.QueryContext(ctx,
		`SELECT pbl.amount_paid::text, s.supplier_name, s.supplier_code,
		        ba.account_number_encrypted, ba.routing_number_encrypted
		 FROM payment_batch_lines pbl
		 JOIN supplier_invoices si ON pbl.invoice_id = si.id
		 JOIN suppliers s ON si.supplier_id = s.id
		 LEFT JOIN bank_accounts ba ON ba.id = $3
		 WHERE pbl.batch_id = $1 AND s.tenant_id = $2`,
		req.BatchId, tenantID, bankAccountID)
	if err != nil {
		return nil, status.Error(codes.Internal, "failed to fetch payment lines")
	}
	defer rows.Close()

	var sb strings.Builder
	// NACHA-style CSV header
	sb.WriteString("RecordType,TransactionCode,ReceivingDFI,AccountNumber,Amount,IndividualName,TraceNumber,Discretionary\n")

	lineNum := 1
	for rows.Next() {
		var amountStr, supplierName, supplierCode string
		var acctEnc, routEnc []byte
		rows.Scan(&amountStr, &supplierName, &supplierCode, &acctEnc, &routEnc)
		// Use supplier code as account number placeholder (in production, store actual supplier bank details)
		accountNum := supplierCode
		routingNum := routingNumber
		if len(routEnc) > 0 {
			routingNum = string(routEnc) // masked in real world
		}
		sb.WriteString(fmt.Sprintf("6,27,%s,%s,%s,%s,%d,PAY\n",
			routingNum, accountNum, amountStr, supplierName, lineNum))
		lineNum++
	}

	return &financev1.ExportPaymentFileResponse{FileContent: sb.String()}, nil
}
