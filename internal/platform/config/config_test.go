package config

import (
	"strings"
	"testing"
	"time"
)

func envOf(m map[string]string) lookupFunc {
	return func(key string) (string, bool) {
		v, ok := m[key]
		return v, ok
	}
}

func requiredEnv() map[string]string {
	return map[string]string{
		"MONGO_URI":     "mongodb://user:s3cret@localhost:27017",
		"MONGO_DB_NAME": "avenza_test",
	}
}

func TestLoadDefaults(t *testing.T) {
	cfg, err := load(envOf(requiredEnv()))
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}

	if cfg.App.Env != EnvDevelopment {
		t.Errorf("App.Env = %q, want %q", cfg.App.Env, EnvDevelopment)
	}
	if got, want := cfg.HTTP.Addr(), "0.0.0.0:8080"; got != want {
		t.Errorf("HTTP.Addr() = %q, want %q", got, want)
	}
	if cfg.HTTP.BodyLimitBytes != 1<<20 {
		t.Errorf("HTTP.BodyLimitBytes = %d, want %d", cfg.HTTP.BodyLimitBytes, 1<<20)
	}
	if cfg.Log.Format != "console" {
		t.Errorf("Log.Format = %q, want console in development", cfg.Log.Format)
	}
	if !cfg.Docs.Enabled {
		t.Error("Docs.Enabled = false, want true outside production")
	}
	if len(cfg.CORS.AllowedOrigins) != 1 || cfg.CORS.AllowedOrigins[0] != "http://localhost:3000" {
		t.Errorf("CORS.AllowedOrigins = %v, want [http://localhost:3000]", cfg.CORS.AllowedOrigins)
	}
}

func TestLoadOverrides(t *testing.T) {
	env := requiredEnv()
	env["APP_ENV"] = "production"
	env["HTTP_PORT"] = "9090"
	env["HTTP_READ_TIMEOUT"] = "3s"
	env["CORS_ALLOWED_ORIGINS"] = " https://avenza.app , https://admin.avenza.app ,"
	env["LOG_LEVEL"] = "WARN"

	cfg, err := load(envOf(env))
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}

	if cfg.HTTP.Port != 9090 {
		t.Errorf("HTTP.Port = %d, want 9090", cfg.HTTP.Port)
	}
	if cfg.HTTP.ReadTimeout != 3*time.Second {
		t.Errorf("HTTP.ReadTimeout = %v, want 3s", cfg.HTTP.ReadTimeout)
	}
	if want := []string{"https://avenza.app", "https://admin.avenza.app"}; strings.Join(cfg.CORS.AllowedOrigins, "|") != strings.Join(want, "|") {
		t.Errorf("CORS.AllowedOrigins = %v, want %v", cfg.CORS.AllowedOrigins, want)
	}
	if cfg.Log.Level != "warn" {
		t.Errorf("Log.Level = %q, want warn", cfg.Log.Level)
	}
	if cfg.Log.Format != "json" {
		t.Errorf("Log.Format = %q, want json in production", cfg.Log.Format)
	}
	if cfg.Docs.Enabled {
		t.Error("Docs.Enabled = true, want false by default in production")
	}
}

func TestLoadErrors(t *testing.T) {
	tests := []struct {
		name    string
		mutate  func(map[string]string)
		wantErr string
	}{
		{"missing mongo uri", func(e map[string]string) { delete(e, "MONGO_URI") }, "MONGO_URI is required"},
		{"missing db name", func(e map[string]string) { delete(e, "MONGO_DB_NAME") }, "MONGO_DB_NAME is required"},
		{"bad mongo scheme", func(e map[string]string) { e["MONGO_URI"] = "postgres://x" }, "MONGO_URI must start with"},
		{"bad env", func(e map[string]string) { e["APP_ENV"] = "prod" }, "APP_ENV must be one of"},
		{"bad port", func(e map[string]string) { e["HTTP_PORT"] = "abc" }, "HTTP_PORT must be an integer"},
		{"port out of range", func(e map[string]string) { e["HTTP_PORT"] = "70000" }, "HTTP_PORT must be between"},
		{"bad duration", func(e map[string]string) { e["HTTP_READ_TIMEOUT"] = "10" }, "HTTP_READ_TIMEOUT must be a positive duration"},
		{"bad bool", func(e map[string]string) { e["API_DOCS_ENABLED"] = "yes please" }, "API_DOCS_ENABLED must be true or false"},
		{"wildcard cors", func(e map[string]string) { e["CORS_ALLOWED_ORIGINS"] = "*" }, "not *"},
		{"bad log level", func(e map[string]string) { e["LOG_LEVEL"] = "verbose" }, "LOG_LEVEL must be one of"},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			env := requiredEnv()
			tt.mutate(env)

			_, err := load(envOf(env))
			if err == nil {
				t.Fatal("expected an error, got nil")
			}
			if !strings.Contains(err.Error(), tt.wantErr) {
				t.Errorf("error %q does not contain %q", err, tt.wantErr)
			}
		})
	}
}

func TestLoadNeverEchoesMongoURI(t *testing.T) {
	env := requiredEnv()
	env["MONGO_URI"] = "http://user:topsecret@host"

	_, err := load(envOf(env))
	if err == nil {
		t.Fatal("expected an error, got nil")
	}
	if strings.Contains(err.Error(), "topsecret") {
		t.Errorf("error leaks the Mongo URI: %q", err)
	}
}

func TestLoadReportsAllErrors(t *testing.T) {
	_, err := load(envOf(map[string]string{"HTTP_PORT": "x"}))
	if err == nil {
		t.Fatal("expected an error, got nil")
	}
	for _, want := range []string{"HTTP_PORT", "MONGO_URI", "MONGO_DB_NAME"} {
		if !strings.Contains(err.Error(), want) {
			t.Errorf("error %q does not mention %s", err, want)
		}
	}
}
