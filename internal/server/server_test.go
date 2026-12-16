package server

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"

	"github.com/gofiber/fiber/v3"
	"go.uber.org/zap"

	"github.com/mr-keshavraj/avenza-backend/internal/health"
	"github.com/mr-keshavraj/avenza-backend/internal/platform/config"
	"github.com/mr-keshavraj/avenza-backend/internal/platform/httpx"
)

type upPinger struct{}

func (upPinger) Ping(context.Context) error { return nil }

func newTestServer(t *testing.T, docs bool) *fiber.App {
	t.Helper()
	cfg := config.Config{
		App:  config.AppConfig{Name: "avenza-api-test", Env: config.EnvTest},
		HTTP: config.HTTPConfig{BodyLimitBytes: 1 << 20, ReadTimeout: time.Second, WriteTimeout: time.Second, IdleTimeout: time.Second},
		CORS: config.CORSConfig{AllowedOrigins: []string{"http://localhost:3000"}},
		Docs: config.DocsConfig{Enabled: docs},
	}
	log := zap.NewNop()
	return New(Deps{
		Config: cfg,
		Logger: log,
		Health: health.NewHandler(health.NewService(upPinger{}, "test", time.Now()), log),
	})
}

func TestHealthIsVersioned(t *testing.T) {
	app := newTestServer(t, false)

	resp, err := app.Test(httptest.NewRequest(http.MethodGet, "/api/v1/health", nil))
	if err != nil {
		t.Fatal(err)
	}
	defer resp.Body.Close()

	if resp.StatusCode != http.StatusOK {
		t.Errorf("GET /api/v1/health status = %d, want 200", resp.StatusCode)
	}
	if resp.Header.Get(fiber.HeaderXRequestID) == "" {
		t.Error("X-Request-ID response header is missing")
	}
	if resp.Header.Get("X-Content-Type-Options") != "nosniff" {
		t.Error("security headers are missing")
	}
}

func TestIncomingRequestIDIsPropagated(t *testing.T) {
	app := newTestServer(t, false)

	req := httptest.NewRequest(http.MethodGet, "/api/v1/nope", nil)
	req.Header.Set(fiber.HeaderXRequestID, "client-req-123")
	resp, err := app.Test(req)
	if err != nil {
		t.Fatal(err)
	}
	defer resp.Body.Close()

	var body httpx.ErrorResponse
	if err := json.NewDecoder(resp.Body).Decode(&body); err != nil {
		t.Fatal(err)
	}
	if resp.StatusCode != http.StatusNotFound || body.Error.Code != httpx.CodeNotFound {
		t.Errorf("got %d %q, want 404 not_found", resp.StatusCode, body.Error.Code)
	}
	if body.Error.RequestID != "client-req-123" {
		t.Errorf("requestId = %q, want client-req-123", body.Error.RequestID)
	}
}

func TestPanicBecomesGeneric500(t *testing.T) {
	app := newTestServer(t, false)
	app.Get("/boom", func(fiber.Ctx) error { panic("db password is hunter2") })

	resp, err := app.Test(httptest.NewRequest(http.MethodGet, "/boom", nil))
	if err != nil {
		t.Fatal(err)
	}
	defer resp.Body.Close()

	var body httpx.ErrorResponse
	if err := json.NewDecoder(resp.Body).Decode(&body); err != nil {
		t.Fatal(err)
	}
	if resp.StatusCode != http.StatusInternalServerError || body.Error.Code != httpx.CodeInternal {
		t.Errorf("got %d %q, want 500 internal_error", resp.StatusCode, body.Error.Code)
	}
	if body.Error.Message != "An unexpected error occurred." {
		t.Errorf("panic message leaked to client: %q", body.Error.Message)
	}
}

func TestCORS(t *testing.T) {
	tests := []struct {
		origin    string
		wantAllow string
	}{
		{"http://localhost:3000", "http://localhost:3000"},
		{"https://evil.example", ""},
	}

	for _, tt := range tests {
		t.Run(tt.origin, func(t *testing.T) {
			app := newTestServer(t, false)

			req := httptest.NewRequest(http.MethodOptions, "/api/v1/health", nil)
			req.Header.Set("Origin", tt.origin)
			req.Header.Set("Access-Control-Request-Method", http.MethodGet)
			resp, err := app.Test(req)
			if err != nil {
				t.Fatal(err)
			}
			defer resp.Body.Close()

			if got := resp.Header.Get("Access-Control-Allow-Origin"); got != tt.wantAllow {
				t.Errorf("Access-Control-Allow-Origin = %q, want %q", got, tt.wantAllow)
			}
		})
	}
}

func TestDocsToggle(t *testing.T) {
	for _, enabled := range []bool{true, false} {
		app := newTestServer(t, enabled)
		for _, path := range []string{"/api/v1/docs", "/api/v1/docs/openapi.yaml"} {
			resp, err := app.Test(httptest.NewRequest(http.MethodGet, path, nil))
			if err != nil {
				t.Fatal(err)
			}
			resp.Body.Close()

			want := http.StatusNotFound
			if enabled {
				want = http.StatusOK
			}
			if resp.StatusCode != want {
				t.Errorf("docs enabled=%v: GET %s = %d, want %d", enabled, path, resp.StatusCode, want)
			}
		}
	}
}
