package handler

import (
	"context"
	"math/big"

	financev1 "github.com/innowebix/pkg/pb/finance/v1"
	"github.com/innowebix/pkg/auth"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"
)

func (s *FinanceServer) TranslateBalanceSheet(ctx context.Context, req *financev1.TranslateBalanceSheetRequest) (*financev1.TranslateBalanceSheetResponse, error) {
	tenantID := auth.GetTenantID(ctx)
	if tenantID == "" {
		return nil, status.Error(codes.Unauthenticated, "tenant context missing")
	}

	// Get functional currency
	var functionalCurrency string
	_ = s.DB.QueryRowContext(ctx, `SELECT functional_currency FROM legal_entities WHERE tenant_id = $1 AND is_primary = true`, tenantID).Scan(&functionalCurrency)
	if functionalCurrency == "" {
		functionalCurrency = "USD"
	}

	// Get balance sheet for the period
	bsResp, err := s.GetBalanceSheet(ctx, &financev1.BalanceSheetRequest{
		FiscalYearId:  req.FiscalYearId,
		PeriodNumber: req.PeriodNumber,
	})
	if err != nil {
		return nil, err
	}

	// Get the period-end rate for each account's currency? Only one rate for the whole sheet.
	var rateStr string
	err = s.DB.QueryRowContext(ctx, `
		SELECT rate::text FROM exchange_rates
		WHERE tenant_id = $1 AND from_currency = $2 AND to_currency = $3 AND rate_type = 'PeriodEnd'
		ORDER BY rate_date DESC LIMIT 1`,
		tenantID, functionalCurrency, req.ReportingCurrency).Scan(&rateStr)
	if err != nil {
		return nil, status.Error(codes.FailedPrecondition, "no exchange rate found for translation")
	}
	rateRat, _ := new(big.Rat).SetString(rateStr)

	// Translate all lines
	translate := func(lines []*financev1.BalanceSheetLine) []*financev1.BalanceSheetLine {
		var trans []*financev1.BalanceSheetLine
		for _, l := range lines {
			amtRat, _ := new(big.Rat).SetString(l.Amount)
			transAmt := new(big.Rat).Mul(amtRat, rateRat)
			trans = append(trans, &financev1.BalanceSheetLine{
				AccountId:    l.AccountId,
				AccountCode:  l.AccountCode,
				AccountName:  l.AccountName,
				Amount:       ratToDecimalString(transAmt),
			})
		}
		return trans
	}

	transAssets := translate(bsResp.AssetLines)
	transLiab := translate(bsResp.LiabilityLines)
	transEquity := translate(bsResp.EquityLines)

	totalAssets := sumAmounts(transAssets)
	totalLiabilities := sumAmounts(transLiab)
	totalEquity := sumAmounts(transEquity)

	// Compute Cumulative Translation Adjustment
	totalLiabilityPlusEquity := new(big.Rat).Add(totalLiabilities, totalEquity)
	cta := new(big.Rat).Sub(totalAssets, totalLiabilityPlusEquity)

	return &financev1.TranslateBalanceSheetResponse{
		ReportingCurrency:        req.ReportingCurrency,
		TranslatedAssetLines:     transAssets,
		TranslatedTotalAssets:    ratToDecimalString(totalAssets),
		TranslatedLiabilityLines: transLiab,
		TranslatedTotalLiabilities: ratToDecimalString(totalLiabilities),
		TranslatedEquityLines:    transEquity,
		TranslatedTotalEquity:    ratToDecimalString(totalEquity),
		TranslationAdjustment:    ratToDecimalString(cta),
	}, nil
}

func sumAmounts(lines []*financev1.BalanceSheetLine) *big.Rat {
	total := new(big.Rat)
	for _, l := range lines {
		r, _ := new(big.Rat).SetString(l.Amount)
		total.Add(total, r)
	}
	return total
}
