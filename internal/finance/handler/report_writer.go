package handler

import (
	"context"
	"encoding/csv"
	"fmt"
	"strings"

	financev1 "github.com/innowebix/pkg/pb/finance/v1"
	"github.com/innowebix/pkg/auth"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"
)

// CreateReportDefinition saves a new custom report SQL
func (s *FinanceServer) CreateReportDefinition(ctx context.Context, req *financev1.CreateReportDefinitionRequest) (*financev1.CreateReportDefinitionResponse, error) {
	tenantID := auth.GetTenantID(ctx)
	if tenantID == "" {
		return nil, status.Error(codes.Unauthenticated, "tenant context missing")
	}

	var id string
	err := s.DB.QueryRowContext(ctx, `
		INSERT INTO report_definitions (tenant_id, report_name, query_content, parameters)
		VALUES ($1, $2, $3, COALESCE($4::jsonb, '{}'))
		RETURNING id`, tenantID, req.ReportName, req.QueryContent, req.Parameters).Scan(&id)
	if err != nil {
		return nil, status.Error(codes.Internal, "failed to create report definition")
	}
	return &financev1.CreateReportDefinitionResponse{ReportId: id}, nil
}

// GetCustomReport executes a saved report and returns CSV results
func (s *FinanceServer) GetCustomReport(ctx context.Context, req *financev1.GetCustomReportRequest) (*financev1.GetCustomReportResponse, error) {
	tenantID := auth.GetTenantID(ctx)
	if tenantID == "" {
		return nil, status.Error(codes.Unauthenticated, "tenant context missing")
	}

	var queryContent, parameters string
	err := s.DB.QueryRowContext(ctx, `
		SELECT query_content, COALESCE(parameters::text,'{}')
		FROM report_definitions WHERE id = $1 AND tenant_id = $2`,
		req.ReportId, tenantID).Scan(&queryContent, &parameters)
	if err != nil {
		return nil, status.Error(codes.NotFound, "report definition not found")
	}

	// Replace parameter placeholders like {{param}} with request values
	for key, val := range req.ParamValues {
		placeholder := fmt.Sprintf("{{%s}}", key)
		queryContent = strings.ReplaceAll(queryContent, placeholder, val)
	}

	// Execute the query
	rows, err := s.DB.QueryContext(ctx, queryContent)
	if err != nil {
		return nil, status.Error(codes.Internal, fmt.Sprintf("report query failed: %v", err))
	}
	defer rows.Close()

	columns, _ := rows.Columns()
	var sb strings.Builder
	writer := csv.NewWriter(&sb)
	_ = writer.Write(columns)

	// Scan each row into a []interface{} and convert to strings
	for rows.Next() {
		vals := make([]interface{}, len(columns))
		valPtrs := make([]interface{}, len(columns))
		for i := range vals {
			valPtrs[i] = &vals[i]
		}
		rows.Scan(valPtrs...)
		rowStrs := make([]string, len(columns))
		for i, v := range vals {
			if v == nil {
				rowStrs[i] = ""
			} else {
				rowStrs[i] = fmt.Sprintf("%v", v)
			}
		}
		_ = writer.Write(rowStrs)
	}
	writer.Flush()

	return &financev1.GetCustomReportResponse{CsvData: sb.String()}, nil
}
