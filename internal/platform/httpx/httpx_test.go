package httpx

import (
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/gofiber/fiber/v3"
	"github.com/gofiber/fiber/v3/middleware/requestid"
	"go.uber.org/zap"
)

func newTestApp() *fiber.App {
	app := fiber.New(fiber.Config{ErrorHandler: NewErrorHandler(zap.NewNop())})
	app.Use(requestid.New())
	return app
}

func doRequest(t *testing.T, app *fiber.App, req *http.Request) (*http.Response, ErrorResponse, string) {
	t.Helper()
	resp, err := app.Test(req)
	if err != nil {
		t.Fatalf("app.Test: %v", err)
	}
	defer resp.Body.Close()
	raw, _ := io.ReadAll(resp.Body)

	var body ErrorResponse
	_ = json.Unmarshal(raw, &body)
	return resp, body, string(raw)
}

func TestErrorHandler(t *testing.T) {
	tests := []struct {
		name       string
		handlerErr error
		wantStatus int
		wantCode   string
		mustNotLog string
	}{
		{
			name:       "app error passes through",
			handlerErr: Conflict("sku_taken", "A product with this SKU already exists."),
			wantStatus: http.StatusConflict,
			wantCode:   "sku_taken",
		},
		{
			name:       "wrapped app error is unwrapped",
			handlerErr: errors.Join(errors.New("ctx"), Forbidden("nope")),
			wantStatus: http.StatusForbidden,
			wantCode:   CodeForbidden,
		},
		{
			name:       "unknown error becomes generic 500",
			handlerErr: errors.New("mongo: connection refused to 10.0.0.5 with password hunter2"),
			wantStatus: http.StatusInternalServerError,
			wantCode:   CodeInternal,
			mustNotLog: "hunter2",
		},
		{
			name:       "internal cause is never serialised",
			handlerErr: Internal(errors.New("secret internal detail")),
			wantStatus: http.StatusInternalServerError,
			wantCode:   CodeInternal,
			mustNotLog: "secret internal detail",
		},
		{
			name:       "fiber error is mapped",
			handlerErr: fiber.ErrTooManyRequests,
			wantStatus: http.StatusTooManyRequests,
			wantCode:   CodeRateLimited,
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			app := newTestApp()
			app.Get("/x", func(fiber.Ctx) error { return tt.handlerErr })

			resp, body, raw := doRequest(t, app, httptest.NewRequest(http.MethodGet, "/x", nil))

			if resp.StatusCode != tt.wantStatus {
				t.Errorf("status = %d, want %d", resp.StatusCode, tt.wantStatus)
			}
			if body.Error.Code != tt.wantCode {
				t.Errorf("code = %q, want %q", body.Error.Code, tt.wantCode)
			}
			if body.Error.Message == "" {
				t.Error("message is empty")
			}
			if body.Error.RequestID == "" || body.Error.RequestID != resp.Header.Get(fiber.HeaderXRequestID) {
				t.Errorf("requestId = %q, header = %q; want equal and non-empty",
					body.Error.RequestID, resp.Header.Get(fiber.HeaderXRequestID))
			}
			if tt.mustNotLog != "" && strings.Contains(raw, tt.mustNotLog) {
				t.Errorf("response leaks internal detail %q: %s", tt.mustNotLog, raw)
			}
		})
	}
}

func TestUnknownRouteReturnsEnvelope(t *testing.T) {
	app := newTestApp()

	resp, body, raw := doRequest(t, app, httptest.NewRequest(http.MethodGet, "/does-not-exist", nil))

	if resp.StatusCode != http.StatusNotFound {
		t.Errorf("status = %d, want 404", resp.StatusCode)
	}
	if body.Error.Code != CodeNotFound {
		t.Errorf("code = %q, want %q", body.Error.Code, CodeNotFound)
	}
	if strings.Contains(raw, "does-not-exist") {
		t.Errorf("404 body echoes the request path: %s", raw)
	}
}

type createShopRequest struct {
	Name    string `json:"name" validate:"required,min=2,max=120"`
	Email   string `json:"email" validate:"required,email"`
	Address struct {
		PinCode string `json:"pinCode" validate:"required,len=6,numeric"`
	} `json:"address"`
	Plan string `json:"plan" validate:"omitempty,oneof=free pro premium"`
}

func TestBindJSON(t *testing.T) {
	v := NewValidator()

	tests := []struct {
		name        string
		contentType string
		body        string
		wantStatus  int
		wantCode    string
		wantFields  []string
	}{
		{
			name:        "valid body",
			contentType: "application/json",
			body:        `{"name":"Sharma Kirana","email":"owner@example.com","address":{"pinCode":"110001"}}`,
			wantStatus:  http.StatusOK,
		},
		{
			name:        "content type with charset",
			contentType: "application/json; charset=utf-8",
			body:        `{"name":"Sharma Kirana","email":"owner@example.com","address":{"pinCode":"110001"}}`,
			wantStatus:  http.StatusOK,
		},
		{
			name:        "validation errors use json field paths",
			contentType: "application/json",
			body:        `{"name":"S","email":"not-an-email","address":{"pinCode":"12"},"plan":"gold"}`,
			wantStatus:  http.StatusBadRequest,
			wantCode:    CodeValidation,
			wantFields:  []string{"name", "email", "address.pinCode", "plan"},
		},
		{
			name:        "malformed json",
			contentType: "application/json",
			body:        `{"name":`,
			wantStatus:  http.StatusBadRequest,
			wantCode:    CodeBadRequest,
		},
		{
			name:        "wrong content type",
			contentType: "text/plain",
			body:        `name=x`,
			wantStatus:  http.StatusUnsupportedMediaType,
			wantCode:    CodeUnsupportedMedia,
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			app := newTestApp()
			app.Post("/shops", func(c fiber.Ctx) error {
				var req createShopRequest
				if err := v.BindJSON(c, &req); err != nil {
					return err
				}
				return OK(c, req)
			})

			req := httptest.NewRequest(http.MethodPost, "/shops", strings.NewReader(tt.body))
			req.Header.Set("Content-Type", tt.contentType)
			resp, body, raw := doRequest(t, app, req)

			if resp.StatusCode != tt.wantStatus {
				t.Fatalf("status = %d, want %d; body: %s", resp.StatusCode, tt.wantStatus, raw)
			}
			if tt.wantCode != "" && body.Error.Code != tt.wantCode {
				t.Errorf("code = %q, want %q", body.Error.Code, tt.wantCode)
			}
			if len(tt.wantFields) > 0 {
				var parsed struct {
					Error struct {
						Details []FieldError `json:"details"`
					} `json:"error"`
				}
				if err := json.Unmarshal([]byte(raw), &parsed); err != nil {
					t.Fatalf("decode details: %v", err)
				}
				got := map[string]bool{}
				for _, d := range parsed.Error.Details {
					got[d.Field] = true
					if d.Message == "" || d.Rule == "" {
						t.Errorf("field %q has empty rule or message", d.Field)
					}
				}
				for _, f := range tt.wantFields {
					if !got[f] {
						t.Errorf("missing field error for %q; got %v", f, parsed.Error.Details)
					}
				}
			}
		})
	}
}

func TestSuccessEnvelope(t *testing.T) {
	app := newTestApp()
	app.Post("/things", func(c fiber.Ctx) error { return Created(c, fiber.Map{"id": "t1"}) })

	resp, err := app.Test(httptest.NewRequest(http.MethodPost, "/things", nil))
	if err != nil {
		t.Fatal(err)
	}
	defer resp.Body.Close()

	if resp.StatusCode != http.StatusCreated {
		t.Errorf("status = %d, want 201", resp.StatusCode)
	}
	var body struct {
		Data map[string]string `json:"data"`
	}
	if err := json.NewDecoder(resp.Body).Decode(&body); err != nil {
		t.Fatal(err)
	}
	if body.Data["id"] != "t1" {
		t.Errorf("data = %v, want id t1", body.Data)
	}
}
