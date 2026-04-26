ALTER TABLE customers ADD COLUMN credit_limit NUMERIC(19,4) DEFAULT 0;
ALTER TABLE customers ADD COLUMN credit_hold BOOLEAN NOT NULL DEFAULT false;

-- Function to check credit limit before invoice creation
CREATE OR REPLACE FUNCTION check_customer_credit()
RETURNS TRIGGER AS $$
DECLARE
    v_credit_limit NUMERIC(19,4);
    v_current_exposure NUMERIC(19,4);
    v_customer_id UUID;
BEGIN
    SELECT customer_id INTO v_customer_id FROM customer_invoices WHERE id = NEW.id;
    SELECT credit_limit INTO v_credit_limit FROM customers WHERE id = v_customer_id;
    SELECT COALESCE(SUM(total_amount), 0) INTO v_current_exposure
        FROM customer_invoices
        WHERE customer_id = v_customer_id AND status IN ('Sent', 'Partially Paid', 'Overdue');
    IF v_credit_limit > 0 AND (v_current_exposure + NEW.total_amount) > v_credit_limit THEN
        RAISE EXCEPTION 'Credit limit exceeded for customer %', v_customer_id;
    END IF;
    RETURN NEW;
END;
$$ LANGUAGE plpgsql;

CREATE TRIGGER trg_check_credit BEFORE INSERT ON customer_invoices
    FOR EACH ROW EXECUTE FUNCTION check_customer_credit();
