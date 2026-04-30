package handler

import (
	"context"
	"math/big"
)

type taxCodeInfo struct {
	TaxCodeID    string
	TaxRate      string
	TaxAccountID string
	IsRecoverable bool
}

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
		rows.Scan(&t.TaxCodeID, &t.TaxRate, &t.TaxAccountID, &t.IsRecoverable)
		taxes = append(taxes, t)
	}
	return taxes, nil
}

func (s *FinanceServer) computeCascadingTax(netRat *big.Rat, taxes []taxCodeInfo) ([]struct {
	AccountID string
	Amount    *big.Rat
}, *big.Rat) {
	var result []struct {
		AccountID string
		Amount    *big.Rat
	}
	runningTotal := new(big.Rat)
	for _, t := range taxes {
		rateRat, ok := new(big.Rat).SetString(t.TaxRate)
		if !ok {
			continue
		}
		base := new(big.Rat).Add(netRat, runningTotal)
		taxAmt := new(big.Rat).Mul(base, rateRat)
		taxAmt.Quo(taxAmt, big.NewRat(100, 1))
		result = append(result, struct {
			AccountID string
			Amount    *big.Rat
		}{AccountID: t.TaxAccountID, Amount: taxAmt})
		runningTotal.Add(runningTotal, taxAmt)
	}
	return result, runningTotal
}
