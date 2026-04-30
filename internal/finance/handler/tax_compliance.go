package handler

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"time"

	financev1 "github.com/innowebix/pkg/pb/finance/v1"
	"github.com/innowebix/pkg/auth"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"
)

// ---- Tax Registrations ----

func (s *FinanceServer) CreateTaxRegistration(ctx context.Context, req *financev1.CreateTaxRegistrationRequest) (*financev1.CreateTaxRegistrationResponse, error) {
	tenantID := auth.GetTenantID(ctx)
	if tenantID == "" {
		return nil, status.Error(codes.Unauthenticated, "tenant context missing")
	}

	var reg financev1.TaxRegistration
	err := s.DB.QueryRowContext(ctx, `
		INSERT INTO tax_registrations (tenant_id, legal_entity_code, country_code, tax_registration_number, registration_type, is_default, valid_from, valid_to)
		VALUES ($1, $2, $3, $4, $5, $6, NULLIF($7,'')::date, NULLIF($8,'')::date)
		RETURNING id, tenant_id, legal_entity_code, country_code, tax_registration_number, registration_type, is_default, COALESCE(valid_from::text,''), COALESCE(valid_to::text,'')`,
		tenantID, req.LegalEntityCode, req.CountryCode, req.TaxRegistrationNumber, req.RegistrationType, req.IsDefault, req.ValidFrom, req.ValidTo,
	).Scan(&reg.Id, &reg.TenantId, &reg.LegalEntityCode, &reg.CountryCode, &reg.TaxRegistrationNumber, &reg.RegistrationType, &reg.IsDefault, &reg.ValidFrom, &reg.ValidTo)
	if err != nil {
		return nil, status.Errorf(codes.Internal, "failed to create tax registration: %v", err)
	}
	return &financev1.CreateTaxRegistrationResponse{Registration: &reg}, nil
}

// ---- Tax Exemptions ----

func (s *FinanceServer) CreateTaxExemption(ctx context.Context, req *financev1.CreateTaxExemptionRequest) (*financev1.CreateTaxExemptionResponse, error) {
	tenantID := auth.GetTenantID(ctx)
	if tenantID == "" {
		return nil, status.Error(codes.Unauthenticated, "tenant context missing")
	}

	var ex financev1.TaxExemptionCertificate
	err := s.DB.QueryRowContext(ctx, `
		INSERT INTO tax_exemption_certificates (tenant_id, customer_id, supplier_id, certificate_number, country_code, tax_type, valid_from, valid_to, document_reference)
		VALUES ($1, NULLIF($2,'')::UUID, NULLIF($3,'')::UUID, $4, $5, $6, NULLIF($7,'')::date, NULLIF($8,'')::date, $9)
		RETURNING id, tenant_id, COALESCE(customer_id::text,''), COALESCE(supplier_id::text,''), certificate_number, country_code, tax_type, COALESCE(valid_from::text,''), COALESCE(valid_to::text,''), COALESCE(document_reference,'')`,
		tenantID, req.CustomerId, req.SupplierId, req.CertificateNumber, req.CountryCode, req.TaxType, req.ValidFrom, req.ValidTo, req.DocumentReference,
	).Scan(&ex.Id, &ex.TenantId, &ex.CustomerId, &ex.SupplierId, &ex.CertificateNumber, &ex.CountryCode, &ex.TaxType, &ex.ValidFrom, &ex.ValidTo, &ex.DocumentReference)
	if err != nil {
		return nil, status.Errorf(codes.Internal, "failed to create tax exemption: %v", err)
	}
	return &financev1.CreateTaxExemptionResponse{Exemption: &ex}, nil
}

// ---- Compliance Tax Filing (country‑specific) ----

func (s *FinanceServer) GenerateComplianceTaxFiling(ctx context.Context, req *financev1.GenerateComplianceTaxFilingRequest) (*financev1.GenerateComplianceTaxFilingResponse, error) {
	tenantID := auth.GetTenantID(ctx)
	if tenantID == "" {
		return nil, status.Error(codes.Unauthenticated, "tenant context missing")
	}

	// US Sales Tax (state‑level)
	if req.CountryCode == "US" && req.StateProvince != "" {
		return s.generateUSStateTaxFiling(ctx, tenantID, req)
	}
	// EU VAT (standard)
	if req.CountryCode == "EU" || (isEUCountry(req.CountryCode)) {
		return s.generateEUVATFiling(ctx, tenantID, req)
	}
	// UK VAT (MTD)
	if req.CountryCode == "GB" {
		return s.generateUKVATFiling(ctx, tenantID, req)
	}

	return nil, status.Error(codes.Unimplemented, "country‑specific filing not yet available")
}

// ---- US State Sales Tax Filing ----

func (s *FinanceServer) generateUSStateTaxFiling(ctx context.Context, tenantID string, req *financev1.GenerateComplianceTaxFilingRequest) (*financev1.GenerateComplianceTaxFilingResponse, error) {
	// Summarize sales tax for the given state and period
	var outputTaxStr, inputTaxStr string
	_ = s.DB.QueryRowContext(ctx, `
		SELECT COALESCE(SUM(CASE WHEN je.source_type = 'ar_invoice' THEN jel.credit_amount ELSE 0 END),0)::text,
		       COALESCE(SUM(CASE WHEN je.source_type = 'ap_invoice' THEN jel.debit_amount ELSE 0 END),0)::text
		FROM journal_entry_lines jel
		JOIN journal_entries je ON jel.journal_entry_id = je.id
		JOIN tax_codes tc ON jel.account_id = tc.tax_account_id
		JOIN tax_jurisdictions tj ON tj.tax_code_id = tc.id
		WHERE je.tenant_id = $1 AND je.status = 'Posted'
		  AND tj.country_code = 'US' AND tj.state_province = $2
		  AND EXTRACT(year FROM je.entry_date) = $3
		  AND EXTRACT(month FROM je.entry_date) = $4`,
		tenantID, req.StateProvince, req.FiscalYear, req.PeriodNumber).Scan(&outputTaxStr, &inputTaxStr)

	filingData := map[string]interface{}{
		"state":            req.StateProvince,
		"period":           fmt.Sprintf("%d-%02d", req.FiscalYear, req.PeriodNumber),
		"output_tax":       outputTaxStr,
		"input_tax":        inputTaxStr,
		"net_tax":          fmt.Sprintf("%.2f", parseFloat(outputTaxStr)-parseFloat(inputTaxStr)),
		"filing_type":      "US State Sales Tax",
		"tax_registration": fetchTaxRegistration(ctx, s, tenantID, req.CountryCode),
	}
	jsonBytes, _ := json.Marshal(filingData)

	// Simulate e‑file submission (HTTP POST to state authority)
	simStatus := simulateEfile("https://tax.example.gov/"+req.StateProvince+"/sales-tax", jsonBytes)

	return &financev1.GenerateComplianceTaxFilingResponse{
		FilingJson:                  string(jsonBytes),
		SimulatedSubmissionStatus: simStatus,
	}, nil
}

// ---- EU VAT Filing ----

func (s *FinanceServer) generateEUVATFiling(ctx context.Context, tenantID string, req *financev1.GenerateComplianceTaxFilingRequest) (*financev1.GenerateComplianceTaxFilingResponse, error) {
	var outputTaxStr, inputTaxStr string
	_ = s.DB.QueryRowContext(ctx, `
		SELECT COALESCE(SUM(CASE WHEN je.source_type = 'ar_invoice' THEN jel.credit_amount ELSE 0 END),0)::text,
		       COALESCE(SUM(CASE WHEN je.source_type = 'ap_invoice' THEN jel.debit_amount ELSE 0 END),0)::text
		FROM journal_entry_lines jel
		JOIN journal_entries je ON jel.journal_entry_id = je.id
		JOIN tax_codes tc ON jel.account_id = tc.tax_account_id
		JOIN tax_jurisdictions tj ON tj.tax_code_id = tc.id
		WHERE je.tenant_id = $1 AND je.status = 'Posted'
		  AND tj.country_code = $2 AND tj.tax_type = 'VAT'
		  AND EXTRACT(year FROM je.entry_date) = $3
		  AND EXTRACT(month FROM je.entry_date) = $4`,
		tenantID, req.CountryCode, req.FiscalYear, req.PeriodNumber).Scan(&outputTaxStr, &inputTaxStr)

	filingData := map[string]interface{}{
		"country":          req.CountryCode,
		"period":           fmt.Sprintf("%d-%02d", req.FiscalYear, req.PeriodNumber),
		"output_vat":       outputTaxStr,
		"input_vat":        inputTaxStr,
		"net_vat":          fmt.Sprintf("%.2f", parseFloat(outputTaxStr)-parseFloat(inputTaxStr)),
		"reverse_charge":   "0", // placeholder
		"filing_type":      "EU VAT Return",
		"tax_registration": fetchTaxRegistration(ctx, s, tenantID, req.CountryCode),
	}
	jsonBytes, _ := json.Marshal(filingData)

	simStatus := simulateEfile("https://vat.example.eu/"+req.CountryCode+"/vat-return", jsonBytes)

	return &financev1.GenerateComplianceTaxFilingResponse{
		FilingJson:                  string(jsonBytes),
		SimulatedSubmissionStatus: simStatus,
	}, nil
}

// ---- UK VAT (MTD) Filing ----

func (s *FinanceServer) generateUKVATFiling(ctx context.Context, tenantID string, req *financev1.GenerateComplianceTaxFilingRequest) (*financev1.GenerateComplianceTaxFilingResponse, error) {
	// UK uses the same EU VAT logic for now; MTD requires specific fields
	return s.generateEUVATFiling(ctx, tenantID, req)
}

// ---- Helpers ----

func parseFloat(s string) float64 {
	var f float64
	fmt.Sscanf(s, "%f", &f)
	return f
}

func fetchTaxRegistration(ctx context.Context, s *FinanceServer, tenantID, countryCode string) string {
	var regNum string
	_ = s.DB.QueryRowContext(ctx, `
		SELECT tax_registration_number FROM tax_registrations
		WHERE tenant_id = $1 AND country_code = $2 AND is_default = true LIMIT 1`,
		tenantID, countryCode).Scan(&regNum)
	return regNum
}

func simulateEfile(url string, payload []byte) string {
	client := &http.Client{Timeout: 10 * time.Second}
	httpReq, _ := http.NewRequest("POST", url, bytes.NewBuffer(payload))
	httpReq.Header.Set("Content-Type", "application/json")
	resp, err := client.Do(httpReq)
	if err != nil {
		return fmt.Sprintf("submission failed: %v", err)
	}
	defer resp.Body.Close()
	body, _ := io.ReadAll(resp.Body)
	if resp.StatusCode >= 200 && resp.StatusCode < 300 {
		return "submission accepted (simulated)"
	}
	return fmt.Sprintf("submission rejected: %s", string(body))
}

func isEUCountry(code string) bool {
	eu := map[string]bool{
		"AT":true,"BE":true,"BG":true,"HR":true,"CY":true,"CZ":true,"DK":true,"EE":true,"FI":true,"FR":true,"DE":true,"GR":true,"HU":true,"IE":true,"IT":true,"LV":true,"LT":true,"LU":true,"MT":true,"NL":true,"PL":true,"PT":true,"RO":true,"SK":true,"SI":true,"ES":true,"SE":true,
	}
	return eu[code]
}
