package config

type IAMConfig struct {
	ServiceName string
	GRPCPort    string
	HTTPPort    string
	DatabaseURL string
}

func LoadIAM() *IAMConfig {
	return &IAMConfig{
		ServiceName: envOrDefault("SERVICE_NAME", "iam"),
		GRPCPort:    envOrDefault("GRPC_PORT", "9091"),
		HTTPPort:    envOrDefault("HTTP_PORT", "8081"),
		DatabaseURL: envOrDefault("DATABASE_URL", "postgres://postgres:innwebiix_dev@localhost:5432/innwebix_iam?sslmode=disable"),
	}
}
