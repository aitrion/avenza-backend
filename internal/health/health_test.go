package health

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/gofiber/fiber/v3"
	"go.uber.org/zap"
)

type fakePinger struct{ err error }

func (f fakePinger) Ping(context.Context) error { return f.err }

func TestServiceCheck(t *testing.T) {
	started := time.Date(2026, 12, 16, 10, 0, 0, 0, time.UTC)

	tests := []struct {
		name       string
		pingErr    error
		wantStatus string
		wantDB     string
	}{
		{"database up", nil, StatusOK, StatusUp},
		{"database down", errors.New("server selection timeout"), StatusUnavailable, StatusDown},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			svc := NewService(fakePinger{err: tt.pingErr}, "1.2.3", started)
			svc.now = func() time.Time { return started.Add(90 * time.Second) }

			report, err := svc.Check(context.Background())

			if !errors.Is(err, tt.pingErr) {
				t.Errorf("err = %v, want %v", err, tt.pingErr)
			}
			if report.Status != tt.wantStatus {
				t.Errorf("Status = %q, want %q", report.Status, tt.wantStatus)
			}
			if got := report.Checks["database"].Status; got != tt.wantDB {
				t.Errorf("database status = %q, want %q", got, tt.wantDB)
			}
			if report.Version != "1.2.3" {
				t.Errorf("Version = %q, want 1.2.3", report.Version)
			}
			if report.UptimeSeconds != 90 {
				t.Errorf("UptimeSeconds = %d, want 90", report.UptimeSeconds)
			}
		})
	}
}

func TestReadinessEndpoint(t *testing.T) {
	tests := []struct {
		name       string
		pingErr    error
		wantStatus int
		wantBody   string
	}{
		{"healthy", nil, http.StatusOK, `"status":"ok"`},
		{"database down", errors.New("dial tcp 10.1.2.3:27017: user=admin pass=hunter2"), http.StatusServiceUnavailable, `"status":"unavailable"`},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			app := fiber.New()
			h := NewHandler(NewService(fakePinger{err: tt.pingErr}, "test", time.Now()), zap.NewNop())
			h.RegisterRoutes(app)

			resp, err := app.Test(httptest.NewRequest(http.MethodGet, "/health", nil))
			if err != nil {
				t.Fatal(err)
			}
			defer resp.Body.Close()
			raw, _ := io.ReadAll(resp.Body)
			body := string(raw)

			if resp.StatusCode != tt.wantStatus {
				t.Errorf("status = %d, want %d", resp.StatusCode, tt.wantStatus)
			}
			if !strings.Contains(body, tt.wantBody) {
				t.Errorf("body %s does not contain %s", body, tt.wantBody)
			}
			for _, secret := range []string{"10.1.2.3", "hunter2", "27017", "dial tcp"} {
				if strings.Contains(body, secret) {
					t.Errorf("health response leaks %q: %s", secret, body)
				}
			}

			var parsed struct {
				Data Report `json:"data"`
			}
			if err := json.Unmarshal(raw, &parsed); err != nil {
				t.Fatalf("decode: %v", err)
			}
			if _, ok := parsed.Data.Checks["database"]; !ok {
				t.Error("database check missing from report")
			}
		})
	}
}

func TestLivenessIgnoresDatabase(t *testing.T) {
	app := fiber.New()
	h := NewHandler(NewService(fakePinger{err: errors.New("down")}, "test", time.Now()), zap.NewNop())
	h.RegisterRoutes(app)

	resp, err := app.Test(httptest.NewRequest(http.MethodGet, "/health/live", nil))
	if err != nil {
		t.Fatal(err)
	}
	defer resp.Body.Close()

	if resp.StatusCode != http.StatusOK {
		t.Errorf("status = %d, want 200 even when the database is down", resp.StatusCode)
	}
}
