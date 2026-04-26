package handler

import (
	"context"

	financev1 "github.com/innowebix/pkg/pb/finance/v1"
	"github.com/innowebix/pkg/auth"
	"github.com/lib/pq"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"
)

func (s *FinanceServer) CreateLegalEntity(ctx context.Context, req *financev1.CreateLegalEntityRequest) (*financev1.CreateLegalEntityResponse, error) {
	tenantID := auth.GetTenantID(ctx)
	if tenantID == "" {
		return nil, status.Error(codes.Unauthenticated, "tenant context missing")
	}

	var le financev1.LegalEntity
	err := s.DB.QueryRowContext(ctx,
		`INSERT INTO legal_entities (tenant_id, entity_code, entity_name, country, tax_id, functional_currency, is_primary)
		 VALUES ($1, $2, $3, $4, $5, $6, $7)
		 RETURNING id, tenant_id, entity_code, entity_name, country, COALESCE(tax_id, ''), functional_currency, is_primary`,
		tenantID, req.EntityCode, req.EntityName, req.Country, req.TaxId, req.FunctionalCurrency, req.IsPrimary,
	).Scan(&le.Id, &le.TenantId, &le.EntityCode, &le.EntityName, &le.Country, &le.TaxId, &le.FunctionalCurrency, &le.IsPrimary)
	if err != nil {
		if pgErr, ok := err.(*pq.Error); ok && pgErr.Code == "23505" {
			return nil, status.Error(codes.AlreadyExists, "legal entity code already exists")
		}
		return nil, status.Error(codes.Internal, "failed to create legal entity")
	}
	return &financev1.CreateLegalEntityResponse{LegalEntity: &le}, nil
}

func (s *FinanceServer) GetLegalEntity(ctx context.Context, req *financev1.GetLegalEntityRequest) (*financev1.GetLegalEntityResponse, error) {
	tenantID := auth.GetTenantID(ctx)
	if tenantID == "" {
		return nil, status.Error(codes.Unauthenticated, "tenant context missing")
	}
	var le financev1.LegalEntity
	err := s.DB.QueryRowContext(ctx,
		`SELECT id, tenant_id, entity_code, entity_name, country, COALESCE(tax_id, ''), functional_currency, is_primary
		 FROM legal_entities WHERE id = $1 AND tenant_id = $2`,
		req.EntityId, tenantID).Scan(&le.Id, &le.TenantId, &le.EntityCode, &le.EntityName, &le.Country, &le.TaxId, &le.FunctionalCurrency, &le.IsPrimary)
	if err != nil {
		return nil, status.Error(codes.NotFound, "legal entity not found")
	}
	return &financev1.GetLegalEntityResponse{LegalEntity: &le}, nil
}

func (s *FinanceServer) ListLegalEntities(ctx context.Context, req *financev1.ListLegalEntitiesRequest) (*financev1.ListLegalEntitiesResponse, error) {
	tenantID := auth.GetTenantID(ctx)
	if tenantID == "" {
		return nil, status.Error(codes.Unauthenticated, "tenant context missing")
	}
	rows, err := s.DB.QueryContext(ctx,
		`SELECT id, tenant_id, entity_code, entity_name, country, COALESCE(tax_id, ''), functional_currency, is_primary
		 FROM legal_entities WHERE tenant_id = $1 ORDER BY entity_code`, tenantID)
	if err != nil {
		return nil, status.Error(codes.Internal, "failed to list legal entities")
	}
	defer rows.Close()
	var entities []*financev1.LegalEntity
	for rows.Next() {
		var le financev1.LegalEntity
		rows.Scan(&le.Id, &le.TenantId, &le.EntityCode, &le.EntityName, &le.Country, &le.TaxId, &le.FunctionalCurrency, &le.IsPrimary)
		entities = append(entities, &le)
	}
	return &financev1.ListLegalEntitiesResponse{LegalEntities: entities}, nil
}

func (s *FinanceServer) SetPrimaryLegalEntity(ctx context.Context, req *financev1.SetPrimaryLegalEntityRequest) (*financev1.SetPrimaryLegalEntityResponse, error) {
	tenantID := auth.GetTenantID(ctx)
	if tenantID == "" {
		return nil, status.Error(codes.Unauthenticated, "tenant context missing")
	}
	// Unset existing primary
	_, _ = s.DB.ExecContext(ctx, `UPDATE legal_entities SET is_primary = false WHERE tenant_id = $1`, tenantID)
	// Set new primary
	tag, err := s.DB.ExecContext(ctx, `UPDATE legal_entities SET is_primary = true WHERE id = $1 AND tenant_id = $2`, req.EntityId, tenantID)
	if err != nil {
		return nil, status.Error(codes.Internal, "failed to set primary legal entity")
	}
	if n, _ := tag.RowsAffected(); n == 0 {
		return nil, status.Error(codes.NotFound, "legal entity not found")
	}
	return &financev1.SetPrimaryLegalEntityResponse{}, nil
}
