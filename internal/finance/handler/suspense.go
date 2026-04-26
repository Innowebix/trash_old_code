package handler

import (
	"context"

	financev1 "github.com/innowebix/pkg/pb/finance/v1"
	"github.com/innowebix/pkg/auth"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"
)

func (s *FinanceServer) CreateSuspenseEntry(ctx context.Context, req *financev1.CreateSuspenseEntryRequest) (*financev1.CreateSuspenseEntryResponse, error) {
	tenantID := auth.GetTenantID(ctx)
	if tenantID == "" {
		return nil, status.Error(codes.Unauthenticated, "tenant context missing")
	}

	// Find the suspense account for this tenant
	var suspenseAcctID string
	err := s.DB.QueryRowContext(ctx,
		`SELECT id FROM chart_of_accounts WHERE tenant_id = $1 AND is_suspense_account = true LIMIT 1`,
		tenantID).Scan(&suspenseAcctID)
	if err != nil {
		return nil, status.Error(codes.FailedPrecondition, "no suspense account configured; mark an account as suspense")
	}

	// Create unbalanced entry parked to suspense
	jeResp, err := s.CreateJournalEntry(ctx, &financev1.CreateJournalEntryRequest{
		EntryDate:   req.EntryDate,
		Description: "SUSPENSE: " + req.Description,
		SourceType:  "suspense",
		Lines:       req.Lines,
	})
	if err != nil {
		return nil, err
	}

	// The journal entry will not be posted (remains Draft)
	// Mark it as a suspense entry
	_, _ = s.DB.ExecContext(ctx,
		`UPDATE journal_entries SET suspense_entry_id = $1 WHERE id = $1`,
		jeResp.EntryId)

	return &financev1.CreateSuspenseEntryResponse{SuspenseEntryId: jeResp.EntryId}, nil
}

func (s *FinanceServer) CorrectEntry(ctx context.Context, req *financev1.CorrectEntryRequest) (*financev1.CorrectEntryResponse, error) {
	tenantID := auth.GetTenantID(ctx)
	if tenantID == "" {
		return nil, status.Error(codes.Unauthenticated, "tenant context missing")
	}

	// Create a correction entry (will post)
	corrResp, err := s.CreateJournalEntry(ctx, &financev1.CreateJournalEntryRequest{
		EntryDate:   req.CorrectionDate,
		Description: "CORRECTION: " + req.CorrectionDate,
		SourceType:  "correction",
		Lines:       req.CorrectionLines,
	})
	if err != nil {
		return nil, err
	}

	// Post the correction
	_, err = s.PostJournalEntry(ctx, &financev1.PostJournalEntryRequest{EntryId: corrResp.EntryId})
	if err != nil {
		return nil, err
	}

	// Link original to correction
	_, _ = s.DB.ExecContext(ctx,
		`UPDATE journal_entries SET correction_entry_id = $1 WHERE id = $2 AND tenant_id = $3`,
		corrResp.EntryId, req.OriginalEntryId, tenantID)

	// Void the original entry
	_, _ = s.DB.ExecContext(ctx,
		`UPDATE journal_entries SET status = 'Void' WHERE id = $1`,
		req.OriginalEntryId)

	return &financev1.CorrectEntryResponse{CorrectionEntryId: corrResp.EntryId}, nil
}
