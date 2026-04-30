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

type oracleCredentials struct {
	Username string `json:"username"`
	Password string `json:"password"`
}

func (s *FinanceServer) callOracleFusion(ctx context.Context, profile *financev1.IntegrationProfile, payload string) (string, error) {
	var creds oracleCredentials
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

	client := &http.Client{Timeout: 30 * time.Second}
	resp, err := client.Do(httpReq)
	if err != nil {
		return "", err
	}
	defer resp.Body.Close()
	body, _ := io.ReadAll(resp.Body)
	if resp.StatusCode >= 400 {
		return string(body), status.Error(codes.Internal, fmt.Sprintf("Oracle returned %d: %s", resp.StatusCode, string(body)))
	}
	return string(body), nil
}
