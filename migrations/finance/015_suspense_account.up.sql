ALTER TABLE chart_of_accounts ADD COLUMN is_suspense_account BOOLEAN NOT NULL DEFAULT false;
ALTER TABLE journal_entries ADD COLUMN suspense_entry_id UUID REFERENCES journal_entries(id);
ALTER TABLE journal_entries ADD COLUMN correction_entry_id UUID REFERENCES journal_entries(id);
