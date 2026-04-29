package handler

import (
	"context"
	"encoding/csv"
	"strings"

	financev1 "github.com/innowebix/pkg/pb/finance/v1"
	"github.com/innowebix/pkg/auth"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"
)

func (s *FinanceServer) ImportChartOfAccounts(ctx context.Context, req *financev1.ImportChartOfAccountsRequest) (*financev1.ImportChartOfAccountsResponse, error) {
	tenantID := auth.GetTenantID(ctx)
	if tenantID == "" {
		return nil, status.Error(codes.Unauthenticated, "tenant context missing")
	}

	r := csv.NewReader(strings.NewReader(req.CsvData))
	records, err := r.ReadAll()
	if err != nil {
		return nil, status.Error(codes.InvalidArgument, "invalid CSV format")
	}
	if len(records) < 2 {
		return nil, status.Error(codes.InvalidArgument, "CSV must have header + at least one row")
	}

	tx, err := s.DB.BeginTx(ctx, nil)
	if err != nil {
		return nil, status.Error(codes.Internal, "begin tx failed")
	}
	defer tx.Rollback()

	imported := 0
	for i, row := range records[1:] {
		if len(row) < 3 {
			continue
		}
		code, name, accountType := strings.TrimSpace(row[0]), strings.TrimSpace(row[1]), strings.TrimSpace(row[2])
		normalBalance := "Debit"
		if accountType == "Liability" || accountType == "Equity" || accountType == "Revenue" {
			normalBalance = "Credit"
		}

		_, err := tx.ExecContext(ctx, `
			INSERT INTO chart_of_accounts (tenant_id, account_code, account_name, account_type, normal_balance)
			VALUES ($1, $2, $3, $4, $5)
			ON CONFLICT (tenant_id, account_code) DO NOTHING`,
			tenantID, code, name, accountType, normalBalance)
		if err == nil {
			imported++
		}
		_ = i // suppress unused
	}

	if err := tx.Commit(); err != nil {
		return nil, status.Error(codes.Internal, "commit failed")
	}

	return &financev1.ImportChartOfAccountsResponse{ImportedCount: int32(imported)}, nil
}
