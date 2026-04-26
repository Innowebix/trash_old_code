package handler

import (
	"context"
	"time"

	financev1 "github.com/innowebix/pkg/pb/finance/v1"
	"github.com/innowebix/pkg/auth"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"
)

func (s *FinanceServer) CreateRecurringJournal(ctx context.Context, req *financev1.CreateRecurringJournalRequest) (*financev1.CreateRecurringJournalResponse, error) {
	tenantID := auth.GetTenantID(ctx)
	if tenantID == "" {
		return nil, status.Error(codes.Unauthenticated, "tenant context missing")
	}

	// First create the journal entry as normal
	jeResp, err := s.CreateJournalEntry(ctx, &financev1.CreateJournalEntryRequest{
		EntryDate:   req.EntryDate,
		Reference:   req.Reference,
		Description: req.Description,
		SourceType:  req.SourceType,
		Lines:       req.Lines,
	})
	if err != nil {
		return nil, err
	}

	// Mark it as recurring
	_, err = s.DB.ExecContext(ctx,
		`UPDATE journal_entries SET is_recurring = true, recurring_frequency = $1, recurring_end_date = NULLIF($2, '')::date
		 WHERE id = $3 AND tenant_id = $4`,
		req.Frequency, req.EndDate, jeResp.EntryId, tenantID)
	if err != nil {
		return nil, status.Error(codes.Internal, "failed to mark recurring")
	}

	return &financev1.CreateRecurringJournalResponse{
		EntryId:     jeResp.EntryId,
		EntryNumber: jeResp.EntryNumber,
	}, nil
}

func (s *FinanceServer) ReverseJournalEntry(ctx context.Context, req *financev1.ReverseJournalEntryRequest) (*financev1.ReverseJournalEntryResponse, error) {
	tenantID := auth.GetTenantID(ctx)
	if tenantID == "" {
		return nil, status.Error(codes.Unauthenticated, "tenant context missing")
	}

	// Fetch the original entry and its lines
	origEntry, err := s.GetJournalEntry(ctx, &financev1.GetJournalEntryRequest{EntryId: req.EntryId})
	if err != nil {
		return nil, err
	}

	if origEntry.Status != "Posted" {
		return nil, status.Error(codes.FailedPrecondition, "original entry must be posted")
	}

	// Create a reversal entry with swapped debit/credit
	reversalLines := make([]*financev1.JournalEntryLine, len(origEntry.Lines))
	for i, line := range origEntry.Lines {
		reversalLines[i] = &financev1.JournalEntryLine{
			AccountId:    line.AccountId,
			DebitAmount:  line.CreditAmount,  // swap
			CreditAmount: line.DebitAmount,   // swap
			CurrencyCode: line.CurrencyCode,
			ExchangeRate: line.ExchangeRate,
			Description:  "Reversal of " + line.Description,
		}
	}

	revEntry, err := s.CreateJournalEntry(ctx, &financev1.CreateJournalEntryRequest{
		EntryDate:   req.ReversalDate,
		Reference:   "REV-" + origEntry.Reference,
		Description: "Reversal of entry " + origEntry.Reference,
		SourceType:  "reversal",
		Lines:       reversalLines,
	})
	if err != nil {
		return nil, err
	}

	// Link reversal to original
	_, _ = s.DB.ExecContext(ctx,
		`UPDATE journal_entries SET is_reversal = true, reversal_date = $1, original_entry_id = $2
		 WHERE id = $3 AND tenant_id = $4`,
		req.ReversalDate, req.EntryId, revEntry.EntryId, tenantID)

	// Auto‑post the reversal if original was posted
	_, err = s.PostJournalEntry(ctx, &financev1.PostJournalEntryRequest{EntryId: revEntry.EntryId})
	if err != nil {
		return nil, err
	}

	return &financev1.ReverseJournalEntryResponse{ReversalEntryId: revEntry.EntryId}, nil
}
