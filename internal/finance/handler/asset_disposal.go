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

func (s *FinanceServer) DisposeFixedAsset(ctx context.Context, req *financev1.DisposeFixedAssetRequest) (*financev1.DisposeFixedAssetResponse, error) {
	tenantID := auth.GetTenantID(ctx)
	if tenantID == "" {
		return nil, status.Error(codes.Unauthenticated, "tenant context missing")
	}

	tx, err := s.DB.BeginTx(ctx, nil)
	if err != nil {
		return nil, status.Error(codes.Internal, "failed to begin transaction")
	}
	defer tx.Rollback()

	// Fetch asset details
	var assetID, costStr, accumDepStr, salvageStr, bookValueStr, method string
	err = tx.QueryRowContext(ctx, `
		SELECT id, purchase_cost::text, accumulated_depreciation::text, salvage_value::text, current_book_value::text, depreciation_method
		FROM fixed_assets WHERE id = $1 AND tenant_id = $2 FOR UPDATE`,
		req.AssetId, tenantID).Scan(&assetID, &costStr, &accumDepStr, &salvageStr, &bookValueStr, &method)
	if err != nil {
		return nil, status.Error(codes.NotFound, "asset not found")
	}

	bookValueRat, _ := new(big.Rat).SetString(bookValueStr)
	proceedsRat, _ := new(big.Rat).SetString(req.Proceeds)

	gainLoss := new(big.Rat).Sub(proceedsRat, bookValueRat)

	// Create journal entry
	entryDate := req.DisposalDate
	if entryDate == "" {
		entryDate = time.Now().Format("2006-01-02")
	}
	var periodID string
	_ = tx.QueryRowContext(ctx, `
		SELECT fp.id FROM fiscal_periods fp
		JOIN fiscal_years fy ON fp.fiscal_year_id = fy.id
		WHERE fy.tenant_id = $1 AND fp.is_open AND $2 BETWEEN fp.start_date AND fp.end_date`,
		tenantID, entryDate).Scan(&periodID)

	var entryNumber int64
	_ = tx.QueryRowContext(ctx, `
		INSERT INTO tenant_sequences (tenant_id, sequence_name, current_value)
		VALUES ($1, 'journal_entry_number', 1)
		ON CONFLICT (tenant_id, sequence_name) DO UPDATE SET current_value = tenant_sequences.current_value + 1
		RETURNING current_value`, tenantID).Scan(&entryNumber)

	var journalID string
	_ = tx.QueryRowContext(ctx, `
		INSERT INTO journal_entries (tenant_id, entry_number, fiscal_period_id, entry_date, reference, description, source_type)
		VALUES ($1, $2, $3, $4, 'DISPOSE', 'Asset disposal', 'asset_disposal')
		RETURNING id`,
		tenantID, entryNumber, periodID, entryDate).Scan(&journalID)

	// 1. Debit Accumulated Depreciation (remove)
	_, _ = tx.ExecContext(ctx, `
		INSERT INTO journal_entry_lines (journal_entry_id, account_id, debit_amount, credit_amount, description)
		VALUES ($1, (SELECT id FROM chart_of_accounts WHERE tenant_id = $2 AND account_name ILIKE '%accumulated%depreciation%' LIMIT 1), $3, 0, 'Eliminate accumulated depreciation')`,
		journalID, tenantID, accumDepStr)

	// 2. Credit Asset cost (remove)
	_, _ = tx.ExecContext(ctx, `
		INSERT INTO journal_entry_lines (journal_entry_id, account_id, debit_amount, credit_amount, description)
		VALUES ($1, (SELECT id FROM chart_of_accounts WHERE tenant_id = $2 AND account_name ILIKE '%fixed%asset%' LIMIT 1), 0, $3, 'Remove asset cost')`,
		journalID, tenantID, costStr)

	// 3. Debit Cash for proceeds
	var cashAccountID string
	_ = tx.QueryRowContext(ctx, `SELECT id FROM chart_of_accounts WHERE tenant_id = $1 AND account_name ILIKE '%cash%' LIMIT 1`, tenantID).Scan(&cashAccountID)
	_, _ = tx.ExecContext(ctx, `
		INSERT INTO journal_entry_lines (journal_entry_id, account_id, debit_amount, credit_amount, description)
		VALUES ($1, $2, $3, 0, 'Asset disposal proceeds')`,
		journalID, cashAccountID, req.Proceeds)

	// 4. Gain/Loss
	var gainLossAcctID string
	if gainLoss.Sign() > 0 {
		// Gain: Credit Gain on Disposal
		_ = tx.QueryRowContext(ctx, `
			SELECT id FROM chart_of_accounts WHERE tenant_id = $1 AND account_name ILIKE '%gain%on%disposal%' LIMIT 1`, tenantID).Scan(&gainLossAcctID)
		if gainLossAcctID == "" {
			_ = tx.QueryRowContext(ctx, `
				INSERT INTO chart_of_accounts (tenant_id, account_code, account_name, account_type, normal_balance)
				VALUES ($1, '7000', 'Gain on Disposal', 'Revenue', 'Credit')
				RETURNING id`, tenantID).Scan(&gainLossAcctID)
		}
		_, _ = tx.ExecContext(ctx, `
			INSERT INTO journal_entry_lines (journal_entry_id, account_id, debit_amount, credit_amount, description)
			VALUES ($1, $2, 0, $3, 'Gain on disposal')`,
			journalID, gainLossAcctID, ratToDecimalString(gainLoss))
	} else {
		// Loss: Debit Loss on Disposal
		pos := new(big.Rat).Abs(gainLoss)
		_ = tx.QueryRowContext(ctx, `
			SELECT id FROM chart_of_accounts WHERE tenant_id = $1 AND account_name ILIKE '%loss%on%disposal%' LIMIT 1`, tenantID).Scan(&gainLossAcctID)
		if gainLossAcctID == "" {
			_ = tx.QueryRowContext(ctx, `
				INSERT INTO chart_of_accounts (tenant_id, account_code, account_name, account_type, normal_balance)
				VALUES ($1, '8000', 'Loss on Disposal', 'Expense', 'Debit')
				RETURNING id`, tenantID).Scan(&gainLossAcctID)
		}
		_, _ = tx.ExecContext(ctx, `
			INSERT INTO journal_entry_lines (journal_entry_id, account_id, debit_amount, credit_amount, description)
			VALUES ($1, $2, $3, 0, 'Loss on disposal')`,
			journalID, gainLossAcctID, ratToDecimalString(pos))
	}

	// Mark asset as disposed
	_, _ = tx.ExecContext(ctx, `UPDATE fixed_assets SET status = 'Disposed', disposal_date = $1 WHERE id = $2`, entryDate, req.AssetId)

	_, _ = tx.ExecContext(ctx, `UPDATE journal_entries SET status = 'Posted', posted_at = now() WHERE id = $1`, journalID)

	if err := tx.Commit(); err != nil {
		return nil, status.Error(codes.Internal, "failed to commit disposal")
	}

	return &financev1.DisposeFixedAssetResponse{
		JournalEntryId: journalID,
		GainLoss:       ratToDecimalString(gainLoss),
	}, nil
}
