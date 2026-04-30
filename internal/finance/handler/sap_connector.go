package handler

import (
	"bytes"
	"context"
	"encoding/base64"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"time"

	financev1 "github.com/innowebix/pkg/pb/finance/v1"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"
)

type sapCredentials struct {
	Username string `json:"username"`
	Password string `json:"password"`
}

func (s *FinanceServer) callSAPOData(ctx context.Context, profile *financev1.IntegrationProfile, payload string) (string, error) {
	var creds sapCredentials
	if profile.AuthCredentials != "" {
		json.Unmarshal([]byte(profile.AuthCredentials), &creds)
	}

	httpReq, err := http.NewRequestWithContext(ctx, "POST", profile.BaseUrl, bytes.NewBufferString(payload))
	if err != nil {
		return "", err
	}
	httpReq.Header.Set("Content-Type", "application/json")
	httpReq.Header.Set("Accept", "application/json")

	// Basic auth
	if creds.Username != "" {
		auth := base64.StdEncoding.EncodeToString([]byte(creds.Username + ":" + creds.Password))
		httpReq.Header.Set("Authorization", "Basic "+auth)
	}
	// Add custom headers from profile
	if profile.Headers != "" {
		var headers map[string]string
		json.Unmarshal([]byte(profile.Headers), &headers)
		for k, v := range headers {
			httpReq.Header.Set(k, v)
		}
	}

	client := &http.Client{Timeout: 30 * time.Second}
	resp, err := client.Do(httpReq)
	if err != nil {
		return "", err
	}
	defer resp.Body.Close()
	body, _ := io.ReadAll(resp.Body)
	if resp.StatusCode >= 400 {
		return string(body), status.Error(codes.Internal, fmt.Sprintf("SAP returned %d: %s", resp.StatusCode, string(body)))
	}
	return string(body), nil
}
