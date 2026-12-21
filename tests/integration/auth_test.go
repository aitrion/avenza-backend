//go:build integration

package integration

import (
	"context"
	"net/http"
	"strings"
	"testing"

	"go.mongodb.org/mongo-driver/v2/bson"

	"github.com/mr-keshavraj/avenza-backend/internal/audit"
	"github.com/mr-keshavraj/avenza-backend/internal/auth"
	"github.com/mr-keshavraj/avenza-backend/internal/membership"
	"github.com/mr-keshavraj/avenza-backend/internal/user"
)

const pw = "plum-tree-river"

var webCSRF = header("X-Requested-With", "avenza-web")

// TestWebAuthFlow: register → verify → login (email and phone) → refresh
// (cookie, empty body) → reuse detection → logout.
func TestWebAuthFlow(t *testing.T) {
	e := newEnv(t)

	// Registration responds identically for a new and an existing email.
	r := e.do(http.MethodPost, "/api/v1/auth/register", map[string]any{"name": " Asha ", "email": "Asha@Example.com", "phone": "98765 43210", "password": pw})
	if r.status != 202 || r.data()["otpSent"] != true {
		t.Fatalf("register: %d %s", r.status, r.raw)
	}
	login := e.do(http.MethodPost, "/api/v1/auth/login", map[string]any{"identifier": "asha@example.com", "password": pw})
	if login.status != 403 || login.errorCode() != "email_not_verified" {
		t.Fatalf("login before verification: %d %s", login.status, login.raw)
	}
	if r := e.do(http.MethodPost, "/api/v1/auth/verify-email", map[string]any{"email": "asha@example.com", "code": "00000x"}); r.status != 400 || r.errorCode() != "validation_failed" {
		t.Fatalf("malformed code: %d %s", r.status, r.raw)
	}

	r = e.do(http.MethodPost, "/api/v1/auth/verify-email", map[string]any{"email": "asha@example.com", "code": e.lastCode("asha@example.com")}, header("X-Client", "web"))
	if r.status != 200 {
		t.Fatalf("verify: %d %s", r.status, r.raw)
	}
	d := r.data()
	if d["accessToken"] == "" || d["expiresIn"] != float64(900) || d["refreshToken"] != nil {
		t.Fatalf("web session body = %s", r.raw)
	}
	u := d["user"].(map[string]any)
	if u["email"] != "asha@example.com" || u["phone"] != "+919876543210" || u["name"] != "Asha" ||
		u["emailVerified"] != true || u["status"] != "active" || u["platformRole"] != nil {
		t.Fatalf("user = %v", u)
	}
	ck := r.cookie(auth.RefreshCookieName)
	if ck == nil || !ck.HttpOnly || !ck.Secure || ck.Path != "/api/v1/auth" || ck.SameSite != http.SameSiteLaxMode || ck.MaxAge <= 0 {
		t.Fatalf("refresh cookie = %+v", ck)
	}
	if strings.Contains(string(r.raw), "passwordHash") {
		t.Fatal("password hash leaked")
	}

	// Existing email: still 202, and an "already have an account" email.
	e.mail.Reset()
	if r := e.do(http.MethodPost, "/api/v1/auth/register", map[string]any{"name": "X", "email": "asha@example.com", "phone": "9876500001", "password": pw}); r.status != 202 {
		t.Fatalf("re-register: %d %s", r.status, r.raw)
	}
	if m, ok := e.mail.LastTo("asha@example.com"); !ok || !strings.Contains(m.Subject, "already have") {
		t.Fatalf("notice email = %+v", m)
	}

	// GET /me and login by phone.
	access := d["accessToken"].(string)
	if r := e.do(http.MethodGet, "/api/v1/me", nil, bearer(access)); r.status != 200 || r.data()["email"] != "asha@example.com" {
		t.Fatalf("/me: %d %s", r.status, r.raw)
	}
	if r := e.do(http.MethodGet, "/api/v1/me", nil); r.status != 401 {
		t.Fatalf("/me without token: %d", r.status)
	}
	if r := e.do(http.MethodPost, "/api/v1/auth/login", map[string]any{"identifier": "asha@example.com", "password": "wrong-password"}); r.status != 401 || r.errorCode() != "invalid_credentials" {
		t.Fatalf("wrong password: %d %s", r.status, r.raw)
	}
	login = e.do(http.MethodPost, "/api/v1/auth/login", map[string]any{"identifier": "9876543210", "password": pw})
	if login.status != 200 {
		t.Fatalf("login by phone: %d %s", login.status, login.raw)
	}
	c0 := login.cookie(auth.RefreshCookieName)

	// Cookie refresh needs the CSRF header; the web sends no body and no Content-Type.
	if r := e.do(http.MethodPost, "/api/v1/auth/refresh", nil, withCookie(c0)); r.status != 401 {
		t.Fatalf("refresh without CSRF header: %d %s", r.status, r.raw)
	}
	r = e.do(http.MethodPost, "/api/v1/auth/refresh", nil, withCookie(c0), webCSRF, header("X-Client", "web"))
	if r.status != 200 {
		t.Fatalf("refresh: %d %s", r.status, r.raw)
	}
	c1 := r.cookie(auth.RefreshCookieName)
	if c1 == nil || c1.Value == c0.Value || r.data()["refreshToken"] != nil {
		t.Fatalf("refresh did not rotate the cookie: %s", r.raw)
	}

	// Replaying the old token is theft: the whole family is revoked and audited.
	if r := e.do(http.MethodPost, "/api/v1/auth/refresh", nil, withCookie(c0), webCSRF); r.status != 401 {
		t.Fatalf("reuse: %d %s", r.status, r.raw)
	}
	if n := e.countAudit(audit.ActionRefreshReuseDetected); n != 1 {
		t.Fatalf("reuse audit entries = %d", n)
	}
	if r := e.do(http.MethodPost, "/api/v1/auth/refresh", nil, withCookie(c1), webCSRF); r.status != 401 {
		t.Fatalf("current token after reuse: %d %s", r.status, r.raw)
	}

	// Logout clears the cookie and revokes the session.
	login = e.do(http.MethodPost, "/api/v1/auth/login", map[string]any{"identifier": "asha@example.com", "password": pw})
	c2 := login.cookie(auth.RefreshCookieName)
	r = e.do(http.MethodPost, "/api/v1/auth/logout", nil, withCookie(c2))
	if r.status != 204 {
		t.Fatalf("logout: %d %s", r.status, r.raw)
	}
	if cleared := r.cookie(auth.RefreshCookieName); cleared == nil || cleared.Value != "" || cleared.Path != "/api/v1/auth" {
		t.Fatalf("cookie not cleared: %+v", cleared)
	}
	if r := e.do(http.MethodPost, "/api/v1/auth/refresh", nil, withCookie(c2), webCSRF); r.status != 401 {
		t.Fatalf("refresh after logout: %d", r.status)
	}
}

func TestMobileAuthFlow(t *testing.T) {
	e := newEnv(t)
	mobile := header("X-Client", "mobile")
	r := e.signUp("Ravi", "ravi@example.com", "+91 90000 00001", pw, mobile)
	d := r.data()
	rt, _ := d["refreshToken"].(string)
	if rt == "" || r.cookie(auth.RefreshCookieName) != nil {
		t.Fatalf("mobile session must carry refreshToken in the body and set no cookie: %s", r.raw)
	}

	r = e.do(http.MethodPost, "/api/v1/auth/refresh", map[string]any{"refreshToken": rt}, mobile)
	rt2, _ := r.data()["refreshToken"].(string)
	if r.status != 200 || rt2 == "" || rt2 == rt {
		t.Fatalf("mobile refresh: %d %s", r.status, r.raw)
	}

	access := r.data()["accessToken"].(string)
	if r := e.do(http.MethodPost, "/api/v1/auth/logout-all", nil, bearer(access)); r.status != 204 {
		t.Fatalf("logout-all: %d %s", r.status, r.raw)
	}
	if r := e.do(http.MethodPost, "/api/v1/auth/refresh", map[string]any{"refreshToken": rt2}, mobile); r.status != 401 {
		t.Fatalf("refresh after logout-all: %d", r.status)
	}
}

func TestResendCooldownAndProfile(t *testing.T) {
	e := newEnv(t)
	r := e.do(http.MethodPost, "/api/v1/auth/register", map[string]any{"name": "Asha", "email": "asha@example.com", "phone": "9876543210", "password": pw})
	if r.status != 202 {
		t.Fatal(r.status)
	}
	r = e.do(http.MethodPost, "/api/v1/auth/resend-otp", map[string]any{"email": "asha@example.com", "purpose": "verify_email"})
	if r.status != 429 || r.errorCode() != "otp_resend_cooldown" || r.header.Get("Retry-After") == "" {
		t.Fatalf("resend in cooldown: %d %s (Retry-After %q)", r.status, r.raw, r.header.Get("Retry-After"))
	}

	s := e.do(http.MethodPost, "/api/v1/auth/verify-email", map[string]any{"email": "asha@example.com", "code": e.lastCode("asha@example.com")})
	access := s.data()["accessToken"].(string)
	other := e.signUp("Ravi", "ravi@example.com", "9000000001", pw)
	_ = other

	if r := e.do(http.MethodPatch, "/api/v1/me", map[string]any{"phone": "9000000001"}, bearer(access)); r.status != 409 || r.errorCode() != "phone_taken" {
		t.Fatalf("taken phone: %d %s", r.status, r.raw)
	}
	if r := e.do(http.MethodPatch, "/api/v1/me", map[string]any{"phone": "12"}, bearer(access)); r.status != 400 || r.errorCode() != "validation_failed" {
		t.Fatalf("bad phone: %d %s", r.status, r.raw)
	}
	r = e.do(http.MethodPatch, "/api/v1/me", map[string]any{"name": "Asha Rao", "phone": "+91 91111 11111"}, bearer(access))
	if r.status != 200 || r.data()["name"] != "Asha Rao" || r.data()["phone"] != "+919111111111" {
		t.Fatalf("patch: %d %s", r.status, r.raw)
	}
	r = e.do(http.MethodPatch, "/api/v1/me", map[string]any{"phone": ""}, bearer(access))
	if r.status != 200 || r.data()["phone"] != nil {
		t.Fatalf("remove phone: %d %s", r.status, r.raw)
	}
	if r := e.do(http.MethodPost, "/api/v1/auth/register", map[string]any{"name": "Z", "email": "z@example.com", "phone": "9000000001", "password": pw}); r.status != 409 || r.errorCode() != "phone_taken" {
		t.Fatalf("register with a taken phone: %d %s", r.status, r.raw)
	}
}

func TestPasswordResetAndChange(t *testing.T) {
	e := newEnv(t)
	s := e.signUp("Asha", "asha@example.com", "9876543210", pw)
	oldCookie := s.cookie(auth.RefreshCookieName)

	if r := e.do(http.MethodPost, "/api/v1/auth/forgot-password", map[string]any{"email": "nobody@example.com"}); r.status != 202 {
		t.Fatalf("forgot for unknown email: %d", r.status)
	}
	if r := e.do(http.MethodPost, "/api/v1/auth/forgot-password", map[string]any{"email": "asha@example.com"}); r.status != 202 {
		t.Fatalf("forgot: %d", r.status)
	}
	code := e.lastCode("asha@example.com")
	if r := e.do(http.MethodPost, "/api/v1/auth/reset-password", map[string]any{"email": "asha@example.com", "code": code, "newPassword": "password123"}); r.status != 400 || r.errorCode() != "validation_failed" {
		t.Fatalf("common new password: %d %s", r.status, r.raw)
	}
	if r := e.do(http.MethodPost, "/api/v1/auth/reset-password", map[string]any{"email": "asha@example.com", "code": code, "newPassword": "a-brand-new-pass"}); r.status != 204 {
		t.Fatalf("reset: %d %s", r.status, r.raw)
	}
	if r := e.do(http.MethodPost, "/api/v1/auth/reset-password", map[string]any{"email": "asha@example.com", "code": code, "newPassword": "another-new-pass"}); r.status != 400 || r.errorCode() != "otp_invalid" {
		t.Fatalf("reused code: %d %s", r.status, r.raw)
	}
	if r := e.do(http.MethodPost, "/api/v1/auth/refresh", nil, withCookie(oldCookie), webCSRF); r.status != 401 {
		t.Fatalf("session survived reset: %d", r.status)
	}
	if e.countAudit(audit.ActionPasswordReset) != 1 {
		t.Fatal("reset not audited")
	}

	login := e.do(http.MethodPost, "/api/v1/auth/login", map[string]any{"identifier": "asha@example.com", "password": "a-brand-new-pass"})
	if login.status != 200 {
		t.Fatalf("login with the new password: %d", login.status)
	}
	access := login.data()["accessToken"].(string)
	if r := e.do(http.MethodPost, "/api/v1/auth/change-password", map[string]any{"currentPassword": "nope-nope", "newPassword": "x-new-password-1"}, bearer(access)); r.status != 400 || r.errorCode() != "invalid_credentials" {
		t.Fatalf("wrong current password: %d %s", r.status, r.raw)
	}
	if r := e.do(http.MethodPost, "/api/v1/auth/change-password", map[string]any{"currentPassword": "a-brand-new-pass", "newPassword": "x-new-password-1"}, bearer(access)); r.status != 204 {
		t.Fatalf("change: %d %s", r.status, r.raw)
	}
	if r := e.do(http.MethodPost, "/api/v1/auth/refresh", nil, withCookie(login.cookie(auth.RefreshCookieName)), webCSRF); r.status != 200 {
		t.Fatalf("current session must survive a password change: %d", r.status)
	}
	if e.countAudit(audit.ActionPasswordChanged) != 1 {
		t.Fatal("change not audited")
	}
}

func TestInvitationAccept(t *testing.T) {
	e := newEnv(t)
	shopID := e.insertShop("Sharma Kirana", "active", "2026-01-01", "2099-12-31")
	ctx := context.Background()
	admin := bson.NewObjectID()

	// New user: owner invite.
	if _, err := e.app.Invitations.Create(ctx, inviteInput(shopID, "owner@example.com", "9000000010", membership.RoleOwner, admin)); err != nil {
		t.Fatal(err)
	}
	tok := e.lastInviteToken("owner@example.com")
	r := e.do(http.MethodGet, "/api/v1/auth/invitations/"+tok, nil)
	if r.status != 200 || r.data()["email"] != "owner@example.com" || r.data()["shopName"] != "Sharma Kirana" || r.data()["role"] != "owner" || r.data()["userExists"] != false {
		t.Fatalf("preview: %d %s", r.status, r.raw)
	}
	if r := e.do(http.MethodPost, "/api/v1/auth/invitations/accept", map[string]any{"token": tok}); r.status != 400 || r.errorCode() != "validation_failed" {
		t.Fatalf("accept without name/password: %d %s", r.status, r.raw)
	}
	r = e.do(http.MethodPost, "/api/v1/auth/invitations/accept", map[string]any{"token": tok, "name": "Mohan Sharma", "password": pw})
	if r.status != 200 || r.cookie(auth.RefreshCookieName) == nil {
		t.Fatalf("accept: %d %s", r.status, r.raw)
	}
	if u := r.data()["user"].(map[string]any); u["phone"] != "+919000000010" || u["emailVerified"] != true {
		t.Fatalf("owner = %v", u)
	}
	ownerAccess := r.data()["accessToken"].(string)
	if r := e.do(http.MethodPost, "/api/v1/auth/invitations/accept", map[string]any{"token": tok, "name": "X", "password": pw}); r.status != 404 {
		t.Fatalf("second accept: %d %s", r.status, r.raw)
	}
	if r := e.do(http.MethodGet, "/api/v1/auth/invitations/"+tok, nil); r.status != 404 {
		t.Fatalf("preview of a used invite: %d", r.status)
	}
	ms := e.do(http.MethodGet, "/api/v1/me/memberships", nil, bearer(ownerAccess))
	list, _ := ms.body["data"].([]any)
	if ms.status != 200 || len(list) != 1 {
		t.Fatalf("memberships: %d %s", ms.status, ms.raw)
	}
	m := list[0].(map[string]any)
	if m["shopId"] != shopID.Hex() || m["shopName"] != "Sharma Kirana" || m["role"] != "owner" || m["shopStatus"] != "active" || m["shopValid"] != true ||
		len(m["permissions"].([]any)) != len(membership.AllPermissions) {
		t.Fatalf("membership = %v", m)
	}
	if e.countAudit(audit.ActionInvitationAccepted) != 1 {
		t.Fatal("acceptance not audited")
	}

	// Existing verified user: employee invite needs the password or the user's own Bearer token.
	cust := e.signUp("Asha", "asha@example.com", "9876543210", pw)
	custAccess := cust.data()["accessToken"].(string)
	if _, err := e.app.Invitations.Create(ctx, inviteInput(shopID, "asha@example.com", "", membership.RoleEmployee, admin)); err != nil {
		t.Fatal(err)
	}
	tok = e.lastInviteToken("asha@example.com")
	if r := e.do(http.MethodGet, "/api/v1/auth/invitations/"+tok, nil); r.data()["userExists"] != true {
		t.Fatalf("preview for an existing user: %s", r.raw)
	}
	if r := e.do(http.MethodPost, "/api/v1/auth/invitations/accept", map[string]any{"token": tok}); r.status != 400 || r.errorCode() != "validation_failed" {
		t.Fatalf("token alone: %d %s", r.status, r.raw)
	}
	if r := e.do(http.MethodPost, "/api/v1/auth/invitations/accept", map[string]any{"token": tok, "password": "wrong-password"}); r.status != 401 || r.errorCode() != "invalid_credentials" {
		t.Fatalf("wrong password: %d %s", r.status, r.raw)
	}
	// Another user's token does not count.
	if r := e.do(http.MethodPost, "/api/v1/auth/invitations/accept", map[string]any{"token": tok}, bearer(ownerAccess)); r.status != 400 {
		t.Fatalf("someone else's token: %d %s", r.status, r.raw)
	}
	r = e.do(http.MethodPost, "/api/v1/auth/invitations/accept", map[string]any{"token": tok}, bearer(custAccess))
	if r.status != 200 || r.data()["user"].(map[string]any)["email"] != "asha@example.com" {
		t.Fatalf("accept with own token: %d %s", r.status, r.raw)
	}
	ms = e.do(http.MethodGet, "/api/v1/me/memberships", nil, bearer(custAccess))
	list, _ = ms.body["data"].([]any)
	if len(list) != 1 || list[0].(map[string]any)["role"] != "employee" || len(list[0].(map[string]any)["permissions"].([]any)) != len(membership.DefaultPermissions(membership.RoleEmployee)) {
		t.Fatalf("employee memberships: %s", ms.raw)
	}

	// Existing user accepting with the password.
	e.signUp("Ravi", "ravi@example.com", "9000000020", pw)
	if _, err := e.app.Invitations.Create(ctx, inviteInput(shopID, "ravi@example.com", "", membership.RoleEmployee, admin)); err != nil {
		t.Fatal(err)
	}
	tok = e.lastInviteToken("ravi@example.com")
	if r := e.do(http.MethodPost, "/api/v1/auth/invitations/accept", map[string]any{"token": tok, "password": pw}); r.status != 200 {
		t.Fatalf("accept with password: %d %s", r.status, r.raw)
	}
}

func inviteInput(shopID bson.ObjectID, email, phone string, role membership.Role, by bson.ObjectID) invitationCreate {
	return invitationCreate{ShopID: shopID, Email: email, Phone: phone, Role: role, InvitedBy: by}
}

func TestSuperAdminCreation(t *testing.T) {
	e := newEnv(t)
	ctx := context.Background()
	hash := hashFor(t, pw)
	u, created, err := e.app.Users.EnsureSuperAdmin(ctx, "Admin@Avenza.example", "Platform Admin", hash)
	if err != nil || !created || u.PlatformRole != user.PlatformRoleSuperAdmin {
		t.Fatalf("create: %+v %v %v", u, created, err)
	}
	if _, created, err := e.app.Users.EnsureSuperAdmin(ctx, "admin@avenza.example", "Again", hash); err != nil || created {
		t.Fatalf("second run must be a no-op: created=%v err=%v", created, err)
	}
	e.signUp("Asha", "asha@example.com", "9876543210", pw)
	if _, _, err := e.app.Users.EnsureSuperAdmin(ctx, "asha@example.com", "Asha", hash); err != user.ErrRoleConflict {
		t.Fatalf("existing customer email: err = %v, want ErrRoleConflict", err)
	}
	if e.countAudit(audit.ActionSuperAdminCreated) != 1 {
		t.Fatal("creation not audited")
	}
	r := e.do(http.MethodPost, "/api/v1/auth/login", map[string]any{"identifier": "admin@avenza.example", "password": pw})
	if r.status != 200 || r.data()["user"].(map[string]any)["platformRole"] != "super_admin" {
		t.Fatalf("super admin login: %d %s", r.status, r.raw)
	}
}
