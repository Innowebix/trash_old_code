package handler

import (
	"context"
	"encoding/csv"
	"encoding/json"
	"strings"

	financev1 "github.com/innowebix/pkg/pb/finance/v1"
	"github.com/innowebix/pkg/auth"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"
)

func (s *FinanceServer) CreateReportDefinition(ctx context.Context, req *financev1.CreateReportDefinitionRequest) (*financev1.CreateReportDefinitionResponse, error) {
	tenantID := auth.GetTenantID(ctx)
	if tenantID == "" {
		return nil, status.Error(codes.Unauthenticated, "tenant context missing")
	}

	var rd financev1.ReportDefinition
	err := s.DB.QueryRowContext(ctx,
		`INSERT INTO report_definitions (tenant_id, report_name, description, query_content, parameters)
		 VALUES ($1, $2, $3, $4, COALESCE(NULLIF($5,'')::jsonb, '[]'::jsonb))
		 RETURNING id, tenant_id, report_name, COALESCE(description,''), query_content, parameters::text`,
		tenantID, req.ReportName, req.Description, req.QueryContent, req.Parameters,
	).Scan(&rd.Id, &rd.TenantId, &rd.ReportName, &rd.Description, &rd.QueryContent, &rd.Parameters)
	if err != nil {
		return nil, status.Errorf(codes.Internal, "failed to create report definition: %v", err)
	}
	return &financev1.CreateReportDefinitionResponse{Report: &rd}, nil
}

func (s *FinanceServer) ListReportDefinitions(ctx context.Context, req *financev1.ListReportDefinitionsRequest) (*financev1.ListReportDefinitionsResponse, error) {
	tenantID := auth.GetTenantID(ctx)
	if tenantID == "" {
		return nil, status.Error(codes.Unauthenticated, "tenant context missing")
	}

	rows, err := s.DB.QueryContext(ctx,
		`SELECT id, tenant_id, report_name, COALESCE(description,''), query_content, COALESCE(parameters::text,'[]')
		 FROM report_definitions WHERE tenant_id = $1`, tenantID)
	if err != nil {
		return nil, status.Error(codes.Internal, "failed to list report definitions")
	}
	defer rows.Close()

	var reports []*financev1.ReportDefinition
	for rows.Next() {
		var r financev1.ReportDefinition
		rows.Scan(&r.Id, &r.TenantId, &r.ReportName, &r.Description, &r.QueryContent, &r.Parameters)
		reports = append(reports, &r)
	}
	return &financev1.ListReportDefinitionsResponse{Reports: reports}, nil
}

func (s *FinanceServer) ExecuteReport(ctx context.Context, req *financev1.ExecuteReportRequest) (*financev1.ExecuteReportResponse, error) {
	tenantID := auth.GetTenantID(ctx)
	if tenantID == "" {
		return nil, status.Error(codes.Unauthenticated, "tenant context missing")
	}

	// Fetch the report definition
	var queryContent, paramDefs string
	err := s.DB.QueryRowContext(ctx,
		`SELECT query_content, COALESCE(parameters::text,'[]') FROM report_definitions WHERE id = $1 AND tenant_id = $2`,
		req.ReportId, tenantID).Scan(&queryContent, &paramDefs)
	if err != nil {
		return nil, status.Error(codes.NotFound, "report definition not found")
	}

	// Parse user-provided parameters
	paramValues := map[string]string{}
	if req.Parameters != "" {
		json.Unmarshal([]byte(req.Parameters), &paramValues)
	}

	// Simple placeholder replacement: {{param_name}} -> value
	resolvedQuery := queryContent
	for k, v := range paramValues {
		resolvedQuery = strings.ReplaceAll(resolvedQuery, "{{"+k+"}}", v)
	}

	// Execute the query
	rows, err := s.DB.QueryContext(ctx, resolvedQuery)
	if err != nil {
		return nil, status.Errorf(codes.Internal, "query execution failed: %v", err)
	}
	defer rows.Close()

	columns, err := rows.Columns()
	if err != nil {
		return nil, status.Error(codes.Internal, "failed to get columns")
	}

	var csvRows []string
	var sb strings.Builder
	writer := csv.NewWriter(&sb)

	// Write header
	writer.Write(columns)

	// Scan rows
	values := make([]interface{}, len(columns))
	valuePtrs := make([]interface{}, len(columns))
	for i := range columns {
		valuePtrs[i] = &values[i]
	}

	for rows.Next() {
		rows.Scan(valuePtrs...)
		record := make([]string, len(columns))
		for i, val := range values {
			if val == nil {
				record[i] = ""
			} else {
				// Convert all values to string representation
				b, _ := json.Marshal(val)
				record[i] = strings.Trim(string(b), "\"")
			}
		}
		writer.Write(record)
		csvRows = append(csvRows, strings.Join(record, ","))
	}
	writer.Flush()

	return &financev1.ExecuteReportResponse{
		Columns: columns,
		Rows:    csvRows,
		RawCsv:  sb.String(),
	}, nil
}
