package handler

import (
	"context"
	"log"
	"math/big"
	"strconv"
	"time"

	financev1 "github.com/innowebix/pkg/pb/finance/v1"
	"github.com/innowebix/pkg/auth"
	"github.com/lib/pq"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"
)

func (s *FinanceServer) CreateFixedAsset(ctx context.Context, req *financev1.CreateFixedAssetRequest) (*financev1.CreateFixedAssetResponse, error) {
	tenantID := auth.GetTenantID(ctx)
	if tenantID == "" {
		return nil, status.Error(codes.Unauthenticated, "tenant context missing")
	}
	var asset financev1.FixedAsset
	err := s.DB.QueryRowContext(ctx,
		`INSERT INTO fixed_assets (tenant_id, asset_code, asset_name, purchase_date, purchase_cost, salvage_value, useful_life_months, depreciation_method, current_book_value)
		 VALUES ($1, $2, $3, $4, $5, $6, $7, $8, $5)
		 RETURNING id, tenant_id, asset_code, asset_name, purchase_date::text, purchase_cost::text, salvage_value::text, useful_life_months, depreciation_method, current_book_value::text, accumulated_depreciation::text, status`,
		tenantID, req.AssetCode, req.AssetName, req.PurchaseDate, req.PurchaseCost, req.SalvageValue, req.UsefulLifeMonths, req.DepreciationMethod,
	).Scan(&asset.Id, &asset.TenantId, &asset.AssetCode, &asset.AssetName, &asset.PurchaseDate,
		&asset.PurchaseCost, &asset.SalvageValue, &asset.UsefulLifeMonths, &asset.DepreciationMethod,
		&asset.CurrentBookValue, &asset.AccumulatedDepreciation, &asset.Status)
	if err != nil {
		if pgErr, ok := err.(*pq.Error); ok && pgErr.Code == "23505" {
			return nil, status.Error(codes.AlreadyExists, "asset code already exists")
		}
		return nil, status.Error(codes.Internal, "failed to create fixed asset")
	}
	return &financev1.CreateFixedAssetResponse{Asset: &asset}, nil
}

func (s *FinanceServer) ListFixedAssets(ctx context.Context, req *financev1.ListFixedAssetsRequest) (*financev1.ListFixedAssetsResponse, error) {
	tenantID := auth.GetTenantID(ctx)
	if tenantID == "" {
		return nil, status.Error(codes.Unauthenticated, "tenant context missing")
	}
	rows, err := s.DB.QueryContext(ctx,
		`SELECT id, tenant_id, asset_code, asset_name, purchase_date::text, purchase_cost::text, salvage_value::text, useful_life_months, depreciation_method, current_book_value::text, accumulated_depreciation::text, status
		 FROM fixed_assets WHERE tenant_id = $1`, tenantID)
	if err != nil {
		return nil, status.Error(codes.Internal, "failed to list assets")
	}
	defer rows.Close()
	var assets []*financev1.FixedAsset
	for rows.Next() {
		var a financev1.FixedAsset
		rows.Scan(&a.Id, &a.TenantId, &a.AssetCode, &a.AssetName, &a.PurchaseDate,
			&a.PurchaseCost, &a.SalvageValue, &a.UsefulLifeMonths, &a.DepreciationMethod,
			&a.CurrentBookValue, &a.AccumulatedDepreciation, &a.Status)
		assets = append(assets, &a)
	}
	return &financev1.ListFixedAssetsResponse{Assets: assets}, nil
}

func (s *FinanceServer) RunDepreciation(ctx context.Context, req *financev1.RunDepreciationRequest) (*financev1.RunDepreciationResponse, error) {
	tenantID := auth.GetTenantID(ctx)
	if tenantID == "" {
		return nil, status.Error(codes.Unauthenticated, "tenant context missing")
	}

	tx, err := s.DB.BeginTx(ctx, nil)
	if err != nil {
		return nil, status.Error(codes.Internal, "failed to begin transaction")
	}
	defer tx.Rollback()

	rows, err := tx.QueryContext(ctx,
		`SELECT id, purchase_cost, salvage_value, useful_life_months, depreciation_method, current_book_value, accumulated_depreciation
		 FROM fixed_assets WHERE tenant_id = $1 AND status = 'Active' FOR UPDATE`, tenantID)
	if err != nil {
		return nil, status.Error(codes.Internal, "failed to fetch active assets")
	}
	defer rows.Close()

	type assetInfo struct {
		id, cost, salvage, lifeMonths, method, bookValue, accumDep string
	}
	var assets []assetInfo
	for rows.Next() {
		var a assetInfo
		rows.Scan(&a.id, &a.cost, &a.salvage, &a.lifeMonths, &a.method, &a.bookValue, &a.accumDep)
		assets = append(assets, a)
	}
	rows.Close()

	totalDepreciation := new(big.Rat)
	processedCount := 0

	for _, a := range assets {
		costRat, _ := new(big.Rat).SetString(a.cost)
		salvageRat, _ := new(big.Rat).SetString(a.salvage)
		bookValueRat, _ := new(big.Rat).SetString(a.bookValue)
		lifeMonthsInt, _ := strconv.Atoi(a.lifeMonths)

		var deprAmount *big.Rat

		switch a.method {
		case "StraightLine":
			deprAmount = new(big.Rat).Sub(costRat, salvageRat)
			deprAmount.Quo(deprAmount, big.NewRat(int64(lifeMonthsInt), 1))
		case "DecliningBalance":
			rate := new(big.Rat).Quo(big.NewRat(2, 1), big.NewRat(int64(lifeMonthsInt), 1))
			deprAmount = new(big.Rat).Mul(bookValueRat, rate)
		case "MACRS":
			deprAmount = s.computeMacrsDepreciation(ctx, a.id, costRat, int(req.PeriodYear), int(req.PeriodMonth))
		default:
			deprAmount = new(big.Rat).Sub(costRat, salvageRat)
			deprAmount.Quo(deprAmount, big.NewRat(int64(lifeMonthsInt), 1))
		}

		remainingAfterDepr := new(big.Rat).Sub(bookValueRat, deprAmount)
		if remainingAfterDepr.Cmp(salvageRat) < 0 {
			deprAmount = new(big.Rat).Sub(bookValueRat, salvageRat)
			remainingAfterDepr = salvageRat
		}

		deprStr := ratToDecimalString(deprAmount)
		newBookValueStr := ratToDecimalString(remainingAfterDepr)

		_, err = tx.ExecContext(ctx,
			`UPDATE fixed_assets SET current_book_value = $1, accumulated_depreciation = accumulated_depreciation + $2, updated_at = now() WHERE id = $3`,
			newBookValueStr, deprStr, a.id)
		if err != nil {
			return nil, status.Error(codes.Internal, "failed to update asset")
		}

		_, err = tx.ExecContext(ctx,
			`INSERT INTO depreciation_schedules (asset_id, tenant_id, period_year, period_month, depreciation_amount, posted)
			 VALUES ($1, $2, $3, $4, $5, true)
			 ON CONFLICT (asset_id, period_year, period_month)
			 DO UPDATE SET depreciation_amount = EXCLUDED.depreciation_amount, posted = true`,
			a.id, tenantID, req.PeriodYear, req.PeriodMonth, deprStr)
		if err != nil {
			log.Printf("schedule insert error asset=%s: %v", a.id, err)
			return nil, status.Error(codes.Internal, "failed to insert depreciation schedule")
		}

		totalDepreciation.Add(totalDepreciation, deprAmount)
		processedCount++

		if remainingAfterDepr.Cmp(salvageRat) <= 0 {
			tx.ExecContext(ctx, `UPDATE fixed_assets SET status = 'FullyDepreciated' WHERE id = $1`, a.id)
		}
	}

	if processedCount == 0 {
		if err := tx.Commit(); err != nil {
			return nil, status.Error(codes.Internal, "failed to commit")
		}
		return &financev1.RunDepreciationResponse{AssetsProcessed: 0, JournalEntryId: ""}, nil
	}

	entryDate := time.Now().Format("2006-01-02")
	var periodID string
	err = tx.QueryRowContext(ctx,
		`SELECT fp.id FROM fiscal_periods fp
		 JOIN fiscal_years fy ON fp.fiscal_year_id = fy.id
		 WHERE fy.tenant_id = $1 AND fp.is_open AND $2 BETWEEN fp.start_date AND fp.end_date`,
		tenantID, entryDate).Scan(&periodID)
	if err != nil {
		return nil, status.Error(codes.FailedPrecondition, "no open period for today")
	}

	var entryNumber int64
	err = tx.QueryRowContext(ctx,
		`INSERT INTO tenant_sequences (tenant_id, sequence_name, current_value)
		 VALUES ($1, 'journal_entry_number', 1)
		 ON CONFLICT (tenant_id, sequence_name) DO UPDATE SET current_value = tenant_sequences.current_value + 1
		 RETURNING current_value`, tenantID).Scan(&entryNumber)
	if err != nil {
		return nil, status.Error(codes.Internal, "failed to generate entry number")
	}

	var journalID string
	err = tx.QueryRowContext(ctx,
		`INSERT INTO journal_entries (tenant_id, entry_number, fiscal_period_id, entry_date, reference, description, source_type)
		 VALUES ($1, $2, $3, $4, 'DEPR', 'Monthly depreciation', 'depreciation')
		 RETURNING id`,
		tenantID, entryNumber, periodID, entryDate).Scan(&journalID)
	if err != nil {
		return nil, status.Error(codes.Internal, "failed to create journal entry")
	}

	var deprExpenseAccountID string
	_ = tx.QueryRowContext(ctx,
		`SELECT id FROM chart_of_accounts WHERE tenant_id = $1 AND account_name ILIKE '%depreciation%' AND account_type = 'Expense' LIMIT 1`,
		tenantID).Scan(&deprExpenseAccountID)
	if deprExpenseAccountID == "" {
		return nil, status.Error(codes.FailedPrecondition, "no Depreciation Expense account found; create one")
	}

	var accumAccountID string
	_ = tx.QueryRowContext(ctx,
		`SELECT id FROM chart_of_accounts WHERE tenant_id = $1 AND account_name ILIKE '%accumulated%depreciation%' AND account_type = 'Asset' LIMIT 1`,
		tenantID).Scan(&accumAccountID)
	if accumAccountID == "" {
		return nil, status.Error(codes.FailedPrecondition, "no Accumulated Depreciation account found; create one")
	}

	totalDepStr := ratToDecimalString(totalDepreciation)
	_, err = tx.ExecContext(ctx,
		`INSERT INTO journal_entry_lines (journal_entry_id, account_id, debit_amount, credit_amount, description)
		 VALUES ($1, $2, $3, 0, 'Monthly depreciation')`,
		journalID, deprExpenseAccountID, totalDepStr)
	if err != nil {
		return nil, status.Error(codes.Internal, "failed to insert depreciation expense line")
	}

	_, err = tx.ExecContext(ctx,
		`INSERT INTO journal_entry_lines (journal_entry_id, account_id, debit_amount, credit_amount, description)
		 VALUES ($1, $2, 0, $3, 'Monthly depreciation')`,
		journalID, accumAccountID, totalDepStr)
	if err != nil {
		return nil, status.Error(codes.Internal, "failed to insert accumulated depreciation line")
	}

	_, err = tx.ExecContext(ctx, `UPDATE journal_entries SET status = 'Posted', posted_at = now() WHERE id = $1`, journalID)
	if err != nil {
		return nil, status.Error(codes.Internal, "failed to mark posted")
	}
	_, err = tx.ExecContext(ctx,
		`INSERT INTO account_balances (tenant_id, account_id, fiscal_year, period_number, period_debit, period_credit)
		 SELECT je.tenant_id, jel.account_id, EXTRACT(year FROM je.entry_date)::int, EXTRACT(month FROM je.entry_date)::int,
		        SUM(jel.debit_amount), SUM(jel.credit_amount)
		 FROM journal_entries je JOIN journal_entry_lines jel ON je.id = jel.journal_entry_id
		 WHERE je.id = $1
		 GROUP BY je.tenant_id, jel.account_id, EXTRACT(year FROM je.entry_date), EXTRACT(month FROM je.entry_date)
		 ON CONFLICT (tenant_id, account_id, fiscal_year, period_number) DO UPDATE SET
		    period_debit = account_balances.period_debit + EXCLUDED.period_debit,
		    period_credit = account_balances.period_credit + EXCLUDED.period_credit`,
		journalID)
	if err != nil {
		return nil, status.Error(codes.Internal, "failed to update balances")
	}

	if err := tx.Commit(); err != nil {
		return nil, status.Error(codes.Internal, "failed to commit depreciation run")
	}

	return &financev1.RunDepreciationResponse{
		AssetsProcessed: int32(processedCount),
		JournalEntryId:  journalID,
	}, nil
}

func (s *FinanceServer) GetDepreciationSchedule(ctx context.Context, req *financev1.GetDepreciationScheduleRequest) (*financev1.GetDepreciationScheduleResponse, error) {
	tenantID := auth.GetTenantID(ctx)
	if tenantID == "" {
		return nil, status.Error(codes.Unauthenticated, "tenant context missing")
	}
	rows, err := s.DB.QueryContext(ctx,
		`SELECT id, asset_id, period_year, period_month, depreciation_amount::text, posted
		 FROM depreciation_schedules WHERE tenant_id = $1 AND asset_id = $2 ORDER BY period_year, period_month`,
		tenantID, req.AssetId)
	if err != nil {
		return nil, status.Error(codes.Internal, "failed to fetch schedule")
	}
	defer rows.Close()
	var schedule []*financev1.DepreciationScheduleLine
	for rows.Next() {
		var l financev1.DepreciationScheduleLine
		rows.Scan(&l.Id, &l.AssetId, &l.PeriodYear, &l.PeriodMonth, &l.DepreciationAmount, &l.Posted)
		schedule = append(schedule, &l)
	}
	return &financev1.GetDepreciationScheduleResponse{Schedule: schedule}, nil
}
