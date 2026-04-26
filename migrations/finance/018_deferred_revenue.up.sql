ALTER TABLE customer_invoice_lines ADD COLUMN deferred_revenue BOOLEAN NOT NULL DEFAULT false;
ALTER TABLE customer_invoice_lines ADD COLUMN revenue_start_date DATE;
ALTER TABLE customer_invoice_lines ADD COLUMN revenue_end_date DATE;

CREATE TABLE deferred_revenue_schedules (
    id UUID PRIMARY KEY DEFAULT gen_random_uuid(),
    tenant_id UUID NOT NULL,
    invoice_line_id UUID NOT NULL REFERENCES customer_invoice_lines(id),
    period_year INT NOT NULL,
    period_month INT NOT NULL,
    amount_to_recognize NUMERIC(19,4) NOT NULL,
    posted BOOLEAN NOT NULL DEFAULT false
);
