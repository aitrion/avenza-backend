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

const (
	testJWTSecret = "jwt-secret-0123456789abcdefghijklmnop"
	testOTPSecret = "otp-secret-0123456789abcdefghijklmnop"
)

func requiredEnv() map[string]string {
	return map[string]string{
		"MONGO_URI":         "mongodb://user:s3cret@localhost:27017",
		"MONGO_DB_NAME":     "avenza_test",
		"JWT_ACCESS_SECRET": testJWTSecret,
		"OTP_HMAC_SECRET":   testOTPSecret,
	}
}

func productionEnv() map[string]string {
	env := requiredEnv()
	env["APP_ENV"] = "production"
	env["APP_WEB_ORIGIN"] = "https://avenza-app.netlify.app"
	env["SMTP_HOST"] = "smtp.example.com"
	env["SMTP_USERNAME"] = "apikey"
	env["SMTP_PASSWORD"] = "smtp-pass-value"
	env["EMAIL_FROM"] = "no-reply@avenza.example"
	return env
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
	if cfg.App.WebOrigin != "http://localhost:3000" {
		t.Errorf("App.WebOrigin = %q", cfg.App.WebOrigin)
	}
	// Development defaults point at Mailpit and allow a non-Secure cookie on http://localhost.
	if cfg.SMTP.Addr() != "localhost:1025" || cfg.SMTP.TLS != SMTPTLSNone || cfg.SMTP.From == "" {
		t.Errorf("SMTP = %+v, want Mailpit defaults", cfg.SMTP)
	}
	if cfg.Auth.CookieSecure {
		t.Error("Auth.CookieSecure = true in development")
	}
	if cfg.HTTP.TrustProxy {
		t.Error("HTTP.TrustProxy = true by default")
	}
}

func TestLoadTestEnvGeneratesSecrets(t *testing.T) {
	env := requiredEnv()
	env["APP_ENV"] = "test"
	delete(env, "JWT_ACCESS_SECRET")
	delete(env, "OTP_HMAC_SECRET")

	cfg, err := load(envOf(env))
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if len(cfg.Auth.JWTAccessSecret) < MinSecretBytes || len(cfg.Auth.OTPHMACSecret) < MinSecretBytes {
		t.Error("test secrets were not generated")
	}
	if cfg.Auth.JWTAccessSecret == cfg.Auth.OTPHMACSecret {
		t.Error("generated secrets are equal")
	}
	if !cfg.Auth.CookieSecure {
		t.Error("Auth.CookieSecure = false outside development")
	}
}

func TestLoadOverrides(t *testing.T) {
	env := productionEnv()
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
	if cfg.SMTP.Addr() != "smtp.example.com:587" || cfg.SMTP.TLS != SMTPTLSStartTLS {
		t.Errorf("SMTP = %s %s, want smtp.example.com:587 starttls", cfg.SMTP.Addr(), cfg.SMTP.TLS)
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
		{"missing jwt secret", func(e map[string]string) { delete(e, "JWT_ACCESS_SECRET") }, "JWT_ACCESS_SECRET is required"},
		{"short jwt secret", func(e map[string]string) { e["JWT_ACCESS_SECRET"] = "short" }, "at least 32 bytes"},
		{"missing otp secret", func(e map[string]string) { delete(e, "OTP_HMAC_SECRET") }, "OTP_HMAC_SECRET is required"},
		{"short previous secret", func(e map[string]string) { e["JWT_ACCESS_SECRET_PREVIOUS"] = "short" }, "JWT_ACCESS_SECRET_PREVIOUS"},
		{"equal secrets", func(e map[string]string) { e["OTP_HMAC_SECRET"] = testJWTSecret }, "must be different"},
		{"bad web origin", func(e map[string]string) { e["APP_WEB_ORIGIN"] = "localhost:3000" }, "APP_WEB_ORIGIN"},
		{"web origin with path", func(e map[string]string) { e["APP_WEB_ORIGIN"] = "https://x.example/app" }, "APP_WEB_ORIGIN"},
		{"bad smtp tls", func(e map[string]string) { e["SMTP_TLS"] = "ssl" }, "SMTP_TLS must be"},
		{"smtp username without password", func(e map[string]string) { e["SMTP_USERNAME"] = "u" }, "set together"},
		{"bad email from", func(e map[string]string) { e["EMAIL_FROM"] = "AVENZA <x@y.z>" }, "EMAIL_FROM"},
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

func TestLoadProductionRules(t *testing.T) {
	tests := []struct {
		name    string
		mutate  func(map[string]string)
		wantErr string
	}{
		{"missing smtp host", func(e map[string]string) { delete(e, "SMTP_HOST") }, "SMTP_HOST is required"},
		{"missing email from", func(e map[string]string) { delete(e, "EMAIL_FROM") }, "EMAIL_FROM"},
		{"plaintext smtp", func(e map[string]string) { e["SMTP_TLS"] = "none" }, "starttls or tls in production"},
		{"http web origin", func(e map[string]string) { e["APP_WEB_ORIGIN"] = "http://avenza.example" }, "https in production"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			env := productionEnv()
			tt.mutate(env)
			_, err := load(envOf(env))
			if err == nil || !strings.Contains(err.Error(), tt.wantErr) {
				t.Fatalf("err = %v, want it to contain %q", err, tt.wantErr)
			}
		})
	}
}

func TestLoadNeverEchoesSecrets(t *testing.T) {
	env := productionEnv()
	env["JWT_ACCESS_SECRET"] = "tiny-jwt-secret"
	env["SMTP_TLS"] = "none"
	delete(env, "SMTP_USERNAME")

	_, err := load(envOf(env))
	if err == nil {
		t.Fatal("expected an error, got nil")
	}
	for _, secret := range []string{"tiny-jwt-secret", "smtp-pass-value", testOTPSecret} {
		if strings.Contains(err.Error(), secret) {
			t.Errorf("error leaks a secret: %q", err)
		}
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
