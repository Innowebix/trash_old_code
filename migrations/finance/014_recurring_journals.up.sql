ALTER TABLE journal_entries ADD COLUMN is_recurring BOOLEAN NOT NULL DEFAULT false;
ALTER TABLE journal_entries ADD COLUMN recurring_frequency VARCHAR(10); -- 'daily','weekly','monthly','yearly'
ALTER TABLE journal_entries ADD COLUMN recurring_end_date DATE;
ALTER TABLE journal_entries ADD COLUMN is_reversal BOOLEAN NOT NULL DEFAULT false;
ALTER TABLE journal_entries ADD COLUMN reversal_date DATE;
ALTER TABLE journal_entries ADD COLUMN original_entry_id UUID REFERENCES journal_entries(id);
