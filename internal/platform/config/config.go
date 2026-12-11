package config

import (
	"errors"
	"os"
	"path/filepath"
	"strconv"

	"github.com/joho/godotenv"
)

type ServerConfig struct {
	Host    string
	Port    int
	Env     string
	Version string
}

type DBConfig struct {
	URL string
}

// AppConfig combines all configurations
type AppConfig struct {
	Server ServerConfig
	DB     DBConfig
}

func Load() (*AppConfig, error) {
	err := godotenv.Load(filepath.Join(".", ".env"))
	if err != nil && !errors.Is(err, os.ErrNotExist) {
		return nil, err
	}

	dbURL := getEnv("DB_URL", "")
	if dbURL == "" {
		return nil, errors.New("DB_URL is required")
	}

	return &AppConfig{
		Server: ServerConfig{
			Host:    getEnv("APP_HOST", "localhost"),
			Port:    getEnvInt("APP_PORT", 8080),
			Env:     getEnv("APP_ENVIRONMENT", "development"),
			Version: getEnv("APP_VERSION", "1.0.0"),
		},
		DB: DBConfig{
			URL: dbURL,
		},
	}, nil

}

func getEnv(key, def string) string {
	if v, ok := os.LookupEnv(key); ok && v != "" {
		return v
	}
	return def
}

func getEnvInt(key string, def int) int {
	if v, ok := os.LookupEnv(key); ok && v != "" {
		if n, err := strconv.Atoi(v); err == nil {
			return n
		}
	}
	return def
}
