CREATE OR REPLACE FUNCTION fn_audit_trigger()
RETURNS TRIGGER AS $$
BEGIN
    IF TG_OP = 'INSERT' THEN
        INSERT INTO audit_log (tenant_id, entity_type, entity_id, action, new_value, occurred_at)
        VALUES (NEW.tenant_id, TG_TABLE_NAME, NEW.id, 'CREATE', row_to_json(NEW.*)::JSONB, now());
        RETURN NEW;
    ELSIF TG_OP = 'UPDATE' THEN
        INSERT INTO audit_log (tenant_id, entity_type, entity_id, action, old_value, new_value, occurred_at)
        VALUES (NEW.tenant_id, TG_TABLE_NAME, NEW.id, 'UPDATE', row_to_json(OLD.*)::JSONB, row_to_json(NEW.*)::JSONB, now());
        RETURN NEW;
    END IF;
    RETURN NULL;
END;
$$ LANGUAGE plpgsql;

-- Table triggers (add for key tables)
CREATE TRIGGER trg_audit_journal_entries AFTER INSERT OR UPDATE ON journal_entries FOR EACH ROW EXECUTE FUNCTION fn_audit_trigger();
CREATE TRIGGER trg_audit_supplier_invoices AFTER INSERT OR UPDATE ON supplier_invoices FOR EACH ROW EXECUTE FUNCTION fn_audit_trigger();
CREATE TRIGGER trg_audit_customer_invoices AFTER INSERT OR UPDATE ON customer_invoices FOR EACH ROW EXECUTE FUNCTION fn_audit_trigger();
CREATE TRIGGER trg_audit_fixed_assets AFTER INSERT OR UPDATE ON fixed_assets FOR EACH ROW EXECUTE FUNCTION fn_audit_trigger();
CREATE TRIGGER trg_audit_receipts AFTER INSERT OR UPDATE ON receipts FOR EACH ROW EXECUTE FUNCTION fn_audit_trigger();
CREATE TRIGGER trg_audit_chart_of_accounts AFTER INSERT OR UPDATE ON chart_of_accounts FOR EACH ROW EXECUTE FUNCTION fn_audit_trigger();
