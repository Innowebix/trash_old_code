package handler

import (
	"context"
	"log"
	"math/big"
	"time"

	financev1 "github.com/innowebix/pkg/pb/finance/v1"
	"github.com/innowebix/pkg/auth"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"
)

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

	// Fetch all active elimination rules for this tenant
	ruleRows, err := tx.QueryContext(ctx, `
		SELECT er.id, er.intercompany_account_id, er.counterparty_legal_entity, er.elimination_account_id
		FROM elimination_rules er
		WHERE er.tenant_id = $1`, tenantID)
	if err != nil {
log.Printf("RunEliminations query error: %v", err)
		return nil, status.Error(codes.Internal, "failed to query elimination rules")
	}
	defer ruleRows.Close()

	type rule struct {
		id, intercompanyAcct, counterparty, eliminationAcct string
	}
	var rules []rule
	for ruleRows.Next() {
		var r rule
		ruleRows.Scan(&r.id, &r.intercompanyAcct, &r.counterparty, &r.eliminationAcct)
		rules = append(rules, r)
	}
	ruleRows.Close()

	if len(rules) == 0 {
		if err := tx.Commit(); err != nil {
			return nil, status.Error(codes.Internal, "failed to commit")
		}
		return &financev1.RunEliminationsResponse{JournalEntryId: ""}, nil
	}

	// Find journal lines involving the inter‑company accounts in the given period
	rows, err := tx.QueryContext(ctx, `
		SELECT jel.id, jel.debit_amount::text, jel.credit_amount::text,
		       jel.dimensions->>'intercompany_partner' AS partner,
		       er.elimination_account_id
		FROM journal_entry_lines jel
		JOIN journal_entries je ON jel.journal_entry_id = je.id
		JOIN elimination_rules er ON jel.account_id = er.intercompany_account_id
		WHERE je.tenant_id = $1
		  AND EXTRACT(year FROM je.entry_date) = (SELECT year FROM fiscal_years WHERE id = $2)
		  AND EXTRACT(month FROM je.entry_date) = $3
		  AND je.status = 'Posted'`,
		tenantID, req.FiscalYearId, req.PeriodNumber)
	if err != nil {
		return nil, status.Error(codes.Internal, "failed to find inter‑company lines")
	}
	defer rows.Close()

	type icLine struct {
		lineID, debit, credit, partner, elimAcctID string
	}
	var icLines []icLine
	for rows.Next() {
		var l icLine
		rows.Scan(&l.lineID, &l.debit, &l.credit, &l.partner, &l.elimAcctID)
		icLines = append(icLines, l)
	}
	rows.Close()

	if len(icLines) == 0 {
		if err := tx.Commit(); err != nil {
			return nil, status.Error(codes.Internal, "failed to commit")
		}
		return &financev1.RunEliminationsResponse{JournalEntryId: ""}, nil
	}

	// Compute net elimination per elimination account
	netByAcct := map[string]*big.Rat{}
	for _, l := range icLines {
		d, _ := new(big.Rat).SetString(l.debit)
		c, _ := new(big.Rat).SetString(l.credit)
		net := new(big.Rat).Sub(d, c)
		if existing, ok := netByAcct[l.elimAcctID]; ok {
			existing.Add(existing, net)
		} else {
			netByAcct[l.elimAcctID] = net
		}
	}

	// Create elimination journal entry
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
		VALUES ($1, $2, $3, $4, 'ELIM', 'Inter‑company eliminations', 'elimination')
		RETURNING id`,
		tenantID, entryNumber, periodID, entryDate).Scan(&journalID)

	for elimAcctID, net := range netByAcct {
		netStr := ratToDecimalString(net)
		if net.Sign() > 0 {
			// Debit elimination account (reduce inter‑company balance)
			_, _ = tx.ExecContext(ctx, `
				INSERT INTO journal_entry_lines (journal_entry_id, account_id, debit_amount, credit_amount, description)
				VALUES ($1, $2, $3, 0, 'Elimination entry')`,
				journalID, elimAcctID, netStr)
		} else {
			pos := new(big.Rat).Abs(net)
			_, _ = tx.ExecContext(ctx, `
				INSERT INTO journal_entry_lines (journal_entry_id, account_id, debit_amount, credit_amount, description)
				VALUES ($1, $2, 0, $3, 'Elimination entry')`,
				journalID, elimAcctID, ratToDecimalString(pos))
		}
	}

	// Balance check
	var dr, cr string
	_ = tx.QueryRowContext(ctx, `
		SELECT SUM(debit_amount)::text, SUM(credit_amount)::text FROM journal_entry_lines WHERE journal_entry_id = $1`,
		journalID).Scan(&dr, &cr)
	drRat, _ := new(big.Rat).SetString(dr)
	crRat, _ := new(big.Rat).SetString(cr)
	if drRat.Cmp(crRat) != 0 {
		return nil, status.Error(codes.InvalidArgument, "elimination entry unbalanced")
	}

	// Post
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
		return nil, status.Error(codes.Internal, "failed to commit eliminations")
	}

	return &financev1.RunEliminationsResponse{JournalEntryId: journalID}, nil
}
