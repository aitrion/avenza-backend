// Package config loads and validates application configuration from the
// environment. Configuration is read once at startup; invalid configuration
// stops the process before it accepts traffic.
package config

import (
	"crypto/rand"
	"encoding/base64"
	"errors"
	"fmt"
	"net"
	"net/mail"
	"net/url"
	"os"
	"strconv"
	"strings"
	"time"
)

// Environment names.
const (
	EnvDevelopment = "development"
	EnvTest        = "test"
	EnvStaging     = "staging"
	EnvProduction  = "production"
)

// Config is the complete application configuration.
type Config struct {
	App   AppConfig
	HTTP  HTTPConfig
	CORS  CORSConfig
	Log   LogConfig
	Mongo MongoConfig
	Docs  DocsConfig
	Auth  AuthConfig
	SMTP  SMTPConfig
}

// AppConfig describes the running application.
type AppConfig struct {
	Name string
	Env  string
	// WebOrigin is the web app's origin, used for links in emails
	// (invitations, sign-in). No trailing slash.
	WebOrigin string
}

// IsProduction reports whether the app runs in production.
func (a AppConfig) IsProduction() bool { return a.Env == EnvProduction }

// IsTest reports whether the app runs under APP_ENV=test.
func (a AppConfig) IsTest() bool { return a.Env == EnvTest }

// HTTPConfig configures the HTTP server.
type HTTPConfig struct {
	Host            string
	Port            int
	BodyLimitBytes  int
	ReadTimeout     time.Duration
	WriteTimeout    time.Duration
	IdleTimeout     time.Duration
	ShutdownTimeout time.Duration
	// TrustProxy makes the client IP come from X-Forwarded-For, skipping
	// private, loopback and link-local hops plus TrustedProxies. Enable it
	// only behind a proxy that sets the header (Render, Netlify).
	TrustProxy     bool
	TrustedProxies []string
}

// Addr returns the listen address in host:port form.
func (h HTTPConfig) Addr() string {
	return net.JoinHostPort(h.Host, strconv.Itoa(h.Port))
}

// CORSConfig configures cross-origin access for browser clients.
type CORSConfig struct {
	AllowedOrigins []string
}

// LogConfig configures structured logging.
type LogConfig struct {
	Level  string // debug | info | warn | error
	Format string // json | console
}

// MongoConfig configures the MongoDB connection.
// URI may contain credentials: never log or return it.
type MongoConfig struct {
	URI            string
	Database       string
	ConnectTimeout time.Duration
	PingTimeout    time.Duration
}

// DocsConfig controls the interactive API documentation.
type DocsConfig struct {
	Enabled bool
}

// MinSecretBytes is the minimum length of JWT and OTP secrets.
const MinSecretBytes = 32

// AuthConfig holds authentication secrets. Never log these values.
type AuthConfig struct {
	JWTAccessSecret string
	// JWTAccessSecretPrevious is accepted for verification during a key
	// rotation; tokens are only signed with JWTAccessSecret.
	JWTAccessSecretPrevious string
	OTPHMACSecret           string
	// CookieSecure sets the Secure flag on the refresh cookie. True outside development.
	CookieSecure bool
}

// SMTP TLS modes.
const (
	SMTPTLSNone     = "none"
	SMTPTLSStartTLS = "starttls"
	SMTPTLSImplicit = "tls"
)

// SMTPConfig configures outgoing email. Password is a secret.
type SMTPConfig struct {
	Host     string
	Port     int
	Username string
	Password string
	TLS      string // none | starttls | tls
	From     string
	FromName string
	Timeout  time.Duration
}

// Addr returns the SMTP server address in host:port form.
func (s SMTPConfig) Addr() string {
	return net.JoinHostPort(s.Host, strconv.Itoa(s.Port))
}

// Load reads configuration from the process environment.
func Load() (Config, error) {
	return load(os.LookupEnv)
}

type lookupFunc func(key string) (string, bool)

// load is separated from Load so tests can supply their own environment.
func load(lookup lookupFunc) (Config, error) {
	r := reader{lookup: lookup}

	env := r.str("APP_ENV", EnvDevelopment)
	isProd := env == EnvProduction
	isDev := env == EnvDevelopment

	// Local development defaults to Mailpit from docker-compose.yml.
	smtpHost, smtpPort, smtpTLS, emailFrom := "", 587, SMTPTLSStartTLS, ""
	if isDev {
		smtpHost, smtpPort, smtpTLS, emailFrom = "localhost", 1025, SMTPTLSNone, "no-reply@avenza.local"
	}

	defaultLogFormat := "console"
	if isProd || env == EnvStaging {
		defaultLogFormat = "json"
	}

	cfg := Config{
		App: AppConfig{
			Name:      r.str("APP_NAME", "avenza-api"),
			Env:       env,
			WebOrigin: strings.TrimRight(r.str("APP_WEB_ORIGIN", "http://localhost:3000"), "/"),
		},
		HTTP: HTTPConfig{
			Host:            r.str("HTTP_HOST", "0.0.0.0"),
			Port:            r.int("HTTP_PORT", 8080),
			BodyLimitBytes:  r.int("HTTP_BODY_LIMIT_BYTES", 1<<20),
			ReadTimeout:     r.duration("HTTP_READ_TIMEOUT", 10*time.Second),
			WriteTimeout:    r.duration("HTTP_WRITE_TIMEOUT", 15*time.Second),
			IdleTimeout:     r.duration("HTTP_IDLE_TIMEOUT", 60*time.Second),
			ShutdownTimeout: r.duration("HTTP_SHUTDOWN_TIMEOUT", 15*time.Second),
			TrustProxy:      r.bool("HTTP_TRUST_PROXY", false),
			TrustedProxies:  r.list("HTTP_TRUSTED_PROXIES", nil),
		},
		CORS: CORSConfig{
			AllowedOrigins: r.list("CORS_ALLOWED_ORIGINS", []string{"http://localhost:3000"}),
		},
		Log: LogConfig{
			Level:  strings.ToLower(r.str("LOG_LEVEL", "info")),
			Format: strings.ToLower(r.str("LOG_FORMAT", defaultLogFormat)),
		},
		Mongo: MongoConfig{
			URI:            r.str("MONGO_URI", ""),
			Database:       r.str("MONGO_DB_NAME", ""),
			ConnectTimeout: r.duration("MONGO_CONNECT_TIMEOUT", 10*time.Second),
			PingTimeout:    r.duration("MONGO_PING_TIMEOUT", 2*time.Second),
		},
		Docs: DocsConfig{
			Enabled: r.bool("API_DOCS_ENABLED", !isProd),
		},
		Auth: AuthConfig{
			JWTAccessSecret:         r.str("JWT_ACCESS_SECRET", ""),
			JWTAccessSecretPrevious: r.str("JWT_ACCESS_SECRET_PREVIOUS", ""),
			OTPHMACSecret:           r.str("OTP_HMAC_SECRET", ""),
			CookieSecure:            !isDev,
		},
		SMTP: SMTPConfig{
			Host:     r.str("SMTP_HOST", smtpHost),
			Port:     r.int("SMTP_PORT", smtpPort),
			Username: r.str("SMTP_USERNAME", ""),
			Password: r.str("SMTP_PASSWORD", ""),
			TLS:      strings.ToLower(r.str("SMTP_TLS", smtpTLS)),
			From:     r.str("EMAIL_FROM", emailFrom),
			FromName: r.str("EMAIL_FROM_NAME", "AVENZA"),
			Timeout:  r.duration("SMTP_TIMEOUT", 15*time.Second),
		},
	}

	// Tests may omit secrets: generate throwaway ones so nothing insecure is hard-coded.
	if env == EnvTest {
		if cfg.Auth.JWTAccessSecret == "" {
			cfg.Auth.JWTAccessSecret = randomSecret()
		}
		if cfg.Auth.OTPHMACSecret == "" {
			cfg.Auth.OTPHMACSecret = randomSecret()
		}
	}

	errs := append(r.errs, cfg.validate()...)
	if len(errs) > 0 {
		return Config{}, fmt.Errorf("invalid configuration: %w", errors.Join(errs...))
	}
	return cfg, nil
}

func (c Config) validate() []error {
	var errs []error

	switch c.App.Env {
	case EnvDevelopment, EnvTest, EnvStaging, EnvProduction:
	default:
		errs = append(errs, fmt.Errorf("APP_ENV must be one of development, test, staging, production; got %q", c.App.Env))
	}

	if c.HTTP.Port < 1 || c.HTTP.Port > 65535 {
		errs = append(errs, fmt.Errorf("HTTP_PORT must be between 1 and 65535; got %d", c.HTTP.Port))
	}
	if c.HTTP.BodyLimitBytes <= 0 {
		errs = append(errs, errors.New("HTTP_BODY_LIMIT_BYTES must be positive"))
	}

	switch c.Log.Level {
	case "debug", "info", "warn", "error":
	default:
		errs = append(errs, fmt.Errorf("LOG_LEVEL must be one of debug, info, warn, error; got %q", c.Log.Level))
	}
	switch c.Log.Format {
	case "json", "console":
	default:
		errs = append(errs, fmt.Errorf("LOG_FORMAT must be json or console; got %q", c.Log.Format))
	}

	if c.Mongo.URI == "" {
		errs = append(errs, errors.New("MONGO_URI is required"))
	} else if !strings.HasPrefix(c.Mongo.URI, "mongodb://") && !strings.HasPrefix(c.Mongo.URI, "mongodb+srv://") {
		// Do not echo the value: it may contain credentials.
		errs = append(errs, errors.New("MONGO_URI must start with mongodb:// or mongodb+srv://"))
	}
	if c.Mongo.Database == "" {
		errs = append(errs, errors.New("MONGO_DB_NAME is required"))
	}

	for _, origin := range c.CORS.AllowedOrigins {
		if origin == "*" {
			// Credentialed requests (refresh-token cookie) cannot use a wildcard origin.
			errs = append(errs, errors.New("CORS_ALLOWED_ORIGINS must list explicit origins, not *"))
			break
		}
	}
	if c.App.IsProduction() && len(c.CORS.AllowedOrigins) == 0 {
		errs = append(errs, errors.New("CORS_ALLOWED_ORIGINS is required in production"))
	}

	errs = append(errs, c.validateWebOrigin()...)
	errs = append(errs, c.validateAuth()...)
	errs = append(errs, c.validateSMTP()...)
	return errs
}

func (c Config) validateWebOrigin() []error {
	u, err := url.Parse(c.App.WebOrigin)
	if err != nil || (u.Scheme != "http" && u.Scheme != "https") || u.Host == "" || (u.Path != "" && u.Path != "/") {
		return []error{fmt.Errorf("APP_WEB_ORIGIN must be an origin such as https://avenza-app.netlify.app; got %q", c.App.WebOrigin)}
	}
	if c.App.IsProduction() && u.Scheme != "https" {
		return []error{errors.New("APP_WEB_ORIGIN must use https in production")}
	}
	return nil
}

// validateAuth never echoes secret values.
func (c Config) validateAuth() []error {
	var errs []error
	a := c.Auth
	if len(a.JWTAccessSecret) < MinSecretBytes {
		errs = append(errs, fmt.Errorf("JWT_ACCESS_SECRET is required and must be at least %d bytes (generate with: openssl rand -base64 48)", MinSecretBytes))
	}
	if len(a.OTPHMACSecret) < MinSecretBytes {
		errs = append(errs, fmt.Errorf("OTP_HMAC_SECRET is required and must be at least %d bytes (generate with: openssl rand -base64 48)", MinSecretBytes))
	}
	if a.JWTAccessSecretPrevious != "" && len(a.JWTAccessSecretPrevious) < MinSecretBytes {
		errs = append(errs, fmt.Errorf("JWT_ACCESS_SECRET_PREVIOUS must be at least %d bytes when set", MinSecretBytes))
	}
	if a.JWTAccessSecret != "" && a.JWTAccessSecret == a.OTPHMACSecret {
		errs = append(errs, errors.New("JWT_ACCESS_SECRET and OTP_HMAC_SECRET must be different"))
	}
	return errs
}

// validateSMTP never echoes the password. Under APP_ENV=test an in-memory
// mailer is used, so SMTP settings are not required.
func (c Config) validateSMTP() []error {
	if c.App.IsTest() {
		return nil
	}
	var errs []error
	s := c.SMTP
	if s.Host == "" {
		errs = append(errs, errors.New("SMTP_HOST is required"))
	}
	if s.Port < 1 || s.Port > 65535 {
		errs = append(errs, fmt.Errorf("SMTP_PORT must be between 1 and 65535; got %d", s.Port))
	}
	switch s.TLS {
	case SMTPTLSNone, SMTPTLSStartTLS, SMTPTLSImplicit:
	default:
		errs = append(errs, fmt.Errorf("SMTP_TLS must be none, starttls or tls; got %q", s.TLS))
	}
	if c.App.IsProduction() && s.TLS == SMTPTLSNone {
		errs = append(errs, errors.New("SMTP_TLS must be starttls or tls in production"))
	}
	if (s.Username == "") != (s.Password == "") {
		errs = append(errs, errors.New("SMTP_USERNAME and SMTP_PASSWORD must be set together"))
	}
	if _, err := mail.ParseAddress(s.From); err != nil || strings.ContainsAny(s.From, "<>\r\n") {
		errs = append(errs, errors.New("EMAIL_FROM is required and must be a plain email address"))
	}
	if strings.ContainsAny(s.FromName, "\r\n") {
		errs = append(errs, errors.New("EMAIL_FROM_NAME must not contain line breaks"))
	}
	return errs
}

// LoadMongo reads and validates only the MongoDB settings. Operator tools
// such as cmd/admin use it so they don't need the API's secrets.
func LoadMongo() (MongoConfig, error) {
	r := reader{lookup: os.LookupEnv}
	cfg := MongoConfig{
		URI:            r.str("MONGO_URI", ""),
		Database:       r.str("MONGO_DB_NAME", ""),
		ConnectTimeout: r.duration("MONGO_CONNECT_TIMEOUT", 10*time.Second),
		PingTimeout:    r.duration("MONGO_PING_TIMEOUT", 2*time.Second),
	}
	errs := r.errs
	if cfg.URI == "" {
		errs = append(errs, errors.New("MONGO_URI is required"))
	} else if !strings.HasPrefix(cfg.URI, "mongodb://") && !strings.HasPrefix(cfg.URI, "mongodb+srv://") {
		errs = append(errs, errors.New("MONGO_URI must start with mongodb:// or mongodb+srv://"))
	}
	if cfg.Database == "" {
		errs = append(errs, errors.New("MONGO_DB_NAME is required"))
	}
	if len(errs) > 0 {
		return MongoConfig{}, fmt.Errorf("invalid configuration: %w", errors.Join(errs...))
	}
	return cfg, nil
}

func randomSecret() string {
	b := make([]byte, 48)
	_, _ = rand.Read(b) // crypto/rand.Read never returns an error on supported platforms
	return base64.RawStdEncoding.EncodeToString(b)
}

// reader parses typed values and collects every parse error, so a
// misconfigured deployment reports all problems at once.
type reader struct {
	lookup lookupFunc
	errs   []error
}

func (r *reader) raw(key string) (string, bool) {
	v, ok := r.lookup(key)
	if !ok {
		return "", false
	}
	v = strings.TrimSpace(v)
	return v, v != ""
}

func (r *reader) str(key, def string) string {
	if v, ok := r.raw(key); ok {
		return v
	}
	return def
}

func (r *reader) int(key string, def int) int {
	v, ok := r.raw(key)
	if !ok {
		return def
	}
	n, err := strconv.Atoi(v)
	if err != nil {
		r.errs = append(r.errs, fmt.Errorf("%s must be an integer; got %q", key, v))
		return def
	}
	return n
}

func (r *reader) bool(key string, def bool) bool {
	v, ok := r.raw(key)
	if !ok {
		return def
	}
	b, err := strconv.ParseBool(v)
	if err != nil {
		r.errs = append(r.errs, fmt.Errorf("%s must be true or false; got %q", key, v))
		return def
	}
	return b
}

func (r *reader) duration(key string, def time.Duration) time.Duration {
	v, ok := r.raw(key)
	if !ok {
		return def
	}
	d, err := time.ParseDuration(v)
	if err != nil || d <= 0 {
		r.errs = append(r.errs, fmt.Errorf("%s must be a positive duration such as 10s; got %q", key, v))
		return def
	}
	return d
}

func (r *reader) list(key string, def []string) []string {
	v, ok := r.raw(key)
	if !ok {
		return def
	}
	var out []string
	for _, item := range strings.Split(v, ",") {
		if item = strings.TrimSpace(item); item != "" {
			out = append(out, item)
		}
	}
	return out
}
