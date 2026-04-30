package main

import (
	"database/sql"
	"fmt"
	"log"
	"net"
	"os"

	hcmv1 "github.com/innowebix/pkg/pb/hcm/v1"
	"github.com/innowebix/internal/hcm/handler"
	"github.com/innowebix/pkg/auth"
	_ "github.com/lib/pq"
	"google.golang.org/grpc"
	"google.golang.org/grpc/health"
	healthpb "google.golang.org/grpc/health/grpc_health_v1"
	"google.golang.org/grpc/reflection"
)

func main() {
	host := os.Getenv("DB_HOST")
	if host == "" { host = "localhost" }
	port := os.Getenv("DB_PORT")
	if port == "" { port = "5432" }
	user := os.Getenv("DB_USER")
	if user == "" { user = "postgres" }
	password := os.Getenv("DB_PASSWORD")
	if password == "" { password = "innwebiix_dev" }
	dbname := os.Getenv("DB_NAME")
	if dbname == "" { dbname = "innwebix_finance" }

	connStr := fmt.Sprintf("host=%s port=%s user=%s password=%s dbname=%s sslmode=disable",
		host, port, user, password, dbname)
	db, err := sql.Open("postgres", connStr)
	if err != nil { log.Fatalf("failed to connect to database: %v", err) }

	jwtSecret := os.Getenv("JWT_SECRET")
	if jwtSecret == "" { jwtSecret = "innwebiix-secret-key-2026" }

	grpcPort := os.Getenv("GRPC_PORT")
	if grpcPort == "" { grpcPort = "9094" }

	lis, err := net.Listen("tcp", ":"+grpcPort)
	if err != nil { log.Fatalf("failed to listen: %v", err) }

	// Auth interceptor (same as Finance)
	authInterceptor := auth.NewAuthInterceptor([]byte(jwtSecret), db)

	s := grpc.NewServer(
		grpc.ChainUnaryInterceptor(authInterceptor.Unary()),
	)
	hcmServer := handler.NewHCMServer(db)
	hcmv1.RegisterHCMServiceServer(s, hcmServer)
	healthpb.RegisterHealthServer(s, health.NewServer())
	reflection.Register(s)

	log.Printf("HCM gRPC listening on port %s", grpcPort)
	if err := s.Serve(lis); err != nil { log.Fatalf("failed to serve: %v", err) }
}
