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

// CreatePaymentRun creates a draft payment batch
func (s *FinanceServer) CreatePaymentRun(ctx context.Context, req *financev1.CreatePaymentRunRequest) (*financev1.CreatePaymentRunResponse, error) {
	tenantID := auth.GetTenantID(ctx)
	if tenantID == "" {
		return nil, status.Error(codes.Unauthenticated, "tenant context missing")
	}

	total := new(big.Rat)
	for _, inv := range req.Invoices {
		amt := new(big.Rat)
		if _, ok := amt.SetString(inv.AmountPaid); !ok {
			return nil, status.Error(codes.InvalidArgument, "invalid amount")
		}
		total.Add(total, amt)
	}
	totalStr := ratToDecimalString(total)

	var batchNumber int64
	err := s.DB.QueryRowContext(ctx,
		`INSERT INTO tenant_sequences (tenant_id, sequence_name, current_value)
		 VALUES ($1, 'payment_batch_number', 1)
		 ON CONFLICT (tenant_id, sequence_name) DO UPDATE SET current_value = tenant_sequences.current_value + 1
		 RETURNING current_value`, tenantID).Scan(&batchNumber)
	if err != nil {
		return nil, status.Error(codes.Internal, "failed to generate batch number")
	}

	tx, err := s.DB.BeginTx(ctx, nil)
	if err != nil {
		return nil, status.Error(codes.Internal, "failed to begin transaction")
	}
	defer tx.Rollback()

	var batchID string
	err = tx.QueryRowContext(ctx,
		`INSERT INTO payment_batches (tenant_id, batch_number, payment_date, payment_method, bank_account_id, total_amount)
		 VALUES ($1, $2, $3, $4, NULLIF($5, '')::UUID, $6)
		 RETURNING id`,
		tenantID, batchNumber, req.PaymentDate, req.PaymentMethod, req.BankAccountId, totalStr,
	).Scan(&batchID)
	if err != nil {
		log.Printf("insert batch error: %v", err)
		return nil, status.Error(codes.Internal, "failed to create payment batch")
	}

	for _, inv := range req.Invoices {
		_, err = tx.ExecContext(ctx,
			`INSERT INTO payment_batch_lines (batch_id, invoice_id, amount_paid)
			 VALUES ($1, $2, $3)`,
			batchID, inv.InvoiceId, inv.AmountPaid)
		if err != nil {
			log.Printf("insert line error: %v", err)
			return nil, status.Error(codes.Internal, "failed to add payment line")
		}
	}

	if err := tx.Commit(); err != nil {
		return nil, status.Error(codes.Internal, "failed to commit payment batch")
	}

	return &financev1.CreatePaymentRunResponse{
		Batch: &financev1.PaymentBatch{
			Id:             batchID,
			TenantId:       tenantID,
			BatchNumber:    batchNumber,
			PaymentDate:    req.PaymentDate,
			PaymentMethod:  req.PaymentMethod,
			BankAccountId:  req.BankAccountId,
			TotalAmount:    totalStr,
			Status:         "Draft",
		},
	}, nil
}

// ProcessPaymentRun finalizes the batch: creates journal entries and marks invoices as paid
func (s *FinanceServer) ProcessPaymentRun(ctx context.Context, req *financev1.ProcessPaymentRunRequest) (*financev1.ProcessPaymentRunResponse, error) {
	tenantID := auth.GetTenantID(ctx)
	if tenantID == "" {
		return nil, status.Error(codes.Unauthenticated, "tenant context missing")
	}

	tx, err := s.DB.BeginTx(ctx, nil)
	if err != nil {
		return nil, status.Error(codes.Internal, "failed to begin transaction")
	}
	defer tx.Rollback()

	var batchStatus, paymentDate, bankAccountID, totalAmount string
	err = tx.QueryRowContext(ctx,
		`SELECT status, payment_date::text, COALESCE(bank_account_id::text, ''), total_amount::text
		 FROM payment_batches WHERE id = $1 AND tenant_id = $2 FOR UPDATE`,
		req.BatchId, tenantID).Scan(&batchStatus, &paymentDate, &bankAccountID, &totalAmount)
	if err != nil {
		return nil, status.Error(codes.NotFound, "batch not found")
	}
	if batchStatus != "Draft" {
		return nil, status.Error(codes.FailedPrecondition, "batch is not in Draft status")
	}

	var apAccountID string
	err = tx.QueryRowContext(ctx,
		`SELECT id FROM chart_of_accounts WHERE tenant_id = $1 AND account_type = 'Liability' AND is_control_account = true LIMIT 1`,
		tenantID).Scan(&apAccountID)
	if err != nil {
		return nil, status.Error(codes.FailedPrecondition, "no AP control account found")
	}

	var cashAccountID string
	if bankAccountID != "" {
		_ = tx.QueryRowContext(ctx,
			`SELECT gl_account_id FROM bank_accounts WHERE id = $1 AND tenant_id = $2`,
			bankAccountID, tenantID).Scan(&cashAccountID)
	}
	if cashAccountID == "" {
		_ = tx.QueryRowContext(ctx,
			`SELECT id FROM chart_of_accounts WHERE tenant_id = $1 AND account_name ILIKE '%cash%' LIMIT 1`,
			tenantID).Scan(&cashAccountID)
	}
	if cashAccountID == "" {
		return nil, status.Error(codes.FailedPrecondition, "no cash account found")
	}

	entryDate := paymentDate
	if entryDate == "" {
		entryDate = time.Now().Format("2006-01-02")
	}
	var periodID string
	err = tx.QueryRowContext(ctx,
		`SELECT fp.id FROM fiscal_periods fp
		 JOIN fiscal_years fy ON fp.fiscal_year_id = fy.id
		 WHERE fy.tenant_id = $1 AND fp.is_open AND $2 BETWEEN fp.start_date AND fp.end_date`,
		tenantID, entryDate).Scan(&periodID)
	if err != nil {
		return nil, status.Error(codes.FailedPrecondition, "no open period for payment date")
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
		`INSERT INTO journal_entries (tenant_id, entry_number, fiscal_period_id, entry_date, reference, description, source_type, source_id)
		 VALUES ($1, $2, $3, $4, $5, $6, 'payment_run', $7)
		 RETURNING id`,
		tenantID, entryNumber, periodID, entryDate, req.BatchId, "Payment batch posting", req.BatchId,
	).Scan(&journalID)
	if err != nil {
		return nil, status.Error(codes.Internal, "failed to create journal entry")
	}

	// Credit Cash for total amount
	_, err = tx.ExecContext(ctx,
		`INSERT INTO journal_entry_lines (journal_entry_id, account_id, debit_amount, credit_amount, description)
		 VALUES ($1, $2, 0, $3, 'Payment batch')`,
		journalID, cashAccountID, totalAmount)
	if err != nil {
		log.Printf("cash credit error: %v", err)
		return nil, status.Error(codes.Internal, "failed to insert cash credit line")
	}

	// Bulk insert AP debit lines from payment_batch_lines
	_, err = tx.ExecContext(ctx,
		`INSERT INTO journal_entry_lines (journal_entry_id, account_id, debit_amount, credit_amount, description)
		 SELECT $1, $2, pbl.amount_paid, 0, 'Payment for invoice ' || pbl.invoice_id
		 FROM payment_batch_lines pbl
		 WHERE pbl.batch_id = $3`,
		journalID, apAccountID, req.BatchId)
	if err != nil {
		log.Printf("bulk AP debit insert error: %v", err)
		return nil, status.Error(codes.Internal, "failed to insert AP debit lines")
	}

	// Mark all invoices in the batch as Paid (bulk update)
	_, err = tx.ExecContext(ctx,
		`UPDATE supplier_invoices si SET
		 status = CASE WHEN si.total_amount <= pbl.amount_paid THEN 'Paid' ELSE 'Approved' END,
		 updated_at = now()
		 FROM payment_batch_lines pbl
		 WHERE si.id = pbl.invoice_id AND pbl.batch_id = $1`,
		req.BatchId)
	if err != nil {
		log.Printf("invoice status update error: %v", err)
		return nil, status.Error(codes.Internal, "failed to update invoice status")
	}

	// Verify JE balance
	var dr, cr string
	_ = tx.QueryRowContext(ctx,
		`SELECT SUM(debit_amount)::text, SUM(credit_amount)::text FROM journal_entry_lines WHERE journal_entry_id = $1`,
		journalID).Scan(&dr, &cr)
	drRat, _ := new(big.Rat).SetString(dr)
	crRat, _ := new(big.Rat).SetString(cr)
	if drRat.Cmp(crRat) != 0 {
		return nil, status.Error(codes.Internal, "journal entry unbalanced")
	}

	// Post JE
	_, err = tx.ExecContext(ctx, `UPDATE journal_entries SET status = 'Posted', posted_at = now() WHERE id = $1`, journalID)
	if err != nil {
		return nil, status.Error(codes.Internal, "failed to mark posted")
	}
	_, err = tx.ExecContext(ctx,
		`INSERT INTO account_balances (tenant_id, account_id, fiscal_year, period_number, period_debit, period_credit)
		 SELECT je.tenant_id, jel.account_id, EXTRACT(year FROM je.entry_date)::int, EXTRACT(month FROM je.entry_date)::int,
		        SUM(jel.debit_amount), SUM(jel.credit_amount)
		 FROM journal_entries je JOIN journal_entry_lines jel ON je.id = jel.journal_entry_id
		 WHERE je.id = $1
		 GROUP BY je.tenant_id, jel.account_id, EXTRACT(year FROM je.entry_date), EXTRACT(month FROM je.entry_date)
		 ON CONFLICT (tenant_id, account_id, fiscal_year, period_number) DO UPDATE SET
		    period_debit = account_balances.period_debit + EXCLUDED.period_debit,
		    period_credit = account_balances.period_credit + EXCLUDED.period_credit`,
		journalID)
	if err != nil {
		return nil, status.Error(codes.Internal, "failed to update balances")
	}

	// Mark batch processed
	_, err = tx.ExecContext(ctx,
		`UPDATE payment_batches SET status = 'Processed', journal_entry_id = $1, updated_at = now() WHERE id = $2`,
		journalID, req.BatchId)
	if err != nil {
		return nil, status.Error(codes.Internal, "failed to finalize batch")
	}

	if err := tx.Commit(); err != nil {
		return nil, status.Error(codes.Internal, "failed to commit payment run")
	}

	return &financev1.ProcessPaymentRunResponse{JournalEntryId: journalID}, nil
}

func (s *FinanceServer) ListPaymentRuns(ctx context.Context, req *financev1.ListPaymentRunsRequest) (*financev1.ListPaymentRunsResponse, error) {
	tenantID := auth.GetTenantID(ctx)
	if tenantID == "" {
		return nil, status.Error(codes.Unauthenticated, "tenant context missing")
	}
	rows, err := s.DB.QueryContext(ctx,
		`SELECT id, tenant_id, batch_number, payment_date::text, payment_method, COALESCE(bank_account_id::text, ''), total_amount::text, status, COALESCE(journal_entry_id::text, '')
		 FROM payment_batches WHERE tenant_id = $1 ORDER BY batch_number DESC`, tenantID)
	if err != nil {
		return nil, status.Error(codes.Internal, "failed to list payment batches")
	}
	defer rows.Close()
	var batches []*financev1.PaymentBatch
	for rows.Next() {
		var b financev1.PaymentBatch
		rows.Scan(&b.Id, &b.TenantId, &b.BatchNumber, &b.PaymentDate, &b.PaymentMethod, &b.BankAccountId, &b.TotalAmount, &b.Status, &b.JournalEntryId)
		batches = append(batches, &b)
	}
	return &financev1.ListPaymentRunsResponse{Batches: batches}, nil
}
