//go:build integration

package integration

import (
	"context"
	"fmt"
	"net/http"
	"strings"
	"time"

	"github.com/mr-keshavraj/avenza-backend/internal/shop"
)

// superAdmin creates the platform admin and returns an access token.
func (e *env) superAdmin() string {
	e.t.Helper()
	if _, _, err := e.app.Users.EnsureSuperAdmin(context.Background(), "admin@avenza.example", "Platform Admin", hashFor(e.t, pw)); err != nil {
		e.t.Fatal(err)
	}
	return e.login("admin@avenza.example")
}

// login signs in with the shared test password and returns the access token.
func (e *env) login(identifier string) string {
	e.t.Helper()
	r := e.do(http.MethodPost, "/api/v1/auth/login", map[string]any{"identifier": identifier, "password": pw})
	if r.status != http.StatusOK {
		e.t.Fatalf("login %s: %d %s", identifier, r.status, r.raw)
	}
	return r.data()["accessToken"].(string)
}

// shopBody is a valid POST /admin/shops body.
func shopBody(name, ownerEmail string) map[string]any {
	return map[string]any{
		"name":      name,
		"ownerName": "Mohan Sharma",
		"owner":     map[string]any{"email": ownerEmail, "phone": "9000000011"},
		"contact":   map[string]any{"phone": "9000000012", "email": "shop@example.com"},
		"gstin":     "27AAPFU0939F1ZV",
		"address": map[string]any{
			"line1": "12 MG Road", "city": "Pune", "district": "Pune", "state": "Maharashtra", "pinCode": "411001",
		},
		"location": map[string]any{"lat": 18.52, "lng": 73.85},
	}
}

// createShop onboards a shop as the admin and returns its data.
func (e *env) createShop(adminToken string, body map[string]any) map[string]any {
	e.t.Helper()
	r := e.do(http.MethodPost, "/api/v1/admin/shops", body, bearer(adminToken))
	if r.status != http.StatusCreated {
		e.t.Fatalf("create shop: %d %s", r.status, r.raw)
	}
	return r.data()
}

// acceptNew accepts the newest invitation to email as a new account and
// returns the access token.
func (e *env) acceptNew(email, name string) string {
	e.t.Helper()
	tok := e.lastInviteToken(email)
	r := e.do(http.MethodPost, "/api/v1/auth/invitations/accept", map[string]any{"token": tok, "name": name, "password": pw})
	if r.status != http.StatusOK {
		e.t.Fatalf("accept %s: %d %s", email, r.status, r.raw)
	}
	return r.data()["accessToken"].(string)
}

// onboard creates a shop and has its owner accept; it returns the shop
// ID and the owner's token.
func (e *env) onboard(adminToken, name, ownerEmail string) (string, string) {
	e.t.Helper()
	body := shopBody(name, ownerEmail)
	body["owner"] = map[string]any{"email": ownerEmail}
	sh := e.createShop(adminToken, body)
	return sh["id"].(string), e.acceptNew(ownerEmail, "Owner of "+name)
}

func (r response) list() []any {
	l, _ := r.body["data"].([]any)
	return l
}

func (r response) meta() map[string]any {
	m, _ := r.body["meta"].(map[string]any)
	return m
}

// fieldErrors returns the field names in a validation_failed response.
func (r response) fieldErrors() []string {
	e, _ := r.body["error"].(map[string]any)
	details, _ := e["details"].([]any)
	var out []string
	for _, d := range details {
		if m, ok := d.(map[string]any); ok {
			out = append(out, fmt.Sprint(m["field"]))
		}
	}
	return out
}

func hasAll(got []string, want ...string) bool {
	joined := "," + strings.Join(got, ",") + ","
	for _, w := range want {
		if !strings.Contains(joined, ","+w+",") {
			return false
		}
	}
	return true
}

func today() string { return shop.Today(time.Now()) }

func addDays(n int) string {
	d, _ := shop.AddDays(today(), n)
	return d
}

func path(format string, args ...any) string {
	return "/api/v1" + fmt.Sprintf(format, args...)
}

func getMap(m map[string]any, keys ...string) any {
	var cur any = m
	for _, k := range keys {
		mm, ok := cur.(map[string]any)
		if !ok {
			return nil
		}
		cur = mm[k]
	}
	return cur
}

func strs(v any) []string {
	l, _ := v.([]any)
	out := make([]string, 0, len(l))
	for _, x := range l {
		out = append(out, fmt.Sprint(x))
	}
	return out
}

func contains(l []string, s string) bool {
	for _, x := range l {
		if x == s {
			return true
		}
	}
	return false
}
