package main

import (
	"context"
	"database/sql"
	"fmt"
	"net"
	"net/http"
	"os"
	"os/signal"
	"path/filepath"
	"syscall"
	"time"

	"github.com/golang-migrate/migrate/v4"
	"github.com/golang-migrate/migrate/v4/database/postgres"
	_ "github.com/golang-migrate/migrate/v4/source/file"
	"github.com/innowebix/internal/iam/handler"
	"github.com/innowebix/pkg/auth"
	"github.com/innowebix/pkg/config"
	"github.com/innowebix/pkg/telemetry"
	iamv1 "github.com/innowebix/pkg/pb/iam/v1"
	_ "github.com/lib/pq"
	"google.golang.org/grpc"
	"google.golang.org/grpc/health"
	healthpb "google.golang.org/grpc/health/grpc_health_v1"
	"google.golang.org/grpc/reflection"
)

func main() {
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()

	cfg := config.LoadIAM()
	logger := telemetry.NewLogger()
	logger.Info("starting IAM service", "service", cfg.ServiceName)

	tp, err := telemetry.InitTracer(ctx, cfg.ServiceName)
	if err != nil {
		logger.Error("failed to init tracer", "error", err)
	}
	defer func() {
		ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		defer cancel()
		if tp != nil { tp.Shutdown(ctx) }
	}()

	if err := telemetry.EnsureDatabase(cfg.DatabaseURL, "innwebix_iam"); err != nil {
		logger.Error("failed to ensure database", "error", err)
		os.Exit(1)
	}
	db, err := sql.Open("postgres", cfg.DatabaseURL)
	if err != nil {
		logger.Error("failed to open database", "error", err)
		os.Exit(1)
	}
	defer db.Close()

	driver, err := postgres.WithInstance(db, &postgres.Config{})
	if err != nil {
		logger.Error("failed to create postgres driver", "error", err)
		os.Exit(1)
	}
	migrationsPath := os.Getenv("MIGRATIONS_PATH")
	if migrationsPath == "" {
		repoRoot, _ := filepath.Abs(".")
		migrationsPath = "file://" + filepath.Join(repoRoot, "migrations", "iam")
	}
	m, err := migrate.NewWithDatabaseInstance(migrationsPath, "postgres", driver)
	if err != nil {
		logger.Error("failed to create migrate instance", "error", err)
		os.Exit(1)
	}
	if err := m.Up(); err != nil && err != migrate.ErrNoChange {
		logger.Error("migration failed", "error", err)
		os.Exit(1)
	}
	logger.Info("migrations applied")

	jwtSecret := []byte(os.Getenv("JWT_SECRET"))
	if len(jwtSecret) == 0 {
		jwtSecret = []byte("dev-secret-innowebix-iam")
	}

	// Initialize JWT interceptor
	authInterceptor := auth.NewAuthInterceptor(jwtSecret, db)

	grpcServer := grpc.NewServer(
		grpc.UnaryInterceptor(telemetry.UnaryInterceptor()),
		grpc.ChainUnaryInterceptor(authInterceptor.Unary()),
	)
	iamServer := handler.NewIAMServer(db, jwtSecret)
	iamv1.RegisterAuthServiceServer(grpcServer, iamServer)
	iamv1.RegisterUserServiceServer(grpcServer, iamServer)
	healthServer := health.NewServer()
	healthpb.RegisterHealthServer(grpcServer, healthServer)
	healthServer.SetServingStatus("", healthpb.HealthCheckResponse_SERVING)
	reflection.Register(grpcServer)

	grpcLis, err := net.Listen("tcp", fmt.Sprintf(":%s", cfg.GRPCPort))
	if err != nil {
		logger.Error("failed to listen gRPC", "error", err)
		os.Exit(1)
	}
	go func() {
		logger.Info("gRPC listening", "port", cfg.GRPCPort)
		if err := grpcServer.Serve(grpcLis); err != nil {
			logger.Error("gRPC serve failed", "error", err)
		}
	}()

	mux := http.NewServeMux()
	mux.HandleFunc("/healthz", func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusOK)
		fmt.Fprint(w, "InnoWebiX IAM Service running")
	})
	httpServer := &http.Server{Addr: ":" + cfg.HTTPPort, Handler: mux}
	go func() {
		logger.Info("HTTP listening", "port", cfg.HTTPPort)
		if err := httpServer.ListenAndServe(); err != http.ErrServerClosed {
			logger.Error("HTTP serve failed", "error", err)
		}
	}()

	quit := make(chan os.Signal, 1)
	signal.Notify(quit, syscall.SIGINT, syscall.SIGTERM)
	sig := <-quit
	logger.Info("received signal, shutting down", "signal", sig.String())

	ctx, cancel = context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	grpcServer.GracefulStop()
	httpServer.Shutdown(ctx)
	logger.Info("shutdown complete")
}
