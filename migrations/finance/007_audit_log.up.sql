CREATE TABLE audit_log (
    id BIGSERIAL,
    tenant_id UUID NOT NULL,
    entity_type VARCHAR(50) NOT NULL,
    entity_id UUID NOT NULL,
    action VARCHAR(20) NOT NULL,          -- 'CREATE','UPDATE','DELETE','POSTED','APPROVED'
    changed_by UUID,
    change_summary TEXT,
    old_value JSONB,
    new_value JSONB,
    ip_address INET,
    user_agent TEXT,
    occurred_at TIMESTAMPTZ NOT NULL DEFAULT now(),
    previous_hash VARCHAR(64),           -- SHA-256 chain
    PRIMARY KEY (id, occurred_at)
) PARTITION BY RANGE (occurred_at);

-- Create a default partition (or we can handle partitioning later)
CREATE TABLE audit_log_default PARTITION OF audit_log DEFAULT;

-- Index on tenant and entity for fast lookups
CREATE INDEX idx_audit_tenant_entity ON audit_log (tenant_id, entity_type, entity_id, occurred_at);

-- Function to set previous_hash automatically
CREATE OR REPLACE FUNCTION audit_log_set_hash()
RETURNS TRIGGER AS $$
DECLARE
    last_hash TEXT;
BEGIN
    SELECT previous_hash INTO last_hash
    FROM audit_log
    WHERE tenant_id = NEW.tenant_id AND entity_type = NEW.entity_type AND entity_id = NEW.entity_id
    ORDER BY occurred_at DESC, id DESC
    LIMIT 1;
    NEW.previous_hash := encode(sha256((COALESCE(last_hash,'') || NEW.id::text)::bytea), 'hex');
    RETURN NEW;
END;
$$ LANGUAGE plpgsql;

CREATE TRIGGER trg_audit_log_hash
BEFORE INSERT ON audit_log
FOR EACH ROW EXECUTE FUNCTION audit_log_set_hash();
