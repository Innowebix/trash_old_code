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

func (s *FinanceServer) CreatePrepayment(ctx context.Context, req *financev1.CreatePrepaymentRequest) (*financev1.CreatePrepaymentResponse, error) {
	tenantID := auth.GetTenantID(ctx)
	if tenantID == "" {
		return nil, status.Error(codes.Unauthenticated, "tenant context missing")
	}
	var p financev1.Prepayment
	err := s.DB.QueryRowContext(ctx,
		`INSERT INTO prepayments (tenant_id, customer_id, supplier_id, amount, prepayment_date)
		 VALUES ($1, NULLIF($2,'')::UUID, NULLIF($3,'')::UUID, $4, $5)
		 RETURNING id, tenant_id, COALESCE(customer_id::text,''), COALESCE(supplier_id::text,''), amount::text, prepayment_date::text, applied_amount::text, status`,
		tenantID, req.CustomerId, req.SupplierId, req.Amount, req.PrepaymentDate,
	).Scan(&p.Id, &p.TenantId, &p.CustomerId, &p.SupplierId, &p.Amount, &p.PrepaymentDate, &p.AppliedAmount, &p.Status)
	if err != nil {
		return nil, status.Error(codes.Internal, "failed to create prepayment")
	}
	return &financev1.CreatePrepaymentResponse{Prepayment: &p}, nil
}

func (s *FinanceServer) ApplyPrepayment(ctx context.Context, req *financev1.ApplyPrepaymentRequest) (*financev1.ApplyPrepaymentResponse, error) {
	tenantID := auth.GetTenantID(ctx)
	if tenantID == "" {
		return nil, status.Error(codes.Unauthenticated, "tenant context missing")
	}

	tx, err := s.DB.BeginTx(ctx, nil)
	if err != nil {
		return nil, status.Error(codes.Internal, "failed to begin transaction")
	}
	defer tx.Rollback()

	// Fetch prepayment
	var customerID, supplierID, prepAmount, appliedAmount, prepStatus string
	err = tx.QueryRowContext(ctx,
		`SELECT COALESCE(customer_id::text,''), COALESCE(supplier_id::text,''), amount::text, applied_amount::text, status
		 FROM prepayments WHERE id = $1 AND tenant_id = $2 FOR UPDATE`,
		req.PrepaymentId, tenantID).Scan(&customerID, &supplierID, &prepAmount, &appliedAmount, &prepStatus)
	if err != nil {
		return nil, status.Error(codes.NotFound, "prepayment not found")
	}
	if prepStatus == "Applied" {
		return nil, status.Error(codes.FailedPrecondition, "prepayment already fully applied")
	}

	// Compute new applied amount
	applyAmtRat, _ := new(big.Rat).SetString(req.Amount)
	prepAmtRat, _ := new(big.Rat).SetString(prepAmount)
	alreadyApplied, _ := new(big.Rat).SetString(appliedAmount)
	newApplied := new(big.Rat).Add(alreadyApplied, applyAmtRat)
	if newApplied.Cmp(prepAmtRat) > 0 {
		return nil, status.Error(codes.InvalidArgument, "applied amount exceeds prepayment balance")
	}

	// Update prepayment
	newStatus := "Partially Applied"
	if newApplied.Cmp(prepAmtRat) >= 0 {
		newStatus = "Applied"
	}
	_, err = tx.ExecContext(ctx,
		`UPDATE prepayments SET applied_amount = $1, status = $2 WHERE id = $3`,
		ratToDecimalString(newApplied), newStatus, req.PrepaymentId)
	if err != nil {
		return nil, status.Error(codes.Internal, "failed to update prepayment")
	}

	// Determine if this is AR or AP based on prepayment fields
	isAR := customerID != ""

	applyAmtStr := ratToDecimalString(applyAmtRat)

	// Create journal entry for prepayment application
	entryDate := time.Now().Format("2006-01-02")
	var entryNumber int64
	_ = tx.QueryRowContext(ctx,
		`INSERT INTO tenant_sequences (tenant_id, sequence_name, current_value)
		 VALUES ($1, 'journal_entry_number', 1)
		 ON CONFLICT (tenant_id, sequence_name) DO UPDATE SET current_value = tenant_sequences.current_value + 1
		 RETURNING current_value`, tenantID).Scan(&entryNumber)

	var periodID string
	_ = tx.QueryRowContext(ctx,
		`SELECT fp.id FROM fiscal_periods fp
		 JOIN fiscal_years fy ON fp.fiscal_year_id = fy.id
		 WHERE fy.tenant_id = $1 AND fp.is_open AND CURRENT_DATE BETWEEN fp.start_date AND fp.end_date`,
		tenantID).Scan(&periodID)

	var journalID string
	_ = tx.QueryRowContext(ctx,
		`INSERT INTO journal_entries (tenant_id, entry_number, fiscal_period_id, entry_date, reference, description, source_type, source_id)
		 VALUES ($1, $2, $3, $4, $5, $6, 'prepayment_application', $7)
		 RETURNING id`,
		tenantID, entryNumber, periodID, entryDate, req.InvoiceId, "Prepayment applied to invoice", req.PrepaymentId).Scan(&journalID)

	if isAR {
		// AR: Debit Prepayment Received (Liability), Credit AR
		var arAcctID, prepLiabilityAcct string
		_ = tx.QueryRowContext(ctx,
			`SELECT id FROM chart_of_accounts WHERE tenant_id = $1 AND account_type = 'Asset' AND is_control_account = true LIMIT 1`,
			tenantID).Scan(&arAcctID)
		if arAcctID == "" {
			_ = tx.QueryRowContext(ctx,
				`SELECT id FROM chart_of_accounts WHERE tenant_id = $1 AND account_name ILIKE '%receivable%' LIMIT 1`,
				tenantID).Scan(&arAcctID)
		}
		_ = tx.QueryRowContext(ctx,
			`SELECT id FROM chart_of_accounts WHERE tenant_id = $1 AND account_name ILIKE '%customer deposit%' LIMIT 1`,
			tenantID).Scan(&prepLiabilityAcct)
		if prepLiabilityAcct == "" {
			// Create a prepayment liability account if missing
			_ = tx.QueryRowContext(ctx,
				`INSERT INTO chart_of_accounts (tenant_id, account_code, account_name, account_type, normal_balance)
				 VALUES ($1, '2200', 'Customer Deposits', 'Liability', 'Credit')
				 RETURNING id`, tenantID).Scan(&prepLiabilityAcct)
		}

		_, _ = tx.ExecContext(ctx,
			`INSERT INTO journal_entry_lines (journal_entry_id, account_id, debit_amount, credit_amount, description)
			 VALUES ($1, $2, $3, 0, 'Prepayment applied')`,
			journalID, prepLiabilityAcct, applyAmtStr)
		_, _ = tx.ExecContext(ctx,
			`INSERT INTO journal_entry_lines (journal_entry_id, account_id, debit_amount, credit_amount, description)
			 VALUES ($1, $2, 0, $3, 'Prepayment applied')`,
			journalID, arAcctID, applyAmtStr)

		// Update invoice status
		_, _ = tx.ExecContext(ctx,
			`UPDATE customer_invoices SET status = 
			 CASE WHEN total_amount <= (SELECT COALESCE(SUM(amount_applied),0) FROM receipt_allocations WHERE invoice_id = $1) + $2
			 THEN 'Paid' ELSE 'Partially Paid' END
			 WHERE id = $1`, req.InvoiceId, applyAmtStr)
	} else {
		// AP: Debit AP, Credit Prepayment (Asset)
		var apAcctID, prepAssetAcct string
		_ = tx.QueryRowContext(ctx,
			`SELECT id FROM chart_of_accounts WHERE tenant_id = $1 AND account_type = 'Liability' AND is_control_account = true LIMIT 1`,
			tenantID).Scan(&apAcctID)
		_ = tx.QueryRowContext(ctx,
			`SELECT id FROM chart_of_accounts WHERE tenant_id = $1 AND account_name ILIKE '%prepayment%' AND account_type = 'Asset' LIMIT 1`,
			tenantID).Scan(&prepAssetAcct)
		if prepAssetAcct == "" {
			_ = tx.QueryRowContext(ctx,
				`INSERT INTO chart_of_accounts (tenant_id, account_code, account_name, account_type, normal_balance)
				 VALUES ($1, '1300', 'Prepayments to Suppliers', 'Asset', 'Debit')
				 RETURNING id`, tenantID).Scan(&prepAssetAcct)
		}

		_, _ = tx.ExecContext(ctx,
			`INSERT INTO journal_entry_lines (journal_entry_id, account_id, debit_amount, credit_amount, description)
			 VALUES ($1, $2, $3, 0, 'Prepayment applied')`,
			journalID, apAcctID, applyAmtStr)
		_, _ = tx.ExecContext(ctx,
			`INSERT INTO journal_entry_lines (journal_entry_id, account_id, debit_amount, credit_amount, description)
			 VALUES ($1, $2, 0, $3, 'Prepayment applied')`,
			journalID, prepAssetAcct, applyAmtStr)

		_, _ = tx.ExecContext(ctx,
			`UPDATE supplier_invoices SET status = 'Paid' WHERE id = $1`, req.InvoiceId)
	}

	// Post the journal entry
	_, _ = tx.ExecContext(ctx, `UPDATE journal_entries SET status = 'Posted', posted_at = now() WHERE id = $1`, journalID)

	// Update balances
	_, _ = tx.ExecContext(ctx,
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

	if err := tx.Commit(); err != nil {
		return nil, status.Error(codes.Internal, "failed to commit prepayment application")
	}

	return &financev1.ApplyPrepaymentResponse{}, nil
}

func (s *FinanceServer) ListPrepayments(ctx context.Context, req *financev1.ListPrepaymentsRequest) (*financev1.ListPrepaymentsResponse, error) {
	tenantID := auth.GetTenantID(ctx)
	if tenantID == "" {
		return nil, status.Error(codes.Unauthenticated, "tenant context missing")
	}
	rows, err := s.DB.QueryContext(ctx,
		`SELECT id, tenant_id, COALESCE(customer_id::text,''), COALESCE(supplier_id::text,''), amount::text, prepayment_date::text, applied_amount::text, status
		 FROM prepayments WHERE tenant_id = $1`, tenantID)
	if err != nil {
		return nil, status.Error(codes.Internal, "failed to list prepayments")
	}
	defer rows.Close()
	var preps []*financev1.Prepayment
	for rows.Next() {
		var p financev1.Prepayment
		rows.Scan(&p.Id, &p.TenantId, &p.CustomerId, &p.SupplierId, &p.Amount, &p.PrepaymentDate, &p.AppliedAmount, &p.Status)
		preps = append(preps, &p)
	}
	return &financev1.ListPrepaymentsResponse{Prepayments: preps}, nil
}
