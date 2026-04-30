package handler

import (
	"context"
	"database/sql"
	"encoding/json"
	"fmt"
	"log"
	"math/big"
	"strconv"
	"time"

	"github.com/innowebix/pkg/auth"
	financev1 "github.com/innowebix/pkg/pb/finance/v1"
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
	s.setAuditUser(ctx)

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
	s.setAuditUser(ctx)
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
	s.setAuditUser(ctx)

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
	s.setAuditUser(ctx)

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
	if err := s.checkWorkflowApproved(ctx, tenantID, req.EntryId, "journal_entry"); err != nil {
		return nil, err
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

	s.logAudit(ctx, tx, "journal_entry", req.EntryId, "POSTED", nil, nil)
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
	s.setAuditUser(ctx)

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
	s.setAuditUser(ctx)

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
	s.setAuditUser(ctx)

	tx, err := s.DB.BeginTx(ctx, nil)
	if err != nil {
		return nil, status.Error(codes.Internal, "failed to begin transaction")
	}
	defer tx.Rollback()

	total := interface{}(nil)
	taxAmt := interface{}(nil)
	if req.TotalAmount != "" {
		total = req.TotalAmount
	}
	if req.TaxAmount != "" {
		taxAmt = req.TaxAmount
	}

	var invoiceID string
	err = tx.QueryRowContext(ctx,
		`INSERT INTO supplier_invoices (tenant_id, supplier_id, invoice_number, invoice_date, due_date, total_amount, tax_amount, currency_code)
		 VALUES ($1, $2, $3, $4, $5, $6, $7, $8)
		 RETURNING id`,
		tenantID, req.SupplierId, req.InvoiceNumber, req.InvoiceDate, req.DueDate,
		total, taxAmt, req.CurrencyCode,
	).Scan(&invoiceID)
	if err != nil {
		return nil, status.Error(codes.Internal, "failed to create invoice header")
	}

	for _, line := range req.Lines {
		qty := interface{}(nil)
		uprice := interface{}(nil)
		trate := interface{}(nil)
		if line.Quantity != "" {
			qty = line.Quantity
		}
		if line.UnitPrice != "" {
			uprice = line.UnitPrice
		}
		if line.TaxRate != "" {
			trate = line.TaxRate
		}
		_, err := tx.ExecContext(ctx,
			`INSERT INTO supplier_invoice_lines (invoice_id, account_id, description, quantity, unit_price, tax_rate)
			 VALUES ($1, $2, $3, $4, $5, $6)`,
			invoiceID, line.AccountId, line.Description, qty, uprice, trate,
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
	s.setAuditUser(ctx)
	tx, err := s.DB.BeginTx(ctx, nil)
	if err != nil {
		return nil, status.Error(codes.Internal, "failed to begin transaction")
	}
	defer tx.Rollback()
	
	var supplierID, invStatus, totalAmountStr string
	err = tx.QueryRowContext(ctx,
		`SELECT supplier_id, status, COALESCE(total_amount::text,'0') FROM supplier_invoices
		 WHERE id = $1 AND tenant_id = $2 FOR UPDATE`,
		req.InvoiceId, tenantID).Scan(&supplierID, &invStatus, &totalAmountStr)
	if err != nil {
		return nil, status.Error(codes.NotFound, "invoice not found")
	}
	if err := s.checkWorkflowApproved(ctx, tenantID, req.InvoiceId, "supplier_invoice"); err != nil {
		return nil, err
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
	var netAmountStr string
	err = tx.QueryRowContext(ctx,
		`SELECT COALESCE(SUM(COALESCE(quantity,0) * COALESCE(unit_price,0)), 0)::text
		 FROM supplier_invoice_lines
		 WHERE invoice_id = $1`, req.InvoiceId).Scan(&netAmountStr)
	if err != nil {
		netAmountStr = "0"
	}
	
	netRat, _ := new(big.Rat).SetString(netAmountStr)
	taxInfos, _ := s.determineTax(ctx, tenantID)
	
	// --- CALL CASCADING TAX HERE ---
	computedLines, totalTaxRat := s.computeCascadingTax(netRat, taxInfos)
	
	taxLines := make([]struct {
		accountID string
		amount    string
	}, 0)
	
	for i, cl := range computedLines {
		var taxDebitAccountID string
		if taxInfos[i].IsRecoverable {
			_ = tx.QueryRowContext(ctx,
				`SELECT id FROM chart_of_accounts WHERE tenant_id = $1 AND account_code = '1110' LIMIT 1`,
				tenantID).Scan(&taxDebitAccountID)
		}
		if taxDebitAccountID == "" {
			taxDebitAccountID = cl.AccountID
		}
		taxLines = append(taxLines, struct {
			accountID string
			amount    string
		}{taxDebitAccountID, ratToDecimalString(cl.Amount)})
	}
	
	grossRat := new(big.Rat).Add(netRat, totalTaxRat)
	grossAmount := ratToDecimalString(grossRat)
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
		journalID, apAccountID, grossAmount)
	if err != nil {
		return nil, status.Error(codes.Internal, "failed to insert AP credit line")
	}
	// Debit expense lines
	_, err = tx.ExecContext(ctx,
		`INSERT INTO journal_entry_lines (journal_entry_id, account_id, debit_amount, credit_amount, description)
		 SELECT $1, sil.account_id, (COALESCE(sil.quantity,0) * COALESCE(sil.unit_price,0)), 0, sil.description
		 FROM supplier_invoice_lines sil
		 WHERE sil.invoice_id = $2`,
		journalID, req.InvoiceId)
	if err != nil {
		return nil, status.Error(codes.Internal, "failed to insert expense debit lines")
	}
	// Debit tax lines (multitax)
	for _, tl := range taxLines {
		_, _ = tx.ExecContext(ctx,
			`INSERT INTO journal_entry_lines (journal_entry_id, account_id, debit_amount, credit_amount, description)
			 VALUES ($1, $2, $3, 0, 'Input tax')`,
			journalID, tl.accountID, tl.amount)
	}
	// Balance check
	var dr, cr string
	_ = tx.QueryRowContext(ctx,
		`SELECT SUM(debit_amount)::text, SUM(credit_amount)::text FROM journal_entry_lines WHERE journal_entry_id = $1`,
		journalID).Scan(&dr, &cr)
	drRat, _ := new(big.Rat).SetString(dr)
	crRat, _ := new(big.Rat).SetString(cr)
	if drRat.Cmp(crRat) != 0 {
		return nil, status.Error(codes.InvalidArgument, "journal entry unbalanced")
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
	s.logAudit(ctx, tx, "supplier_invoice", req.InvoiceId, "APPROVED", nil, nil)
	if err := tx.Commit(); err != nil {
		return nil, status.Error(codes.Internal, "failed to commit posting")
	}
	s.notifyEvent(ctx, "invoice_approved", "supplier_invoice", req.InvoiceId, map[string]string{"invoice_id": req.InvoiceId, "status": "Approved"})
	return &financev1.PostSupplierInvoiceResponse{JournalEntryId: journalID}, nil
}

// ---------- Customers ----------
func (s *FinanceServer) CreateCustomer(ctx context.Context, req *financev1.CreateCustomerRequest) (*financev1.CreateCustomerResponse, error) {
	tenantID := auth.GetTenantID(ctx)
	if tenantID == "" {
		return nil, status.Error(codes.Unauthenticated, "tenant context missing")
	}
	s.setAuditUser(ctx)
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
	s.setAuditUser(ctx)

	// Credit limit check
	var creditLimit, currentExposure float64
	_ = s.DB.QueryRowContext(ctx, 
		`SELECT COALESCE(credit_limit, 0) FROM customers WHERE id = $1 AND tenant_id = $2`,
		req.CustomerId, tenantID).Scan(&creditLimit)
	_ = s.DB.QueryRowContext(ctx,
		`SELECT COALESCE(SUM(total_amount), 0) FROM customer_invoices 
		 WHERE customer_id = $1 AND status IN ('Sent', 'Partially Paid') AND tenant_id = $2`,
		req.CustomerId, tenantID).Scan(&currentExposure)
	
	totalAmt, _ := strconv.ParseFloat(req.TotalAmount, 64)
	if creditLimit > 0 && (currentExposure + totalAmt) > creditLimit {
		return nil, status.Error(codes.FailedPrecondition, 
			fmt.Sprintf("credit limit of %.2f exceeded for customer (limit: %.2f, current exposure: %.2f)", 
			creditLimit, creditLimit, currentExposure))
	}

	tx, err := s.DB.BeginTx(ctx, nil)
	if err != nil {
		return nil, status.Error(codes.Internal, "failed to begin transaction")
	}
	defer tx.Rollback()

	total := interface{}(nil)
	taxAmt := interface{}(nil)
	if req.TotalAmount != "" {
		total = req.TotalAmount
	}
	if req.TaxAmount != "" {
		taxAmt = req.TaxAmount
	}

	var invoiceID string
	err = tx.QueryRowContext(ctx,
		`INSERT INTO customer_invoices (tenant_id, customer_id, invoice_number, invoice_date, due_date, total_amount, tax_amount, currency_code)
		 VALUES ($1, $2, $3, $4, $5, $6, $7, $8)
		 RETURNING id`,
		tenantID, req.CustomerId, req.InvoiceNumber, req.InvoiceDate, req.DueDate,
		total, taxAmt, req.CurrencyCode,
	).Scan(&invoiceID)
	if err != nil {
		return nil, status.Error(codes.Internal, "failed to create invoice header")
	}
	for _, line := range req.Lines {
		qty := interface{}(nil)
		uprice := interface{}(nil)
		trate := interface{}(nil)
		if line.Quantity != "" {
			qty = line.Quantity
		}
		if line.UnitPrice != "" {
			uprice = line.UnitPrice
		}
		if line.TaxRate != "" {
			trate = line.TaxRate
		}
		_, err := tx.ExecContext(ctx,
			`INSERT INTO customer_invoice_lines (invoice_id, account_id, description, quantity, unit_price, tax_rate)
			 VALUES ($1, $2, $3, $4, $5, $6)`,
			invoiceID, line.AccountId, line.Description, qty, uprice, trate,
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
	s.setAuditUser(ctx)
	tx, err := s.DB.BeginTx(ctx, nil)
	if err != nil {
		return nil, status.Error(codes.Internal, "failed to begin transaction")
	}
	defer tx.Rollback()
	
	var customerID, invStatus, totalAmountStr string
	err = tx.QueryRowContext(ctx,
		`SELECT customer_id, status, COALESCE(total_amount::text,'0') FROM customer_invoices
		 WHERE id = $1 AND tenant_id = $2 FOR UPDATE`,
		req.InvoiceId, tenantID).Scan(&customerID, &invStatus, &totalAmountStr)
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
		return nil, status.Error(codes.FailedPrecondition, "no AR control account found")
	}
	_, err = tx.ExecContext(ctx,
		`UPDATE customer_invoices SET status = 'Sent', updated_at = now() WHERE id = $1`, req.InvoiceId)
	if err != nil {
		return nil, status.Error(codes.Internal, "failed to update invoice status")
	}
	var netAmountStr string
	err = tx.QueryRowContext(ctx,
		`SELECT COALESCE(SUM(COALESCE(quantity,0) * COALESCE(unit_price,0)), 0)::text
		 FROM customer_invoice_lines
		 WHERE invoice_id = $1`, req.InvoiceId).Scan(&netAmountStr)
	if err != nil {
		netAmountStr = "0"
	}
	
	netRat, _ := new(big.Rat).SetString(netAmountStr)
	taxInfos, _ := s.determineTax(ctx, tenantID)
	
	// --- CALL CASCADING TAX HERE ---
	computedLines, totalTaxRat := s.computeCascadingTax(netRat, taxInfos)
	
	taxLines := make([]struct {
		accountID string
		amount    string
	}, 0)
	
	for _, cl := range computedLines {
		taxLines = append(taxLines, struct {
			accountID string
			amount    string
		}{cl.AccountID, ratToDecimalString(cl.Amount)})
	}
	
	grossRat := new(big.Rat).Add(netRat, totalTaxRat)
	grossAmount := ratToDecimalString(grossRat)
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
		journalID, arAccountID, grossAmount)
	if err != nil {
		return nil, status.Error(codes.Internal, "failed to insert AR debit line")
	}
	// Credit revenue lines
	_, err = tx.ExecContext(ctx,
		`INSERT INTO journal_entry_lines (journal_entry_id, account_id, debit_amount, credit_amount, description)
		 SELECT $1, cil.account_id, 0, (COALESCE(cil.quantity,0) * COALESCE(cil.unit_price,0)), cil.description
		 FROM customer_invoice_lines cil
		 WHERE cil.invoice_id = $2`,
		journalID, req.InvoiceId)
	if err != nil {
		return nil, status.Error(codes.Internal, "failed to insert revenue credit lines")
	}
	// Credit tax payable (multitax)
	for _, tl := range taxLines {
		_, _ = tx.ExecContext(ctx,
			`INSERT INTO journal_entry_lines (journal_entry_id, account_id, debit_amount, credit_amount, description)
			 VALUES ($1, $2, 0, $3, 'Output tax')`,
			journalID, tl.accountID, tl.amount)
	}
	// Balance check
	var dr, cr string
	_ = tx.QueryRowContext(ctx,
		`SELECT SUM(debit_amount)::text, SUM(credit_amount)::text FROM journal_entry_lines WHERE journal_entry_id = $1`,
		journalID).Scan(&dr, &cr)
	drRat, _ := new(big.Rat).SetString(dr)
	crRat, _ := new(big.Rat).SetString(cr)
	if drRat.Cmp(crRat) != 0 {
		return nil, status.Error(codes.InvalidArgument, "journal entry unbalanced")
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
	s.logAudit(ctx, tx, "customer_invoice", req.InvoiceId, "SENT", nil, nil)
	if err := tx.Commit(); err != nil {
		return nil, status.Error(codes.Internal, "failed to commit posting")
	}
	s.notifyEvent(ctx, "invoice_sent", "customer_invoice", req.InvoiceId, map[string]string{"invoice_id": req.InvoiceId, "status": "Sent"})
	return &financev1.PostCustomerInvoiceResponse{JournalEntryId: journalID}, nil
}

// ---------- Receipts ----------
func (s *FinanceServer) CreateReceipt(ctx context.Context, req *financev1.CreateReceiptRequest) (*financev1.CreateReceiptResponse, error) {
	tenantID := auth.GetTenantID(ctx)
	if tenantID == "" {
		return nil, status.Error(codes.Unauthenticated, "tenant context missing")
	}
	s.setAuditUser(ctx)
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

	s.setAuditUser(ctx)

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

	if err := s.checkWorkflowApproved(ctx, tenantID, req.ReceiptId, "receipt"); err != nil {
		return nil, err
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

	receiptDateStr := ""
	_ = tx.QueryRowContext(ctx, `SELECT receipt_date::text FROM receipts WHERE id = $1`, req.ReceiptId).Scan(&receiptDateStr)  // from the request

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
	totalDiscount := 0.0

	for _, alloc := range req.Allocations {
		// --- Early payment discount calculation ---
		var discountRate float64
		var discountDays int
		_ = tx.QueryRowContext(ctx, `
			SELECT COALESCE(pt.discount_percent,0), COALESCE(pt.discount_days,0)
			FROM customer_invoices ci
			LEFT JOIN payment_terms pt ON ci.payment_term_id = pt.id
			WHERE ci.id = $1`, alloc.InvoiceId).Scan(&discountRate, &discountDays)

		appliedAmt, _ := strconv.ParseFloat(alloc.AmountApplied, 64)
		discountTaken := 0.0

		if discountRate > 0 && discountDays > 0 && receiptDateStr != "" {
			var invDateStr string
			_ = tx.QueryRowContext(ctx, `SELECT invoice_date::text FROM customer_invoices WHERE id = $1`, alloc.InvoiceId).Scan(&invDateStr)
			invDate, e1 := time.Parse("2006-01-02", invDateStr)
			receiptDate, e2 := time.Parse("2006-01-02", receiptDateStr)
			if e1 == nil && e2 == nil {
				daysDiff := int(receiptDate.Sub(invDate).Hours() / 24)
				if daysDiff <= discountDays {
					discountTaken = (appliedAmt * discountRate) / 100.0
					appliedAmt = appliedAmt - discountTaken
				}
			}
		}

		alloc.DiscountTaken = fmt.Sprintf("%.4f", discountTaken)
		alloc.AmountApplied = fmt.Sprintf("%.4f", appliedAmt)

		_, err = tx.ExecContext(ctx,
			`INSERT INTO receipt_allocations (receipt_id, invoice_id, amount_applied, discount_taken, write_off_amount)
			 VALUES ($1, $2, $3, $4, $5)`,
			req.ReceiptId, alloc.InvoiceId, alloc.AmountApplied, alloc.DiscountTaken, alloc.WriteOffAmount)
		if err != nil {
			log.Printf("Allocation insert error: %v", err)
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

		totalAllocated += appliedAmt
		totalDiscount += discountTaken
	}

	// Debit Cash for the net amount received (totalAllocated)
	_, err = tx.ExecContext(ctx,
		`INSERT INTO journal_entry_lines (journal_entry_id, account_id, debit_amount, credit_amount, description)
		 VALUES ($1, $2, $3, 0, 'Cash receipt')`,
		journalID, cashAccountID, fmt.Sprintf("%.4f", totalAllocated))
	if err != nil {
		return nil, status.Error(codes.Internal, "failed to insert cash debit line")
	}

	// Credit AR for the gross invoice amount (totalAllocated + totalDiscount)
	grossAmount := totalAllocated + totalDiscount
	_, err = tx.ExecContext(ctx,
		`INSERT INTO journal_entry_lines (journal_entry_id, account_id, debit_amount, credit_amount, description)
		 VALUES ($1, $2, 0, $3, 'Payment allocation')`,
		journalID, arAccountID, fmt.Sprintf("%.4f", grossAmount))
	if err != nil {
		return nil, status.Error(codes.Internal, "failed to insert AR credit line")
	}

	// If there's a discount, create a debit line for Sales Discount (contra‑revenue)
	if totalDiscount > 0 {
		var discountAcctID string
		_ = tx.QueryRowContext(ctx,
			`SELECT id FROM chart_of_accounts WHERE tenant_id = $1 AND account_name ILIKE '%sales discount%' LIMIT 1`,
			tenantID).Scan(&discountAcctID)
		if discountAcctID == "" {
			// Create the account automatically
			_ = tx.QueryRowContext(ctx,
				`INSERT INTO chart_of_accounts (tenant_id, account_code, account_name, account_type, normal_balance)
				 VALUES ($1, '4010', 'Sales Discounts', 'Revenue', 'Debit')
				 RETURNING id`, tenantID).Scan(&discountAcctID)
		}
		_, _ = tx.ExecContext(ctx,
			`INSERT INTO journal_entry_lines (journal_entry_id, account_id, debit_amount, credit_amount, description)
			 VALUES ($1, $2, $3, 0, 'Early payment discount')`,
			journalID, discountAcctID, fmt.Sprintf("%.4f", totalDiscount))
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

	s.publishEvent(tx, journalID, "Receipt", "finance.receipt.posted", map[string]interface{}{"receipt_id": req.ReceiptId, "journal_id": journalID})

	s.notifyEvent(ctx, "payment_received", "receipt", req.ReceiptId, map[string]string{"receipt_id": req.ReceiptId, "status": "Allocated"})
	return &financev1.PostReceiptResponse{JournalEntryId: journalID}, nil
}

// ---------- Fiscal Period Management ----------
func (s *FinanceServer) CreateFiscalYear(ctx context.Context, req *financev1.CreateFiscalYearRequest) (*financev1.CreateFiscalYearResponse, error) {
	tenantID := auth.GetTenantID(ctx)
	if tenantID == "" {
		return nil, status.Error(codes.Unauthenticated, "tenant context missing")
	}
	s.setAuditUser(ctx)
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
	s.setAuditUser(ctx)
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
	s.setAuditUser(ctx)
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
	s.setAuditUser(ctx)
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
	s.setAuditUser(ctx)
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
	s.setAuditUser(ctx)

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
	s.setAuditUser(ctx)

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
			SELECT COALESCE(SUM(pbl.amount_paid), 0) AS total_paid
			FROM payment_batch_lines pbl
			JOIN payment_batches pb ON pbl.batch_id = pb.id
			WHERE pbl.invoice_id = si.id AND pb.status = 'Processed'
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

// setAuditUser sets the PostgreSQL session variable for audit triggers
func (s *FinanceServer) setAuditUser(ctx context.Context) {
	userID := auth.GetUserID(ctx)
	if userID != "" {
		s.DB.ExecContext(ctx, fmt.Sprintf("SET app.current_user_id = '%s'", userID))
	}
}

// checkWorkflowApproved ensures all workflow tasks for an entity are completed
func (s *FinanceServer) checkWorkflowApproved(ctx context.Context, tenantID, entityID, entityType string) error {
	var pending int
	err := s.DB.QueryRowContext(ctx, `
		SELECT COUNT(*) FROM workflow_tasks wt
		JOIN workflow_instances wi ON wt.instance_id = wi.id
		WHERE wi.tenant_id = $1 AND wi.entity_type = $2 AND wi.entity_id = $3
		  AND wt.status != 'completed'
	`, tenantID, entityType, entityID).Scan(&pending)
	if err != nil {
		return status.Error(codes.Internal, "failed to check workflow")
	}
	if pending > 0 {
		return status.Error(codes.FailedPrecondition, "pending workflow approvals exist")
	}
	return nil
}

// publishEvent writes an outbox record for CDC
func (s *FinanceServer) publishEvent(tx *sql.Tx, aggregateID string, aggregateType, eventType string, payload map[string]interface{}) error {
	payloadJSON, _ := json.Marshal(payload)
	_, err := tx.ExecContext(context.Background(),
		`INSERT INTO outbox (aggregate_id, aggregate_type, event_type, payload)
		 VALUES ($1, $2, $3, $4)`,
		aggregateID, aggregateType, eventType, payloadJSON)
	return err
}

// logAudit inserts an explicit audit trail entry with the authenticated user.
func (s *FinanceServer) logAudit(ctx context.Context, tx *sql.Tx, entityType string, entityID string, action string, oldValue, newValue interface{}) {
	userID := auth.GetUserID(ctx)
	if userID == "" {
		userID = "00000000-0000-0000-0000-000000000000" // system fallback
	}
	newJSON := "{}"
	if newValue != nil {
		if b, err := json.Marshal(newValue); err == nil {
			newJSON = string(b)
		}
	}
	oldJSON := "{}"
	if oldValue != nil {
		if b, err := json.Marshal(oldValue); err == nil {
			oldJSON = string(b)
		}
	}
	_, _ = tx.ExecContext(ctx,
		`INSERT INTO audit_log (tenant_id, entity_type, entity_id, action, changed_by, old_value, new_value, occurred_at)
		 VALUES ($1, $2, $3, $4, $5, $6::jsonb, $7::jsonb, now())`,
		auth.GetTenantID(ctx), entityType, entityID, action, userID, oldJSON, newJSON)
}
