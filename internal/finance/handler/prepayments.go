package handler

import (
	"context"
	financev1 "github.com/innowebix/pkg/pb/finance/v1"
	"github.com/innowebix/pkg/auth"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"
)

func (s *FinanceServer) CreatePrepayment(ctx context.Context, req *financev1.CreatePrepaymentRequest) (*financev1.CreatePrepaymentResponse, error) {
	tenantID := auth.GetTenantID(ctx)
	if tenantID == "" {
		return nil, status.Error(codes.Unauthenticated, "tenant context missing")
	}
	var p financev1.Prepayment
	err := s.DB.QueryRowContext(ctx,
		`INSERT INTO prepayments (tenant_id, customer_id, supplier_id, amount, prepayment_date)
		 VALUES ($1, NULLIF($2,'')::UUID, NULLIF($3,'')::UUID, $4, $5)
		 RETURNING id, tenant_id, COALESCE(customer_id::text,''), COALESCE(supplier_id::text,''), amount::text, prepayment_date::text, applied_amount::text, status`,
		tenantID, req.CustomerId, req.SupplierId, req.Amount, req.PrepaymentDate,
	).Scan(&p.Id, &p.TenantId, &p.CustomerId, &p.SupplierId, &p.Amount, &p.PrepaymentDate, &p.AppliedAmount, &p.Status)
	if err != nil {
		return nil, status.Error(codes.Internal, "failed to create prepayment")
	}
	return &financev1.CreatePrepaymentResponse{Prepayment: &p}, nil
}

func (s *FinanceServer) ApplyPrepayment(ctx context.Context, req *financev1.ApplyPrepaymentRequest) (*financev1.ApplyPrepaymentResponse, error) {
	tenantID := auth.GetTenantID(ctx)
	if tenantID == "" {
		return nil, status.Error(codes.Unauthenticated, "tenant context missing")
	}
	_, err := s.DB.ExecContext(ctx,
		`UPDATE prepayments SET applied_amount = applied_amount + $1, status = CASE WHEN applied_amount >= amount THEN 'Applied' ELSE 'Partially Applied' END WHERE id = $2 AND tenant_id = $3`,
		req.Amount, req.PrepaymentId, tenantID)
	if err != nil {
		return nil, status.Error(codes.Internal, "failed to apply prepayment")
	}
	return &financev1.ApplyPrepaymentResponse{}, nil
}

func (s *FinanceServer) ListPrepayments(ctx context.Context, req *financev1.ListPrepaymentsRequest) (*financev1.ListPrepaymentsResponse, error) {
	tenantID := auth.GetTenantID(ctx)
	if tenantID == "" {
		return nil, status.Error(codes.Unauthenticated, "tenant context missing")
	}
	rows, err := s.DB.QueryContext(ctx,
		`SELECT id, tenant_id, COALESCE(customer_id::text,''), COALESCE(supplier_id::text,''), amount::text, prepayment_date::text, applied_amount::text, status
		 FROM prepayments WHERE tenant_id = $1`, tenantID)
	if err != nil {
		return nil, status.Error(codes.Internal, "failed to list prepayments")
	}
	defer rows.Close()
	var preps []*financev1.Prepayment
	for rows.Next() {
		var p financev1.Prepayment
		rows.Scan(&p.Id, &p.TenantId, &p.CustomerId, &p.SupplierId, &p.Amount, &p.PrepaymentDate, &p.AppliedAmount, &p.Status)
		preps = append(preps, &p)
	}
	return &financev1.ListPrepaymentsResponse{Prepayments: preps}, nil
}
