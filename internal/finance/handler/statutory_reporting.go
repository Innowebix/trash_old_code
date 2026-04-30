package handler

import (
	"context"
	"math/big"

	financev1 "github.com/innowebix/pkg/pb/finance/v1"
	"github.com/innowebix/pkg/auth"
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

	var assetSectionName, liabSectionName, reportName string
	switch req.ReportCode {
	// existing 8
	case "FR_BALANCE_SHEET":
		assetSectionName = "ACTIF (Assets)"
		liabSectionName = "PASSIF (Liabilities & Equity)"
		reportName = "Bilan (French GAAP Balance Sheet)"
	case "UK_BALANCE_SHEET":
		assetSectionName = "ASSETS"
		liabSectionName = "LIABILITIES & CAPITAL"
		reportName = "Balance Sheet (UK GAAP)"
	case "DE_BALANCE_SHEET":
		assetSectionName = "AKTIVA (Vermögen)"
		liabSectionName = "PASSIVA (Kapital)"
		reportName = "Bilanz (German HGB Balance Sheet)"
	case "JP_BALANCE_SHEET":
		assetSectionName = "資産の部 (ASSETS)"
		liabSectionName = "負債及び純資産の部 (LIABILITIES & NET ASSETS)"
		reportName = "貸借対照表 (Japan J-GAAP Balance Sheet)"
	case "IN_BALANCE_SHEET":
		assetSectionName = "ASSETS (Schedule III)"
		liabSectionName = "EQUITY & LIABILITIES (Schedule III)"
		reportName = "Balance Sheet (India Ind AS)"
	case "AU_BALANCE_SHEET":
		assetSectionName = "ASSETS"
		liabSectionName = "LIABILITIES & EQUITY"
		reportName = "Statement of Financial Position (Australia AASB)"
	case "BR_BALANCE_SHEET":
		assetSectionName = "ATIVO"
		liabSectionName = "PASSIVO + PATRIMÔNIO LÍQUIDO"
		reportName = "Balanço Patrimonial (Brazil CPC)"
	case "MX_BALANCE_SHEET":
		assetSectionName = "ACTIVO"
		liabSectionName = "PASIVO + CAPITAL CONTABLE"
		reportName = "Estado de Situación Financiera (Mexico NIF)"
	// new 7
	case "CN_BALANCE_SHEET":
		assetSectionName = "资产 (ASSETS)"
		liabSectionName = "负债和所有者权益 (LIABILITIES & EQUITY)"
		reportName = "资产负债表 (China CAS Balance Sheet)"
	case "KR_BALANCE_SHEET":
		assetSectionName = "자산 (ASSETS)"
		liabSectionName = "부채 및 자본 (LIABILITIES & EQUITY)"
		reportName = "재무상태표 (South Korea K-IFRS Balance Sheet)"
	case "CA_BALANCE_SHEET":
		assetSectionName = "ASSETS"
		liabSectionName = "LIABILITIES & SHAREHOLDERS' EQUITY"
		reportName = "Statement of Financial Position (Canada ASPE/IFRS)"
	case "ZA_BALANCE_SHEET":
		assetSectionName = "ASSETS"
		liabSectionName = "EQUITY & LIABILITIES"
		reportName = "Statement of Financial Position (South Africa SA GAAP)"
	case "RU_BALANCE_SHEET":
		assetSectionName = "АКТИВ"
		liabSectionName = "ПАССИВ"
		reportName = "Бухгалтерский баланс (Russia RAP)"
	case "SG_BALANCE_SHEET":
		assetSectionName = "ASSETS"
		liabSectionName = "LIABILITIES & EQUITY"
		reportName = "Statement of Financial Position (Singapore SFRS)"
	case "AE_BALANCE_SHEET":
		assetSectionName = "ASSETS"
		liabSectionName = "LIABILITIES & EQUITY"
		reportName = "Statement of Financial Position (UAE IFRS)"
	default:
		return nil, status.Error(codes.Unimplemented, "unsupported report code")
	}

	var profileCode string
	err := s.DB.QueryRowContext(ctx, `SELECT profile_code FROM gaap_profiles WHERE id = $1 AND tenant_id = $2`, req.GaapProfileId, tenantID).Scan(&profileCode)
	if err != nil {
		return nil, status.Error(codes.NotFound, "GAAP profile not found")
	}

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

	assetLines := []*financev1.StatutoryReportLine{}
	liabLines := []*financev1.StatutoryReportLine{}
	totalAsset := new(big.Rat)
	totalLiab := new(big.Rat)

	for rows.Next() {
		var code, label, balType, amtStr string
		rows.Scan(&code, &label, &balType, &amtStr)
		line := &financev1.StatutoryReportLine{StatutoryCode: code, StatutoryLabel: label, Amount: amtStr}
		amtRat, _ := new(big.Rat).SetString(amtStr)
		if balType == "Asset" {
			assetLines = append(assetLines, line)
			totalAsset.Add(totalAsset, amtRat)
		} else {
			liabLines = append(liabLines, line)
			totalLiab.Add(totalLiab, amtRat)
		}
	}

	return &financev1.StatutoryReportResponse{
		GaapProfileCode: profileCode,
		ReportName:      reportName,
		Sections: []*financev1.StatutoryReportSection{
			{SectionName: assetSectionName, Lines: assetLines, SectionTotal: ratToDecimalString(totalAsset)},
			{SectionName: liabSectionName, Lines: liabLines, SectionTotal: ratToDecimalString(totalLiab)},
		},
		TotalActif:  ratToDecimalString(totalAsset),
		TotalPassif: ratToDecimalString(totalLiab),
	}, nil
}
