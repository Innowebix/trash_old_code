CREATE TABLE tax_codes (
    id UUID PRIMARY KEY DEFAULT gen_random_uuid(),
    tenant_id UUID NOT NULL,
    tax_code VARCHAR(20) NOT NULL,
    description TEXT,
    tax_rate NUMERIC(5,2) NOT NULL,
    tax_account_id UUID NOT NULL REFERENCES chart_of_accounts(id),
    is_recoverable BOOLEAN NOT NULL DEFAULT false,
    UNIQUE(tenant_id, tax_code)
);

CREATE TABLE tax_jurisdictions (
    id UUID PRIMARY KEY DEFAULT gen_random_uuid(),
    tenant_id UUID NOT NULL,
    country_code CHAR(2),
    state_province VARCHAR(50),
    tax_code_id UUID NOT NULL REFERENCES tax_codes(id),
    priority INT NOT NULL DEFAULT 1,
    UNIQUE(tenant_id, country_code, state_province, tax_code_id)
);

-- Tax breakdown per invoice
CREATE TABLE invoice_tax_lines (
    id UUID PRIMARY KEY DEFAULT gen_random_uuid(),
    tenant_id UUID NOT NULL,
    invoice_id UUID NOT NULL,               -- can reference either AP or AR invoice
    invoice_type VARCHAR(3) NOT NULL CHECK (invoice_type IN ('AP','AR')),
    tax_code_id UUID NOT NULL REFERENCES tax_codes(id),
    base_amount NUMERIC(19,4) NOT NULL,
    tax_amount NUMERIC(19,4) NOT NULL,
    recoverable BOOLEAN NOT NULL DEFAULT false
);

-- Tax transaction register for reporting
CREATE TABLE tax_transactions (
    id UUID PRIMARY KEY DEFAULT gen_random_uuid(),
    tenant_id UUID NOT NULL,
    tax_code_id UUID NOT NULL REFERENCES tax_codes(id),
    transaction_type VARCHAR(20) NOT NULL CHECK (transaction_type IN ('Sale','Purchase','Reversal')),
    base_amount NUMERIC(19,4) NOT NULL,
    tax_amount NUMERIC(19,4) NOT NULL,
    source_document_id UUID,
    posted_at TIMESTAMPTZ NOT NULL DEFAULT now()
);
