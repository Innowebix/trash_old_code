package handler

import (
	"context"
	financev1 "github.com/innowebix/pkg/pb/finance/v1"
	"github.com/innowebix/pkg/auth"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"
)

func (s *FinanceServer) CreateDebitNote(ctx context.Context, req *financev1.CreateDebitNoteRequest) (*financev1.CreateDebitNoteResponse, error) {
	tenantID := auth.GetTenantID(ctx)
	if tenantID == "" {
		return nil, status.Error(codes.Unauthenticated, "tenant context missing")
	}
	var dn financev1.DebitNote
	err := s.DB.QueryRowContext(ctx,
		`INSERT INTO debit_notes (tenant_id, supplier_id, debit_note_number, debit_note_date, amount, reason)
		 VALUES ($1, $2, $3, $4, $5, $6)
		 RETURNING id, tenant_id, supplier_id, debit_note_number, debit_note_date::text, amount::text, COALESCE(reason,''), COALESCE(journal_entry_id::text,'')`,
		tenantID, req.SupplierId, req.DebitNoteNumber, req.DebitNoteDate, req.Amount, req.Reason,
	).Scan(&dn.Id, &dn.TenantId, &dn.SupplierId, &dn.DebitNoteNumber, &dn.DebitNoteDate, &dn.Amount, &dn.Reason, &dn.JournalEntryId)
	if err != nil {
		return nil, status.Error(codes.Internal, "failed to create debit note")
	}
	return &financev1.CreateDebitNoteResponse{DebitNote: &dn}, nil
}
