package handler

import (
	"context"
	"math/big"
	"strconv"
	"time"

	financev1 "github.com/innowebix/pkg/pb/finance/v1"
	"github.com/innowebix/pkg/auth"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"
)

func (s *FinanceServer) CreatePerformanceObligation(ctx context.Context, req *financev1.CreatePerformanceObligationRequest) (*financev1.CreatePerformanceObligationResponse, error) {
	tenantID := auth.GetTenantID(ctx)
	if tenantID == "" {
		return nil, status.Error(codes.Unauthenticated, "tenant context missing")
	}

	// Handle empty contract ID properly so it inserts NULL instead of an empty string
	var contractID *string
	if req.ContractId != "" {
		contractID = &req.ContractId
	}

	var obl financev1.PerformanceObligation
	err := s.DB.QueryRowContext(ctx, `
		INSERT INTO performance_obligations (tenant_id, obligation_name, contract_id, total_transaction_price, allocated_price, recognition_method, progress_percent)
		VALUES ($1, $2, $3, $4, $5, $6, $7)
		RETURNING id, tenant_id, obligation_name, COALESCE(contract_id::text,''), total_transaction_price::text, allocated_price::text, satisfied_amount::text, status, recognition_method, progress_percent::text`,
		tenantID, req.ObligationName, contractID, req.TotalTransactionPrice, req.AllocatedPrice, req.RecognitionMethod, req.ProgressPercent,
	).Scan(&obl.Id, &obl.TenantId, &obl.ObligationName, &obl.ContractId, &obl.TotalTransactionPrice, &obl.AllocatedPrice, &obl.SatisfiedAmount, &obl.Status, &obl.RecognitionMethod, &obl.ProgressPercent)

	if err != nil {
		return nil, status.Errorf(codes.Internal, "failed to create performance obligation: %v", err)
	}
	return &financev1.CreatePerformanceObligationResponse{Obligation: &obl}, nil
}

func (s *FinanceServer) AllocateTransactionPrice(ctx context.Context, req *financev1.AllocateTransactionPriceRequest) (*financev1.AllocateTransactionPriceResponse, error) {
	tenantID := auth.GetTenantID(ctx)
	if tenantID == "" {
		return nil, status.Error(codes.Unauthenticated, "tenant context missing")
	}

	_, err := s.DB.ExecContext(ctx, `
		UPDATE performance_obligations SET allocated_price = $1 WHERE id = $2 AND tenant_id = $3`,
		req.AllocatedPrice, req.ObligationId, tenantID)

	if err != nil {
		return nil, status.Error(codes.Internal, "failed to allocate price")
	}

	var obl financev1.PerformanceObligation
	s.DB.QueryRowContext(ctx, `
		SELECT id, tenant_id, obligation_name, COALESCE(contract_id::text,''), total_transaction_price::text, allocated_price::text, satisfied_amount::text, status, recognition_method, progress_percent::text
		FROM performance_obligations WHERE id = $1 AND tenant_id = $2`,
		req.ObligationId, tenantID).Scan(&obl.Id, &obl.TenantId, &obl.ObligationName, &obl.ContractId, &obl.TotalTransactionPrice, &obl.AllocatedPrice, &obl.SatisfiedAmount, &obl.Status, &obl.RecognitionMethod, &obl.ProgressPercent)

	return &financev1.AllocateTransactionPriceResponse{Obligation: &obl}, nil
}

func (s *FinanceServer) RecognizeRevenue(ctx context.Context, req *financev1.RecognizeRevenueRequest) (*financev1.RecognizeRevenueResponse, error) {
	tenantID := auth.GetTenantID(ctx)
	if tenantID == "" {
		return nil, status.Error(codes.Unauthenticated, "tenant context missing")
	}

	tx, err := s.DB.BeginTx(ctx, nil)
	if err != nil {
		return nil, status.Error(codes.Internal, "failed to begin transaction")
	}
	defer tx.Rollback()

	// Fetch obligation
	var oblID, oblName, allocatedStr, satisfiedStr, method, progressStr, oblStatus string
	var totalPrice float64
	err = tx.QueryRowContext(ctx, `
		SELECT id, obligation_name, allocated_price::text, satisfied_amount::text, status, recognition_method, progress_percent::text, total_transaction_price
		FROM performance_obligations WHERE id = $1 AND tenant_id = $2 FOR UPDATE`,
		req.ObligationId, tenantID).Scan(&oblID, &oblName, &allocatedStr, &satisfiedStr, &oblStatus, &method, &progressStr, &totalPrice)

	if err != nil {
		return nil, status.Error(codes.NotFound, "obligation not found")
	}

	allocatedRat, _ := new(big.Rat).SetString(allocatedStr)
	satisfiedRat, _ := new(big.Rat).SetString(satisfiedStr)
	var revenueToRecognise *big.Rat

	if method == "PointInTime" {
		if oblStatus == "Satisfied" {
			return nil, status.Error(codes.FailedPrecondition, "obligation already satisfied")
		}
		revenueToRecognise = allocatedRat
		_, _ = tx.ExecContext(ctx, `UPDATE performance_obligations SET status = 'Satisfied', satisfied_amount = allocated_price WHERE id = $1`, req.ObligationId)
	} else {
		progress, _ := strconv.ParseFloat(progressStr, 64)
		revenueToRecognise = new(big.Rat).Mul(allocatedRat, big.NewRat(int64(progress), 100))
		revenueToRecognise.Sub(revenueToRecognise, satisfiedRat)
		
		if revenueToRecognise.Sign() <= 0 {
			return nil, status.Error(codes.FailedPrecondition, "no additional revenue to recognise")
		}
		newSatisfied := new(big.Rat).Add(satisfiedRat, revenueToRecognise)
		_, _ = tx.ExecContext(ctx, `UPDATE performance_obligations SET satisfied_amount = $1 WHERE id = $2`, newSatisfied.FloatString(4), req.ObligationId)
	}

	// Create journal entry
	entryDate := time.Now().Format("2006-01-02")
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
		VALUES ($1, $2, $3, $4, $5, $6, 'revenue_recognition')
		RETURNING id`,
		tenantID, entryNumber, periodID, entryDate, oblName, "Revenue recognition – "+oblName).Scan(&journalID)

	// Debit Deferred Revenue (liability), Credit Revenue
	var deferredRevAcctID, revenueAcctID string
	_ = tx.QueryRowContext(ctx, `SELECT id FROM chart_of_accounts WHERE tenant_id = $1 AND account_name ILIKE '%deferred%revenue%' AND account_type = 'Liability' LIMIT 1`, tenantID).Scan(&deferredRevAcctID)
	if deferredRevAcctID == "" {
		_ = tx.QueryRowContext(ctx, `INSERT INTO chart_of_accounts (tenant_id, account_code, account_name, account_type, normal_balance) VALUES ($1, '2201', 'Deferred Revenue', 'Liability', 'Credit') RETURNING id`, tenantID).Scan(&deferredRevAcctID)
	}
	_ = tx.QueryRowContext(ctx, `SELECT id FROM chart_of_accounts WHERE tenant_id = $1 AND account_name ILIKE '%sales%revenue%' AND account_type = 'Revenue' LIMIT 1`, tenantID).Scan(&revenueAcctID)
	if revenueAcctID == "" {
		_ = tx.QueryRowContext(ctx, `INSERT INTO chart_of_accounts (tenant_id, account_code, account_name, account_type, normal_balance) VALUES ($1, '4000', 'Sales Revenue', 'Revenue', 'Credit') RETURNING id`, tenantID).Scan(&revenueAcctID)
	}

	revStr := revenueToRecognise.FloatString(4)
	_, _ = tx.ExecContext(ctx, `
		INSERT INTO journal_entry_lines (journal_entry_id, account_id, debit_amount, credit_amount, description)
		VALUES ($1, $2, $3, 0, 'Revenue recognition')`,
		journalID, deferredRevAcctID, revStr)
	_, _ = tx.ExecContext(ctx, `
		INSERT INTO journal_entry_lines (journal_entry_id, account_id, debit_amount, credit_amount, description)
		VALUES ($1, $2, 0, $3, 'Revenue recognition')`,
		journalID, revenueAcctID, revStr)

	_, _ = tx.ExecContext(ctx, `UPDATE journal_entries SET status = 'Posted', posted_at = now() WHERE id = $1`, journalID)
	_, _ = tx.ExecContext(ctx, `
		INSERT INTO account_balances (tenant_id, account_id, fiscal_year, period_number, period_debit, period_credit)
		SELECT je.tenant_id, jel.account_id, EXTRACT(year FROM je.entry_date)::int, EXTRACT(month FROM je.entry_date)::int,
		       SUM(jel.debit_amount), SUM(jel.credit_amount)
		FROM journal_entries je JOIN journal_entry_lines jel ON je.id = jel.journal_entry_id
		WHERE je.id = $1
		GROUP BY je.tenant_id, jel.account_id, EXTRACT(year FROM je.entry_date), EXTRACT(month FROM je.entry_date)
		ON CONFLICT (tenant_id, account_id, fiscal_year, period_number) DO UPDATE SET
			period_debit = account_balances.period_debit + EXCLUDED.period_debit,
			period_credit = account_balances.period_credit + EXCLUDED.period_credit`,
		journalID)

	if err := tx.Commit(); err != nil {
		return nil, status.Error(codes.Internal, "failed to commit revenue recognition")
	}

	return &financev1.RecognizeRevenueResponse{
		JournalEntryId:    journalID,
		RevenueRecognised: revStr,
	}, nil
}
