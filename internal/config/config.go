package config

import (
	"bufio"
	"os"
	"strings"
)

// Config holds runtime settings for the AgentLens server and CLI.
type Config struct {
	DatabaseURL string
	Addr        string
	AutoMigrate bool
}

// Load reads environment variables (with optional .env fallback in working dir).
func Load() Config {
	loadDotEnv(".env")
	addr := os.Getenv("ADDR")
	if addr == "" {
		addr = ":8080"
	}
	return Config{
		DatabaseURL: os.Getenv("DATABASE_URL"),
		Addr:        addr,
		AutoMigrate: strings.EqualFold(os.Getenv("AUTO_MIGRATE"), "true") || os.Getenv("AUTO_MIGRATE") == "1",
	}
}

func loadDotEnv(path string) {
	f, err := os.Open(path)
	if err != nil {
		return
	}
	defer f.Close()

	sc := bufio.NewScanner(f)
	for sc.Scan() {
		line := strings.TrimSpace(sc.Text())
		if line == "" || strings.HasPrefix(line, "#") {
			continue
		}
		k, v, ok := strings.Cut(line, "=")
		if !ok {
			continue
		}
		k = strings.TrimSpace(k)
		v = strings.Trim(strings.TrimSpace(v), `"'`)
		if os.Getenv(k) == "" {
			_ = os.Setenv(k, v)
		}
	}
}
