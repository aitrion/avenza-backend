// Package config loads and validates application configuration from the
// environment. Configuration is read once at startup; invalid configuration
// stops the process before it accepts traffic.
package config

import (
	"errors"
	"fmt"
	"net"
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
}

// AppConfig describes the running application.
type AppConfig struct {
	Name string
	Env  string
}

// IsProduction reports whether the app runs in production.
func (a AppConfig) IsProduction() bool { return a.Env == EnvProduction }

// HTTPConfig configures the HTTP server.
type HTTPConfig struct {
	Host            string
	Port            int
	BodyLimitBytes  int
	ReadTimeout     time.Duration
	WriteTimeout    time.Duration
	IdleTimeout     time.Duration
	ShutdownTimeout time.Duration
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

	defaultLogFormat := "console"
	if isProd || env == EnvStaging {
		defaultLogFormat = "json"
	}

	cfg := Config{
		App: AppConfig{
			Name: r.str("APP_NAME", "avenza-api"),
			Env:  env,
		},
		HTTP: HTTPConfig{
			Host:            r.str("HTTP_HOST", "0.0.0.0"),
			Port:            r.int("HTTP_PORT", 8080),
			BodyLimitBytes:  r.int("HTTP_BODY_LIMIT_BYTES", 1<<20),
			ReadTimeout:     r.duration("HTTP_READ_TIMEOUT", 10*time.Second),
			WriteTimeout:    r.duration("HTTP_WRITE_TIMEOUT", 15*time.Second),
			IdleTimeout:     r.duration("HTTP_IDLE_TIMEOUT", 60*time.Second),
			ShutdownTimeout: r.duration("HTTP_SHUTDOWN_TIMEOUT", 15*time.Second),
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

	return errs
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
