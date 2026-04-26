CREATE TABLE IF NOT EXISTS budgets (
    id UUID PRIMARY KEY DEFAULT gen_random_uuid(),
    tenant_id UUID NOT NULL,
    name VARCHAR(255) NOT NULL,
    fiscal_year INT NOT NULL,
    budget_type VARCHAR(20) NOT NULL DEFAULT 'Department',
    dimension_value JSONB,
    UNIQUE(tenant_id, name, fiscal_year)
);

CREATE TABLE IF NOT EXISTS budget_lines (
    id UUID PRIMARY KEY DEFAULT gen_random_uuid(),
    budget_id UUID NOT NULL REFERENCES budgets(id) ON DELETE CASCADE,
    account_id UUID NOT NULL REFERENCES chart_of_accounts(id),
    period_1_amount NUMERIC(19,4) DEFAULT 0,
    period_2_amount NUMERIC(19,4) DEFAULT 0,
    period_3_amount NUMERIC(19,4) DEFAULT 0,
    period_4_amount NUMERIC(19,4) DEFAULT 0,
    period_5_amount NUMERIC(19,4) DEFAULT 0,
    period_6_amount NUMERIC(19,4) DEFAULT 0,
    period_7_amount NUMERIC(19,4) DEFAULT 0,
    period_8_amount NUMERIC(19,4) DEFAULT 0,
    period_9_amount NUMERIC(19,4) DEFAULT 0,
    period_10_amount NUMERIC(19,4) DEFAULT 0,
    period_11_amount NUMERIC(19,4) DEFAULT 0,
    period_12_amount NUMERIC(19,4) DEFAULT 0
);
