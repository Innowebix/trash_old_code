package handler

import (
	"context"
	"reflect"
	"strings"

	"github.com/innowebix/pkg/auth"
	"google.golang.org/grpc"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"
)

func CombinedUnaryInterceptor(ctx context.Context, req interface{}, info *grpc.UnaryServerInfo, handler grpc.UnaryHandler) (interface{}, error) {
	// 1. Input validation (SQL injection check)
	v := reflect.ValueOf(req)
	if v.Kind() == reflect.Ptr {
		v = v.Elem()
	}
	if v.Kind() == reflect.Struct {
		for i := 0; i < v.NumField(); i++ {
			field := v.Field(i)
			if field.Kind() == reflect.String {
				if containsSQLInjection(field.String()) {
					return nil, status.Error(codes.InvalidArgument, "invalid input: potential SQL injection detected")
				}
			}
		}
	}

	// 2. Rate limiting per tenant
	tenantID := auth.GetTenantID(ctx)
	if tenantID != "" && !tenantLimiter.allow(tenantID) {
		return nil, status.Error(codes.ResourceExhausted, "rate limit exceeded")
	}

	return handler(ctx, req)
}

// containsSQLInjection checks for common SQL injection patterns
func containsSQLInjection(s string) bool {
	upper := strings.ToUpper(s)
	keywords := []string{"DROP", "DELETE", "INSERT", "UPDATE", "EXEC", "SCRIPT", "--", ";", "/*"}
	for _, kw := range keywords {
		if strings.Contains(upper, kw) {
			return true
		}
	}
	return false
}
