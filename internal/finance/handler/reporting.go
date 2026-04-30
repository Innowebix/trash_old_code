package handler

import (
	"context"
	"fmt"
	"strconv"

	financev1 "github.com/innowebix/pkg/pb/finance/v1"
	"github.com/innowebix/pkg/auth"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"
)

func (s *FinanceServer) GetReport(ctx context.Context, req *financev1.ReportRequest) (*financev1.ReportResponse, error) {
	tenantID := auth.GetTenantID(ctx)
	if tenantID == "" {
		return nil, status.Error(codes.Unauthenticated, "tenant context missing")
	}

	switch req.ReportType {
	case "revenue_trend":
		return s.revenueTrendReport(ctx, tenantID, req.Parameters)
	case "ar_aging_summary":
		return s.arAgingSummaryReport(ctx, tenantID, req.Parameters)
	case "ap_aging_summary":
		return s.apAgingSummaryReport(ctx, tenantID, req.Parameters)
	case "top_customers":
		return s.topCustomersReport(ctx, tenantID, req.Parameters)
	case "top_suppliers":
		return s.topSuppliersReport(ctx, tenantID, req.Parameters)
	case "trial_balance_summary":
		return s.trialBalanceSummaryReport(ctx, tenantID, req.Parameters)
	default:
		return nil, status.Error(codes.InvalidArgument, "unknown report type")
	}
}

func (s *FinanceServer) revenueTrendReport(ctx context.Context, tenantID string, params map[string]string) (*financev1.ReportResponse, error) {
	fiscalYearID := params["fiscal_year_id"]
	if fiscalYearID == "" {
		return nil, status.Error(codes.InvalidArgument, "fiscal_year_id required")
	}

	rows, err := s.DB.QueryContext(ctx, `
		SELECT ab.period_number, SUM(COALESCE(ab.period_credit,0) - COALESCE(ab.period_debit,0))::text
		FROM account_balances ab
		JOIN chart_of_accounts coa ON ab.account_id = coa.id
		WHERE coa.tenant_id = $1 AND coa.account_type IN ('Revenue','Other Income')
		  AND ab.fiscal_year = (SELECT year FROM fiscal_years WHERE id = $2)
		GROUP BY ab.period_number ORDER BY ab.period_number`, tenantID, fiscalYearID)
	if err != nil {
		return nil, status.Error(codes.Internal, "failed to query revenue trend")
	}
	defer rows.Close()

	months := []string{"JAN","FEB","MAR","APR","MAY","JUN","JUL","AUG","SEP","OCT","NOV","DEC"}
	labels := make([]string, 12)
	data := make([]string, 12)
	for i := 0; i < 12; i++ {
		labels[i] = months[i]
		data[i] = "0"
	}
	for rows.Next() {
		var period int32
		var amount string
		rows.Scan(&period, &amount)
		if period >= 1 && period <= 12 {
			data[period-1] = amount
		}
	}

	return &financev1.ReportResponse{
		ReportType: "revenue_trend",
		Labels:     labels,
		Series: []*financev1.ChartSeries{
			{Name: "Revenue", Data: data},
		},
	}, nil
}

func (s *FinanceServer) arAgingSummaryReport(ctx context.Context, tenantID string, params map[string]string) (*financev1.ReportResponse, error) {
	arResp, err := s.GetAgedReceivables(ctx, &financev1.AgedReceivablesRequest{
		BucketDays: []int32{30, 60, 90},
	})
	if err != nil {
		return nil, err
	}

	total := 0.0
	buckets := []float64{0, 0, 0, 0}
	for _, l := range arResp.Lines {
		t, _ := strconv.ParseFloat(l.TotalOutstanding, 64)
		b1, _ := strconv.ParseFloat(l.Bucket_1Amount, 64)
		b2, _ := strconv.ParseFloat(l.Bucket_2Amount, 64)
		b3, _ := strconv.ParseFloat(l.Bucket_3Amount, 64)
		b4, _ := strconv.ParseFloat(l.Bucket_4Amount, 64)
		total += t
		buckets[0] += b1
		buckets[1] += b2
		buckets[2] += b3
		buckets[3] += b4
	}

	return &financev1.ReportResponse{
		ReportType: "ar_aging_summary",
		Labels:     []string{"0-30 days", "31-60 days", "61-90 days", "Over 90 days"},
		Series: []*financev1.ChartSeries{
			{Name: "AR Aging", Data: []string{
				fmt.Sprintf("%.2f", buckets[0]),
				fmt.Sprintf("%.2f", buckets[1]),
				fmt.Sprintf("%.2f", buckets[2]),
				fmt.Sprintf("%.2f", buckets[3]),
			}},
		},
		Kpis: []*financev1.KPI{
			{Title: "Total AR", Value: fmt.Sprintf("%.2f", total), Format: "currency"},
		},
	}, nil
}

func (s *FinanceServer) apAgingSummaryReport(ctx context.Context, tenantID string, params map[string]string) (*financev1.ReportResponse, error) {
	apResp, err := s.GetAgedPayables(ctx, &financev1.AgedPayablesRequest{
		BucketDays: []int32{30, 60, 90},
	})
	if err != nil {
		return nil, err
	}

	total := 0.0
	buckets := []float64{0, 0, 0, 0}
	for _, l := range apResp.Lines {
		t, _ := strconv.ParseFloat(l.TotalOutstanding, 64)
		b1, _ := strconv.ParseFloat(l.Bucket_1Amount, 64)
		b2, _ := strconv.ParseFloat(l.Bucket_2Amount, 64)
		b3, _ := strconv.ParseFloat(l.Bucket_3Amount, 64)
		b4, _ := strconv.ParseFloat(l.Bucket_4Amount, 64)
		total += t
		buckets[0] += b1
		buckets[1] += b2
		buckets[2] += b3
		buckets[3] += b4
	}

	return &financev1.ReportResponse{
		ReportType: "ap_aging_summary",
		Labels:     []string{"0-30 days", "31-60 days", "61-90 days", "Over 90 days"},
		Series: []*financev1.ChartSeries{
			{Name: "AP Aging", Data: []string{
				fmt.Sprintf("%.2f", buckets[0]),
				fmt.Sprintf("%.2f", buckets[1]),
				fmt.Sprintf("%.2f", buckets[2]),
				fmt.Sprintf("%.2f", buckets[3]),
			}},
		},
		Kpis: []*financev1.KPI{
			{Title: "Total AP", Value: fmt.Sprintf("%.2f", total), Format: "currency"},
		},
	}, nil
}

func (s *FinanceServer) topCustomersReport(ctx context.Context, tenantID string, params map[string]string) (*financev1.ReportResponse, error) {
	yearStr := params["year"]
	if yearStr == "" {
		yearStr = "2026"
	}
	limit := 5
	if l, ok := params["limit"]; ok {
		limit, _ = strconv.Atoi(l)
	}

	rows, err := s.DB.QueryContext(ctx, `
		SELECT c.customer_name, SUM(ci.total_amount)::text
		FROM customer_invoices ci
		JOIN customers c ON ci.customer_id = c.id
		WHERE ci.tenant_id = $1 AND EXTRACT(year FROM ci.invoice_date) = $2
		GROUP BY c.id, c.customer_name
		ORDER BY SUM(ci.total_amount) DESC LIMIT $3`, tenantID, yearStr, limit)
	if err != nil {
		return nil, status.Error(codes.Internal, "failed to query top customers")
	}
	defer rows.Close()

	var labels []string
	var data []string
	for rows.Next() {
		var name, amt string
		rows.Scan(&name, &amt)
		if len(name) > 25 {
			name = name[:22] + "..."
		}
		labels = append(labels, name)
		data = append(data, amt)
	}

	return &financev1.ReportResponse{
		ReportType: "top_customers",
		Labels:     labels,
		Series: []*financev1.ChartSeries{
			{Name: "Revenue", Data: data},
		},
	}, nil
}

func (s *FinanceServer) topSuppliersReport(ctx context.Context, tenantID string, params map[string]string) (*financev1.ReportResponse, error) {
	yearStr := params["year"]
	if yearStr == "" {
		yearStr = "2026"
	}
	limit := 5
	if l, ok := params["limit"]; ok {
		limit, _ = strconv.Atoi(l)
	}

	rows, err := s.DB.QueryContext(ctx, `
		SELECT s.supplier_name, SUM(si.total_amount)::text
		FROM supplier_invoices si
		JOIN suppliers s ON si.supplier_id = s.id
		WHERE si.tenant_id = $1 AND EXTRACT(year FROM si.invoice_date) = $2
		GROUP BY s.id, s.supplier_name
		ORDER BY SUM(si.total_amount) DESC LIMIT $3`, tenantID, yearStr, limit)
	if err != nil {
		return nil, status.Error(codes.Internal, "failed to query top suppliers")
	}
	defer rows.Close()

	var labels []string
	var data []string
	for rows.Next() {
		var name, amt string
		rows.Scan(&name, &amt)
		if len(name) > 25 {
			name = name[:22] + "..."
		}
		labels = append(labels, name)
		data = append(data, amt)
	}

	return &financev1.ReportResponse{
		ReportType: "top_suppliers",
		Labels:     labels,
		Series: []*financev1.ChartSeries{
			{Name: "Expense", Data: data},
		},
	}, nil
}

func (s *FinanceServer) trialBalanceSummaryReport(ctx context.Context, tenantID string, params map[string]string) (*financev1.ReportResponse, error) {
	fiscalYearID := params["fiscal_year_id"]
	periodStr := params["period_number"]
	if fiscalYearID == "" || periodStr == "" {
		return nil, status.Error(codes.InvalidArgument, "fiscal_year_id and period_number required")
	}
	periodNumber, _ := strconv.Atoi(periodStr)

	bs, err := s.GetBalanceSheet(ctx, &financev1.BalanceSheetRequest{
		FiscalYearId: fiscalYearID,
		PeriodNumber: int32(periodNumber),
	})
	if err != nil {
		return nil, err
	}
	is, err := s.GetIncomeStatement(ctx, &financev1.IncomeStatementRequest{
		FiscalYearId: fiscalYearID,
		PeriodNumber: int32(periodNumber),
	})
	if err != nil {
		return nil, err
	}

	totalAssets, _ := strconv.ParseFloat(bs.TotalAssets, 64)
	totalLiabilities, _ := strconv.ParseFloat(bs.TotalLiabilities, 64)
	totalEquity, _ := strconv.ParseFloat(bs.TotalEquity, 64)
	totalRevenue, _ := strconv.ParseFloat(is.TotalRevenue, 64)
	totalExpenses, _ := strconv.ParseFloat(is.TotalExpenses, 64)
	netIncome := totalRevenue - totalExpenses

	return &financev1.ReportResponse{
		ReportType: "trial_balance_summary",
		Labels:     []string{"Assets", "Liabilities", "Equity"},
		Series: []*financev1.ChartSeries{
			{Name: "Balance Sheet", Data: []string{
				fmt.Sprintf("%.2f", totalAssets),
				fmt.Sprintf("%.2f", totalLiabilities),
				fmt.Sprintf("%.2f", totalEquity),
			}},
		},
		Kpis: []*financev1.KPI{
			{Title: "Total Assets", Value: fmt.Sprintf("%.2f", totalAssets), Format: "currency"},
			{Title: "Total Liabilities", Value: fmt.Sprintf("%.2f", totalLiabilities), Format: "currency"},
			{Title: "Total Equity", Value: fmt.Sprintf("%.2f", totalEquity), Format: "currency"},
			{Title: "Revenue", Value: fmt.Sprintf("%.2f", totalRevenue), Format: "currency"},
			{Title: "Expenses", Value: fmt.Sprintf("%.2f", totalExpenses), Format: "currency"},
			{Title: "Net Income", Value: fmt.Sprintf("%.2f", netIncome), Format: "currency"},
		},
	}, nil
}
