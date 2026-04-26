package handler

import (
	"context"

	financev1 "github.com/innowebix/pkg/pb/finance/v1"
	"github.com/innowebix/pkg/auth"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"
)

func (s *FinanceServer) GetAuditTrail(ctx context.Context, req *financev1.GetAuditTrailRequest) (*financev1.GetAuditTrailResponse, error) {
	tenantID := auth.GetTenantID(ctx)
	if tenantID == "" {
		return nil, status.Error(codes.Unauthenticated, "tenant context missing")
	}

	rows, err := s.DB.QueryContext(ctx,
		`SELECT id::text, tenant_id::text, entity_type, entity_id::text, action, COALESCE(changed_by::text, ''),
		        COALESCE(change_summary, ''), COALESCE(old_value::text, ''), COALESCE(new_value::text, ''), occurred_at::text
		 FROM audit_log
		 WHERE tenant_id = $1 AND entity_type = $2 AND entity_id = $3
		 ORDER BY occurred_at DESC`, tenantID, req.EntityType, req.EntityId)
	if err != nil {
		return nil, status.Error(codes.Internal, "failed to query audit trail")
	}
	defer rows.Close()

	var entries []*financev1.AuditLogEntry
	for rows.Next() {
		var e financev1.AuditLogEntry
		rows.Scan(&e.Id, &e.TenantId, &e.EntityType, &e.EntityId, &e.Action, &e.ChangedBy,
			&e.ChangeSummary, &e.OldValue, &e.NewValue, &e.OccurredAt)
		entries = append(entries, &e)
	}
	return &financev1.GetAuditTrailResponse{Entries: entries}, nil
}
