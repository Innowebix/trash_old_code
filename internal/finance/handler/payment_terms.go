package handler

import (
	"context"
	financev1 "github.com/innowebix/pkg/pb/finance/v1"
	"github.com/innowebix/pkg/auth"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"
)

func (s *FinanceServer) CreatePaymentTerm(ctx context.Context, req *financev1.CreatePaymentTermRequest) (*financev1.CreatePaymentTermResponse, error) {
	tenantID := auth.GetTenantID(ctx)
	if tenantID == "" {
		return nil, status.Error(codes.Unauthenticated, "tenant context missing")
	}
	var pt financev1.PaymentTerm
	err := s.DB.QueryRowContext(ctx,
		`INSERT INTO payment_terms (tenant_id, term_name, due_days, discount_days, discount_percent)
		 VALUES ($1, $2, $3, $4, $5)
		 RETURNING id, tenant_id, term_name, due_days, discount_days, discount_percent::text`,
		tenantID, req.TermName, req.DueDays, req.DiscountDays, req.DiscountPercent,
	).Scan(&pt.Id, &pt.TenantId, &pt.TermName, &pt.DueDays, &pt.DiscountDays, &pt.DiscountPercent)
	if err != nil {
		return nil, status.Error(codes.Internal, "failed to create payment term")
	}
	return &financev1.CreatePaymentTermResponse{PaymentTerm: &pt}, nil
}

func (s *FinanceServer) ListPaymentTerms(ctx context.Context, req *financev1.ListPaymentTermsRequest) (*financev1.ListPaymentTermsResponse, error) {
	tenantID := auth.GetTenantID(ctx)
	if tenantID == "" {
		return nil, status.Error(codes.Unauthenticated, "tenant context missing")
	}
	rows, err := s.DB.QueryContext(ctx,
		`SELECT id, tenant_id, term_name, due_days, discount_days, discount_percent::text FROM payment_terms WHERE tenant_id = $1`, tenantID)
	if err != nil {
		return nil, status.Error(codes.Internal, "failed to list payment terms")
	}
	defer rows.Close()
	var terms []*financev1.PaymentTerm
	for rows.Next() {
		var t financev1.PaymentTerm
		rows.Scan(&t.Id, &t.TenantId, &t.TermName, &t.DueDays, &t.DiscountDays, &t.DiscountPercent)
		terms = append(terms, &t)
	}
	return &financev1.ListPaymentTermsResponse{PaymentTerms: terms}, nil
}
