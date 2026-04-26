ALTER TABLE chart_of_accounts ADD COLUMN cash_flow_category VARCHAR(20) CHECK (cash_flow_category IN ('Operating','Investing','Financing','None'));
