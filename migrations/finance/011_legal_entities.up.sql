CREATE TABLE legal_entities (
    id UUID PRIMARY KEY DEFAULT gen_random_uuid(),
    tenant_id UUID NOT NULL,
    entity_code VARCHAR(20) NOT NULL,
    entity_name VARCHAR(255) NOT NULL,
    country CHAR(2) NOT NULL,
    tax_id VARCHAR(50),
    functional_currency VARCHAR(3) NOT NULL DEFAULT 'USD',
    is_primary BOOLEAN NOT NULL DEFAULT false,
    intercompany_account_id UUID REFERENCES chart_of_accounts(id),
    version INT NOT NULL DEFAULT 1,
    created_at TIMESTAMPTZ NOT NULL DEFAULT now(),
    updated_at TIMESTAMPTZ NOT NULL DEFAULT now(),
    UNIQUE(tenant_id, entity_code)
);

CREATE UNIQUE INDEX idx_primary_legal_entity ON legal_entities (tenant_id) WHERE is_primary = true;
