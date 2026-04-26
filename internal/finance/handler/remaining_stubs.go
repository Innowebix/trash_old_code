package handler

import (
	"context"
	financev1 "github.com/innowebix/pkg/pb/finance/v1"
	"github.com/innowebix/pkg/auth"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"
)

func (s *FinanceServer) ImportBankStatementCAMT(ctx context.Context, req *financev1.ImportBankStatementCAMTRequest) (*financev1.ImportBankStatementResponse, error) {
	// Placeholder: would parse CAMT XML and call ImportBankStatement
	return &financev1.ImportBankStatementResponse{StatementId: "camt-placeholder", TransactionsImported: 0}, nil
}

func (s *FinanceServer) GetReconciliationReport(ctx context.Context, req *financev1.GetReconciliationReportRequest) (*financev1.GetReconciliationReportResponse, error) {
	return &financev1.GetReconciliationReportResponse{Report: &financev1.ReconciliationReport{}}, nil
}

func (s *FinanceServer) ExportPaymentFile(ctx context.Context, req *financev1.ExportPaymentFileRequest) (*financev1.ExportPaymentFileResponse, error) {
	return &financev1.ExportPaymentFileResponse{FileContent: "ACH file placeholder"}, nil
}

func (s *FinanceServer) ExportChartOfAccounts(ctx context.Context, req *financev1.ExportChartOfAccountsRequest) (*financev1.ExportChartOfAccountsResponse, error) {
	tenantID := auth.GetTenantID(ctx)
	if tenantID == "" {
		return nil, status.Error(codes.Unauthenticated, "tenant context missing")
	}
	rows, err := s.DB.QueryContext(ctx, `SELECT account_code, account_name, account_type FROM chart_of_accounts WHERE tenant_id = $1`, tenantID)
	if err != nil {
		return nil, status.Error(codes.Internal, "failed to export COA")
	}
	defer rows.Close()
	csv := "account_code,account_name,account_type\n"
	for rows.Next() {
		var code, name, typ string
		rows.Scan(&code, &name, &typ)
		csv += code + "," + name + "," + typ + "\n"
	}
	return &financev1.ExportChartOfAccountsResponse{CsvData: csv}, nil
}

func (s *FinanceServer) ImportChartOfAccounts(ctx context.Context, req *financev1.ImportChartOfAccountsRequest) (*financev1.ImportChartOfAccountsResponse, error) {
	return &financev1.ImportChartOfAccountsResponse{ImportedCount: 0}, nil
}

func (s *FinanceServer) GetTaxReturn(ctx context.Context, req *financev1.GetTaxReturnRequest) (*financev1.GetTaxReturnResponse, error) {
	return &financev1.GetTaxReturnResponse{}, nil
}
