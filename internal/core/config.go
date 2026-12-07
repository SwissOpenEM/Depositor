package core

import (
	"fmt"
	"os"
	"strconv"
	"time"
)

type Config struct {
	Port           int
	AllowOrigins   []string
	OneDepBaseUrl  string
	OneDepTimeZone time.Location
	OneDepTimeout  int
	OneDepCountry  string
	LogLevel       string
	DataDir        string
}

func GetConfig() (Config, error) {
	port, err := strconv.Atoi(getEnv("PORT", "8080"))
	if err != nil {
		return Config{}, fmt.Errorf("invalid PORT: %w", err)
	}

	timeout, err := strconv.Atoi(getEnv("ONEDEP_TIMEOUT", "240"))
	if err != nil {
		return Config{}, fmt.Errorf("invalid ONEDEP_TIMEOUT: %w", err)
	}

	loc, err := time.LoadLocation(getEnv("ONEDEP_TZ", "America/New_York"))
	if err != nil {
		return Config{}, fmt.Errorf("invalid ONEDEP_TZ: %w", err)
	}

	return Config{
		Port:           port,
		AllowOrigins:   []string{getEnv("ALLOW_ORIGINS", "http://localhost:4200")},
		OneDepBaseUrl:  getEnv("ONEDEP_API_BASE_URL", "https://onedep-depui-test.wwpdb.org/deposition/api/v1"),
		OneDepTimeZone: *loc,
		OneDepTimeout:  timeout,
		OneDepCountry:  getEnv("ONEDEP_COUNTRY", "United States"),
		LogLevel:       getEnv("LOG_LEVEL", "Debug"),
		DataDir:        getEnv("DATA_DIR", "data"),
	}, nil
}

func getEnv(key, defaultValue string) string {
	if value, exists := os.LookupEnv(key); exists {
		return value
	}
	return defaultValue
}
