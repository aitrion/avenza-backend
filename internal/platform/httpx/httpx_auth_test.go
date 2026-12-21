package httpx

import (
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/gofiber/fiber/v3"

	"github.com/mr-keshavraj/avenza-backend/internal/platform/ratelimit"
	"github.com/mr-keshavraj/avenza-backend/internal/platform/validation"
)

func TestServiceErrorsAreMapped(t *testing.T) {
	tests := []struct {
		name           string
		err            error
		wantStatus     int
		wantCode       string
		wantRetryAfter string
	}{
		{"validation error", validation.Field("phone", "phone", "Bad phone."), 400, CodeValidation, ""},
		{"wrapped validation error", fmt.Errorf("register: %w", validation.Field("password", "common", "Too common.")), 400, CodeValidation, ""},
		{"rate limit", &ratelimit.ExceededError{RetryAfter: 1500 * time.Millisecond}, 429, CodeRateLimited, "2"},
		{"custom 429", TooManyRequests("otp_resend_cooldown", "Wait.", 40*time.Second), 429, "otp_resend_cooldown", "40"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			app := newTestApp()
			app.Get("/x", func(fiber.Ctx) error { return tt.err })
			resp, body, raw := doRequest(t, app, httptest.NewRequest(http.MethodGet, "/x", nil))
			if resp.StatusCode != tt.wantStatus || body.Error.Code != tt.wantCode {
				t.Fatalf("got %d %q, want %d %q", resp.StatusCode, body.Error.Code, tt.wantStatus, tt.wantCode)
			}
			if got := resp.Header.Get("Retry-After"); got != tt.wantRetryAfter {
				t.Errorf("Retry-After = %q, want %q", got, tt.wantRetryAfter)
			}
			if tt.wantCode == CodeValidation {
				var parsed struct {
					Error struct {
						Details []FieldError `json:"details"`
					} `json:"error"`
				}
				_ = json.Unmarshal([]byte(raw), &parsed)
				if len(parsed.Error.Details) != 1 || parsed.Error.Details[0].Field == "" {
					t.Errorf("details = %+v", parsed.Error.Details)
				}
			}
		})
	}
}

func TestSafePathHidesTokens(t *testing.T) {
	app := newTestApp()
	var logged string
	app.Get("/auth/invitations/:token", func(c fiber.Ctx) error {
		logged = SafePath(c)
		return c.SendStatus(http.StatusOK)
	})
	app.Get("/shops/:shopId", func(c fiber.Ctx) error {
		logged = SafePath(c)
		return c.SendStatus(http.StatusOK)
	})

	resp, _, _ := doRequest(t, app, httptest.NewRequest(http.MethodGet, "/auth/invitations/secret-token-value", nil))
	if resp.StatusCode != 200 || strings.Contains(logged, "secret-token-value") || logged != "/auth/invitations/:token" {
		t.Errorf("logged path = %q", logged)
	}
	doRequest(t, app, httptest.NewRequest(http.MethodGet, "/shops/abc", nil))
	if logged != "/shops/abc" {
		t.Errorf("ordinary path = %q, want the real path", logged)
	}
}

type normalizedRequest struct {
	Email string `json:"email" validate:"required,email"`
}

func (r *normalizedRequest) Normalize() { r.Email = strings.ToLower(strings.TrimSpace(r.Email)) }

func TestBindJSONNormalizesBeforeValidating(t *testing.T) {
	v := NewValidator()
	app := newTestApp()
	app.Post("/x", func(c fiber.Ctx) error {
		var req normalizedRequest
		if err := v.BindJSON(c, &req); err != nil {
			return err
		}
		return OK(c, req)
	})
	req := httptest.NewRequest(http.MethodPost, "/x", strings.NewReader(`{"email":"  Asha@Example.COM "}`))
	req.Header.Set("Content-Type", "application/json")
	resp, err := app.Test(req)
	if err != nil {
		t.Fatal(err)
	}
	defer resp.Body.Close()
	raw, _ := io.ReadAll(resp.Body)
	if resp.StatusCode != 200 || !strings.Contains(string(raw), `"asha@example.com"`) {
		t.Errorf("got %d %s", resp.StatusCode, raw)
	}
}
