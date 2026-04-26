package handler

import (
	"context"

	financev1 "github.com/innowebix/pkg/pb/finance/v1"
	"github.com/innowebix/pkg/auth"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"
)

func (s *FinanceServer) GetSourceDocument(ctx context.Context, req *financev1.SourceDocumentRequest) (*financev1.SourceDocumentResponse, error) {
	tenantID := auth.GetTenantID(ctx)
	if tenantID == "" {
		return nil, status.Error(codes.Unauthenticated, "tenant context missing")
	}

	// Get the journal entry
	jeResp, err := s.GetJournalEntry(ctx, &financev1.GetJournalEntryRequest{EntryId: req.JournalEntryId})
	if err != nil {
		return nil, err
	}

	// Determine the source document type and fetch its details
	var srcType, srcID, srcRef, srcDesc, srcDate, srcAmt string

	switch jeResp.SourceType {
	case "ap_invoice":
		err = s.DB.QueryRowContext(ctx,
			`SELECT invoice_number, id::text, total_amount::text, invoice_date::text
			 FROM supplier_invoices WHERE journal_entry_id = $1 AND tenant_id = $2`,
			req.JournalEntryId, tenantID).Scan(&srcRef, &srcID, &srcAmt, &srcDate)
		srcType = "Supplier Invoice"
		srcDesc = "AP Invoice " + srcRef
	case "ar_invoice":
		err = s.DB.QueryRowContext(ctx,
			`SELECT invoice_number, id::text, total_amount::text, invoice_date::text
			 FROM customer_invoices WHERE journal_entry_id = $1 AND tenant_id = $2`,
			req.JournalEntryId, tenantID).Scan(&srcRef, &srcID, &srcAmt, &srcDate)
		srcType = "Customer Invoice"
		srcDesc = "AR Invoice " + srcRef
	case "payment_run":
		var batchNum int64
		err = s.DB.QueryRowContext(ctx,
			`SELECT batch_number::text, id::text, total_amount::text, payment_date::text
			 FROM payment_batches WHERE journal_entry_id = $1 AND tenant_id = $2`,
			req.JournalEntryId, tenantID).Scan(&srcRef, &srcID, &srcAmt, &srcDate)
		srcType = "Payment Batch"
		srcDesc = "Payment Batch " + srcRef
		_ = batchNum
	case "receipt":
		err = s.DB.QueryRowContext(ctx,
			`SELECT receipt_number::text, id::text, amount::text, receipt_date::text
			 FROM receipts WHERE journal_entry_id = $1 AND tenant_id = $2`,
			req.JournalEntryId, tenantID).Scan(&srcRef, &srcID, &srcAmt, &srcDate)
		srcType = "Receipt"
		srcDesc = "Receipt " + srcRef
	case "depreciation":
		srcType = "Depreciation Run"
		srcDesc = "Depreciation Run"
		srcRef = jeResp.Reference
	case "revaluation":
		srcType = "Currency Revaluation"
		srcDesc = "Revaluation"
		srcRef = jeResp.Reference
	default:
		srcType = "Manual Journal"
		srcDesc = jeResp.Description
		srcRef = jeResp.Reference
	}
	_ = err // ignore if no source document found

	return &financev1.SourceDocumentResponse{
		DocumentType: srcType,
		DocumentId:   srcID,
		Reference:    srcRef,
		Description:  srcDesc,
		Amount:       srcAmt,
		Date:         srcDate,
		Lines:        jeResp.Lines,
	}, nil
}
