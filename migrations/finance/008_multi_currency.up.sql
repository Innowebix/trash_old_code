CREATE TABLE exchange_rates (
    id UUID PRIMARY KEY DEFAULT gen_random_uuid(),
    tenant_id UUID NOT NULL,
    from_currency VARCHAR(3) NOT NULL,
    to_currency VARCHAR(3) NOT NULL,
    rate NUMERIC(19,8) NOT NULL,
    rate_date DATE NOT NULL,
    rate_type VARCHAR(20) NOT NULL DEFAULT 'Spot' CHECK (rate_type IN ('Spot','PeriodEnd','Historical')),
    UNIQUE(tenant_id, from_currency, to_currency, rate_date, rate_type)
);

-- Track revaluation entries for reversal
CREATE TABLE pending_reversals (
    id UUID PRIMARY KEY DEFAULT gen_random_uuid(),
    tenant_id UUID NOT NULL,
    revaluation_journal_entry_id UUID NOT NULL,
    reversal_journal_entry_id UUID,
    period_year INT NOT NULL,
    period_month INT NOT NULL,
    reversed BOOLEAN NOT NULL DEFAULT false,
    created_at TIMESTAMPTZ NOT NULL DEFAULT now()
);
