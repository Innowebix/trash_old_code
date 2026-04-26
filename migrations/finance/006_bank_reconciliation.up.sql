CREATE TABLE bank_accounts (
    id UUID PRIMARY KEY DEFAULT gen_random_uuid(),
    tenant_id UUID NOT NULL,
    account_name VARCHAR(100) NOT NULL,
    bank_name VARCHAR(100),
    account_number_encrypted BYTEA,
    routing_number_encrypted BYTEA,
    currency_code VARCHAR(3) NOT NULL DEFAULT 'USD',
    gl_account_id UUID NOT NULL REFERENCES chart_of_accounts(id),
    opening_balance NUMERIC(19,4) NOT NULL DEFAULT 0,
    current_balance NUMERIC(19,4) NOT NULL DEFAULT 0,
    version INT NOT NULL DEFAULT 1,
    created_at TIMESTAMPTZ NOT NULL DEFAULT now(),
    updated_at TIMESTAMPTZ NOT NULL DEFAULT now(),
    UNIQUE(tenant_id, account_name)
);

CREATE TABLE bank_statements (
    id UUID PRIMARY KEY DEFAULT gen_random_uuid(),
    bank_account_id UUID NOT NULL REFERENCES bank_accounts(id),
    tenant_id UUID NOT NULL,
    statement_date DATE NOT NULL,
    starting_balance NUMERIC(19,4) NOT NULL,
    ending_balance NUMERIC(19,4) NOT NULL,
    reconciled BOOLEAN NOT NULL DEFAULT false,
    version INT NOT NULL DEFAULT 1,
    created_at TIMESTAMPTZ NOT NULL DEFAULT now()
);

CREATE TABLE bank_transactions (
    id UUID PRIMARY KEY DEFAULT gen_random_uuid(),
    statement_id UUID NOT NULL REFERENCES bank_statements(id) ON DELETE CASCADE,
    tenant_id UUID NOT NULL,
    transaction_date DATE NOT NULL,
    description TEXT,
    amount NUMERIC(19,4) NOT NULL,
    type VARCHAR(10) NOT NULL CHECK (type IN ('Credit','Debit')),
    reference VARCHAR(100),
    matched_entry_id UUID,       -- references journal_entries.id when matched
    reconciled BOOLEAN NOT NULL DEFAULT false,
    version INT NOT NULL DEFAULT 1
);

CREATE TABLE reconciliation_runs (
    id UUID PRIMARY KEY DEFAULT gen_random_uuid(),
    bank_account_id UUID NOT NULL REFERENCES bank_accounts(id),
    tenant_id UUID NOT NULL,
    as_of_date DATE NOT NULL,
    gl_balance NUMERIC(19,4) NOT NULL,
    statement_balance NUMERIC(19,4) NOT NULL,
    difference NUMERIC(19,4) NOT NULL,
    created_at TIMESTAMPTZ NOT NULL DEFAULT now()
);
