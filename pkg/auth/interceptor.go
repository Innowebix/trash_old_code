package auth

import (
	"context"
	"crypto/sha256"
	"database/sql"
	"encoding/hex"
	"strings"

	"github.com/golang-jwt/jwt/v5"
	"google.golang.org/grpc"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/metadata"
	"google.golang.org/grpc/status"
)

type contextKey string

const (
	TenantIDKey contextKey = "tenant_id"
	UserIDKey   contextKey = "user_id"
)

type AuthInterceptor struct {
	JWTSecret []byte
	DB        *sql.DB
}

func NewAuthInterceptor(jwtSecret []byte, db *sql.DB) *AuthInterceptor {
	return &AuthInterceptor{JWTSecret: jwtSecret, DB: db}
}

func (inter *AuthInterceptor) Unary() grpc.UnaryServerInterceptor {
	return func(
		ctx context.Context,
		req interface{},
		info *grpc.UnaryServerInfo,
		handler grpc.UnaryHandler,
	) (interface{}, error) {
		// Public endpoints – no auth required
		publicMethods := []string{
			"/iam.v1.AuthService/Login",
			"/iam.v1.AuthService/RefreshToken",
			"/iam.v1.UserService/CreateUser",
			"/grpc.health.v1.Health/Check",
			"/grpc.health.v1.Health/Watch",
		}
		for _, m := range publicMethods {
			if info.FullMethod == m {
				return handler(ctx, req)
			}
		}

		md, ok := metadata.FromIncomingContext(ctx)
		if !ok {
			return nil, status.Error(codes.Unauthenticated, "missing metadata")
		}
		authHeader := md["authorization"]
		if len(authHeader) == 0 {
			return nil, status.Error(codes.Unauthenticated, "authorization header missing")
		}
		token := strings.TrimPrefix(authHeader[0], "Bearer ")

		claims := jwt.MapClaims{}
		parsed, err := jwt.ParseWithClaims(token, claims, func(t *jwt.Token) (interface{}, error) {
			return inter.JWTSecret, nil
		})
		if err != nil || !parsed.Valid {
			return nil, status.Error(codes.Unauthenticated, "invalid or expired token")
		}

		jti, _ := claims["jti"].(string)
		if jti != "" {
			var exists bool
			_ = inter.DB.QueryRowContext(ctx, "SELECT EXISTS(SELECT 1 FROM revoked_tokens WHERE jti = $1)", jti).Scan(&exists)
			if exists {
				return nil, status.Error(codes.Unauthenticated, "token has been revoked")
			}
		}

		sub, _ := claims["sub"].(string)
		tenantID, _ := claims["tenant_id"].(string)
		ctx = context.WithValue(ctx, TenantIDKey, tenantID)
		ctx = context.WithValue(ctx, UserIDKey, sub)

		return handler(ctx, req)
	}
}

func hashToken(token string) string {
	h := sha256.Sum256([]byte(token))
	return hex.EncodeToString(h[:])
}
