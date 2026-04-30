package handler

import (
	"context"
	"encoding/json"
	"fmt"
	"time"

	"github.com/innowebix/pkg/auth"
	financev1 "github.com/innowebix/pkg/pb/finance/v1"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"
)

func (s *FinanceServer) UploadInvoiceDocument(ctx context.Context, req *financev1.UploadInvoiceDocumentRequest) (*financev1.UploadInvoiceDocumentResponse, error) {
	tenantID := auth.GetTenantID(ctx)
	if tenantID == "" {
		return nil, status.Error(codes.Unauthenticated, "tenant context missing")
	}

	var docID string
	err := s.DB.QueryRowContext(ctx, `
		INSERT INTO ocr_documents (tenant_id, file_name, file_size, mime_type, storage_path)
		VALUES ($1, $2, $3, $4, $5)
		RETURNING id`,
		tenantID, req.FileName, req.FileSize, req.MimeType, "/uploads/"+req.FileName,
	).Scan(&docID)
	if err != nil {
		return nil, status.Errorf(codes.Internal, "failed to store document: %v", err)
	}
	return &financev1.UploadInvoiceDocumentResponse{DocumentId: docID}, nil
}

func (s *FinanceServer) GetOCRResult(ctx context.Context, req *financev1.GetOCRResultRequest) (*financev1.GetOCRResultResponse, error) {
	tenantID := auth.GetTenantID(ctx)
	if tenantID == "" {
		return nil, status.Error(codes.Unauthenticated, "tenant context missing")
	}

	var statusStr string
	var resultJSON []byte
	err := s.DB.QueryRowContext(ctx, `
		SELECT ocr_status, COALESCE(ocr_result_json::text, '{}') FROM ocr_documents WHERE id = $1 AND tenant_id = $2`,
		req.DocumentId, tenantID).Scan(&statusStr, &resultJSON)
	if err != nil {
		return nil, status.Error(codes.NotFound, "document not found")
	}

	if statusStr == "pending" {
		mockResult := financev1.OCRResult{
			VendorName:   "Acme Global Supplies",
			InvoiceDate:  "2026-04-30",
			DueDate:      "2026-05-15",
			TotalAmount:  "1500.00",
			TaxAmount:     "150.00",
			Lines: []*financev1.ExtractedLineItem{
				{Description: "Office chairs", Quantity: "2", UnitPrice: "300.00"},
				{Description: "Desk lamps", Quantity: "5", UnitPrice: "120.00"},
			},
		}
		resultBytes, _ := json.Marshal(mockResult)
		_, _ = s.DB.ExecContext(ctx, `
			UPDATE ocr_documents SET ocr_status = 'completed', ocr_result_json = $1 WHERE id = $2`,
			string(resultBytes), req.DocumentId)
		statusStr = "completed"
		resultJSON = resultBytes
	}

	if statusStr != "completed" {
		return nil, status.Error(codes.FailedPrecondition, "OCR processing not complete")
	}

	var result financev1.OCRResult
	if err := json.Unmarshal(resultJSON, &result); err != nil {
		return nil, status.Error(codes.Internal, "failed to parse OCR result")
	}
	return &financev1.GetOCRResultResponse{
		DocumentId: req.DocumentId,
		Status:     statusStr,
		Result:     &result,
	}, nil
}

func (s *FinanceServer) AutoCreateInvoiceFromOCR(ctx context.Context, req *financev1.AutoCreateInvoiceFromOCRRequest) (*financev1.CreateSupplierInvoiceResponse, error) {
	tenantID := auth.GetTenantID(ctx)
	if tenantID == "" {
		return nil, status.Error(codes.Unauthenticated, "tenant context missing")
	}

	var resultJSON []byte
	err := s.DB.QueryRowContext(ctx, `
		SELECT COALESCE(ocr_result_json::text, '{}') FROM ocr_documents WHERE id = $1 AND tenant_id = $2 AND ocr_status = 'completed'`,
		req.DocumentId, tenantID).Scan(&resultJSON)
	if err != nil {
		return nil, status.Error(codes.NotFound, "document not found or OCR not complete")
	}

	var ocrResult financev1.OCRResult
	if err := json.Unmarshal(resultJSON, &ocrResult); err != nil {
		return nil, status.Error(codes.Internal, "failed to parse OCR result")
	}

	supplierID := req.SupplierId
	if supplierID == "" {
		_ = s.DB.QueryRowContext(ctx, `
			SELECT id FROM suppliers WHERE tenant_id = $1 AND supplier_name ILIKE '%' || $2 || '%' LIMIT 1`,
			tenantID, ocrResult.VendorName).Scan(&supplierID)
		if supplierID == "" {
			_ = s.DB.QueryRowContext(ctx, `
				INSERT INTO suppliers (tenant_id, supplier_code, supplier_name, currency_code)
				VALUES ($1, $2, $3, 'USD')
				RETURNING id`, tenantID, ocrResult.VendorName[:6]+"-OCR", ocrResult.VendorName).Scan(&supplierID)
		}
	}

	tx, err := s.DB.BeginTx(ctx, nil)
	if err != nil {
		return nil, status.Error(codes.Internal, "failed to begin transaction")
	}
	defer tx.Rollback()

	totalAmt := ocrResult.TotalAmount
	taxAmt := ocrResult.TaxAmount

	var invoiceID string
	err = tx.QueryRowContext(ctx, `
		INSERT INTO supplier_invoices (tenant_id, supplier_id, invoice_number, invoice_date, due_date, total_amount, tax_amount, currency_code)
		VALUES ($1, $2, $3, $4, $5, $6, $7, 'USD')
		RETURNING id`,
		tenantID, supplierID, "OCR-"+fmt.Sprint(time.Now().Unix()), ocrResult.InvoiceDate, ocrResult.DueDate, totalAmt, taxAmt,
	).Scan(&invoiceID)
	if err != nil {
		return nil, status.Errorf(codes.Internal, "failed to create invoice from OCR: %v", err)
	}

	for _, line := range ocrResult.Lines {
		_, err = tx.ExecContext(ctx, `
			INSERT INTO supplier_invoice_lines (invoice_id, account_id, description, quantity, unit_price)
			VALUES ($1, $2, $3, $4, $5)`,
			invoiceID, "692928aa-bfbb-4a20-89c6-fa0d33754664", line.Description, line.Quantity, line.UnitPrice)
		if err != nil {
			return nil, status.Error(codes.Internal, "failed to create invoice line")
		}
	}

	if err := tx.Commit(); err != nil {
		return nil, status.Error(codes.Internal, "failed to commit invoice")
	}

	return &financev1.CreateSupplierInvoiceResponse{InvoiceId: invoiceID}, nil
}