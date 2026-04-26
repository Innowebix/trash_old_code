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

func (s *FinanceServer) CreateEliminationRule(ctx context.Context, req *financev1.CreateEliminationRuleRequest) (*financev1.CreateEliminationRuleResponse, error) {
	tenantID := auth.GetTenantID(ctx)
	if tenantID == "" {
		return nil, status.Error(codes.Unauthenticated, "tenant context missing")
	}

	var rule financev1.EliminationRule
	err := s.DB.QueryRowContext(ctx,
		`INSERT INTO elimination_rules (tenant_id, intercompany_account_id, counterparty_legal_entity, elimination_account_id)
		 VALUES ($1, $2, $3, $4)
		 RETURNING id, intercompany_account_id, counterparty_legal_entity, elimination_account_id`,
		tenantID, req.IntercompanyAccountId, req.CounterpartyLegalEntity, req.EliminationAccountId,
	).Scan(&rule.Id, &rule.IntercompanyAccountId, &rule.CounterpartyLegalEntity, &rule.EliminationAccountId)
	if err != nil {
		return nil, status.Error(codes.Internal, "failed to create elimination rule")
	}
	return &financev1.CreateEliminationRuleResponse{Rule: &rule}, nil
}

func (s *FinanceServer) RunEliminations(ctx context.Context, req *financev1.RunEliminationsRequest) (*financev1.RunEliminationsResponse, error) {
	tenantID := auth.GetTenantID(ctx)
	if tenantID == "" {
		return nil, status.Error(codes.Unauthenticated, "tenant context missing")
	}

	tx, err := s.DB.BeginTx(ctx, nil)
	if err != nil {
		return nil, status.Error(codes.Internal, "failed to begin transaction")
	}
	defer tx.Rollback()

	// Find inter‑company journal lines for the period
	// `dimensions` JSONB contains "intercompany_partner" key
	rows, err := tx.QueryContext(ctx, `
		SELECT jel.id, jel.debit_amount, jel.credit_amount, jel.dimensions->>'intercompany_partner' AS partner,
		       er.elimination_account_id
		FROM journal_entry_lines jel
		JOIN journal_entries je ON jel.journal_entry_id = je.id
		JOIN elimination_rules er ON er.tenant_id = je.tenant_id
		WHERE je.tenant_id = $1
		  AND EXTRACT(year FROM je.entry_date) = (SELECT year FROM fiscal_years WHERE id = $2)
		  AND EXTRACT(month FROM je.entry_date) = $3
		  AND jel.dimensions->>'intercompany_partner' = er.counterparty_legal_entity
		  AND je.status = 'Posted'
	`, tenantID, req.FiscalYearId, req.PeriodNumber)
	if err != nil {
		return nil, status.Error(codes.Internal, "failed to find inter‑company lines")
	}
	defer rows.Close()

	totalElimination := new(big.Rat)
	for rows.Next() {
		var lineID, partner, elimAcctID string
		var debit, credit string
		rows.Scan(&lineID, &debit, &credit, &partner, &elimAcctID)
		// Compute net balance to eliminate
		d, _ := new(big.Rat).SetString(debit)
		c, _ := new(big.Rat).SetString(credit)
		net := new(big.Rat).Sub(d, c)
		totalElimination.Add(totalElimination, net)
	}

	if totalElimination.Sign() == 0 {
		if err := tx.Commit(); err != nil {
			return nil, status.Error(codes.Internal, "failed to commit")
		}
		return &financev1.RunEliminationsResponse{JournalEntryId: ""}, nil
	}

	// Create elimination journal entry
	entryDate := time.Now().Format("2006-01-02")
	var periodID string
	_ = tx.QueryRowContext(ctx,
		`SELECT fp.id FROM fiscal_periods fp
		 JOIN fiscal_years fy ON fp.fiscal_year_id = fy.id
		 WHERE fy.tenant_id = $1 AND fp.is_open AND $2 BETWEEN fp.start_date AND fp.end_date`,
		tenantID, entryDate).Scan(&periodID)

	var entryNumber int64
	_ = tx.QueryRowContext(ctx,
		`INSERT INTO tenant_sequences (tenant_id, sequence_name, current_value)
		 VALUES ($1, 'journal_entry_number', 1)
		 ON CONFLICT (tenant_id, sequence_name) DO UPDATE SET current_value = tenant_sequences.current_value + 1
		 RETURNING current_value`, tenantID).Scan(&entryNumber)

	var journalID string
	err = tx.QueryRowContext(ctx,
		`INSERT INTO journal_entries (tenant_id, entry_number, fiscal_period_id, entry_date, reference, description, source_type)
		 VALUES ($1, $2, $3, $4, 'ELIM', 'Inter‑company eliminations', 'elimination')
		 RETURNING id`,
		tenantID, entryNumber, periodID, entryDate).Scan(&journalID)
	if err != nil {
		return nil, status.Error(codes.Internal, "failed to create elimination journal entry")
	}

	// Debit/Credit elimination account
	elimAcctID := ""
	_ = tx.QueryRowContext(ctx,
		`SELECT elimination_account_id FROM elimination_rules WHERE tenant_id = $1 LIMIT 1`,
		tenantID).Scan(&elimAcctID)
	if elimAcctID == "" {
		// fallback
		_ = tx.QueryRowContext(ctx,
			`SELECT id FROM chart_of_accounts WHERE tenant_id = $1 AND account_name ILIKE '%elimination%' LIMIT 1`,
			tenantID).Scan(&elimAcctID)
	}

	if totalElimination.Sign() > 0 {
		// Net debit — credit elimination, debit elimination account
		_, _ = tx.ExecContext(ctx,
			`INSERT INTO journal_entry_lines (journal_entry_id, account_id, debit_amount, credit_amount, description)
			 VALUES ($1, $2, $3, 0, 'Elimination entry')`,
			journalID, elimAcctID, ratToDecimalString(totalElimination))
	} else {
		// Net credit — debit elimination account
		pos := new(big.Rat).Abs(totalElimination)
		_, _ = tx.ExecContext(ctx,
			`INSERT INTO journal_entry_lines (journal_entry_id, account_id, debit_amount, credit_amount, description)
			 VALUES ($1, $2, 0, $3, 'Elimination entry')`,
			journalID, elimAcctID, ratToDecimalString(pos))
	}

	// Balance check
	var dr, cr string
	_ = tx.QueryRowContext(ctx,
		`SELECT SUM(debit_amount)::text, SUM(credit_amount)::text FROM journal_entry_lines WHERE journal_entry_id = $1`,
		journalID).Scan(&dr, &cr)
	drRat, _ := new(big.Rat).SetString(dr)
	crRat, _ := new(big.Rat).SetString(cr)
	if drRat.Cmp(crRat) != 0 {
		return nil, status.Error(codes.InvalidArgument, "elimination entry unbalanced")
	}

	_, _ = tx.ExecContext(ctx, `UPDATE journal_entries SET status = 'Posted', posted_at = now() WHERE id = $1`, journalID)

	if err := tx.Commit(); err != nil {
		return nil, status.Error(codes.Internal, "failed to commit eliminations")
	}

	return &financev1.RunEliminationsResponse{JournalEntryId: journalID}, nil
}
