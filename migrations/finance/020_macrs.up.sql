ALTER TABLE fixed_assets ADD COLUMN IF NOT EXISTS macrs_recovery_period INT DEFAULT 5;
ALTER TABLE fixed_assets ADD COLUMN IF NOT EXISTS placed_in_service_date DATE;
ALTER TABLE fixed_assets ADD COLUMN IF NOT EXISTS depreciation_convention VARCHAR(20) DEFAULT 'HalfYear';
