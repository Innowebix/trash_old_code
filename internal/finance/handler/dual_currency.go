package handler

import (
	"context"
	"math/big"

	financev1 "github.com/innowebix/pkg/pb/finance/v1"
	"github.com/innowebix/pkg/auth"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"
)

func (s *FinanceServer) FillBaseAmounts(ctx context.Context, req *financev1.FillBaseAmountsRequest) (*financev1.FillBaseAmountsResponse, error) {
	tenantID := auth.GetTenantID(ctx)
	if tenantID == "" {
		return nil, status.Error(codes.Unauthenticated, "tenant context missing")
	}

	// Find the functional currency of the primary legal entity
	var funcCurrency string
	_ = s.DB.QueryRowContext(ctx, `SELECT functional_currency FROM legal_entities WHERE tenant_id = $1 AND is_primary = true LIMIT 1`, tenantID).Scan(&funcCurrency)
	if funcCurrency == "" {
		funcCurrency = "USD"
	}

	// Find all journal lines without base amounts and with a foreign currency
	rows, err := s.DB.QueryContext(ctx, `
		SELECT jel.id, jel.debit_amount::text, jel.credit_amount::text, jel.currency_code
		FROM journal_entry_lines jel
		JOIN journal_entries je ON jel.journal_entry_id = je.id
		WHERE je.tenant_id = $1
		  AND jel.currency_code != $2
		  AND (jel.base_debit_amount IS NULL AND jel.base_credit_amount IS NULL)`, tenantID, funcCurrency)
	if err != nil {
		return nil, status.Error(codes.Internal, "query failed")
	}
	defer rows.Close()

	type fxLine struct {
		id, debit, credit, currency string
	}
	var lines []fxLine
	for rows.Next() {
		var l fxLine
		rows.Scan(&l.id, &l.debit, &l.credit, &l.currency)
		lines = append(lines, l)
	}
	rows.Close()

	tx, err := s.DB.BeginTx(ctx, nil)
	if err != nil {
		return nil, status.Error(codes.Internal, "begin tx failed")
	}
	defer tx.Rollback()

	updated := 0
	for _, l := range lines {
		// Get the latest exchange rate for this currency pair (rate to functional)
		var rateStr string
		err := tx.QueryRowContext(ctx, `
			SELECT rate::text FROM exchange_rates
			WHERE tenant_id = $1 AND from_currency = $2 AND to_currency = $3
			ORDER BY rate_date DESC LIMIT 1`, tenantID, l.currency, funcCurrency).Scan(&rateStr)
		if err != nil {
			continue // skip if no rate
		}
		rate, _ := new(big.Rat).SetString(rateStr)

		debitRat, _ := new(big.Rat).SetString(l.debit)
		creditRat, _ := new(big.Rat).SetString(l.credit)

		baseDebit := new(big.Rat).Mul(debitRat, rate)
		baseCredit := new(big.Rat).Mul(creditRat, rate)

		_, _ = tx.ExecContext(ctx, `
			UPDATE journal_entry_lines SET base_debit_amount = $1, base_credit_amount = $2 WHERE id = $3`,
			ratToDecimalString(baseDebit), ratToDecimalString(baseCredit), l.id)
		updated++
	}

	if err := tx.Commit(); err != nil {
		return nil, status.Error(codes.Internal, "commit failed")
	}

	return &financev1.FillBaseAmountsResponse{UpdatedLines: int32(updated)}, nil
}
