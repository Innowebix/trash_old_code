package handler

import (
	"context"
	"database/sql"
	"fmt"
	"log"

	platformv1 "github.com/innowebix/pkg/pb/platform/v1"
	"github.com/lib/pq"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"
)

type PlatformServer struct {
	platformv1.UnimplementedPlatformServiceServer
	DB *sql.DB
}

func (s *PlatformServer) CreateTenant(ctx context.Context, req *platformv1.CreateTenantRequest) (*platformv1.CreateTenantResponse, error) {
	// --- enterprise enforcement ---
	if req.Tier == "enterprise" || req.EmployeeCount > 1500 {
		if req.CellId == "" {
			return nil, status.Error(codes.InvalidArgument, "enterprise tenants must provide a dedicated cell_id")
		}
		var cellType string
		err := s.DB.QueryRowContext(ctx, `SELECT cell_type FROM cells WHERE id = $1`, req.CellId).Scan(&cellType)
		if err != nil || cellType != "dedicated_cluster" {
			return nil, status.Error(codes.InvalidArgument, "provided cell_id is not a dedicated_cluster")
		}
	}

	var cellID *string
	if req.CellId != "" {
		cellID = &req.CellId
	}

	var tenant platformv1.Tenant
	err := s.DB.QueryRowContext(ctx,
		`INSERT INTO tenants (tenant_key, display_name, tier, employee_count, status, cell_id)
		 VALUES ($1, $2, $3, $4, 'active',
		   COALESCE($5::UUID, (SELECT id FROM cells WHERE cell_type = 'shared_rls' LIMIT 1)))
		 RETURNING id, tenant_key, display_name, tier, employee_count, status, cell_id`,
		req.TenantKey, req.DisplayName, req.Tier, req.EmployeeCount, cellID,
	).Scan(&tenant.Id, &tenant.TenantKey, &tenant.DisplayName, &tenant.Tier,
		&tenant.EmployeeCount, &tenant.Status, &tenant.CellId)
	if err != nil {
		if pgErr, ok := err.(*pq.Error); ok && pgErr.Code == "23505" {
			return nil, status.Error(codes.AlreadyExists, "tenant key already exists")
		}
		log.Printf("failed to create tenant: %v", err)
		return nil, status.Error(codes.Internal, "failed to create tenant")
	}
	return &platformv1.CreateTenantResponse{Tenant: &tenant}, nil
}

func (s *PlatformServer) GetTenant(ctx context.Context, req *platformv1.GetTenantRequest) (*platformv1.GetTenantResponse, error) {
	var tenant platformv1.Tenant
	var row *sql.Row
	if req.Id != "" {
		row = s.DB.QueryRowContext(ctx,
			`SELECT id, tenant_key, display_name, tier, employee_count, status, cell_id
			 FROM tenants WHERE id = $1`, req.Id,
		)
	} else if req.TenantKey != "" {
		row = s.DB.QueryRowContext(ctx,
			`SELECT id, tenant_key, display_name, tier, employee_count, status, cell_id
			 FROM tenants WHERE tenant_key = $1`, req.TenantKey,
		)
	} else {
		return nil, status.Error(codes.InvalidArgument, "id or tenant_key required")
	}
	err := row.Scan(&tenant.Id, &tenant.TenantKey, &tenant.DisplayName, &tenant.Tier,
		&tenant.EmployeeCount, &tenant.Status, &tenant.CellId)
	if err != nil {
		if err == sql.ErrNoRows {
			return nil, status.Error(codes.NotFound, "tenant not found")
		}
		return nil, status.Error(codes.Internal, "failed to get tenant")
	}
	return &platformv1.GetTenantResponse{Tenant: &tenant}, nil
}

func (s *PlatformServer) ListTenants(ctx context.Context, req *platformv1.ListTenantsRequest) (*platformv1.ListTenantsResponse, error) {
	query := `SELECT id, tenant_key, display_name, tier, employee_count, status, cell_id FROM tenants WHERE 1=1`
	var args []interface{}
	idx := 1
	if req.Tier != "" {
		args = append(args, req.Tier)
		query += fmt.Sprintf(" AND tier = $%d", idx)
		idx++
	}
	if req.Status != "" {
		args = append(args, req.Status)
		query += fmt.Sprintf(" AND status = $%d", idx)
		idx++
	}
	rows, err := s.DB.QueryContext(ctx, query, args...)
	if err != nil {
		return nil, status.Error(codes.Internal, "failed to list tenants")
	}
	defer rows.Close()
	var tenants []*platformv1.Tenant
	for rows.Next() {
		var t platformv1.Tenant
		if err := rows.Scan(&t.Id, &t.TenantKey, &t.DisplayName, &t.Tier,
			&t.EmployeeCount, &t.Status, &t.CellId); err != nil {
			return nil, status.Error(codes.Internal, "failed to scan tenant")
		}
		tenants = append(tenants, &t)
	}
	return &platformv1.ListTenantsResponse{Tenants: tenants}, nil
}

// AssignDedicatedCell allows operators to move a tenant to a dedicated cluster cell
func (s *PlatformServer) AssignDedicatedCell(ctx context.Context, req *platformv1.AssignDedicatedCellRequest) (*platformv1.AssignDedicatedCellResponse, error) {
	// Verify the target cell is a dedicated cluster
	var cellType string
	err := s.DB.QueryRowContext(ctx, `SELECT cell_type FROM cells WHERE id = $1`, req.CellId).Scan(&cellType)
	if err != nil {
		return nil, status.Error(codes.NotFound, "cell not found")
	}
	if cellType != "dedicated_cluster" {
		return nil, status.Error(codes.InvalidArgument, "cell is not a dedicated_cluster")
	}

	// Update the tenant
	var tenant platformv1.Tenant
	err = s.DB.QueryRowContext(ctx,
		`UPDATE tenants SET cell_id = $1, updated_at = now()
		 WHERE id = $2
		 RETURNING id, tenant_key, display_name, tier, employee_count, status, cell_id`,
		req.CellId, req.TenantId,
	).Scan(&tenant.Id, &tenant.TenantKey, &tenant.DisplayName, &tenant.Tier,
		&tenant.EmployeeCount, &tenant.Status, &tenant.CellId)
	if err != nil {
		if err == sql.ErrNoRows {
			return nil, status.Error(codes.NotFound, "tenant not found")
		}
		return nil, status.Error(codes.Internal, "failed to assign cell")
	}
	return &platformv1.AssignDedicatedCellResponse{Tenant: &tenant}, nil
}
