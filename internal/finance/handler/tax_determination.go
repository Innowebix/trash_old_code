package handler

import (
	"context"
	"database/sql"

	financev1 "github.com/innowebix/pkg/pb/finance/v1"
	"github.com/innowebix/pkg/auth"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"
)

type taxCodeInfo struct {
	TaxCodeID     string
	TaxRate       string
	TaxAccountID  string
	IsRecoverable bool
}

// determineTax returns ALL applicable tax codes for the primary legal entity's country
func (s *FinanceServer) determineTax(ctx context.Context, tenantID string) ([]taxCodeInfo, error) {
	var country string
	err := s.DB.QueryRowContext(ctx,
		`SELECT country FROM legal_entities WHERE tenant_id = $1 AND is_primary = true LIMIT 1`,
		tenantID).Scan(&country)
	if err != nil {
		return nil, nil
	}

	rows, err := s.DB.QueryContext(ctx,
		`SELECT tc.id, tc.tax_rate::text, tc.tax_account_id, tc.is_recoverable
		 FROM tax_jurisdictions tj
		 JOIN tax_codes tc ON tj.tax_code_id = tc.id
		 WHERE tj.tenant_id = $1 AND tj.country_code = $2
		 ORDER BY tj.priority ASC`, tenantID, country)
	if err != nil {
		return nil, err
	}
	defer rows.Close()

	var taxes []taxCodeInfo
	for rows.Next() {
		var t taxCodeInfo
		if err := rows.Scan(&t.TaxCodeID, &t.TaxRate, &t.TaxAccountID, &t.IsRecoverable); err == nil {
			taxes = append(taxes, t)
		}
	}
	return taxes, nil
}
