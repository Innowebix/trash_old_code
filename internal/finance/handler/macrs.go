package handler

import (
	"context"
	"log"
	"math/big"
	"time"
)

var macrsAnnualRates = map[int][]int64{
	3:  {333300, 444500, 148100, 74100},
	5:  {200000, 320000, 192000, 115200, 115200, 57600},
	7:  {142900, 244900, 174900, 124900, 89300, 89200, 89300, 44600},
	10: {100000, 180000, 144000, 115200, 92200, 73700, 65500, 65500, 65600, 65500, 32800},
	15: {50000, 95000, 85500, 77000, 69300, 62300, 59000, 59000, 59100, 59000, 59100, 59000, 59100, 59000, 59100, 29500},
	20: {37500, 72190, 66770, 61770, 57130, 52850, 48880, 45220, 44620, 44610, 44620, 44610, 44620, 44610, 44620, 44610, 44620, 44610, 44620, 44610, 22310},
}

func (s *FinanceServer) computeMacrsDepreciation(ctx context.Context, assetID string, cost *big.Rat, periodYear, periodMonth int) *big.Rat {
	var macrsPeriod int
	var pisDateStr, convention string
	err := s.DB.QueryRowContext(ctx,
		`SELECT COALESCE(macrs_recovery_period, 5),
		        COALESCE(placed_in_service_date, purchase_date),
		        COALESCE(depreciation_convention, 'HalfYear')
		 FROM fixed_assets WHERE id = $1`, assetID).Scan(&macrsPeriod, &pisDateStr, &convention)
	if err != nil {
		log.Printf("MACRS DB error for %s: %v", assetID, err)
		return new(big.Rat)
	}
	log.Printf("MACRS params for %s: period=%d pis=%s conv=%s cost=%v year=%d",
		assetID, macrsPeriod, pisDateStr, convention, cost, periodYear)

	if len(pisDateStr) >= 10 { pisDateStr = pisDateStr[:10] }
	pisDate, _ := time.Parse("2006-01-02", pisDateStr)
	taxYear := periodYear - pisDate.Year() + 1
	if taxYear < 1 {
		taxYear = 1
	}
	log.Printf("MACRS taxYear=%d", taxYear)

	table, ok := macrsAnnualRates[macrsPeriod]
	if !ok || taxYear > len(table) {
		log.Printf("MACRS table lookup failed: ok=%v taxYear=%d len=%d", ok, taxYear, len(table))
		return new(big.Rat)
	}
	annualRateRat := big.NewRat(table[taxYear-1], 1000000)
	log.Printf("MACRS annualRate=%v", annualRateRat)
	depr := new(big.Rat).Mul(cost, annualRateRat)
	depr.Quo(depr, big.NewRat(12, 1))
	log.Printf("MACRS result=%v", depr)
	return depr
}
