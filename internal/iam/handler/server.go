package handler

import (
	"context"
	"crypto/rand"
	"crypto/sha256"
	"database/sql"
	"encoding/hex"
	"strings"
	"time"

	"github.com/innowebix/pkg/auth"
	iamv1 "github.com/innowebix/pkg/pb/iam/v1"
	"github.com/golang-jwt/jwt/v5"
	"github.com/lib/pq"
	"golang.org/x/crypto/bcrypt"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"
)

type IAMServer struct {
	iamv1.UnimplementedAuthServiceServer
	iamv1.UnimplementedUserServiceServer
	DB        *sql.DB
	JWTSecret []byte
}

func NewIAMServer(db *sql.DB, jwtSecret []byte) *IAMServer {
	return &IAMServer{DB: db, JWTSecret: jwtSecret}
}

// ---------- Auth ----------
func (s *IAMServer) Login(ctx context.Context, req *iamv1.LoginRequest) (*iamv1.LoginResponse, error) {
	var userID, passwordHash, userStatus string
	err := s.DB.QueryRowContext(ctx,
		`SELECT id, password_hash, status FROM users WHERE tenant_id = $1 AND username = $2`,
		req.TenantId, req.Username).Scan(&userID, &passwordHash, &userStatus)
	if err != nil {
		return nil, status.Error(codes.Unauthenticated, "invalid credentials")
	}
	if userStatus != "active" {
		return nil, status.Error(codes.PermissionDenied, "account inactive")
	}
	if err := bcrypt.CompareHashAndPassword([]byte(passwordHash), []byte(req.Password)); err != nil {
		return nil, status.Error(codes.Unauthenticated, "invalid credentials")
	}

	// Load permissions
	perms, err := s.userPermissions(ctx, userID)
	if err != nil {
		return nil, status.Error(codes.Internal, "failed to load permissions")
	}

	accessToken, accessExp, err := s.generateAccessToken(userID, req.TenantId, perms)
	if err != nil {
		return nil, status.Error(codes.Internal, "failed to generate access token")
	}
	refreshToken, _, err := s.generateRefreshToken(ctx, userID)
	if err != nil {
		return nil, status.Error(codes.Internal, "failed to generate refresh token")
	}

	_, _ = s.DB.ExecContext(ctx, `UPDATE users SET last_login_at = now() WHERE id = $1`, userID)

	return &iamv1.LoginResponse{
		AccessToken:  accessToken,
		RefreshToken: refreshToken,
		ExpiresIn:    int64(time.Until(accessExp).Seconds()),
	}, nil
}

func (s *IAMServer) RefreshToken(ctx context.Context, req *iamv1.RefreshTokenRequest) (*iamv1.RefreshTokenResponse, error) {
	var userID, tenantID string
	var expiresAt time.Time
	var revoked bool
	err := s.DB.QueryRowContext(ctx,
		`SELECT u.id, u.tenant_id, r.expires_at, r.revoked
		 FROM refresh_tokens r JOIN users u ON r.user_id = u.id
		 WHERE r.token_hash = $1`, hashToken(req.RefreshToken)).Scan(&userID, &tenantID, &expiresAt, &revoked)
	if err != nil || revoked || time.Now().After(expiresAt) {
		return nil, status.Error(codes.Unauthenticated, "invalid or expired refresh token")
	}

	perms, _ := s.userPermissions(ctx, userID)
	accessToken, accessExp, err := s.generateAccessToken(userID, tenantID, perms)
	if err != nil {
		return nil, status.Error(codes.Internal, "failed to generate access token")
	}
	return &iamv1.RefreshTokenResponse{
		AccessToken: accessToken,
		ExpiresIn:   int64(time.Until(accessExp).Seconds()),
	}, nil
}

func (s *IAMServer) Logout(ctx context.Context, req *iamv1.LogoutRequest) (*iamv1.LogoutResponse, error) {
	parser := jwt.NewParser(jwt.WithoutClaimsValidation())
	token, _, _ := parser.ParseUnverified(req.AccessToken, jwt.MapClaims{})
	if claims, ok := token.Claims.(jwt.MapClaims); ok {
		jti, _ := claims["jti"].(string)
		exp, _ := claims["exp"].(float64)
		if jti != "" {
			s.DB.ExecContext(ctx, `INSERT INTO revoked_tokens (jti, expires_at) VALUES ($1, $2) ON CONFLICT DO NOTHING`,
				jti, time.Unix(int64(exp), 0))
		}
	}
	return &iamv1.LogoutResponse{}, nil
}

func (s *IAMServer) userPermissions(ctx context.Context, userID string) ([]string, error) {
	rows, err := s.DB.QueryContext(ctx,
		`SELECT p.resource || ':' || p.action
		 FROM user_roles ur
		 JOIN role_permissions rp ON ur.role_id = rp.role_id
		 JOIN permissions p ON rp.permission_id = p.id
		 WHERE ur.user_id = $1`, userID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var perms []string
	for rows.Next() {
		var p string
		if err := rows.Scan(&p); err != nil {
			return nil, err
		}
		perms = append(perms, p)
	}
	return perms, nil
}

func (s *IAMServer) generateAccessToken(userID, tenantID string, permissions []string) (string, time.Time, error) {
	now := time.Now()
	expiresAt := now.Add(15 * time.Minute)
	jti := generateJTI()
	claims := jwt.MapClaims{
		"sub":         userID,
		"tenant_id":   tenantID,
		"permissions": strings.Join(permissions, " "), // single string for easy parsing
		"jti":         jti,
		"iat":         now.Unix(),
		"exp":         expiresAt.Unix(),
	}
	token := jwt.NewWithClaims(jwt.SigningMethodHS256, claims)
	signed, err := token.SignedString(s.JWTSecret)
	return signed, expiresAt, err
}

func (s *IAMServer) generateRefreshToken(ctx context.Context, userID string) (string, time.Time, error) {
	raw := make([]byte, 32)
	rand.Read(raw)
	token := hex.EncodeToString(raw)
	hash := hashToken(token)
	expiresAt := time.Now().Add(7 * 24 * time.Hour)
	_, err := s.DB.ExecContext(ctx, `INSERT INTO refresh_tokens (user_id, token_hash, expires_at) VALUES ($1, $2, $3)`,
		userID, hash, expiresAt)
	return token, expiresAt, err
}

func generateJTI() string { b := make([]byte, 16); rand.Read(b); return hex.EncodeToString(b) }
func hashToken(s string) string { h := sha256.Sum256([]byte(s)); return hex.EncodeToString(h[:]) }

// ---------- User CRUD (tenant-isolated) ----------
func (s *IAMServer) CreateUser(ctx context.Context, req *iamv1.CreateUserRequest) (*iamv1.CreateUserResponse, error) {
	// Public, but enforce that request tenant matches token tenant if token present
	tenantID := req.TenantId
	if t := auth.GetTenantID(ctx); t != "" {
		if tenantID != "" && tenantID != t {
			return nil, status.Error(codes.PermissionDenied, "cannot create user in another tenant")
		}
		tenantID = t
	}
	if tenantID == "" {
		return nil, status.Error(codes.InvalidArgument, "tenant_id required")
	}

	hashed, err := bcrypt.GenerateFromPassword([]byte(req.Password), bcrypt.DefaultCost)
	if err != nil {
		return nil, status.Error(codes.Internal, "failed to hash password")
	}
	var user iamv1.User
	err = s.DB.QueryRowContext(ctx,
		`INSERT INTO users (tenant_id, username, email, password_hash) VALUES ($1,$2,$3,$4)
		 RETURNING id, tenant_id, username, email, status`,
		tenantID, req.Username, req.Email, string(hashed),
	).Scan(&user.Id, &user.TenantId, &user.Username, &user.Email, &user.Status)
	if err != nil {
		if pgErr, ok := err.(*pq.Error); ok && pgErr.Code == "23505" {
			return nil, status.Error(codes.AlreadyExists, "username or email exists")
		}
		return nil, status.Error(codes.Internal, "failed to create user")
	}
	return &iamv1.CreateUserResponse{User: &user}, nil
}

func (s *IAMServer) GetUser(ctx context.Context, req *iamv1.GetUserRequest) (*iamv1.GetUserResponse, error) {
	tenantID := auth.GetTenantID(ctx) // guaranteed by interceptor
	if tenantID == "" {
		return nil, status.Error(codes.Unauthenticated, "missing tenant context")
	}
	var user iamv1.User
	err := s.DB.QueryRowContext(ctx,
		`SELECT id, tenant_id, username, email, status FROM users WHERE id = $1 AND tenant_id = $2`,
		req.UserId, tenantID).Scan(&user.Id, &user.TenantId, &user.Username, &user.Email, &user.Status)
	if err != nil {
		if err == sql.ErrNoRows {
			return nil, status.Error(codes.NotFound, "user not found")
		}
		return nil, status.Error(codes.Internal, "failed to get user")
	}
	return &iamv1.GetUserResponse{User: &user}, nil
}

func (s *IAMServer) ListUsers(ctx context.Context, req *iamv1.ListUsersRequest) (*iamv1.ListUsersResponse, error) {
	tenantID := auth.GetTenantID(ctx)
	if tenantID == "" {
		return nil, status.Error(codes.Unauthenticated, "missing tenant context")
	}
	rows, err := s.DB.QueryContext(ctx,
		`SELECT id, tenant_id, username, email, status FROM users WHERE tenant_id = $1`, tenantID)
	if err != nil {
		return nil, status.Error(codes.Internal, "failed to list users")
	}
	defer rows.Close()
	var users []*iamv1.User
	for rows.Next() {
		var u iamv1.User
		if err := rows.Scan(&u.Id, &u.TenantId, &u.Username, &u.Email, &u.Status); err != nil {
			return nil, status.Error(codes.Internal, "scan error")
		}
		users = append(users, &u)
	}
	return &iamv1.ListUsersResponse{Users: users}, nil
}

// TODO: UpdateUser, DeleteUser, AssignRole, RevokeRole with same tenant isolation
