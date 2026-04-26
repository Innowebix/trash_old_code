ALTER TABLE supplier_invoices ADD COLUMN prepayment_applied NUMERIC(19,4) DEFAULT 0;
ALTER TABLE customer_invoices ADD COLUMN prepayment_applied NUMERIC(19,4) DEFAULT 0;

CREATE TABLE prepayments (
    id UUID PRIMARY KEY DEFAULT gen_random_uuid(),
    tenant_id UUID NOT NULL,
    customer_id UUID REFERENCES customers(id),
    supplier_id UUID REFERENCES suppliers(id),
    amount NUMERIC(19,4) NOT NULL,
    prepayment_date DATE NOT NULL,
    applied_amount NUMERIC(19,4) DEFAULT 0,
    status VARCHAR(20) DEFAULT 'Unapplied'
);

CREATE TABLE debit_notes (
    id UUID PRIMARY KEY DEFAULT gen_random_uuid(),
    tenant_id UUID NOT NULL,
    supplier_id UUID NOT NULL REFERENCES suppliers(id),
    debit_note_number VARCHAR(100) NOT NULL,
    debit_note_date DATE NOT NULL,
    amount NUMERIC(19,4) NOT NULL,
    reason TEXT,
    journal_entry_id UUID
);
