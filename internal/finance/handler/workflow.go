package handler

import (
	"context"

	financev1 "github.com/innowebix/pkg/pb/finance/v1"
	"github.com/innowebix/pkg/auth"
	"github.com/lib/pq"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"
)

// CreateWorkflow defines a new approval flow for an entity type
func (s *FinanceServer) CreateWorkflow(ctx context.Context, req *financev1.CreateWorkflowRequest) (*financev1.CreateWorkflowResponse, error) {
	tenantID := auth.GetTenantID(ctx)
	if tenantID == "" {
		return nil, status.Error(codes.Unauthenticated, "tenant context missing")
	}
	var wf financev1.WorkflowDefinition
	err := s.DB.QueryRowContext(ctx,
		`INSERT INTO workflow_definitions (tenant_id, name, entity_type, stages, transitions)
		 VALUES ($1, $2, $3, $4::jsonb, $5::jsonb)
		 RETURNING id, name, entity_type, stages::text, transitions::text`,
		tenantID, req.Name, req.EntityType, req.Stages, req.Transitions,
	).Scan(&wf.Id, &wf.Name, &wf.EntityType, &wf.Stages, &wf.Transitions)
	if err != nil {
		if pgErr, ok := err.(*pq.Error); ok && pgErr.Code == "23505" {
			return nil, status.Error(codes.AlreadyExists, "workflow name already exists")
		}
		return nil, status.Error(codes.Internal, "failed to create workflow")
	}
	return &financev1.CreateWorkflowResponse{Workflow: &wf}, nil
}

// StartWorkflow initiates a workflow instance for a given entity
func (s *FinanceServer) StartWorkflow(ctx context.Context, req *financev1.StartWorkflowRequest) (*financev1.StartWorkflowResponse, error) {
	tenantID := auth.GetTenantID(ctx)
	if tenantID == "" {
		return nil, status.Error(codes.Unauthenticated, "tenant context missing")
	}

	// Fetch the workflow definition
	var entityType, stagesJSON, transitionsJSON string
	err := s.DB.QueryRowContext(ctx,
		`SELECT entity_type, stages::text, transitions::text FROM workflow_definitions WHERE id = $1 AND (tenant_id = $2 OR tenant_id IS NULL)`,
		req.DefinitionId, tenantID).Scan(&entityType, &stagesJSON, &transitionsJSON)
	if err != nil {
		return nil, status.Error(codes.NotFound, "workflow definition not found")
	}

	// Determine first stage (simplified: first stage in stages array)
	// For now we just insert the instance and set current_stage to 'Submitted'
	var instanceID string
	err = s.DB.QueryRowContext(ctx,
		`INSERT INTO workflow_instances (definition_id, tenant_id, entity_type, entity_id, current_stage, state, status)
		 VALUES ($1, $2, $3, $4, 'Submitted', '{}', 'active')
		 RETURNING id`,
		req.DefinitionId, tenantID, entityType, req.EntityId).Scan(&instanceID)
	if err != nil {
		return nil, status.Error(codes.Internal, "failed to start workflow")
	}

	// Auto-assign the first approval task to a role or user (simplified: no task creation now, just instance)
	// In a real engine, we'd create a task for the first approval step.

	s.notifyEvent(ctx, "workflow_task_assigned", "workflow_instance", instanceID, map[string]string{"instance_id": instanceID})
	return &financev1.StartWorkflowResponse{InstanceId: instanceID}, nil
}

// ApproveTask approves a workflow task and advances the workflow
func (s *FinanceServer) ApproveTask(ctx context.Context, req *financev1.ApproveTaskRequest) (*financev1.ApproveTaskResponse, error) {
	tenantID := auth.GetTenantID(ctx)
	if tenantID == "" {
		return nil, status.Error(codes.Unauthenticated, "tenant context missing")
	}

	// Mark task as completed
	tag, err := s.DB.ExecContext(ctx,
		`UPDATE workflow_tasks SET status = 'completed', completed_at = now(), completed_by = $1 WHERE id = $2 AND tenant_id = $3`,
		auth.GetUserID(ctx), req.TaskId, tenantID)
	if err != nil {
		return nil, status.Error(codes.Internal, "failed to approve task")
	}
	if n, _ := tag.RowsAffected(); n == 0 {
		return nil, status.Error(codes.NotFound, "task not found")
	}

	// For simplicity, we advance the workflow instance to 'Approved' (should be based on transitions)
	// In a full implementation, we'd look at the next stage from the definition.
	_, err = s.DB.ExecContext(ctx,
		`UPDATE workflow_instances SET current_stage = 'Approved', updated_at = now()
		 WHERE id = (SELECT instance_id FROM workflow_tasks WHERE id = $1)`, req.TaskId)
	if err != nil {
		return nil, status.Error(codes.Internal, "failed to update workflow instance")
	}

	return &financev1.ApproveTaskResponse{}, nil
}

func (s *FinanceServer) RejectTask(ctx context.Context, req *financev1.RejectTaskRequest) (*financev1.RejectTaskResponse, error) {
	tenantID := auth.GetTenantID(ctx)
	if tenantID == "" {
		return nil, status.Error(codes.Unauthenticated, "tenant context missing")
	}

	tag, err := s.DB.ExecContext(ctx,
		`UPDATE workflow_tasks SET status = 'completed', completed_at = now(), completed_by = $1 WHERE id = $2 AND tenant_id = $3`,
		auth.GetUserID(ctx), req.TaskId, tenantID)
	if err != nil {
		return nil, status.Error(codes.Internal, "failed to reject task")
	}
	if n, _ := tag.RowsAffected(); n == 0 {
		return nil, status.Error(codes.NotFound, "task not found")
	}

	// Set workflow to rejected
	_, err = s.DB.ExecContext(ctx,
		`UPDATE workflow_instances SET current_stage = 'Rejected', updated_at = now()
		 WHERE id = (SELECT instance_id FROM workflow_tasks WHERE id = $1)`, req.TaskId)
	if err != nil {
		return nil, status.Error(codes.Internal, "failed to update workflow instance")
	}

	return &financev1.RejectTaskResponse{}, nil
}
