CREATE TABLE fixed_assets (
    id UUID PRIMARY KEY DEFAULT gen_random_uuid(),
    tenant_id UUID NOT NULL,
    asset_code VARCHAR(50) NOT NULL,
    asset_name VARCHAR(255) NOT NULL,
    purchase_date DATE NOT NULL,
    purchase_cost NUMERIC(19,4) NOT NULL,
    salvage_value NUMERIC(19,4) NOT NULL DEFAULT 0,
    useful_life_months INT NOT NULL,
    depreciation_method VARCHAR(20) NOT NULL DEFAULT 'StraightLine' CHECK (depreciation_method IN ('StraightLine','DecliningBalance')),
    current_book_value NUMERIC(19,4) NOT NULL,
    accumulated_depreciation NUMERIC(19,4) NOT NULL DEFAULT 0,
    status VARCHAR(20) NOT NULL DEFAULT 'Active' CHECK (status IN ('Active','Disposed','FullyDepreciated')),
    version INT NOT NULL DEFAULT 1,
    created_at TIMESTAMPTZ NOT NULL DEFAULT now(),
    updated_at TIMESTAMPTZ NOT NULL DEFAULT now(),
    UNIQUE(tenant_id, asset_code)
);

CREATE TABLE depreciation_schedules (
    id UUID PRIMARY KEY DEFAULT gen_random_uuid(),
    asset_id UUID NOT NULL REFERENCES fixed_assets(id) ON DELETE CASCADE,
    tenant_id UUID NOT NULL,
    period_year INT NOT NULL,
    period_month INT NOT NULL,
    depreciation_amount NUMERIC(19,4) NOT NULL,
    posted BOOLEAN NOT NULL DEFAULT false,
    journal_entry_id UUID,
    version INT NOT NULL DEFAULT 1,
    created_at TIMESTAMPTZ NOT NULL DEFAULT now(),
    UNIQUE(asset_id, period_year, period_month)
);
