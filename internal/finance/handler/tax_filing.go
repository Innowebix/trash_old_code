package handler

import (
	"context"
	"encoding/json"
	"fmt"
	"math/big"

	financev1 "github.com/innowebix/pkg/pb/finance/v1"
	"github.com/innowebix/pkg/auth"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"
)

func (s *FinanceServer) GenerateTaxFiling(ctx context.Context, req *financev1.GenerateTaxFilingRequest) (*financev1.GenerateTaxFilingResponse, error) {
	tenantID := auth.GetTenantID(ctx)
	if tenantID == "" {
		return nil, status.Error(codes.Unauthenticated, "tenant context missing")
	}

	// Get the highest‑priority tax jurisdiction for this country
	var jurID, countryName, reportingPeriod string
	var deadlineDays int
	err := s.DB.QueryRowContext(ctx, `
		SELECT tj.id, COALESCE(tj.country_name, tj.country_code), COALESCE(tj.reporting_period,'Monthly'), COALESCE(tj.filing_deadline_days,20)
		FROM tax_jurisdictions tj
		WHERE tj.tenant_id = $1 AND tj.country_code = $2
		ORDER BY tj.priority ASC LIMIT 1`,
		tenantID, req.CountryCode).Scan(&jurID, &countryName, &reportingPeriod, &deadlineDays)
	if err != nil {
		return nil, status.Error(codes.NotFound, "no tax jurisdiction found for that country")
	}

	// Compute output and input tax for this country's tax codes
	var outputTaxStr, inputTaxStr string
	_ = s.DB.QueryRowContext(ctx, `
		SELECT COALESCE(SUM(CASE WHEN je.source_type = 'ar_invoice' THEN jel.credit_amount ELSE 0 END),0)::text,
		       COALESCE(SUM(CASE WHEN je.source_type = 'ap_invoice' THEN jel.debit_amount ELSE 0 END),0)::text
		FROM journal_entry_lines jel
		JOIN journal_entries je ON jel.journal_entry_id = je.id
		JOIN tax_codes tc ON jel.account_id = tc.tax_account_id
		JOIN tax_jurisdictions tj ON tj.tax_code_id = tc.id
		WHERE je.tenant_id = $1 AND je.status = 'Posted'
		  AND tj.country_code = $2
		  AND EXTRACT(year FROM je.entry_date) = $3
		  AND EXTRACT(month FROM je.entry_date) = $4`,
		tenantID, req.CountryCode, req.FiscalYear, req.PeriodNumber).Scan(&outputTaxStr, &inputTaxStr)

	outputRat, _ := new(big.Rat).SetString(outputTaxStr)
	inputRat, _ := new(big.Rat).SetString(inputTaxStr)
	netRat := new(big.Rat).Sub(outputRat, inputRat)

	// Build the structured filing JSON (can be extended per country)
	filingData := map[string]interface{}{
		"country":          req.CountryCode,
		"country_name":     countryName,
		"period":           fmt.Sprintf("%d-%02d", req.FiscalYear, req.PeriodNumber),
		"reporting_period": reportingPeriod,
		"filing_deadline_days": deadlineDays,
		"output_tax":       outputRat.FloatString(4),
		"input_tax":        inputRat.FloatString(4),
		"net_tax":          netRat.FloatString(4),
		"tax_codes":        []string{}, // populate with individual tax code breakdowns if needed
	}
	filingJSON, _ := json.Marshal(filingData)

	// Insert a filing record
	var filingID string
	err = s.DB.QueryRowContext(ctx, `
		INSERT INTO tax_filings (tenant_id, jurisdiction_id, fiscal_year, period_number, filing_type, output_tax, input_tax, net_tax, filing_json)
		VALUES ($1, $2, $3, $4, 'VAT', $5, $6, $7, $8)
		RETURNING id`,
		tenantID, jurID, req.FiscalYear, req.PeriodNumber, outputRat.FloatString(4), inputRat.FloatString(4), netRat.FloatString(4), string(filingJSON)).Scan(&filingID)
	if err != nil {
		return nil, status.Errorf(codes.Internal, "failed to save tax filing: %v", err)
	}

	return &financev1.GenerateTaxFilingResponse{
		Filing: &financev1.TaxFilingSummary{
			FilingId:   filingID,
			CountryCode: req.CountryCode,
			CountryName: countryName,
			ReportingPeriod: reportingPeriod,
			OutputTax:  outputRat.FloatString(4),
			InputTax:   inputRat.FloatString(4),
			NetTax:     netRat.FloatString(4),
			FilingJson:  string(filingJSON),
		},
	}, nil
}
