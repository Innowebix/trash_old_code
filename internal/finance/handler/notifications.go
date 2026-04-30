package handler

import (
	"context"
	"fmt"
	"log"
	"strings"

	financev1 "github.com/innowebix/pkg/pb/finance/v1"
	"github.com/innowebix/pkg/auth"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"
)

// notifyEvent is the internal helper that fires a notification based on an event.
func (s *FinanceServer) notifyEvent(ctx context.Context, eventType, entityType, entityID string, placeholders map[string]string) {
	tenantID := auth.GetTenantID(ctx)
	if tenantID == "" {
		return
	}

	// Look for an active template for this event type
	var templateID, subjectTpl, bodyTpl string
	err := s.DB.QueryRowContext(ctx, `
		SELECT id, COALESCE(subject_template,''), COALESCE(body_template,'')
		FROM notification_templates
		WHERE tenant_id = $1 AND event_type = $2 AND is_active = true
		LIMIT 1`, tenantID, eventType).Scan(&templateID, &subjectTpl, &bodyTpl)
	if err != nil {
		// No template defined – log a warning and skip
		log.Printf("no active template for event %s, skipping notification", eventType)
		return
	}

	// Replace placeholders in subject and body
	subject := replacePlaceholders(subjectTpl, placeholders)
	body := replacePlaceholders(bodyTpl, placeholders)

	// Determine recipient – for now, use a hard‑coded admin user
	recipientUserID := "00000000-0000-0000-0000-000000000001"

	// Insert notification record
	var notifID string
	err = s.DB.QueryRowContext(ctx, `
		INSERT INTO notifications (tenant_id, template_id, recipient_user_id, entity_type, entity_id, subject, body, channel, status)
		VALUES ($1, $2, $3, $4, $5, $6, $7, 'email', 'pending')
		RETURNING id`,
		tenantID, templateID, recipientUserID, entityType, entityID, subject, body).Scan(&notifID)
	if err != nil {
		log.Printf("failed to insert notification: %v", err)
		return
	}

	// Simulate email sending (console log)
	log.Printf("NOTIFICATION [%s] to user %s: %s — %s", notifID, recipientUserID, subject, body)

	// Mark as sent
	_, _ = s.DB.ExecContext(ctx, `
		UPDATE notifications SET status = 'sent', sent_at = now() WHERE id = $1`, notifID)
}

func replacePlaceholders(template string, values map[string]string) string {
	result := template
	for k, v := range values {
		result = strings.ReplaceAll(result, "{{"+k+"}}", v)
	}
	return result
}

// gRPC endpoint: send a notification explicitly
func (s *FinanceServer) SendNotification(ctx context.Context, req *financev1.SendNotificationRequest) (*financev1.SendNotificationResponse, error) {
	tenantID := auth.GetTenantID(ctx)
	if tenantID == "" {
		return nil, status.Error(codes.Unauthenticated, "tenant context missing")
	}

	// Look up template
	var templateID, subjectTpl, bodyTpl string
	err := s.DB.QueryRowContext(ctx, `
		SELECT id, COALESCE(subject_template,''), COALESCE(body_template,'')
		FROM notification_templates
		WHERE tenant_id = $1 AND event_type = $2 AND is_active = true
		LIMIT 1`, tenantID, req.EventType).Scan(&templateID, &subjectTpl, &bodyTpl)
	if err != nil {
		return nil, status.Error(codes.NotFound, "no active template found for this event type")
	}

	subject := replacePlaceholders(subjectTpl, req.Placeholders)
	body := replacePlaceholders(bodyTpl, req.Placeholders)
	recipientUserID := "00000000-0000-0000-0000-000000000001"

	var notif financev1.Notification
	err = s.DB.QueryRowContext(ctx, `
		INSERT INTO notifications (tenant_id, template_id, recipient_user_id, entity_type, entity_id, subject, body, channel, status)
		VALUES ($1, $2, $3, $4, $5, $6, $7, 'email', 'pending')
		RETURNING id, tenant_id, template_id, COALESCE(recipient_user_id::text,''), entity_type, COALESCE(entity_id::text,''), subject, body, channel, status, COALESCE(sent_at::text,''), created_at::text`,
		tenantID, templateID, recipientUserID, req.EntityType, req.EntityId, subject, body,
	).Scan(&notif.Id, &notif.TenantId, &notif.TemplateId, &notif.RecipientUserId, &notif.EntityType, &notif.EntityId, &notif.Subject, &notif.Body, &notif.Channel, &notif.Status, &notif.SentAt, &notif.CreatedAt)
	if err != nil {
		return nil, status.Error(codes.Internal, "failed to create notification")
	}

	// Simulate send
	log.Printf("NOTIFICATION [%s] to user %s: %s — %s", notif.Id, notif.RecipientUserId, subject, body)
	_, _ = s.DB.ExecContext(ctx, `UPDATE notifications SET status = 'sent', sent_at = now() WHERE id = $1`, notif.Id)

	return &financev1.SendNotificationResponse{Notification: &notif}, nil
}

func (s *FinanceServer) ListNotifications(ctx context.Context, req *financev1.ListNotificationsRequest) (*financev1.ListNotificationsResponse, error) {
	tenantID := auth.GetTenantID(ctx)
	if tenantID == "" {
		return nil, status.Error(codes.Unauthenticated, "tenant context missing")
	}

	query := `SELECT id, tenant_id, COALESCE(template_id::text,''), COALESCE(recipient_user_id::text,''), entity_type, COALESCE(entity_id::text,''), subject, body, channel, status, COALESCE(sent_at::text,''), created_at::text
		FROM notifications WHERE tenant_id = $1`
	args := []interface{}{tenantID}

	if req.EntityType != "" {
		query += ` AND entity_type = $` + fmt.Sprint(len(args)+1)
		args = append(args, req.EntityType)
	}
	if req.EntityId != "" {
		query += ` AND entity_id = $` + fmt.Sprint(len(args)+1)
		args = append(args, req.EntityId)
	}
	query += ` ORDER BY created_at DESC`

	rows, err := s.DB.QueryContext(ctx, query, args...)
	if err != nil {
		return nil, status.Error(codes.Internal, "failed to list notifications")
	}
	defer rows.Close()

	var notifications []*financev1.Notification
	for rows.Next() {
		var n financev1.Notification
		rows.Scan(&n.Id, &n.TenantId, &n.TemplateId, &n.RecipientUserId, &n.EntityType, &n.EntityId, &n.Subject, &n.Body, &n.Channel, &n.Status, &n.SentAt, &n.CreatedAt)
		notifications = append(notifications, &n)
	}
	return &financev1.ListNotificationsResponse{Notifications: notifications}, nil
}
