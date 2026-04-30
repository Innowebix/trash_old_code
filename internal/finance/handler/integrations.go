package handler

import (
	"context"

	"github.com/innowebix/pkg/auth"
	financev1 "github.com/innowebix/pkg/pb/finance/v1"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"
)

func (s *FinanceServer) CreateIntegrationProfile(ctx context.Context, req *financev1.CreateIntegrationProfileRequest) (*financev1.CreateIntegrationProfileResponse, error) {
	tenantID := auth.GetTenantID(ctx)
	if tenantID == "" {
		return nil, status.Error(codes.Unauthenticated, "tenant context missing")
	}

	var prof financev1.IntegrationProfile
	err := s.DB.QueryRowContext(ctx, `
		INSERT INTO integration_profiles (tenant_id, profile_name, connector_type, base_url, auth_type, auth_credentials, headers)
		VALUES ($1, $2, $3, $4, $5, $6::jsonb, $7::jsonb)
		RETURNING id, tenant_id, profile_name, connector_type, COALESCE(base_url,''), auth_type, COALESCE(auth_credentials::text,'{}'), COALESCE(headers::text,'{}'), is_active`,
		tenantID, req.ProfileName, req.ConnectorType, req.BaseUrl, req.AuthType, req.AuthCredentials, req.Headers,
	).Scan(&prof.Id, &prof.TenantId, &prof.ProfileName, &prof.ConnectorType, &prof.BaseUrl, &prof.AuthType, &prof.AuthCredentials, &prof.Headers, &prof.IsActive)
	if err != nil {
		return nil, status.Errorf(codes.Internal, "failed to create integration profile: %v", err)
	}
	return &financev1.CreateIntegrationProfileResponse{Profile: &prof}, nil
}

func (s *FinanceServer) CreateIntegrationMapping(ctx context.Context, req *financev1.CreateIntegrationMappingRequest) (*financev1.CreateIntegrationMappingResponse, error) {
	tenantID := auth.GetTenantID(ctx)
	if tenantID == "" {
		return nil, status.Error(codes.Unauthenticated, "tenant context missing")
	}

	var mapping financev1.IntegrationMapping
	err := s.DB.QueryRowContext(ctx, `
		INSERT INTO integration_mappings (tenant_id, profile_id, mapping_name, source_entity, target_entity, field_map, transformation_rules)
		VALUES ($1, $2, $3, $4, $5, $6::jsonb, $7::jsonb)
		RETURNING id, tenant_id, profile_id, mapping_name, COALESCE(source_entity,''), COALESCE(target_entity,''), field_map::text, transformation_rules::text`,
		tenantID, req.ProfileId, req.MappingName, req.SourceEntity, req.TargetEntity, req.FieldMap, req.TransformationRules,
	).Scan(&mapping.Id, &mapping.TenantId, &mapping.ProfileId, &mapping.MappingName, &mapping.SourceEntity, &mapping.TargetEntity, &mapping.FieldMap, &mapping.TransformationRules)
	if err != nil {
		return nil, status.Errorf(codes.Internal, "failed to create mapping: %v", err)
	}
	return &financev1.CreateIntegrationMappingResponse{Mapping: &mapping}, nil
}

func (s *FinanceServer) CreateIntegrationJob(ctx context.Context, req *financev1.CreateIntegrationJobRequest) (*financev1.CreateIntegrationJobResponse, error) {
	tenantID := auth.GetTenantID(ctx)
	if tenantID == "" {
		return nil, status.Error(codes.Unauthenticated, "tenant context missing")
	}

	var job financev1.IntegrationJob
	err := s.DB.QueryRowContext(ctx, `
		INSERT INTO integration_jobs (tenant_id, profile_id, mapping_id, job_type, entity_type, direction, trigger_type, cron_expression)
		VALUES ($1, $2, $3, $4, $5, $6, $7, NULLIF($8,''))
		RETURNING id, tenant_id, profile_id, COALESCE(mapping_id::text,''), job_type, COALESCE(entity_type,''), direction, trigger_type, COALESCE(cron_expression,''), COALESCE(last_run_at::text,''), COALESCE(last_status,'')`,
		tenantID, req.ProfileId, req.MappingId, req.JobType, req.EntityType, req.Direction, req.TriggerType, req.CronExpression,
	).Scan(&job.Id, &job.TenantId, &job.ProfileId, &job.MappingId, &job.JobType, &job.EntityType, &job.Direction, &job.TriggerType, &job.CronExpression, &job.LastRunAt, &job.LastStatus)
	if err != nil {
		return nil, status.Errorf(codes.Internal, "failed to create integration job: %v", err)
	}
	return &financev1.CreateIntegrationJobResponse{Job: &job}, nil
}

func (s *FinanceServer) RunIntegrationJob(ctx context.Context, req *financev1.RunIntegrationJobRequest) (*financev1.RunIntegrationJobResponse, error) {
	tenantID := auth.GetTenantID(ctx)
	if tenantID == "" {
		return nil, status.Error(codes.Unauthenticated, "tenant context missing")
	}

	// Fetch job and profile details
	var jobID, profileID, mappingID, direction, entityType, connType, baseURL string
	var headersRaw []byte
	err := s.DB.QueryRowContext(ctx, `
		SELECT j.id, j.profile_id, COALESCE(j.mapping_id::text,''), j.direction, j.entity_type,
		       ip.connector_type, ip.base_url, ip.headers
		FROM integration_jobs j
		JOIN integration_profiles ip ON j.profile_id = ip.id
		WHERE j.id = $1 AND j.tenant_id = $2`,
		req.JobId, tenantID).Scan(&jobID, &profileID, &mappingID, &direction, &entityType, &connType, &baseURL, &headersRaw)
	if err != nil {
		return nil, status.Error(codes.NotFound, "job not found")
	}

	// Build integration profile object
	var prof financev1.IntegrationProfile
	_ = s.DB.QueryRowContext(ctx, `
		SELECT id, tenant_id, profile_name, connector_type, COALESCE(base_url,''), auth_type, COALESCE(auth_credentials::text,'{}'), COALESCE(headers::text,'{}')
		FROM integration_profiles WHERE id = $1`, profileID).Scan(&prof.Id, &prof.TenantId, &prof.ProfileName, &prof.ConnectorType, &prof.BaseUrl, &prof.AuthType, &prof.AuthCredentials, &prof.Headers)

	payload := req.Payload
	if payload == "" {
		payload = "{}"
	}

	// Dispatch to connector
	var responseBody string
	var callErr error
	switch connType {
	case "SAP_S4HANA":
		responseBody, callErr = s.callSAPOData(ctx, &prof, payload)
	case "ORACLE_FUSION":
		responseBody, callErr = s.callOracleFusion(ctx, &prof, payload)
	case "NETSUITE":
		responseBody, callErr = s.callNetSuiteSOAP(ctx, &prof, payload)
	default:
		return nil, status.Error(codes.Unimplemented, "connector type not supported")
	}

	respStatus := "success"
	if callErr != nil {
		respStatus = "failed"
		responseBody = callErr.Error()
	}

	// Log the result
	var logID string
	s.DB.QueryRowContext(ctx, `
		INSERT INTO integration_logs (tenant_id, job_id, run_at, status, records_processed, response_payload)
		VALUES ($1, $2, now(), $3, 1, $4)
		RETURNING id`,
		tenantID, req.JobId, respStatus, responseBody).Scan(&logID)

	// Update job last run status
	s.DB.ExecContext(ctx, `UPDATE integration_jobs SET last_run_at = now(), last_status = $1 WHERE id = $2`, respStatus, req.JobId)

	return &financev1.RunIntegrationJobResponse{
		LogId:           logID,
		Status:          respStatus,
		ResponsePayload: responseBody,
	}, nil
}

// Old RunIntegrationJob continued (but we replaced it entirely)


func (s *FinanceServer) ListIntegrationJobs(ctx context.Context, req *financev1.ListIntegrationJobsRequest) (*financev1.ListIntegrationJobsResponse, error) {
	tenantID := auth.GetTenantID(ctx)
	if tenantID == "" {
		return nil, status.Error(codes.Unauthenticated, "tenant context missing")
	}

	rows, err := s.DB.QueryContext(ctx, `
		SELECT id, tenant_id, profile_id, COALESCE(mapping_id::text,''), job_type, COALESCE(entity_type,''), direction, trigger_type, COALESCE(cron_expression,''), COALESCE(last_run_at::text,''), COALESCE(last_status,'')
		FROM integration_jobs WHERE tenant_id = $1`, tenantID)
	if err != nil {
		return nil, status.Error(codes.Internal, "failed to list jobs")
	}
	defer rows.Close()

	var jobs []*financev1.IntegrationJob
	for rows.Next() {
		var j financev1.IntegrationJob
		rows.Scan(&j.Id, &j.TenantId, &j.ProfileId, &j.MappingId, &j.JobType, &j.EntityType, &j.Direction, &j.TriggerType, &j.CronExpression, &j.LastRunAt, &j.LastStatus)
		jobs = append(jobs, &j)
	}
	return &financev1.ListIntegrationJobsResponse{Jobs: jobs}, nil
}

// TestConnection validates credentials against the external system.
func (s *FinanceServer) TestConnection(ctx context.Context, req *financev1.TestConnectionRequest) (*financev1.TestConnectionResponse, error) {
	tenantID := auth.GetTenantID(ctx)
	if tenantID == "" {
		return nil, status.Error(codes.Unauthenticated, "tenant context missing")
	}

	// Fetch profile
	var prof financev1.IntegrationProfile
	err := s.DB.QueryRowContext(ctx, `
		SELECT id, tenant_id, profile_name, connector_type, COALESCE(base_url,''), auth_type, COALESCE(auth_credentials::text,'{}'), COALESCE(headers::text,'{}')
		FROM integration_profiles WHERE id = $1 AND tenant_id = $2`,
		req.ProfileId, tenantID).Scan(&prof.Id, &prof.TenantId, &prof.ProfileName, &prof.ConnectorType, &prof.BaseUrl, &prof.AuthType, &prof.AuthCredentials, &prof.Headers)
	if err != nil {
		return nil, status.Error(codes.NotFound, "profile not found")
	}

	var responseBody string
	switch prof.ConnectorType {
	case "SAP_S4HANA":
		responseBody, err = s.callSAPOData(ctx, &prof, `{"$top":1}`) // just fetch one row to test
	case "ORACLE_FUSION":
		responseBody, err = s.callOracleFusion(ctx, &prof, `{"limit":1}`)
	case "NETSUITE":
		responseBody, err = s.callNetSuiteSOAP(ctx, &prof, `<soapenv:Envelope xmlns:soapenv="http://schemas.xmlsoap.org/soap/envelope/"><soapenv:Body><getServerTime/></soapenv:Body></soapenv:Envelope>`)
	default:
		return nil, status.Error(codes.Unimplemented, "connector type not supported")
	}

	preview := responseBody
	if len(preview) > 500 {
		preview = preview[:500] + "..."
	}

	success := err == nil
	msg := "connection successful"
	if err != nil {
		msg = err.Error()
	}

	return &financev1.TestConnectionResponse{
		Success:         success,
		Message:         msg,
		ResponsePreview: preview,
	}, nil
}
