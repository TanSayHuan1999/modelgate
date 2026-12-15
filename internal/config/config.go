// Package config loads modelgate's environment configuration.
package config

import (
	"fmt"
	"os"
	"strings"
)

// Config is everything the gateway needs from the environment.
type Config struct {
	// DatabaseURL is the PostgreSQL DSN. Empty means "run on the
	// in-memory store" (local dev / tests) with a loud warning.
	DatabaseURL string
	Port        string

	GeminiAPIKey string
	// GeminiBaseURL defaults to the real API; overridable for tests.
	GeminiBaseURL string

	// OpenAICompatBaseURL / OpenAICompatAPIKey configure the generic
	// OpenAI-compatible upstream (any provider that speaks the OpenAI
	// chat API: OpenAI itself, OpenRouter, a local stub, ...).
	OpenAICompatBaseURL string
	OpenAICompatAPIKey  string

	// AdminToken guards the key-management API and the admin UI login.
	// Empty disables admin entirely.
	AdminToken string
}

func Load() (*Config, error) {
	c := &Config{
		DatabaseURL:         os.Getenv("DATABASE_URL"),
		Port:                envOr("PORT", "8087"),
		GeminiAPIKey:        os.Getenv("GEMINI_API_KEY"),
		GeminiBaseURL:       strings.TrimSuffix(envOr("GEMINI_BASE_URL", "https://generativelanguage.googleapis.com"), "/"),
		OpenAICompatBaseURL: strings.TrimSuffix(os.Getenv("OPENAI_COMPAT_BASE_URL"), "/"),
		OpenAICompatAPIKey:  os.Getenv("OPENAI_COMPAT_API_KEY"),
		AdminToken:          os.Getenv("ADMIN_TOKEN"),
	}
	if c.Port == "" {
		return nil, fmt.Errorf("PORT must not be empty")
	}
	return c, nil
}

func envOr(key, def string) string {
	if v := os.Getenv(key); v != "" {
		return v
	}
	return def
}
