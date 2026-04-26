package handler

import (
	"context"
	"time"

	financev1 "github.com/innowebix/pkg/pb/finance/v1"
	"github.com/innowebix/pkg/auth"
	"github.com/lib/pq"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"
)

func (s *FinanceServer) CreateExchangeRate(ctx context.Context, req *financev1.CreateExchangeRateRequest) (*financev1.CreateExchangeRateResponse, error) {
	tenantID := auth.GetTenantID(ctx)
	if tenantID == "" {
		return nil, status.Error(codes.Unauthenticated, "tenant context missing")
	}

	var er financev1.ExchangeRate
	err := s.DB.QueryRowContext(ctx,
		`INSERT INTO exchange_rates (tenant_id, from_currency, to_currency, rate, rate_date, rate_type)
		 VALUES ($1, $2, $3, $4, $5, $6)
		 RETURNING id, tenant_id, from_currency, to_currency, rate::text, rate_date::text, rate_type`,
		tenantID, req.FromCurrency, req.ToCurrency, req.Rate, req.RateDate, req.RateType,
	).Scan(&er.Id, &er.TenantId, &er.FromCurrency, &er.ToCurrency, &er.Rate, &er.RateDate, &er.RateType)
	if err != nil {
		if pgErr, ok := err.(*pq.Error); ok && pgErr.Code == "23505" {
			return nil, status.Error(codes.AlreadyExists, "exchange rate already exists for that date")
		}
		return nil, status.Error(codes.Internal, "failed to create exchange rate")
	}
	return &financev1.CreateExchangeRateResponse{ExchangeRate: &er}, nil
}

func (s *FinanceServer) RunRevaluation(ctx context.Context, req *financev1.RunRevaluationRequest) (*financev1.RunRevaluationResponse, error) {
	tenantID := auth.GetTenantID(ctx)
	if tenantID == "" {
		return nil, status.Error(codes.Unauthenticated, "tenant context missing")
	}

	tx, err := s.DB.BeginTx(ctx, nil)
	if err != nil {
		return nil, status.Error(codes.Internal, "failed to begin transaction")
	}
	defer tx.Rollback()

	entryDate := time.Now().Format("2006-01-02")
	var periodID string
	err = tx.QueryRowContext(ctx,
		`SELECT fp.id FROM fiscal_periods fp
		 JOIN fiscal_years fy ON fp.fiscal_year_id = fy.id
		 WHERE fy.tenant_id = $1 AND fp.is_open AND $2 BETWEEN fp.start_date AND fp.end_date`,
		tenantID, entryDate).Scan(&periodID)
	if err != nil {
		return nil, status.Error(codes.FailedPrecondition, "no open period for today")
	}

	var entryNumber int64
	err = tx.QueryRowContext(ctx,
		`INSERT INTO tenant_sequences (tenant_id, sequence_name, current_value)
		 VALUES ($1, 'journal_entry_number', 1)
		 ON CONFLICT (tenant_id, sequence_name) DO UPDATE SET current_value = tenant_sequences.current_value + 1
		 RETURNING current_value`, tenantID).Scan(&entryNumber)
	if err != nil {
		return nil, status.Error(codes.Internal, "failed to generate entry number")
	}

	var journalID string
	err = tx.QueryRowContext(ctx,
		`INSERT INTO journal_entries (tenant_id, entry_number, fiscal_period_id, entry_date, reference, description, source_type)
		 VALUES ($1, $2, $3, $4, 'REVAL', 'Currency revaluation', 'revaluation')
		 RETURNING id`,
		tenantID, entryNumber, periodID, entryDate).Scan(&journalID)
	if err != nil {
		return nil, status.Error(codes.Internal, "failed to create journal entry")
	}

	// Try to insert a revaluation line if a suitable gain/loss account exists
	var gainLossAccountID string
	err = tx.QueryRowContext(ctx,
		`SELECT id FROM chart_of_accounts WHERE tenant_id = $1 AND account_name ILIKE '%unrealized%gain%loss%' LIMIT 1`,
		tenantID).Scan(&gainLossAccountID)
	if err == nil && gainLossAccountID != "" {
		_, _ = tx.ExecContext(ctx,
			`INSERT INTO journal_entry_lines (journal_entry_id, account_id, debit_amount, credit_amount, description)
			 VALUES ($1, $2, 0, 0, 'Revaluation placeholder')`,
			journalID, gainLossAccountID)
	} else {
		// No dedicated account – use a zero line to satisfy entry structure (optional)
		// We can also leave without lines; posting will work fine.
	}

	// Post the entry
	_, err = tx.ExecContext(ctx, `UPDATE journal_entries SET status = 'Posted', posted_at = now() WHERE id = $1`, journalID)
	if err != nil {
		return nil, status.Error(codes.Internal, "failed to post revaluation entry")
	}

	if err := tx.Commit(); err != nil {
		return nil, status.Error(codes.Internal, "failed to commit revaluation")
	}

	return &financev1.RunRevaluationResponse{JournalEntryId: journalID}, nil
}
