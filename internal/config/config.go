package config

import (
	"encoding/json"
	"fmt"
	"os"
)

// Config holds all application configuration
type Config struct {
	Database DatabaseConfig `json:"database"`
	API      APIConfig      `json:"api"`
}

type DatabaseConfig struct {
	Host     string `json:"host"`
	Port     int    `json:"port"`
	Name     string `json:"name"`
	User     string `json:"user"`
	Password string `json:"password"`
	SSLMode  string `json:"sslmode"`
}

type APIConfig struct {
	BaseURL string `json:"base_url"`
	Token   string `json:"token"`
}

// ConnectionString builds a PostgreSQL connection string from config
func (d DatabaseConfig) ConnectionString() string {
	return fmt.Sprintf(
		"host=%s port=%d dbname=%s user=%s password=%s sslmode=%s",
		d.Host, d.Port, d.Name, d.User, d.Password, d.SSLMode,
	)
}

// Load reads configuration from a JSON file, falling back to environment variables
func Load(configPath string) (*Config, error) {
	cfg := &Config{}

	// Try loading from config file first
	if configPath != "" {
		data, err := os.ReadFile(configPath)
		if err != nil {
			return nil, fmt.Errorf("reading config file: %w", err)
		}
		if err := json.Unmarshal(data, cfg); err != nil {
			return nil, fmt.Errorf("parsing config file: %w", err)
		}
		return cfg, nil
	}

	// Fall back to environment variables
	cfg.Database = DatabaseConfig{
		Host:     getEnv("DB_HOST", "localhost"),
		Port:     getEnvInt("DB_PORT", 5432),
		Name:     getEnv("DB_NAME", "ecommerce"),
		User:     getEnv("DB_USER", "postgres"),
		Password: getEnv("DB_PASSWORD", ""),
		SSLMode:  getEnv("DB_SSLMODE", "disable"),
	}

	cfg.API = APIConfig{
		BaseURL: getEnv("API_BASE_URL", "https://api.bi-platform.com"),
		Token:   getEnv("API_TOKEN", ""),
	}

	return cfg, nil
}

func getEnv(key, fallback string) string {
	if val := os.Getenv(key); val != "" {
		return val
	}
	return fallback
}

func getEnvInt(key string, fallback int) int {
	val := os.Getenv(key)
	if val == "" {
		return fallback
	}
	var result int
	fmt.Sscanf(val, "%d", &result)
	if result == 0 {
		return fallback
	}
	return result
}
