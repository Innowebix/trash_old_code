-- Deferred Revenue Schedule Table

CREATE TABLE IF NOT EXISTS deferred_revenue_schedules (
    id UUID PRIMARY KEY DEFAULT gen_random_uuid(),
    tenant_id UUID NOT NULL,
    invoice_line_id UUID NOT NULL,
    total_amount NUMERIC(19,4) NOT NULL,
    recognized_amount NUMERIC(19,4) NOT NULL DEFAULT 0,
    start_date DATE NOT NULL,
    end_date DATE NOT NULL,
    last_recognized_date DATE,
    created_at TIMESTAMPTZ DEFAULT now()
);

CREATE INDEX IF NOT EXISTS idx_deferred_tenant 
ON deferred_revenue_schedules(tenant_id);

