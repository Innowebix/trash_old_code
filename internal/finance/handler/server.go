package handler

import (
	"context"
	"database/sql"
	"fmt"
	"log"
	"math/big"
	"strconv"
	"time"

	financev1 "github.com/innowebix/pkg/pb/finance/v1"
	"github.com/innowebix/pkg/auth"
	"github.com/lib/pq"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"
)

type FinanceServer struct {
	financev1.UnimplementedFinanceServiceServer
	DB *sql.DB
}

func NewFinanceServer(db *sql.DB) *FinanceServer {
	return &FinanceServer{DB: db}
}

// ---------- Chart of Accounts ----------
func (s *FinanceServer) CreateAccount(ctx context.Context, req *financev1.CreateAccountRequest) (*financev1.CreateAccountResponse, error) {
	tenantID := auth.GetTenantID(ctx)
	if tenantID == "" {
		return nil, status.Error(codes.Unauthenticated, "tenant context missing")
	}

	var parentID *string
	if req.ParentAccountId != "" {
		parentID = &req.ParentAccountId
	}

	var account financev1.Account
	err := s.DB.QueryRowContext(ctx,
		`INSERT INTO chart_of_accounts (tenant_id, account_code, account_name, account_type, normal_balance, parent_account_id, is_control_account, is_closing_account)
		 VALUES ($1, $2, $3, $4, $5, $6, $7, $8)
		 RETURNING id, tenant_id, account_code, account_name, account_type, normal_balance, COALESCE(parent_account_id::text, ''), is_control_account, is_closing_account, is_active`,
		tenantID, req.AccountCode, req.AccountName, req.AccountType, req.NormalBalance, parentID, req.IsControlAccount, req.IsClosingAccount,
	).Scan(&account.Id, &account.TenantId, &account.AccountCode, &account.AccountName, &account.AccountType,
		&account.NormalBalance, &account.ParentAccountId, &account.IsControlAccount, &account.IsClosingAccount, &account.IsActive)
	if err != nil {
		if pgErr, ok := err.(*pq.Error); ok && pgErr.Code == "23505" {
			return nil, status.Error(codes.AlreadyExists, "account code already exists")
		}
		log.Printf("failed to create account: %v", err)
		return nil, status.Error(codes.Internal, "failed to create account")
	}
	return &financev1.CreateAccountResponse{Account: &account}, nil
}

func (s *FinanceServer) ListAccounts(ctx context.Context, req *financev1.ListAccountsRequest) (*financev1.ListAccountsResponse, error) {
	tenantID := auth.GetTenantID(ctx)
	if tenantID == "" {
		return nil, status.Error(codes.Unauthenticated, "tenant context missing")
	}
	rows, err := s.DB.QueryContext(ctx,
		`SELECT id, tenant_id, account_code, account_name, account_type, normal_balance, COALESCE(parent_account_id::text, ''), is_control_account, is_closing_account, is_active
		 FROM chart_of_accounts WHERE tenant_id = $1`, tenantID)
	if err != nil {
		return nil, status.Error(codes.Internal, "failed to list accounts")
	}
	defer rows.Close()
	var accounts []*financev1.Account
	for rows.Next() {
		var a financev1.Account
		if err := rows.Scan(&a.Id, &a.TenantId, &a.AccountCode, &a.AccountName, &a.AccountType,
			&a.NormalBalance, &a.ParentAccountId, &a.IsControlAccount, &a.IsClosingAccount, &a.IsActive); err != nil {
			return nil, status.Error(codes.Internal, "scan error")
		}
		accounts = append(accounts, &a)
	}
	return &financev1.ListAccountsResponse{Accounts: accounts}, nil
}

// ---------- Journal Entries ----------
func (s *FinanceServer) CreateJournalEntry(ctx context.Context, req *financev1.CreateJournalEntryRequest) (*financev1.CreateJournalEntryResponse, error) {
	tenantID := auth.GetTenantID(ctx)
	if tenantID == "" {
		return nil, status.Error(codes.Unauthenticated, "tenant context missing")
	}

	entryDate, _ := time.Parse("2006-01-02", req.EntryDate)
	var periodID string
	err := s.DB.QueryRowContext(ctx,
		`SELECT fp.id FROM fiscal_periods fp
		 JOIN fiscal_years fy ON fp.fiscal_year_id = fy.id
		 WHERE fy.tenant_id = $1 AND fp.is_open AND $2 BETWEEN fp.start_date AND fp.end_date`,
		tenantID, entryDate).Scan(&periodID)
	if err != nil {
		return nil, status.Error(codes.FailedPrecondition, "entry date does not fall within an open period")
	}

	var entryNumber int64
	err = s.DB.QueryRowContext(ctx,
		`INSERT INTO tenant_sequences (tenant_id, sequence_name, current_value)
		 VALUES ($1, 'journal_entry_number', 1)
		 ON CONFLICT (tenant_id, sequence_name) DO UPDATE SET current_value = tenant_sequences.current_value + 1
		 RETURNING current_value`, tenantID).Scan(&entryNumber)
	if err != nil {
		return nil, status.Error(codes.Internal, "failed to generate entry number")
	}

	tx, err := s.DB.BeginTx(ctx, nil)
	if err != nil {
		return nil, status.Error(codes.Internal, "failed to begin transaction")
	}
	defer tx.Rollback()

	var entryID string
	err = tx.QueryRowContext(ctx,
		`INSERT INTO journal_entries (tenant_id, entry_number, fiscal_period_id, entry_date, reference, description, source_type)
		 VALUES ($1, $2, $3, $4, $5, $6, $7)
		 RETURNING id`,
		tenantID, entryNumber, periodID, req.EntryDate, req.Reference, req.Description, req.SourceType,
	).Scan(&entryID)
	if err != nil {
		return nil, status.Error(codes.Internal, "failed to create entry")
	}

	for _, line := range req.Lines {
		var exchRate interface{}
		if line.ExchangeRate == "" {
			exchRate = nil
		} else {
			exchRate = line.ExchangeRate
		}
		_, err := tx.ExecContext(ctx,
			`INSERT INTO journal_entry_lines (journal_entry_id, account_id, debit_amount, credit_amount, currency_code, exchange_rate, description)
			 VALUES ($1, $2, $3, $4, $5, $6, $7)`,
			entryID, line.AccountId, line.DebitAmount, line.CreditAmount, line.CurrencyCode, exchRate, line.Description)
		if err != nil {
			return nil, status.Error(codes.Internal, "failed to create entry lines")
		}
	}

	if err := tx.Commit(); err != nil {
		return nil, status.Error(codes.Internal, "failed to commit entry")
	}

	// Auto-start workflow if a definition exists for journal_entry
	var wfDefID string
	if err := s.DB.QueryRowContext(ctx, `SELECT id FROM workflow_definitions WHERE (tenant_id = $1 OR tenant_id IS NULL) AND entity_type = 'journal_entry' AND is_active = true LIMIT 1`, tenantID).Scan(&wfDefID); err == nil {
		var wfInstID string
		if err := s.DB.QueryRowContext(ctx, `INSERT INTO workflow_instances (definition_id, tenant_id, entity_type, entity_id, current_stage, state) VALUES ($1, $2, 'journal_entry', $3, 'Submitted', '{}') RETURNING id`, wfDefID, tenantID, entryID).Scan(&wfInstID); err == nil {
			s.DB.ExecContext(ctx, `INSERT INTO workflow_tasks (instance_id, tenant_id, task_type, status) VALUES ($1, $2, 'approval', 'pending')`, wfInstID, tenantID)
		}
	}

	return &financev1.CreateJournalEntryResponse{
		EntryId:     entryID,
		EntryNumber: fmt.Sprintf("%d", entryNumber),
	}, nil
}

func (s *FinanceServer) PostJournalEntry(ctx context.Context, req *financev1.PostJournalEntryRequest) (*financev1.PostJournalEntryResponse, error) {
	tenantID := auth.GetTenantID(ctx)
	if tenantID == "" {
		return nil, status.Error(codes.Unauthenticated, "tenant context missing")
	}

	tx, err := s.DB.BeginTx(ctx, nil)
	if err != nil {
		return nil, status.Error(codes.Internal, "failed to begin transaction")
	}
	defer tx.Rollback()

	var entryStatus string
	err = tx.QueryRowContext(ctx,
		`SELECT status FROM journal_entries WHERE id = $1 AND tenant_id = $2 FOR UPDATE`,
		req.EntryId, tenantID).Scan(&entryStatus)
	if err != nil {
		return nil, status.Error(codes.NotFound, "entry not found")
	}
	if entryStatus != "Draft" {
		return nil, status.Error(codes.FailedPrecondition, "entry is not in Draft status")
	}

	_, err = tx.ExecContext(ctx,
		`UPDATE journal_entries SET status = 'Posted', posted_at = now() WHERE id = $1`, req.EntryId)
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
		req.EntryId)
	if err != nil {
		return nil, status.Error(codes.Internal, "failed to update balances")
	}

	if err := tx.Commit(); err != nil {
		return nil, status.Error(codes.Internal, "failed to commit posting")
	}

	return &financev1.PostJournalEntryResponse{Status: "Posted"}, nil
}

func (s *FinanceServer) GetJournalEntry(ctx context.Context, req *financev1.GetJournalEntryRequest) (*financev1.GetJournalEntryResponse, error) {
	tenantID := auth.GetTenantID(ctx)
	if tenantID == "" {
		return nil, status.Error(codes.Unauthenticated, "tenant context missing")
	}

	var response financev1.GetJournalEntryResponse
	err := s.DB.QueryRowContext(ctx,
		`SELECT id, tenant_id, entry_number, entry_date::text, reference, description, source_type, status
		 FROM journal_entries WHERE id = $1 AND tenant_id = $2`,
		req.EntryId, tenantID).Scan(&response.Id, &response.TenantId, &response.EntryNumber,
		&response.EntryDate, &response.Reference, &response.Description, &response.SourceType, &response.Status)
	if err != nil {
		return nil, status.Error(codes.NotFound, "entry not found")
	}

	linesRows, _ := s.DB.QueryContext(ctx,
		`SELECT account_id, debit_amount::text, credit_amount::text, currency_code, COALESCE(exchange_rate::text, ''), description
		 FROM journal_entry_lines WHERE journal_entry_id = $1`, req.EntryId)
	defer linesRows.Close()
	for linesRows.Next() {
		var l financev1.JournalEntryLine
		linesRows.Scan(&l.AccountId, &l.DebitAmount, &l.CreditAmount, &l.CurrencyCode, &l.ExchangeRate, &l.Description)
		response.Lines = append(response.Lines, &l)
	}
	return &response, nil
}

// ---------- Suppliers ----------
func (s *FinanceServer) CreateSupplier(ctx context.Context, req *financev1.CreateSupplierRequest) (*financev1.CreateSupplierResponse, error) {
	tenantID := auth.GetTenantID(ctx)
	if tenantID == "" {
		return nil, status.Error(codes.Unauthenticated, "tenant context missing")
	}

	currency := req.CurrencyCode
	if currency == "" {
		currency = "USD"
	}

	var supplier financev1.Supplier
	err := s.DB.QueryRowContext(ctx,
		`INSERT INTO suppliers (tenant_id, supplier_code, supplier_name, currency_code)
		 VALUES ($1, $2, $3, $4)
		 RETURNING id, tenant_id, supplier_code, supplier_name, currency_code, status`,
		tenantID, req.SupplierCode, req.SupplierName, currency,
	).Scan(&supplier.Id, &supplier.TenantId, &supplier.SupplierCode, &supplier.SupplierName, &supplier.CurrencyCode, &supplier.Status)
	if err != nil {
		if pgErr, ok := err.(*pq.Error); ok && pgErr.Code == "23505" {
			return nil, status.Error(codes.AlreadyExists, "supplier code already exists")
		}
		return nil, status.Error(codes.Internal, "failed to create supplier")
	}
	return &financev1.CreateSupplierResponse{Supplier: &supplier}, nil
}

// ---------- Supplier Invoices ----------
func (s *FinanceServer) CreateSupplierInvoice(ctx context.Context, req *financev1.CreateSupplierInvoiceRequest) (*financev1.CreateSupplierInvoiceResponse, error) {
	tenantID := auth.GetTenantID(ctx)
	if tenantID == "" {
		return nil, status.Error(codes.Unauthenticated, "tenant context missing")
	}

	tx, err := s.DB.BeginTx(ctx, nil)
	if err != nil {
		return nil, status.Error(codes.Internal, "failed to begin transaction")
	}
	defer tx.Rollback()

	var invoiceID string
	err = tx.QueryRowContext(ctx,
		`INSERT INTO supplier_invoices (tenant_id, supplier_id, invoice_number, invoice_date, due_date, total_amount, tax_amount, currency_code)
		 VALUES ($1, $2, $3, $4, $5, $6, $7, $8)
		 RETURNING id`,
		tenantID, req.SupplierId, req.InvoiceNumber, req.InvoiceDate, req.DueDate,
		req.TotalAmount, req.TaxAmount, req.CurrencyCode,
	).Scan(&invoiceID)
	if err != nil {
		return nil, status.Error(codes.Internal, "failed to create invoice header")
	}

	for _, line := range req.Lines {
		_, err := tx.ExecContext(ctx,
			`INSERT INTO supplier_invoice_lines (invoice_id, account_id, description, quantity, unit_price, tax_rate)
			 VALUES ($1, $2, $3, $4, $5, $6)`,
			invoiceID, line.AccountId, line.Description, line.Quantity, line.UnitPrice, line.TaxRate,
		)
		if err != nil {
			return nil, status.Error(codes.Internal, "failed to create invoice line")
		}
	}

	if err := tx.Commit(); err != nil {
		return nil, status.Error(codes.Internal, "failed to commit invoice")
	}

	return &financev1.CreateSupplierInvoiceResponse{InvoiceId: invoiceID}, nil
}

func (s *FinanceServer) PostSupplierInvoice(ctx context.Context, req *financev1.PostSupplierInvoiceRequest) (*financev1.PostSupplierInvoiceResponse, error) {
	tenantID := auth.GetTenantID(ctx)
	if tenantID == "" {
		return nil, status.Error(codes.Unauthenticated, "tenant context missing")
	}

	tx, err := s.DB.BeginTx(ctx, nil)
	if err != nil {
		return nil, status.Error(codes.Internal, "failed to begin transaction")
	}
	defer tx.Rollback()

	var supplierID, invStatus, totalAmount string
	err = tx.QueryRowContext(ctx,
		`SELECT supplier_id, status, total_amount::text FROM supplier_invoices
		 WHERE id = $1 AND tenant_id = $2 FOR UPDATE`,
		req.InvoiceId, tenantID).Scan(&supplierID, &invStatus, &totalAmount)
	if err != nil {
		return nil, status.Error(codes.NotFound, "invoice not found")
	}
	if invStatus != "Draft" {
		return nil, status.Error(codes.FailedPrecondition, "invoice is not draft")
	}

	var apAccountID string
	err = tx.QueryRowContext(ctx,
		`SELECT id FROM chart_of_accounts WHERE tenant_id = $1 AND account_type = 'Liability' AND is_control_account = true LIMIT 1`,
		tenantID).Scan(&apAccountID)
	if err != nil {
		return nil, status.Error(codes.FailedPrecondition, "no AP control account found")
	}

	_, err = tx.ExecContext(ctx,
		`UPDATE supplier_invoices SET status = 'Approved', updated_at = now() WHERE id = $1`, req.InvoiceId)
	if err != nil {
		return nil, status.Error(codes.Internal, "failed to approve invoice")
	}

	entryDate := time.Now().Format("2006-01-02")
	var entryNumber int64
	err = tx.QueryRowContext(ctx,
		`INSERT INTO tenant_sequences (tenant_id, sequence_name, current_value)
		 VALUES ($1, 'journal_entry_number', 1)
		 ON CONFLICT (tenant_id, sequence_name) DO UPDATE SET current_value = tenant_sequences.current_value + 1
		 RETURNING current_value`, tenantID).Scan(&entryNumber)
	if err != nil {
		return nil, status.Error(codes.Internal, "failed to generate entry number")
	}

	var periodID string
	err = tx.QueryRowContext(ctx,
		`SELECT fp.id FROM fiscal_periods fp
		 JOIN fiscal_years fy ON fp.fiscal_year_id = fy.id
		 WHERE fy.tenant_id = $1 AND fp.is_open AND CURRENT_DATE BETWEEN fp.start_date AND fp.end_date`,
		tenantID).Scan(&periodID)
	if err != nil {
		return nil, status.Error(codes.FailedPrecondition, "no open period for today")
	}

	var journalID string
	err = tx.QueryRowContext(ctx,
		`INSERT INTO journal_entries (tenant_id, entry_number, fiscal_period_id, entry_date, reference, description, source_type, source_id)
		 VALUES ($1, $2, $3, $4, $5, $6, 'ap_invoice', $7)
		 RETURNING id`,
		tenantID, entryNumber, periodID, entryDate, req.InvoiceId, "Supplier invoice posting", req.InvoiceId,
	).Scan(&journalID)
	if err != nil {
		return nil, status.Error(codes.Internal, "failed to create journal entry")
	}

	// Credit AP
	_, err = tx.ExecContext(ctx,
		`INSERT INTO journal_entry_lines (journal_entry_id, account_id, debit_amount, credit_amount, description)
		 VALUES ($1, $2, 0, $3, 'Supplier invoice')`,
		journalID, apAccountID, totalAmount)
	if err != nil {
		return nil, status.Error(codes.Internal, "failed to insert AP credit line")
	}

	// Debit expense lines (using SQL arithmetic)
	_, err = tx.ExecContext(ctx,
		`INSERT INTO journal_entry_lines (journal_entry_id, account_id, debit_amount, credit_amount, description)
		 SELECT $1, sil.account_id, (sil.quantity * sil.unit_price), 0, sil.description
		 FROM supplier_invoice_lines sil
		 WHERE sil.invoice_id = $2`,
		journalID, req.InvoiceId)
	if err != nil {
		return nil, status.Error(codes.Internal, "failed to insert expense debit lines")
	}

	// Handle recoverable input tax: debit Input Tax Recoverable asset (code 1110)
	var inputTaxAccountID string
	_ = tx.QueryRowContext(ctx,
		`SELECT id FROM chart_of_accounts WHERE tenant_id = $1 AND account_code = '1110' LIMIT 1`,
		tenantID).Scan(&inputTaxAccountID)
	if inputTaxAccountID != "" {
		_, err = tx.ExecContext(ctx,
			`INSERT INTO journal_entry_lines (journal_entry_id, account_id, debit_amount, credit_amount, description)
			 SELECT $1, $4,
			        (sil.quantity * sil.unit_price * sil.tax_rate / 100),
			        0,
			        'Input tax on ' || sil.description
			 FROM supplier_invoice_lines sil
			 WHERE sil.invoice_id = $2 AND sil.tax_rate > 0
			   AND EXISTS (SELECT 1 FROM tax_codes tc WHERE tc.tenant_id = $3 AND tc.tax_rate = sil.tax_rate AND tc.is_recoverable = true)`,
			journalID, req.InvoiceId, tenantID, inputTaxAccountID)
		if err != nil {
			log.Printf("recoverable tax line insertion warning: %v", err)
		}
	}

	// Post journal entry and update balances
	_, err = tx.ExecContext(ctx, `UPDATE journal_entries SET status = 'Posted', posted_at = now() WHERE id = $1`, journalID)
	if err != nil {
		return nil, status.Error(codes.Internal, "failed to mark journal entry posted")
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

	_, err = tx.ExecContext(ctx,
		`UPDATE supplier_invoices SET journal_entry_id = $1 WHERE id = $2`, journalID, req.InvoiceId)
	if err != nil {
		return nil, status.Error(codes.Internal, "failed to link journal entry")
	}

	if err := tx.Commit(); err != nil {
		return nil, status.Error(codes.Internal, "failed to commit posting")
	}

	return &financev1.PostSupplierInvoiceResponse{JournalEntryId: journalID}, nil
}

// ---------- Customers ----------
func (s *FinanceServer) CreateCustomer(ctx context.Context, req *financev1.CreateCustomerRequest) (*financev1.CreateCustomerResponse, error) {
	tenantID := auth.GetTenantID(ctx)
	if tenantID == "" {
		return nil, status.Error(codes.Unauthenticated, "tenant context missing")
	}
	currency := req.CurrencyCode
	if currency == "" {
		currency = "USD"
	}
	var customer financev1.Customer
	err := s.DB.QueryRowContext(ctx,
		`INSERT INTO customers (tenant_id, customer_code, customer_name, currency_code)
		 VALUES ($1, $2, $3, $4)
		 RETURNING id, tenant_id, customer_code, customer_name, currency_code, status`,
		tenantID, req.CustomerCode, req.CustomerName, currency,
	).Scan(&customer.Id, &customer.TenantId, &customer.CustomerCode, &customer.CustomerName, &customer.CurrencyCode, &customer.Status)
	if err != nil {
		if pgErr, ok := err.(*pq.Error); ok && pgErr.Code == "23505" {
			return nil, status.Error(codes.AlreadyExists, "customer code already exists")
		}
		return nil, status.Error(codes.Internal, "failed to create customer")
	}
	return &financev1.CreateCustomerResponse{Customer: &customer}, nil
}

// ---------- Customer Invoices ----------
func (s *FinanceServer) CreateCustomerInvoice(ctx context.Context, req *financev1.CreateCustomerInvoiceRequest) (*financev1.CreateCustomerInvoiceResponse, error) {
	tenantID := auth.GetTenantID(ctx)
	if tenantID == "" {
		return nil, status.Error(codes.Unauthenticated, "tenant context missing")
	}
	tx, err := s.DB.BeginTx(ctx, nil)
	if err != nil {
		return nil, status.Error(codes.Internal, "failed to begin transaction")
	}
	defer tx.Rollback()

	var invoiceID string
	err = tx.QueryRowContext(ctx,
		`INSERT INTO customer_invoices (tenant_id, customer_id, invoice_number, invoice_date, due_date, total_amount, tax_amount, currency_code)
		 VALUES ($1, $2, $3, $4, $5, $6, $7, $8)
		 RETURNING id`,
		tenantID, req.CustomerId, req.InvoiceNumber, req.InvoiceDate, req.DueDate,
		req.TotalAmount, req.TaxAmount, req.CurrencyCode,
	).Scan(&invoiceID)
	if err != nil {
		return nil, status.Error(codes.Internal, "failed to create invoice header")
	}
	for _, line := range req.Lines {
		_, err := tx.ExecContext(ctx,
			`INSERT INTO customer_invoice_lines (invoice_id, account_id, description, quantity, unit_price, tax_rate)
			 VALUES ($1, $2, $3, $4, $5, $6)`,
			invoiceID, line.AccountId, line.Description, line.Quantity, line.UnitPrice, line.TaxRate,
		)
		if err != nil {
			return nil, status.Error(codes.Internal, "failed to create invoice line")
		}
	}
	if err := tx.Commit(); err != nil {
		return nil, status.Error(codes.Internal, "failed to commit invoice")
	}
	return &financev1.CreateCustomerInvoiceResponse{InvoiceId: invoiceID}, nil
}

func (s *FinanceServer) PostCustomerInvoice(ctx context.Context, req *financev1.PostCustomerInvoiceRequest) (*financev1.PostCustomerInvoiceResponse, error) {
	tenantID := auth.GetTenantID(ctx)
	if tenantID == "" {
		return nil, status.Error(codes.Unauthenticated, "tenant context missing")
	}
	tx, err := s.DB.BeginTx(ctx, nil)
	if err != nil {
		return nil, status.Error(codes.Internal, "failed to begin transaction")
	}
	defer tx.Rollback()

	var customerID, invStatus, totalAmount string
	err = tx.QueryRowContext(ctx,
		`SELECT customer_id, status, total_amount::text FROM customer_invoices
		 WHERE id = $1 AND tenant_id = $2 FOR UPDATE`,
		req.InvoiceId, tenantID).Scan(&customerID, &invStatus, &totalAmount)
	if err != nil {
		return nil, status.Error(codes.NotFound, "invoice not found")
	}
	if invStatus != "Draft" {
		return nil, status.Error(codes.FailedPrecondition, "invoice is not draft")
	}

	var arAccountID string
	err = tx.QueryRowContext(ctx,
		`SELECT id FROM chart_of_accounts WHERE tenant_id = $1 AND account_type = 'Asset' AND is_control_account = true LIMIT 1`,
		tenantID).Scan(&arAccountID)
	if err != nil {
		err = tx.QueryRowContext(ctx,
			`SELECT id FROM chart_of_accounts WHERE tenant_id = $1 AND account_name ILIKE '%receivable%' LIMIT 1`,
			tenantID).Scan(&arAccountID)
		if err != nil {
			return nil, status.Error(codes.FailedPrecondition, "no AR control account found")
		}
	}

	_, err = tx.ExecContext(ctx,
		`UPDATE customer_invoices SET status = 'Sent', updated_at = now() WHERE id = $1`, req.InvoiceId)
	if err != nil {
		return nil, status.Error(codes.Internal, "failed to update invoice status")
	}

	entryDate := time.Now().Format("2006-01-02")
	var entryNumber int64
	err = tx.QueryRowContext(ctx,
		`INSERT INTO tenant_sequences (tenant_id, sequence_name, current_value)
		 VALUES ($1, 'journal_entry_number', 1)
		 ON CONFLICT (tenant_id, sequence_name) DO UPDATE SET current_value = tenant_sequences.current_value + 1
		 RETURNING current_value`, tenantID).Scan(&entryNumber)
	if err != nil {
		return nil, status.Error(codes.Internal, "failed to generate entry number")
	}
	var periodID string
	err = tx.QueryRowContext(ctx,
		`SELECT fp.id FROM fiscal_periods fp
		 JOIN fiscal_years fy ON fp.fiscal_year_id = fy.id
		 WHERE fy.tenant_id = $1 AND fp.is_open AND CURRENT_DATE BETWEEN fp.start_date AND fp.end_date`,
		tenantID).Scan(&periodID)
	if err != nil {
		return nil, status.Error(codes.FailedPrecondition, "no open period for today")
	}

	var journalID string
	err = tx.QueryRowContext(ctx,
		`INSERT INTO journal_entries (tenant_id, entry_number, fiscal_period_id, entry_date, reference, description, source_type, source_id)
		 VALUES ($1, $2, $3, $4, $5, $6, 'ar_invoice', $7)
		 RETURNING id`,
		tenantID, entryNumber, periodID, entryDate, req.InvoiceId, "Customer invoice posting", req.InvoiceId,
	).Scan(&journalID)
	if err != nil {
		return nil, status.Error(codes.Internal, "failed to create journal entry")
	}

	// Debit AR
	_, err = tx.ExecContext(ctx,
		`INSERT INTO journal_entry_lines (journal_entry_id, account_id, debit_amount, credit_amount, description)
		 VALUES ($1, $2, $3, 0, 'Customer invoice')`,
		journalID, arAccountID, totalAmount)
	if err != nil {
		return nil, status.Error(codes.Internal, "failed to insert AR debit line")
	}

	// Credit revenue lines
	_, err = tx.ExecContext(ctx,
		`INSERT INTO journal_entry_lines (journal_entry_id, account_id, debit_amount, credit_amount, description)
		 SELECT $1, cil.account_id, 0, (cil.quantity * cil.unit_price), cil.description
		 FROM customer_invoice_lines cil
		 WHERE cil.invoice_id = $2`,
		journalID, req.InvoiceId)
	if err != nil {
		return nil, status.Error(codes.Internal, "failed to insert revenue credit lines")
	}

	// Tax lines for customer invoice (output tax – credit Tax Payable)
	_, err = tx.ExecContext(ctx,
		`INSERT INTO journal_entry_lines (journal_entry_id, account_id, debit_amount, credit_amount, description)
		 SELECT $1, 
		        COALESCE((SELECT tc.tax_account_id FROM tax_codes tc WHERE tc.tenant_id = $3 AND tc.tax_rate = cil.tax_rate LIMIT 1), $4),
		        0,
		        (cil.quantity * cil.unit_price * cil.tax_rate / 100),
		        'Output tax on ' || cil.description
		 FROM customer_invoice_lines cil
		 WHERE cil.invoice_id = $2 AND cil.tax_rate > 0`,
		journalID, req.InvoiceId, tenantID, arAccountID)
	if err != nil {
		log.Printf("output tax line insertion warning: %v", err)
	}

	_, err = tx.ExecContext(ctx, `UPDATE journal_entries SET status = 'Posted', posted_at = now() WHERE id = $1`, journalID)
	if err != nil {
		return nil, status.Error(codes.Internal, "failed to mark journal entry posted")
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

	_, err = tx.ExecContext(ctx,
		`UPDATE customer_invoices SET journal_entry_id = $1 WHERE id = $2`, journalID, req.InvoiceId)
	if err != nil {
		return nil, status.Error(codes.Internal, "failed to link journal entry")
	}

	if err := tx.Commit(); err != nil {
		return nil, status.Error(codes.Internal, "failed to commit posting")
	}

	return &financev1.PostCustomerInvoiceResponse{JournalEntryId: journalID}, nil
}

// ---------- Receipts ----------
func (s *FinanceServer) CreateReceipt(ctx context.Context, req *financev1.CreateReceiptRequest) (*financev1.CreateReceiptResponse, error) {
	tenantID := auth.GetTenantID(ctx)
	if tenantID == "" {
		return nil, status.Error(codes.Unauthenticated, "tenant context missing")
	}
	var receiptNumber int64
	err := s.DB.QueryRowContext(ctx,
		`INSERT INTO tenant_sequences (tenant_id, sequence_name, current_value)
		 VALUES ($1, 'receipt_number', 1)
		 ON CONFLICT (tenant_id, sequence_name) DO UPDATE SET current_value = tenant_sequences.current_value + 1
		 RETURNING current_value`, tenantID).Scan(&receiptNumber)
	if err != nil {
		return nil, status.Error(codes.Internal, "failed to generate receipt number")
	}
	var receiptID string
	err = s.DB.QueryRowContext(ctx,
		`INSERT INTO receipts (tenant_id, customer_id, receipt_number, receipt_date, amount, payment_method, reference)
		 VALUES ($1, $2, $3, $4, $5, $6, $7)
		 RETURNING id`,
		tenantID, req.CustomerId, receiptNumber, req.ReceiptDate, req.Amount, req.PaymentMethod, req.Reference,
	).Scan(&receiptID)
	if err != nil {
		return nil, status.Error(codes.Internal, "failed to create receipt")
	}
	return &financev1.CreateReceiptResponse{ReceiptId: receiptID}, nil
}

func (s *FinanceServer) PostReceipt(ctx context.Context, req *financev1.PostReceiptRequest) (*financev1.PostReceiptResponse, error) {
	tenantID := auth.GetTenantID(ctx)
	if tenantID == "" {
		return nil, status.Error(codes.Unauthenticated, "tenant context missing")
	}
	tx, err := s.DB.BeginTx(ctx, nil)
	if err != nil {
		return nil, status.Error(codes.Internal, "failed to begin transaction")
	}
	defer tx.Rollback()

	var customerID, receiptAmount string
	var receiptStatus string
	err = tx.QueryRowContext(ctx,
		`SELECT customer_id, amount::text, status FROM receipts WHERE id = $1 AND tenant_id = $2 FOR UPDATE`,
		req.ReceiptId, tenantID).Scan(&customerID, &receiptAmount, &receiptStatus)
	if err != nil {
		return nil, status.Error(codes.NotFound, "receipt not found")
	}
	if receiptStatus != "Unallocated" && receiptStatus != "Partially Allocated" {
		return nil, status.Error(codes.FailedPrecondition, "receipt already fully allocated")
	}

	var cashAccountID string
	err = tx.QueryRowContext(ctx,
		`SELECT id FROM chart_of_accounts WHERE tenant_id = $1 AND account_name ILIKE '%cash%' LIMIT 1`,
		tenantID).Scan(&cashAccountID)
	if err != nil {
		return nil, status.Error(codes.FailedPrecondition, "no cash account found; create one")
	}

	var arAccountID string
	err = tx.QueryRowContext(ctx,
		`SELECT id FROM chart_of_accounts WHERE tenant_id = $1 AND account_type = 'Asset' AND is_control_account = true LIMIT 1`,
		tenantID).Scan(&arAccountID)
	if err != nil {
		err = tx.QueryRowContext(ctx,
			`SELECT id FROM chart_of_accounts WHERE tenant_id = $1 AND account_name ILIKE '%receivable%' LIMIT 1`,
			tenantID).Scan(&arAccountID)
		if err != nil {
			return nil, status.Error(codes.FailedPrecondition, "no AR control account")
		}
	}

	entryDate := time.Now().Format("2006-01-02")
	var entryNumber int64
	err = tx.QueryRowContext(ctx,
		`INSERT INTO tenant_sequences (tenant_id, sequence_name, current_value)
		 VALUES ($1, 'journal_entry_number', 1)
		 ON CONFLICT (tenant_id, sequence_name) DO UPDATE SET current_value = tenant_sequences.current_value + 1
		 RETURNING current_value`, tenantID).Scan(&entryNumber)
	if err != nil {
		return nil, status.Error(codes.Internal, "failed to generate entry number")
	}
	var periodID string
	err = tx.QueryRowContext(ctx,
		`SELECT fp.id FROM fiscal_periods fp
		 JOIN fiscal_years fy ON fp.fiscal_year_id = fy.id
		 WHERE fy.tenant_id = $1 AND fp.is_open AND CURRENT_DATE BETWEEN fp.start_date AND fp.end_date`,
		tenantID).Scan(&periodID)
	if err != nil {
		return nil, status.Error(codes.FailedPrecondition, "no open period for today")
	}

	var journalID string
	err = tx.QueryRowContext(ctx,
		`INSERT INTO journal_entries (tenant_id, entry_number, fiscal_period_id, entry_date, reference, description, source_type, source_id)
		 VALUES ($1, $2, $3, $4, $5, $6, 'receipt', $7)
		 RETURNING id`,
		tenantID, entryNumber, periodID, entryDate, req.ReceiptId, "Receipt allocation posting", req.ReceiptId,
	).Scan(&journalID)
	if err != nil {
		return nil, status.Error(codes.Internal, "failed to create journal entry")
	}

	var totalAllocated float64
	for _, alloc := range req.Allocations {
		_, err = tx.ExecContext(ctx,
			`INSERT INTO receipt_allocations (receipt_id, invoice_id, amount_applied, discount_taken, write_off_amount)
			 VALUES ($1, $2, $3, $4, $5)`,
			req.ReceiptId, alloc.InvoiceId, alloc.AmountApplied, alloc.DiscountTaken, alloc.WriteOffAmount)
		if err != nil {
			return nil, status.Error(codes.Internal, "failed to record allocation")
		}
		_, err = tx.ExecContext(ctx,
			`UPDATE customer_invoices SET status = 
			 CASE WHEN total_amount <= (SELECT COALESCE(SUM(amount_applied),0) FROM receipt_allocations WHERE invoice_id = $1) THEN 'Paid' ELSE 'Partially Paid' END
			 WHERE id = $1`,
			alloc.InvoiceId)
		if err != nil {
			return nil, status.Error(codes.Internal, "failed to update invoice status")
		}
		amt, _ := strconv.ParseFloat(alloc.AmountApplied, 64)
		totalAllocated += amt
	}

	// Debit Cash
	_, err = tx.ExecContext(ctx,
		`INSERT INTO journal_entry_lines (journal_entry_id, account_id, debit_amount, credit_amount, description)
		 VALUES ($1, $2, $3, 0, 'Cash receipt')`,
		journalID, cashAccountID, fmt.Sprintf("%.4f", totalAllocated))
	if err != nil {
		return nil, status.Error(codes.Internal, "failed to insert cash debit line")
	}

	// Credit AR
	_, err = tx.ExecContext(ctx,
		`INSERT INTO journal_entry_lines (journal_entry_id, account_id, debit_amount, credit_amount, description)
		 VALUES ($1, $2, 0, $3, 'Payment allocation')`,
		journalID, arAccountID, fmt.Sprintf("%.4f", totalAllocated))
	if err != nil {
		return nil, status.Error(codes.Internal, "failed to insert AR credit line")
	}

	_, err = tx.ExecContext(ctx,
		`UPDATE receipts SET status = 'Fully Allocated', journal_entry_id = $1 WHERE id = $2`, journalID, req.ReceiptId)
	if err != nil {
		return nil, status.Error(codes.Internal, "failed to update receipt status")
	}

	_, err = tx.ExecContext(ctx, `UPDATE journal_entries SET status = 'Posted', posted_at = now() WHERE id = $1`, journalID)
	if err != nil {
		return nil, status.Error(codes.Internal, "failed to mark journal entry posted")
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

	if err := tx.Commit(); err != nil {
		return nil, status.Error(codes.Internal, "failed to commit posting")
	}

	return &financev1.PostReceiptResponse{JournalEntryId: journalID}, nil
}

// ---------- Fiscal Period Management ----------
func (s *FinanceServer) CreateFiscalYear(ctx context.Context, req *financev1.CreateFiscalYearRequest) (*financev1.CreateFiscalYearResponse, error) {
	tenantID := auth.GetTenantID(ctx)
	if tenantID == "" {
		return nil, status.Error(codes.Unauthenticated, "tenant context missing")
	}
	var fy financev1.FiscalYear
	err := s.DB.QueryRowContext(ctx,
		`INSERT INTO fiscal_years (tenant_id, year, start_date, end_date, status)
		 VALUES ($1, $2, $3, $4, 'open')
		 RETURNING id, tenant_id, year, start_date::text, end_date::text, status`,
		tenantID, req.Year, req.StartDate, req.EndDate,
	).Scan(&fy.Id, &fy.TenantId, &fy.Year, &fy.StartDate, &fy.EndDate, &fy.Status)
	if err != nil {
		if pgErr, ok := err.(*pq.Error); ok && pgErr.Code == "23505" {
			return nil, status.Error(codes.AlreadyExists, "fiscal year already exists for this tenant")
		}
		return nil, status.Error(codes.Internal, "failed to create fiscal year")
	}
	return &financev1.CreateFiscalYearResponse{FiscalYear: &fy}, nil
}

func (s *FinanceServer) CreateFiscalPeriod(ctx context.Context, req *financev1.CreateFiscalPeriodRequest) (*financev1.CreateFiscalPeriodResponse, error) {
	tenantID := auth.GetTenantID(ctx)
	if tenantID == "" {
		return nil, status.Error(codes.Unauthenticated, "tenant context missing")
	}
	var fp financev1.FiscalPeriod
	err := s.DB.QueryRowContext(ctx,
		`INSERT INTO fiscal_periods (fiscal_year_id, period_number, start_date, end_date, is_open)
		 VALUES ($1, $2, $3, $4, true)
		 RETURNING id, fiscal_year_id, period_number, start_date::text, end_date::text, is_open`,
		req.FiscalYearId, req.PeriodNumber, req.StartDate, req.EndDate,
	).Scan(&fp.Id, &fp.FiscalYearId, &fp.PeriodNumber, &fp.StartDate, &fp.EndDate, &fp.IsOpen)
	if err != nil {
		if pgErr, ok := err.(*pq.Error); ok && pgErr.Code == "23505" {
			return nil, status.Error(codes.AlreadyExists, "period already exists for this fiscal year")
		}
		return nil, status.Error(codes.Internal, "failed to create fiscal period")
	}
	return &financev1.CreateFiscalPeriodResponse{FiscalPeriod: &fp}, nil
}

func (s *FinanceServer) ClosePeriod(ctx context.Context, req *financev1.ClosePeriodRequest) (*financev1.ClosePeriodResponse, error) {
	tenantID := auth.GetTenantID(ctx)
	if tenantID == "" {
		return nil, status.Error(codes.Unauthenticated, "tenant context missing")
	}
	tag, err := s.DB.ExecContext(ctx,
		`UPDATE fiscal_periods SET is_open = false WHERE id = $1 AND fiscal_year_id IN (SELECT id FROM fiscal_years WHERE tenant_id = $2)`,
		req.PeriodId, tenantID)
	if err != nil {
		return nil, status.Error(codes.Internal, "failed to close period")
	}
	n, _ := tag.RowsAffected()
	if n == 0 {
		return nil, status.Error(codes.NotFound, "period not found or not owned by tenant")
	}
	return &financev1.ClosePeriodResponse{}, nil
}

func (s *FinanceServer) OpenPeriod(ctx context.Context, req *financev1.OpenPeriodRequest) (*financev1.OpenPeriodResponse, error) {
	tenantID := auth.GetTenantID(ctx)
	if tenantID == "" {
		return nil, status.Error(codes.Unauthenticated, "tenant context missing")
	}
	tag, err := s.DB.ExecContext(ctx,
		`UPDATE fiscal_periods SET is_open = true WHERE id = $1 AND fiscal_year_id IN (SELECT id FROM fiscal_years WHERE tenant_id = $2)`,
		req.PeriodId, tenantID)
	if err != nil {
		return nil, status.Error(codes.Internal, "failed to open period")
	}
	n, _ := tag.RowsAffected()
	if n == 0 {
		return nil, status.Error(codes.NotFound, "period not found or not owned by tenant")
	}
	return &financev1.OpenPeriodResponse{}, nil
}

// ---------- Trial Balance ----------
func (s *FinanceServer) GetTrialBalance(ctx context.Context, req *financev1.TrialBalanceRequest) (*financev1.TrialBalanceResponse, error) {
	tenantID := auth.GetTenantID(ctx)
	if tenantID == "" {
		return nil, status.Error(codes.Unauthenticated, "tenant context missing")
	}
	rows, err := s.DB.QueryContext(ctx,
		`SELECT
			coa.id, coa.account_code, coa.account_name,
			COALESCE(ab.opening_balance_debit::text, '0'),
			COALESCE(ab.opening_balance_credit::text, '0'),
			COALESCE(ab.period_debit::text, '0'),
			COALESCE(ab.period_credit::text, '0')
		FROM chart_of_accounts coa
		LEFT JOIN account_balances ab ON coa.id = ab.account_id AND coa.tenant_id = ab.tenant_id AND ab.fiscal_year = (SELECT year FROM fiscal_years WHERE id = $2) AND ab.period_number = $3
		WHERE coa.tenant_id = $1`,
		tenantID, req.FiscalYearId, req.PeriodNumber)
	if err != nil {
		return nil, status.Error(codes.Internal, "failed to query trial balance")
	}
	defer rows.Close()
	var lines []*financev1.TrialBalanceLine
	totalDebit := new(big.Rat)
	totalCredit := new(big.Rat)
	for rows.Next() {
		var l financev1.TrialBalanceLine
		var openDr, openCr, perDr, perCr string
		rows.Scan(&l.AccountId, &l.AccountCode, &l.AccountName, &openDr, &openCr, &perDr, &perCr)
		l.OpeningDebit, l.OpeningCredit, l.PeriodDebit, l.PeriodCredit = openDr, openCr, perDr, perCr

		openDrRat, _ := new(big.Rat).SetString(openDr)
		openCrRat, _ := new(big.Rat).SetString(openCr)
		perDrRat, _ := new(big.Rat).SetString(perDr)
		perCrRat, _ := new(big.Rat).SetString(perCr)

		closingDr := new(big.Rat).Add(openDrRat, perDrRat)
		closingCr := new(big.Rat).Add(openCrRat, perCrRat)
		l.ClosingDebit = ratToDecimalString(closingDr)
		l.ClosingCredit = ratToDecimalString(closingCr)

		totalDebit.Add(totalDebit, closingDr)
		totalCredit.Add(totalCredit, closingCr)

		lines = append(lines, &l)
	}
	return &financev1.TrialBalanceResponse{
		Lines:      lines,
		TotalDebit:  ratToDecimalString(totalDebit),
		TotalCredit: ratToDecimalString(totalCredit),
	}, nil
}

func ratToDecimalString(r *big.Rat) string {
	f, _ := new(big.Float).SetRat(r).Float64()
	return strconv.FormatFloat(f, 'f', 4, 64)
}

// ---------- Aged Reports ----------
func (s *FinanceServer) GetAgedReceivables(ctx context.Context, req *financev1.AgedReceivablesRequest) (*financev1.AgedReceivablesResponse, error) {
	tenantID := auth.GetTenantID(ctx)
	if tenantID == "" {
		return nil, status.Error(codes.Unauthenticated, "tenant context missing")
	}

	asOfDate := time.Now().Format("2006-01-02")
	if req.AsOfDate != "" {
		asOfDate = req.AsOfDate
	}

	buckets := req.BucketDays
	if len(buckets) != 3 {
		buckets = []int32{30, 60, 90}
	}

	query := fmt.Sprintf(`
		SELECT
			c.id, c.customer_code, c.customer_name,
			COALESCE(SUM(ci.total_amount - COALESCE(alloc_received.total_allocated, 0)), 0) AS total_outstanding,
			COALESCE(SUM(CASE WHEN (ci.due_date::date - $2::date) BETWEEN 0 AND %d THEN ci.total_amount - COALESCE(alloc_received.total_allocated, 0) ELSE 0 END), 0) AS bucket1,
			COALESCE(SUM(CASE WHEN (ci.due_date::date - $2::date) BETWEEN %d+1 AND %d THEN ci.total_amount - COALESCE(alloc_received.total_allocated, 0) ELSE 0 END), 0) AS bucket2,
			COALESCE(SUM(CASE WHEN (ci.due_date::date - $2::date) BETWEEN %d+1 AND %d THEN ci.total_amount - COALESCE(alloc_received.total_allocated, 0) ELSE 0 END), 0) AS bucket3,
			COALESCE(SUM(CASE WHEN (ci.due_date::date - $2::date) > %d THEN ci.total_amount - COALESCE(alloc_received.total_allocated, 0) ELSE 0 END), 0) AS bucket4
		FROM customers c
		INNER JOIN customer_invoices ci ON c.id = ci.customer_id
		LEFT JOIN LATERAL (
			SELECT SUM(ra.amount_applied) AS total_allocated
			FROM receipt_allocations ra
			INNER JOIN receipts r ON ra.receipt_id = r.id
			WHERE ra.invoice_id = ci.id
		) alloc_received ON true
		WHERE c.tenant_id = $1
			AND ci.status IN ('Sent', 'Partially Paid', 'Overdue')
		GROUP BY c.id, c.customer_code, c.customer_name
		ORDER BY c.customer_code
	`, buckets[0], buckets[0], buckets[1], buckets[1], buckets[2], buckets[2])

	rows, err := s.DB.QueryContext(ctx, query, tenantID, asOfDate)
	if err != nil {
		log.Printf("GetAgedReceivables query error: %v", err)
		return nil, status.Error(codes.Internal, "failed to query aged receivables")
	}
	defer rows.Close()

	var lines []*financev1.AgedReceivablesLine
	total := new(big.Rat)
	for rows.Next() {
		var l financev1.AgedReceivablesLine
		var outstand, b1, b2, b3, b4 string
		rows.Scan(&l.CustomerId, &l.CustomerCode, &l.CustomerName, &outstand, &b1, &b2, &b3, &b4)
		l.TotalOutstanding = outstand
		l.Bucket_1Amount = b1
		l.Bucket_2Amount = b2
		l.Bucket_3Amount = b3
		l.Bucket_4Amount = b4

		ratOutstanding, _ := new(big.Rat).SetString(outstand)
		total.Add(total, ratOutstanding)

		lines = append(lines, &l)
	}

	return &financev1.AgedReceivablesResponse{
		Lines:          lines,
		TotalOutstanding: ratToDecimalString(total),
	}, nil
}

func (s *FinanceServer) GetAgedPayables(ctx context.Context, req *financev1.AgedPayablesRequest) (*financev1.AgedPayablesResponse, error) {
	tenantID := auth.GetTenantID(ctx)
	if tenantID == "" {
		return nil, status.Error(codes.Unauthenticated, "tenant context missing")
	}

	asOfDate := time.Now().Format("2006-01-02")
	if req.AsOfDate != "" {
		asOfDate = req.AsOfDate
	}

	buckets := req.BucketDays
	if len(buckets) != 3 {
		buckets = []int32{30, 60, 90}
	}

	query := fmt.Sprintf(`
		SELECT
			s.id, s.supplier_code, s.supplier_name,
			COALESCE(SUM(si.total_amount - COALESCE(alloc_paid.total_paid, 0)), 0) AS total_outstanding,
			COALESCE(SUM(CASE WHEN (si.due_date::date - $2::date) BETWEEN 0 AND %d THEN si.total_amount - COALESCE(alloc_paid.total_paid, 0) ELSE 0 END), 0) AS bucket1,
			COALESCE(SUM(CASE WHEN (si.due_date::date - $2::date) BETWEEN %d+1 AND %d THEN si.total_amount - COALESCE(alloc_paid.total_paid, 0) ELSE 0 END), 0) AS bucket2,
			COALESCE(SUM(CASE WHEN (si.due_date::date - $2::date) BETWEEN %d+1 AND %d THEN si.total_amount - COALESCE(alloc_paid.total_paid, 0) ELSE 0 END), 0) AS bucket3,
			COALESCE(SUM(CASE WHEN (si.due_date::date - $2::date) > %d THEN si.total_amount - COALESCE(alloc_paid.total_paid, 0) ELSE 0 END), 0) AS bucket4
		FROM suppliers s
		INNER JOIN supplier_invoices si ON s.id = si.supplier_id
		LEFT JOIN LATERAL (
			SELECT 0 AS total_paid
		) alloc_paid ON true
		WHERE s.tenant_id = $1
			AND si.status IN ('Approved', 'Partially Paid')
		GROUP BY s.id, s.supplier_code, s.supplier_name
		ORDER BY s.supplier_code
	`, buckets[0], buckets[0], buckets[1], buckets[1], buckets[2], buckets[2])

	rows, err := s.DB.QueryContext(ctx, query, tenantID, asOfDate)
	if err != nil {
		log.Printf("GetAgedPayables query error: %v", err)
		return nil, status.Error(codes.Internal, "failed to query aged payables")
	}
	defer rows.Close()

	var lines []*financev1.AgedPayablesLine
	total := new(big.Rat)
	for rows.Next() {
		var l financev1.AgedPayablesLine
		var outstand, b1, b2, b3, b4 string
		rows.Scan(&l.SupplierId, &l.SupplierCode, &l.SupplierName, &outstand, &b1, &b2, &b3, &b4)
		l.TotalOutstanding = outstand
		l.Bucket_1Amount = b1
		l.Bucket_2Amount = b2
		l.Bucket_3Amount = b3
		l.Bucket_4Amount = b4

		ratOutstanding, _ := new(big.Rat).SetString(outstand)
		total.Add(total, ratOutstanding)

		lines = append(lines, &l)
	}

	return &financev1.AgedPayablesResponse{
		Lines:          lines,
		TotalOutstanding: ratToDecimalString(total),
	}, nil
}

// ---------- Tax Engine ----------
func (s *FinanceServer) CreateTaxCode(ctx context.Context, req *financev1.CreateTaxCodeRequest) (*financev1.CreateTaxCodeResponse, error) {
	tenantID := auth.GetTenantID(ctx)
	if tenantID == "" {
		return nil, status.Error(codes.Unauthenticated, "tenant context missing")
	}
	var t financev1.TaxCode
	err := s.DB.QueryRowContext(ctx,
		`INSERT INTO tax_codes (tenant_id, tax_code, description, tax_rate, tax_account_id, is_recoverable)
		 VALUES ($1, $2, $3, $4, $5, $6)
		 RETURNING id, tenant_id, tax_code, COALESCE(description, ''), tax_rate::text, tax_account_id, is_recoverable`,
		tenantID, req.TaxCode, req.Description, req.TaxRate, req.TaxAccountId, req.IsRecoverable,
	).Scan(&t.Id, &t.TenantId, &t.TaxCode, &t.Description, &t.TaxRate, &t.TaxAccountId, &t.IsRecoverable)
	if err != nil {
		if pgErr, ok := err.(*pq.Error); ok && pgErr.Code == "23505" {
			return nil, status.Error(codes.AlreadyExists, "tax code already exists")
		}
		return nil, status.Error(codes.Internal, "failed to create tax code")
	}
	return &financev1.CreateTaxCodeResponse{TaxCode: &t}, nil
}

func (s *FinanceServer) ListTaxCodes(ctx context.Context, req *financev1.ListTaxCodesRequest) (*financev1.ListTaxCodesResponse, error) {
	tenantID := auth.GetTenantID(ctx)
	if tenantID == "" {
		return nil, status.Error(codes.Unauthenticated, "tenant context missing")
	}
	rows, err := s.DB.QueryContext(ctx,
		`SELECT id, tenant_id, tax_code, COALESCE(description, ''), tax_rate::text, tax_account_id, is_recoverable
		 FROM tax_codes WHERE tenant_id = $1`, tenantID)
	if err != nil {
		return nil, status.Error(codes.Internal, "failed to list tax codes")
	}
	defer rows.Close()
	var codes []*financev1.TaxCode
	for rows.Next() {
		var t financev1.TaxCode
		rows.Scan(&t.Id, &t.TenantId, &t.TaxCode, &t.Description, &t.TaxRate, &t.TaxAccountId, &t.IsRecoverable)
		codes = append(codes, &t)
	}
	return &financev1.ListTaxCodesResponse{TaxCodes: codes}, nil
}

func (s *FinanceServer) GetTaxTransactions(ctx context.Context, req *financev1.GetTaxTransactionsRequest) (*financev1.GetTaxTransactionsResponse, error) {
	tenantID := auth.GetTenantID(ctx)
	if tenantID == "" {
		return nil, status.Error(codes.Unauthenticated, "tenant context missing")
	}
	query := `SELECT id, tax_code_id, transaction_type, base_amount::text, tax_amount::text, source_document_id::text, posted_at::text
		 FROM tax_transactions WHERE tenant_id = $1`
	args := []interface{}{tenantID}
	if req.StartDate != "" {
		query += " AND posted_at >= $2"
		args = append(args, req.StartDate)
	}
	if req.EndDate != "" {
		query += " AND posted_at <= $" + strconv.Itoa(len(args)+1)
		args = append(args, req.EndDate)
	}
	rows, err := s.DB.QueryContext(ctx, query, args...)
	if err != nil {
		return nil, status.Error(codes.Internal, "failed to query tax transactions")
	}
	defer rows.Close()
	var txs []*financev1.TaxTransaction
	totalBase := new(big.Rat)
	totalTax := new(big.Rat)
	for rows.Next() {
		var t financev1.TaxTransaction
		var baseAmt, taxAmt string
		rows.Scan(&t.Id, &t.TaxCodeId, &t.TransactionType, &baseAmt, &taxAmt, &t.SourceDocumentId, &t.PostedAt)
		t.BaseAmount = baseAmt
		t.TaxAmount = taxAmt
		b, _ := new(big.Rat).SetString(baseAmt)
		tx, _ := new(big.Rat).SetString(taxAmt)
		totalBase.Add(totalBase, b)
		totalTax.Add(totalTax, tx)
		txs = append(txs, &t)
	}
	return &financev1.GetTaxTransactionsResponse{
		Transactions:   txs,
		TotalBaseAmount: ratToDecimalString(totalBase),
		TotalTaxAmount:  ratToDecimalString(totalTax),
	}, nil
}
