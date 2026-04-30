package handler

import (
	"bytes"
	"context"
	"fmt"
	"io"
	"net/http"
	"time"

	financev1 "github.com/innowebix/pkg/pb/finance/v1"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"
)

type netsuiteCredentials struct {
	AccountID   string `json:"account_id"`
	ConsumerKey string `json:"consumer_key"`
	ConsumerSecret string `json:"consumer_secret"`
	TokenID     string `json:"token_id"`
	TokenSecret string `json:"token_secret"`
}

func (s *FinanceServer) callNetSuiteSOAP(ctx context.Context, profile *financev1.IntegrationProfile, payload string) (string, error) {
	// NetSuite SOAP services require OAuth 1.0 signature – we simulate the call here
	// In production, use a library like go-oauth1 to sign the request.
	httpReq, err := http.NewRequestWithContext(ctx, "POST", profile.BaseUrl, bytes.NewBufferString(payload))
	if err != nil {
		return "", err
	}
	httpReq.Header.Set("Content-Type", "text/xml; charset=utf-8")
	httpReq.Header.Set("SOAPAction", "urn:core_2021_2.platform.webservices.netsuite.com/search")

	client := &http.Client{Timeout: 30 * time.Second}
	resp, err := client.Do(httpReq)
	if err != nil {
		return "", err
	}
	defer resp.Body.Close()
	body, _ := io.ReadAll(resp.Body)
	if resp.StatusCode >= 400 {
		return string(body), status.Error(codes.Internal, fmt.Sprintf("NetSuite returned %d: %s", resp.StatusCode, string(body)))
	}
	return string(body), nil
}
