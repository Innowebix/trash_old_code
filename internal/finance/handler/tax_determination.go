package handler

import (
	"context"
	"database/sql"
)

// taxCodeInfo holds the key fields of a tax code
type taxCodeInfo struct {
	TaxCodeID     string
	TaxRate       string
	TaxAccountID  string
	IsRecoverable bool
}

// determineTax looks up the applicable tax code for a given tenant and country.
// It uses the primary legal entity's country as the jurisdiction.
func (s *FinanceServer) determineTax(ctx context.Context, tenantID string) (*taxCodeInfo, error) {
	// Get the primary legal entity's country
	var country string
	err := s.DB.QueryRowContext(ctx,
		`SELECT country FROM legal_entities WHERE tenant_id = $1 AND is_primary = true LIMIT 1`,
		tenantID).Scan(&country)
	if err != nil {
		// fallback: return nil if no legal entity
		return nil, nil
	}

	// Find the highest‑priority tax jurisdiction for that country
	var t taxCodeInfo
	err = s.DB.QueryRowContext(ctx,
		`SELECT tc.id, tc.tax_rate::text, tc.tax_account_id, tc.is_recoverable
		 FROM tax_jurisdictions tj
		 JOIN tax_codes tc ON tj.tax_code_id = tc.id
		 WHERE tj.tenant_id = $1 AND tj.country_code = $2
		 ORDER BY tj.priority ASC
		 LIMIT 1`,
		tenantID, country).Scan(&t.TaxCodeID, &t.TaxRate, &t.TaxAccountID, &t.IsRecoverable)
	if err != nil {
		if err == sql.ErrNoRows {
			return nil, nil
		}
		return nil, err
	}
	return &t, nil
}
