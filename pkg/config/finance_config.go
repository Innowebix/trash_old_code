package config

type FinanceConfig struct {
	ServiceName string
	GRPCPort    string
	HTTPPort    string
	DatabaseURL string
}

func LoadFinance() *FinanceConfig {
	return &FinanceConfig{
		ServiceName: envOrDefault("SERVICE_NAME", "finance"),
		GRPCPort:    envOrDefault("GRPC_PORT", "9092"),
		HTTPPort:    envOrDefault("HTTP_PORT", "8082"),
		DatabaseURL: envOrDefault("DATABASE_URL", "postgres://postgres:innwebiix_dev@localhost:5432/innwebix_finance?sslmode=disable"),
	}
}
