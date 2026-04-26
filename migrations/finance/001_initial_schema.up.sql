CREATE EXTENSION IF NOT EXISTS "pgcrypto";

CREATE TABLE chart_of_accounts (
    id UUID PRIMARY KEY DEFAULT gen_random_uuid(),
    tenant_id UUID NOT NULL,
    account_code VARCHAR(50) NOT NULL,
    account_name VARCHAR(255) NOT NULL,
    account_type VARCHAR(20) NOT NULL CHECK (account_type IN ('Asset','Liability','Equity','Revenue','Expense','Other Income','Other Expense')),
    normal_balance VARCHAR(6) NOT NULL CHECK (normal_balance IN ('Debit','Credit')),
    parent_account_id UUID REFERENCES chart_of_accounts(id),
    is_control_account BOOLEAN NOT NULL DEFAULT false,
    is_closing_account BOOLEAN NOT NULL DEFAULT false,
    is_active BOOLEAN NOT NULL DEFAULT true,
    version INT NOT NULL DEFAULT 1,
    created_at TIMESTAMPTZ NOT NULL DEFAULT now(),
    updated_at TIMESTAMPTZ NOT NULL DEFAULT now(),
    UNIQUE(tenant_id, account_code)
);

CREATE TABLE fiscal_years (
    id UUID PRIMARY KEY DEFAULT gen_random_uuid(),
    tenant_id UUID NOT NULL,
    year INT NOT NULL,
    start_date DATE NOT NULL,
    end_date DATE NOT NULL,
    status VARCHAR(20) NOT NULL DEFAULT 'open' CHECK (status IN ('open','closed')),
    UNIQUE(tenant_id, year)
);

CREATE TABLE fiscal_periods (
    id UUID PRIMARY KEY DEFAULT gen_random_uuid(),
    fiscal_year_id UUID NOT NULL REFERENCES fiscal_years(id) ON DELETE CASCADE,
    period_number INT NOT NULL,
    start_date DATE NOT NULL,
    end_date DATE NOT NULL,
    is_open BOOLEAN NOT NULL DEFAULT true,
    UNIQUE(fiscal_year_id, period_number)
);

CREATE TABLE journal_entries (
    id UUID PRIMARY KEY DEFAULT gen_random_uuid(),
    tenant_id UUID NOT NULL,
    entry_number BIGINT NOT NULL,
    fiscal_period_id UUID NOT NULL REFERENCES fiscal_periods(id),
    entry_date DATE NOT NULL,
    posting_date DATE NOT NULL DEFAULT CURRENT_DATE,
    reference VARCHAR(100),
    description TEXT,
    source_type VARCHAR(50) NOT NULL,
    source_id UUID,
    status VARCHAR(20) NOT NULL DEFAULT 'Draft' CHECK (status IN ('Draft','Posted','Void')),
    created_by UUID,
    version INT NOT NULL DEFAULT 1,
    created_at TIMESTAMPTZ NOT NULL DEFAULT now(),
    posted_at TIMESTAMPTZ,
    UNIQUE(tenant_id, entry_number)
);

CREATE TABLE journal_entry_lines (
    id UUID PRIMARY KEY DEFAULT gen_random_uuid(),
    journal_entry_id UUID NOT NULL REFERENCES journal_entries(id) ON DELETE CASCADE,
    account_id UUID NOT NULL REFERENCES chart_of_accounts(id),
    debit_amount NUMERIC(19,4) NOT NULL DEFAULT 0,
    credit_amount NUMERIC(19,4) NOT NULL DEFAULT 0,
    currency_code VARCHAR(3) NOT NULL DEFAULT 'USD',
    exchange_rate NUMERIC(19,8),
    description TEXT,
    dimensions JSONB NOT NULL DEFAULT '{}',
    version INT NOT NULL DEFAULT 1,
    CONSTRAINT ck_line_balance CHECK (
        (debit_amount > 0 AND credit_amount = 0) OR
        (credit_amount > 0 AND debit_amount = 0)
    )
);

CREATE TABLE account_balances (
    tenant_id UUID NOT NULL,
    account_id UUID NOT NULL REFERENCES chart_of_accounts(id),
    fiscal_year INT NOT NULL,
    period_number INT NOT NULL,
    opening_balance_debit NUMERIC(19,4) NOT NULL DEFAULT 0,
    opening_balance_credit NUMERIC(19,4) NOT NULL DEFAULT 0,
    period_debit NUMERIC(19,4) NOT NULL DEFAULT 0,
    period_credit NUMERIC(19,4) NOT NULL DEFAULT 0,
    PRIMARY KEY (tenant_id, account_id, fiscal_year, period_number)
);

CREATE TABLE tenant_sequences (
    tenant_id UUID NOT NULL,
    sequence_name VARCHAR(100) NOT NULL,
    current_value BIGINT NOT NULL DEFAULT 0,
    PRIMARY KEY (tenant_id, sequence_name)
);

CREATE TABLE outbox (
    id BIGSERIAL PRIMARY KEY,
    aggregate_id UUID NOT NULL,
    aggregate_type VARCHAR(100) NOT NULL,
    event_type VARCHAR(200) NOT NULL,
    event_version INT NOT NULL DEFAULT 1,
    payload JSONB NOT NULL,
    created_at TIMESTAMPTZ NOT NULL DEFAULT now(),
    commit_timestamp TIMESTAMPTZ NOT NULL DEFAULT clock_timestamp()
);
