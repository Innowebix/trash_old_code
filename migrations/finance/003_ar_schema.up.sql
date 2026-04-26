CREATE TABLE customers (
    id UUID PRIMARY KEY DEFAULT gen_random_uuid(),
    tenant_id UUID NOT NULL,
    customer_code VARCHAR(50) NOT NULL,
    customer_name VARCHAR(255) NOT NULL,
    payment_terms_id UUID,
    tax_id VARCHAR(50),
    currency_code VARCHAR(3) NOT NULL DEFAULT 'USD',
    status VARCHAR(20) NOT NULL DEFAULT 'active' CHECK (status IN ('active','inactive','blocked')),
    version INT NOT NULL DEFAULT 1,
    created_at TIMESTAMPTZ NOT NULL DEFAULT now(),
    updated_at TIMESTAMPTZ NOT NULL DEFAULT now(),
    UNIQUE(tenant_id, customer_code)
);

CREATE TABLE customer_invoices (
    id UUID PRIMARY KEY DEFAULT gen_random_uuid(),
    tenant_id UUID NOT NULL,
    customer_id UUID NOT NULL REFERENCES customers(id),
    invoice_number VARCHAR(100) NOT NULL,
    invoice_date DATE NOT NULL,
    due_date DATE NOT NULL,
    total_amount NUMERIC(19,4) NOT NULL,
    tax_amount NUMERIC(19,4) NOT NULL DEFAULT 0,
    currency_code VARCHAR(3) NOT NULL DEFAULT 'USD',
    original_exchange_rate NUMERIC(19,8),
    status VARCHAR(20) NOT NULL DEFAULT 'Draft' CHECK (status IN ('Draft','Sent','Partially Paid','Paid','Overdue','Written Off')),
    payment_terms_id UUID,
    journal_entry_id UUID,
    version INT NOT NULL DEFAULT 1,
    created_at TIMESTAMPTZ NOT NULL DEFAULT now(),
    updated_at TIMESTAMPTZ NOT NULL DEFAULT now(),
    UNIQUE(tenant_id, customer_id, invoice_number)
);

CREATE TABLE customer_invoice_lines (
    id UUID PRIMARY KEY DEFAULT gen_random_uuid(),
    invoice_id UUID NOT NULL REFERENCES customer_invoices(id) ON DELETE CASCADE,
    item_id UUID,
    description TEXT NOT NULL,
    quantity NUMERIC(19,4) NOT NULL,
    unit_price NUMERIC(19,4) NOT NULL,
    tax_rate NUMERIC(5,2),
    account_id UUID NOT NULL REFERENCES chart_of_accounts(id),  -- Revenue account
    version INT NOT NULL DEFAULT 1
);

CREATE TABLE receipts (
    id UUID PRIMARY KEY DEFAULT gen_random_uuid(),
    tenant_id UUID NOT NULL,
    customer_id UUID NOT NULL REFERENCES customers(id),
    receipt_number BIGINT NOT NULL,
    receipt_date DATE NOT NULL,
    amount NUMERIC(19,4) NOT NULL,
    payment_method VARCHAR(20) NOT NULL DEFAULT 'Cash',
    reference VARCHAR(100),
    status VARCHAR(20) NOT NULL DEFAULT 'Unallocated' CHECK (status IN ('Unallocated','Partially Allocated','Fully Allocated')),
    journal_entry_id UUID,
    version INT NOT NULL DEFAULT 1,
    created_at TIMESTAMPTZ NOT NULL DEFAULT now(),
    updated_at TIMESTAMPTZ NOT NULL DEFAULT now()
);

CREATE TABLE receipt_allocations (
    id UUID PRIMARY KEY DEFAULT gen_random_uuid(),
    receipt_id UUID NOT NULL REFERENCES receipts(id) ON DELETE CASCADE,
    invoice_id UUID NOT NULL REFERENCES customer_invoices(id),
    amount_applied NUMERIC(19,4) NOT NULL,
    discount_taken NUMERIC(19,4) NOT NULL DEFAULT 0,
    write_off_amount NUMERIC(19,4) NOT NULL DEFAULT 0,
    version INT NOT NULL DEFAULT 1
);
