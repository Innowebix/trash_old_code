package config

import (
	"os"
)

type Config struct {
	GRPCPort     string
	HTTPPort     string
	DatabaseURL  string
	ServiceName  string
}

func Load() *Config {
	return &Config{
		GRPCPort:    envOrDefault("GRPC_PORT", "9090"),
		HTTPPort:    envOrDefault("HTTP_PORT", "8080"),
		DatabaseURL: envOrDefault("DATABASE_URL", "postgres://postgres:innwebiix_dev@localhost:5432/innwebix_global?sslmode=disable"),
		ServiceName: envOrDefault("SERVICE_NAME", "platform"),
	}
}

func envOrDefault(key, def string) string {
	if v := os.Getenv(key); v != "" {
		return v
	}
	return def
}
