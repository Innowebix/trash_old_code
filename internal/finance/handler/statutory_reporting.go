package handler

import (
	"context"
	"math/big"

	"github.com/innowebix/pkg/auth"
	financev1 "github.com/innowebix/pkg/pb/finance/v1"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"
)

func (s *FinanceServer) CreateGAAPProfile(ctx context.Context, req *financev1.CreateGAAPProfileRequest) (*financev1.CreateGAAPProfileResponse, error) {
	tenantID := auth.GetTenantID(ctx)
	if tenantID == "" {
		return nil, status.Error(codes.Unauthenticated, "tenant context missing")
	}

	var prof financev1.GAAPProfile
	err := s.DB.QueryRowContext(ctx, `
		INSERT INTO gaap_profiles (tenant_id, profile_code, profile_name, country_code, currency)
		VALUES ($1, $2, $3, $4, $5)
		RETURNING id, tenant_id, profile_code, profile_name, COALESCE(country_code,''), COALESCE(currency,''), is_active`,
		tenantID, req.ProfileCode, req.ProfileName, req.CountryCode, req.Currency,
	).Scan(&prof.Id, &prof.TenantId, &prof.ProfileCode, &prof.ProfileName, &prof.CountryCode, &prof.Currency, &prof.IsActive)
	if err != nil {
		return nil, status.Errorf(codes.Internal, "failed to create GAAP profile: %v", err)
	}
	return &financev1.CreateGAAPProfileResponse{Profile: &prof}, nil
}

func (s *FinanceServer) CreateStatutoryMapping(ctx context.Context, req *financev1.CreateStatutoryMappingRequest) (*financev1.CreateStatutoryMappingResponse, error) {
	tenantID := auth.GetTenantID(ctx)
	if tenantID == "" {
		return nil, status.Error(codes.Unauthenticated, "tenant context missing")
	}

	var mapping financev1.StatutoryCOAMapping
	err := s.DB.QueryRowContext(ctx, `
		INSERT INTO statutory_coa_mappings (tenant_id, gaap_profile_id, local_account_id, statutory_code, statutory_label, balance_type)
		VALUES ($1, $2, $3, $4, $5, $6)
		RETURNING id, tenant_id, gaap_profile_id, COALESCE(local_account_id::text,''), statutory_code, COALESCE(statutory_label,''), balance_type`,
		tenantID, req.GaapProfileId, req.LocalAccountId, req.StatutoryCode, req.StatutoryLabel, req.BalanceType,
	).Scan(&mapping.Id, &mapping.TenantId, &mapping.GaapProfileId, &mapping.LocalAccountId, &mapping.StatutoryCode, &mapping.StatutoryLabel, &mapping.BalanceType)
	if err != nil {
		return nil, status.Errorf(codes.Internal, "failed to create statutory mapping: %v", err)
	}
	return &financev1.CreateStatutoryMappingResponse{Mapping: &mapping}, nil
}

func (s *FinanceServer) GenerateStatutoryReport(ctx context.Context, req *financev1.StatutoryReportRequest) (*financev1.StatutoryReportResponse, error) {
	tenantID := auth.GetTenantID(ctx)
	if tenantID == "" {
		return nil, status.Error(codes.Unauthenticated, "tenant context missing")
	}

	// Only French Balance Sheet is implemented for now
	if req.ReportCode != "FR_BALANCE_SHEET" {
		return nil, status.Error(codes.Unimplemented, "only FR_BALANCE_SHEET is implemented")
	}

	// Get the GAAP profile
	var profileCode string
	err := s.DB.QueryRowContext(ctx, `SELECT profile_code FROM gaap_profiles WHERE id = $1 AND tenant_id = $2`, req.GaapProfileId, tenantID).Scan(&profileCode)
	if err != nil {
		return nil, status.Error(codes.NotFound, "GAAP profile not found")
	}

	// Fetch all statutory codes with aggregate local balances for the given period
	rows, err := s.DB.QueryContext(ctx, `
		SELECT scm.statutory_code, COALESCE(scm.statutory_label, ''), scm.balance_type,
		       COALESCE(SUM(COALESCE(ab.period_debit,0) - COALESCE(ab.period_credit,0)), 0)::text
		FROM statutory_coa_mappings scm
		LEFT JOIN account_balances ab ON scm.local_account_id = ab.account_id AND ab.tenant_id = scm.tenant_id
		                        AND ab.fiscal_year = (SELECT year FROM fiscal_years WHERE id = $2)
		                        AND ab.period_number = $3
		WHERE scm.tenant_id = $1 AND scm.gaap_profile_id = $4
		GROUP BY scm.statutory_code, scm.statutory_label, scm.balance_type
		ORDER BY scm.statutory_code`, tenantID, req.FiscalYearId, req.PeriodNumber, req.GaapProfileId)
	if err != nil {
		return nil, status.Error(codes.Internal, "failed to fetch statutory balances")
	}
	defer rows.Close()

	// Organize into sections: Actif (assets), Passif (liabilities + equity)
	actifLines := []*financev1.StatutoryReportLine{}
	passifLines := []*financev1.StatutoryReportLine{}
	totalActif := new(big.Rat)
	totalPassif := new(big.Rat)

	for rows.Next() {
		var code, label, balType, amtStr string
		rows.Scan(&code, &label, &balType, &amtStr)
		line := &financev1.StatutoryReportLine{
			StatutoryCode:  code,
			StatutoryLabel: label,
			Amount:         amtStr,
		}
		amtRat, _ := new(big.Rat).SetString(amtStr)
		if balType == "Asset" {
			actifLines = append(actifLines, line)
			totalActif.Add(totalActif, amtRat)
		} else {
			passifLines = append(passifLines, line)
			totalPassif.Add(totalPassif, amtRat)
		}
	}

	return &financev1.StatutoryReportResponse{
		GaapProfileCode: profileCode,
		ReportName:      "Bilan (French GAAP Balance Sheet)",
		Sections: []*financev1.StatutoryReportSection{
			{
				SectionName:  "ACTIF (Assets)",
				Lines:        actifLines,
				SectionTotal: ratToDecimalString(totalActif),
			},
			{
				SectionName:  "PASSIF (Liabilities & Equity)",
				Lines:        passifLines,
				SectionTotal: ratToDecimalString(totalPassif),
			},
		},
		TotalActif:  ratToDecimalString(totalActif),
		TotalPassif: ratToDecimalString(totalPassif),
	}, nil
}
