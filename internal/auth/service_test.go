package auth

import (
	"context"
	"errors"
	"testing"
	"time"

	"github.com/mr-keshavraj/avenza-backend/internal/audit"
	"github.com/mr-keshavraj/avenza-backend/internal/platform/authctx"
	"github.com/mr-keshavraj/avenza-backend/internal/platform/ratelimit"
	"github.com/mr-keshavraj/avenza-backend/internal/platform/validation"
	"github.com/mr-keshavraj/avenza-backend/internal/user"
)

const goodPassword = "plum-tree-river"

func register(t *testing.T, h *harness, email, phone string) {
	t.Helper()
	if err := h.svc.Register(ctxFrom("198.51.100.1"), RegisterInput{Name: "Asha", Email: email, Phone: phone, Password: goodPassword}); err != nil {
		t.Fatalf("register: %v", err)
	}
}

func TestRegisterValidation(t *testing.T) {
	tests := []struct {
		name      string
		in        RegisterInput
		wantField string
		wantRule  string
	}{
		{"short password", RegisterInput{Name: "A", Email: "a@example.com", Phone: "9876543210", Password: "short"}, "password", "min"},
		{"common password", RegisterInput{Name: "A", Email: "a@example.com", Phone: "9876543210", Password: "password123"}, "password", "common"},
		{"bad phone", RegisterInput{Name: "A", Email: "a@example.com", Phone: "12345", Password: goodPassword}, "phone", "phone"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			h := newHarness()
			err := h.svc.Register(ctxFrom("198.51.100.1"), tt.in)
			var verr *validation.Error
			if !errors.As(err, &verr) || verr.Fields[0].Field != tt.wantField || verr.Fields[0].Rule != tt.wantRule {
				t.Fatalf("err = %v, want %s/%s", err, tt.wantField, tt.wantRule)
			}
			if len(h.users.byID) != 0 || len(h.mailer.sent) != 0 {
				t.Error("side effects on invalid input")
			}
		})
	}
}

func TestRegisterOutcomes(t *testing.T) {
	t.Run("new email creates a pending user and sends a code", func(t *testing.T) {
		h := newHarness()
		register(t, h, "Asha@Example.com", "98765 43210")
		u, err := h.users.FindByEmail(context.Background(), "asha@example.com")
		if err != nil || u.Status != user.StatusPendingVerification || u.Phone != "+919876543210" {
			t.Fatalf("user = %+v, %v", u, err)
		}
		m, ok := h.mailer.last("verify")
		if !ok || !validCodeFormat(m.code) {
			t.Fatalf("verification email = %+v, %v", m, ok)
		}
		if h.otps.recs[0].CodeHash == m.code {
			t.Error("the code is stored in plain text")
		}
	})

	t.Run("active email gets an 'already registered' notice, no code", func(t *testing.T) {
		h := newHarness()
		h.users.add("asha@example.com", "", user.StatusActive)
		register(t, h, "asha@example.com", "9876543210")
		if h.mailer.count("exists") != 1 || h.mailer.count("verify") != 0 {
			t.Errorf("mails = %+v", h.mailer.sent)
		}
		if h.hasher.hashes != 1 {
			t.Errorf("hashes = %d; the password must be hashed even for existing emails", h.hasher.hashes)
		}
	})

	t.Run("pending email is re-registered with the latest data", func(t *testing.T) {
		h := newHarness()
		register(t, h, "asha@example.com", "9876543210")
		h.clock.advance(2 * time.Minute)
		if err := h.svc.Register(ctxFrom("198.51.100.1"), RegisterInput{Name: "Asha R", Email: "asha@example.com", Phone: "9876500000", Password: "another-good-pass"}); err != nil {
			t.Fatal(err)
		}
		u, _ := h.users.FindByEmail(context.Background(), "asha@example.com")
		if u.Name != "Asha R" || u.PasswordHash != "h:another-good-pass" || u.Phone != "+919876500000" {
			t.Errorf("pending account not replaced: %+v", u)
		}
		if h.mailer.count("verify") != 2 {
			t.Errorf("verify mails = %d, want 2", h.mailer.count("verify"))
		}
	})

	t.Run("phone of another account is rejected", func(t *testing.T) {
		h := newHarness()
		h.users.add("ravi@example.com", "+919876543210", user.StatusActive)
		err := h.svc.Register(ctxFrom("198.51.100.1"), RegisterInput{Name: "A", Email: "asha@example.com", Phone: "9876543210", Password: goodPassword})
		if !errors.Is(err, user.ErrPhoneTaken) {
			t.Fatalf("err = %v, want ErrPhoneTaken", err)
		}
	})

	t.Run("disabled email: nothing is sent", func(t *testing.T) {
		h := newHarness()
		h.users.add("asha@example.com", "", user.StatusDisabled)
		register(t, h, "asha@example.com", "9876543210")
		if len(h.mailer.sent) != 0 {
			t.Errorf("mails = %+v", h.mailer.sent)
		}
	})
}

func TestRegisterRateLimitPerIP(t *testing.T) {
	h := newHarness()
	for i := range 10 {
		if err := h.svc.Register(ctxFrom("198.51.100.9"), RegisterInput{Name: "A", Email: "x@example.com", Phone: "9876543210", Password: goodPassword}); err != nil {
			t.Fatalf("attempt %d: %v", i+1, err)
		}
	}
	err := h.svc.Register(ctxFrom("198.51.100.9"), RegisterInput{Name: "A", Email: "y@example.com", Phone: "9876543211", Password: goodPassword})
	var ex *ratelimit.ExceededError
	if !errors.As(err, &ex) {
		t.Fatalf("11th register: err = %v, want rate limit", err)
	}
	if err := h.svc.Register(ctxFrom("198.51.100.10"), RegisterInput{Name: "A", Email: "z@example.com", Phone: "9876543212", Password: goodPassword}); err != nil {
		t.Errorf("another IP was limited: %v", err)
	}
}

func TestVerifyEmailOTP(t *testing.T) {
	tests := []struct {
		name    string
		prepare func(h *harness) (email, code string)
		wantErr error
	}{
		{"correct code", func(h *harness) (string, string) {
			m, _ := h.mailer.last("verify")
			return "ASHA@example.com", m.code
		}, nil},
		{"wrong code", func(*harness) (string, string) { return "asha@example.com", "000000" }, ErrOTPInvalid},
		{"malformed code", func(*harness) (string, string) { return "asha@example.com", "12ab56" }, ErrOTPInvalid},
		{"unknown email", func(*harness) (string, string) { return "nobody@example.com", "123456" }, ErrOTPInvalid},
		{"expired", func(h *harness) (string, string) {
			m, _ := h.mailer.last("verify")
			h.clock.advance(10 * time.Minute)
			return "asha@example.com", m.code
		}, ErrOTPExpired},
		{"reset code does not verify email", func(h *harness) (string, string) {
			h.users.byID[firstUserID(h)].Status = user.StatusActive
			_ = h.svc.ForgotPassword(ctxFrom("198.51.100.1"), "asha@example.com")
			m, _ := h.mailer.last("reset")
			return "asha@example.com", m.code
		}, ErrOTPInvalid},
		{"older code stops working after a resend", func(h *harness) (string, string) {
			old, _ := h.mailer.last("verify")
			h.clock.advance(61 * time.Second)
			if err := h.svc.ResendOTP(ctxFrom("198.51.100.1"), "asha@example.com", PurposeVerifyEmail); err != nil {
				t.Fatal(err)
			}
			if n, _ := h.mailer.last("verify"); n.code == old.code {
				t.Skip("random codes collided")
			}
			return "asha@example.com", old.code
		}, ErrOTPInvalid},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			h := newHarness()
			register(t, h, "asha@example.com", "9876543210")
			email, code := tt.prepare(h)
			sess, err := h.svc.VerifyEmail(ctxFrom("198.51.100.1"), email, code)
			if !errors.Is(err, tt.wantErr) {
				t.Fatalf("err = %v, want %v", err, tt.wantErr)
			}
			if tt.wantErr != nil {
				return
			}
			if sess.AccessToken == "" || sess.RefreshToken == "" || sess.User.Status != user.StatusActive || !sess.User.EmailVerified() {
				t.Errorf("session = %+v", sess)
			}
			// Single use.
			if _, err := h.svc.VerifyEmail(ctxFrom("198.51.100.1"), email, code); !errors.Is(err, ErrOTPInvalid) {
				t.Errorf("second use: err = %v, want ErrOTPInvalid", err)
			}
		})
	}
}

func firstUserID(h *harness) (id [12]byte) {
	for k := range h.users.byID {
		return k
	}
	return id
}

func TestOTPAttemptsExceeded(t *testing.T) {
	h := newHarness()
	register(t, h, "asha@example.com", "9876543210")
	m, _ := h.mailer.last("verify")
	wrong := "000000"
	if m.code == wrong {
		wrong = "111111"
	}
	for i := 1; i <= 5; i++ {
		_, err := h.svc.VerifyEmail(ctxFrom("198.51.100.1"), "asha@example.com", wrong)
		want := ErrOTPInvalid
		if i == 5 {
			want = ErrOTPAttemptsExceeded
		}
		if !errors.Is(err, want) {
			t.Fatalf("attempt %d: err = %v, want %v", i, err, want)
		}
	}
	if _, err := h.svc.VerifyEmail(ctxFrom("198.51.100.1"), "asha@example.com", m.code); !errors.Is(err, ErrOTPAttemptsExceeded) {
		t.Fatalf("correct code after 5 failures: err = %v, want ErrOTPAttemptsExceeded", err)
	}
}

func TestResendOTP(t *testing.T) {
	t.Run("cooldown applies to unknown addresses too", func(t *testing.T) {
		h := newHarness()
		if err := h.svc.ResendOTP(ctxFrom("198.51.100.1"), "nobody@example.com", PurposeVerifyEmail); err != nil {
			t.Fatalf("first resend: %v", err)
		}
		var cd *CooldownError
		if err := h.svc.ResendOTP(ctxFrom("198.51.100.1"), "nobody@example.com", PurposeVerifyEmail); !errors.As(err, &cd) || cd.RetryAfter <= 0 {
			t.Fatalf("second resend: err = %v, want CooldownError", err)
		}
		if len(h.mailer.sent) != 0 {
			t.Error("mail sent to an unknown address")
		}
	})

	t.Run("cooldown right after registration", func(t *testing.T) {
		h := newHarness()
		register(t, h, "asha@example.com", "9876543210")
		h.clock.advance(20 * time.Second)
		var cd *CooldownError
		err := h.svc.ResendOTP(ctxFrom("198.51.100.1"), "asha@example.com", PurposeVerifyEmail)
		if !errors.As(err, &cd) || cd.RetryAfter != 40*time.Second {
			t.Fatalf("err = %v, want a 40s cooldown", err)
		}
	})

	t.Run("hourly cap stops sending silently", func(t *testing.T) {
		h := newHarness()
		register(t, h, "asha@example.com", "9876543210")
		for range 6 {
			h.clock.advance(61 * time.Second)
			if err := h.svc.ResendOTP(ctxFrom("198.51.100.1"), "asha@example.com", PurposeVerifyEmail); err != nil {
				t.Fatalf("resend: %v", err)
			}
		}
		if got := h.mailer.count("verify"); got != 5 {
			t.Errorf("codes sent in an hour = %d, want 5", got)
		}
	})

	t.Run("verified accounts get no verify code", func(t *testing.T) {
		h := newHarness()
		h.users.add("asha@example.com", "", user.StatusActive)
		if err := h.svc.ResendOTP(ctxFrom("198.51.100.1"), "asha@example.com", PurposeVerifyEmail); err != nil {
			t.Fatal(err)
		}
		if len(h.mailer.sent) != 0 {
			t.Errorf("mails = %+v", h.mailer.sent)
		}
	})
}

func TestLogin(t *testing.T) {
	tests := []struct {
		name       string
		status     user.Status
		identifier string
		password   string
		wantErr    error
		wantDummy  bool
	}{
		{"email", user.StatusActive, "Asha@Example.com", goodPassword, nil, false},
		{"10-digit phone", user.StatusActive, "9876543210", goodPassword, nil, false},
		{"E.164 phone", user.StatusActive, "+91 98765 43210", goodPassword, nil, false},
		{"wrong password", user.StatusActive, "asha@example.com", "wrong-password", ErrInvalidCredentials, false},
		{"unknown email runs a dummy hash", user.StatusActive, "nobody@example.com", goodPassword, ErrInvalidCredentials, true},
		{"unparseable identifier", user.StatusActive, "asha", goodPassword, ErrInvalidCredentials, true},
		{"unverified", user.StatusPendingVerification, "asha@example.com", goodPassword, ErrEmailNotVerified, false},
		{"unverified with a wrong password reveals nothing", user.StatusPendingVerification, "asha@example.com", "nope-nope-nope", ErrInvalidCredentials, false},
		{"disabled", user.StatusDisabled, "asha@example.com", goodPassword, ErrAccountDisabled, false},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			h := newHarness()
			h.users.add("asha@example.com", "+919876543210", tt.status)
			sess, err := h.svc.Login(ctxFrom("198.51.100.1"), tt.identifier, tt.password)
			if !errors.Is(err, tt.wantErr) {
				t.Fatalf("err = %v, want %v", err, tt.wantErr)
			}
			if (h.hasher.dummies > 0) != tt.wantDummy {
				t.Errorf("dummy hashes = %d, want dummy=%v", h.hasher.dummies, tt.wantDummy)
			}
			if err == nil {
				p, perr := h.svc.VerifyAccessToken(sess.AccessToken)
				if perr != nil || p.UserID != sess.User.ID {
					t.Errorf("access token invalid: %v", perr)
				}
				if sess.ExpiresIn != 900 {
					t.Errorf("ExpiresIn = %d, want 900", sess.ExpiresIn)
				}
			}
		})
	}
}

func TestLoginRehashesOutdatedHash(t *testing.T) {
	h := newHarness()
	h.users.add("asha@example.com", "", user.StatusActive)
	h.hasher.rehash = true
	if _, err := h.svc.Login(ctxFrom("198.51.100.1"), "asha@example.com", goodPassword); err != nil {
		t.Fatal(err)
	}
	if h.hasher.hashes != 1 {
		t.Errorf("hashes = %d, want a re-hash on login", h.hasher.hashes)
	}
}

func TestLoginLockout(t *testing.T) {
	h := newHarness()
	h.users.add("asha@example.com", "+919876543210", user.StatusActive)
	// Failures through different identifier spellings count against one account key.
	ids := []string{"asha@example.com", "ASHA@example.com"}
	for i := range 10 {
		ip := "198.51.100." + string(rune('1'+i%2))
		if _, err := h.svc.Login(ctxFrom(ip), ids[i%2], "wrong-password"); !errors.Is(err, ErrInvalidCredentials) {
			t.Fatalf("failure %d: err = %v", i+1, err)
		}
	}
	if !h.audit.has(audit.ActionLoginLocked) {
		t.Error("lockout not audited")
	}
	var ex *ratelimit.ExceededError
	if _, err := h.svc.Login(ctxFrom("203.0.113.7"), "asha@example.com", goodPassword); !errors.As(err, &ex) {
		t.Fatalf("login while locked: err = %v, want rate limit", err)
	}
	h.clock.advance(15 * time.Minute)
	if _, err := h.svc.Login(ctxFrom("203.0.113.7"), "asha@example.com", goodPassword); err != nil {
		t.Fatalf("login after the lock: %v", err)
	}
}

func TestLoginRateLimitPerIP(t *testing.T) {
	h := newHarness()
	for i := range 20 {
		_, _ = h.svc.Login(ctxFrom("198.51.100.50"), "u"+string(rune('a'+i))+"@example.com", "whatever-pass")
	}
	var ex *ratelimit.ExceededError
	if _, err := h.svc.Login(ctxFrom("198.51.100.50"), "z@example.com", "whatever-pass"); !errors.As(err, &ex) {
		t.Fatalf("21st login from one IP: err = %v, want rate limit", err)
	}
}

func TestRefreshRotationAndReuse(t *testing.T) {
	h := newHarness()
	h.users.add("asha@example.com", "", user.StatusActive)
	ctx := ctxFrom("198.51.100.1")
	s0, err := h.svc.Login(ctx, "asha@example.com", goodPassword)
	if err != nil {
		t.Fatal(err)
	}
	p0, _ := h.svc.VerifyAccessToken(s0.AccessToken)

	h.clock.advance(time.Minute)
	s1, err := h.svc.Refresh(ctx, s0.RefreshToken)
	if err != nil {
		t.Fatalf("refresh: %v", err)
	}
	if s1.RefreshToken == s0.RefreshToken {
		t.Fatal("refresh token not rotated")
	}
	p1, _ := h.svc.VerifyAccessToken(s1.AccessToken)
	if p1.SessionID != p0.SessionID {
		t.Error("rotation changed the session family")
	}

	// Replay within the grace period: refused, family kept (two tabs).
	h.clock.advance(5 * time.Second)
	if _, err := h.svc.Refresh(ctx, s0.RefreshToken); !errors.Is(err, ErrUnauthorized) {
		t.Fatalf("replay in grace: err = %v", err)
	}
	if h.sessions.live(p0.SessionID) != 1 || h.audit.has(audit.ActionRefreshReuseDetected) {
		t.Fatal("family revoked inside the grace period")
	}

	// Replay after the grace period: theft; the whole family dies.
	h.clock.advance(time.Minute)
	if _, err := h.svc.Refresh(ctx, s0.RefreshToken); !errors.Is(err, ErrUnauthorized) {
		t.Fatalf("reuse: err = %v", err)
	}
	if !h.audit.has(audit.ActionRefreshReuseDetected) {
		t.Error("reuse not audited")
	}
	if _, err := h.svc.Refresh(ctx, s1.RefreshToken); !errors.Is(err, ErrUnauthorized) {
		t.Fatalf("current token after reuse detection: err = %v, want ErrUnauthorized", err)
	}
}

func TestRefreshFailures(t *testing.T) {
	tests := []struct {
		name  string
		setup func(h *harness, s Session)
	}{
		{"unknown token", func(*harness, Session) {}},
		{"expired sliding window", func(h *harness, _ Session) { h.clock.advance(31 * 24 * time.Hour) }},
		{"logged out", func(h *harness, s Session) { _ = h.svc.Logout(context.Background(), s.RefreshToken) }},
		{"user disabled", func(h *harness, s Session) { h.users.byID[s.User.ID].Status = user.StatusDisabled }},
		{"logout everywhere", func(h *harness, s Session) { _ = h.svc.LogoutAll(context.Background(), s.User.ID) }},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			h := newHarness()
			h.users.add("asha@example.com", "", user.StatusActive)
			s, _ := h.svc.Login(ctxFrom("198.51.100.1"), "asha@example.com", goodPassword)
			tt.setup(h, s)
			token := s.RefreshToken
			if tt.name == "unknown token" {
				token = "unknown"
			}
			if _, err := h.svc.Refresh(ctxFrom("198.51.100.1"), token); !errors.Is(err, ErrUnauthorized) {
				t.Errorf("err = %v, want ErrUnauthorized", err)
			}
		})
	}
}

func TestRefreshFamilyAbsoluteLifetime(t *testing.T) {
	h := newHarness()
	h.users.add("asha@example.com", "", user.StatusActive)
	s, _ := h.svc.Login(ctxFrom("198.51.100.1"), "asha@example.com", goodPassword)
	familyEnd := h.clock.now().Add(90 * 24 * time.Hour)
	tok := s.RefreshToken
	for range 3 { // three 29-day hops stay within the sliding window but exceed 90 days
		h.clock.advance(29 * 24 * time.Hour)
		next, err := h.svc.Refresh(ctxFrom("198.51.100.1"), tok)
		if err != nil {
			t.Fatalf("refresh: %v", err)
		}
		tok = next.RefreshToken
		if next.RefreshExpiresAt.After(familyEnd) {
			t.Fatalf("refresh expiry %v beyond the family's 90 days", next.RefreshExpiresAt)
		}
	}
	h.clock.advance(4 * 24 * time.Hour) // day 91
	if _, err := h.svc.Refresh(ctxFrom("198.51.100.1"), tok); !errors.Is(err, ErrUnauthorized) {
		t.Fatalf("refresh after 90 days: err = %v", err)
	}
}

func TestPasswordReset(t *testing.T) {
	h := newHarness()
	u := h.users.add("asha@example.com", "", user.StatusActive)
	s, _ := h.svc.Login(ctxFrom("198.51.100.1"), "asha@example.com", goodPassword)

	if err := h.svc.ForgotPassword(ctxFrom("198.51.100.1"), "nobody@example.com"); err != nil {
		t.Fatalf("forgot for unknown email must succeed silently: %v", err)
	}
	if err := h.svc.ForgotPassword(ctxFrom("198.51.100.1"), "Asha@example.com"); err != nil {
		t.Fatal(err)
	}
	m, ok := h.mailer.last("reset")
	if !ok || len(h.mailer.sent) != 1 {
		t.Fatalf("mails = %+v", h.mailer.sent)
	}

	// A weak password is rejected without burning the code.
	var verr *validation.Error
	if err := h.svc.ResetPassword(ctxFrom("198.51.100.1"), "asha@example.com", m.code, "short"); !errors.As(err, &verr) || verr.Fields[0].Field != "newPassword" {
		t.Fatalf("weak password: err = %v", err)
	}
	if err := h.svc.ResetPassword(ctxFrom("198.51.100.1"), "asha@example.com", m.code, "a-brand-new-pass"); err != nil {
		t.Fatalf("reset: %v", err)
	}
	if h.users.byID[u.ID].PasswordHash != "h:a-brand-new-pass" {
		t.Error("password not changed")
	}
	if _, err := h.svc.Refresh(ctxFrom("198.51.100.1"), s.RefreshToken); !errors.Is(err, ErrUnauthorized) {
		t.Error("sessions survived a password reset")
	}
	if !h.audit.has(audit.ActionPasswordReset) {
		t.Error("reset not audited")
	}
	if err := h.svc.ResetPassword(ctxFrom("198.51.100.1"), "asha@example.com", m.code, "yet-another-pass"); !errors.Is(err, ErrOTPInvalid) {
		t.Errorf("reused reset code: err = %v", err)
	}
}

func TestPasswordResetVerifiesPendingAccount(t *testing.T) {
	h := newHarness()
	u := h.users.add("asha@example.com", "", user.StatusPendingVerification)
	_ = h.svc.ForgotPassword(ctxFrom("198.51.100.1"), "asha@example.com")
	m, _ := h.mailer.last("reset")
	if err := h.svc.ResetPassword(ctxFrom("198.51.100.1"), "asha@example.com", m.code, "a-brand-new-pass"); err != nil {
		t.Fatal(err)
	}
	if got := h.users.byID[u.ID]; got.Status != user.StatusActive || !got.EmailVerified() {
		t.Errorf("user = %+v, want active and verified", got)
	}
}

func TestChangePassword(t *testing.T) {
	h := newHarness()
	h.users.add("asha@example.com", "", user.StatusActive)
	current, _ := h.svc.Login(ctxFrom("198.51.100.1"), "asha@example.com", goodPassword)
	other, _ := h.svc.Login(ctxFrom("198.51.100.2"), "asha@example.com", goodPassword)
	p, _ := h.svc.VerifyAccessToken(current.AccessToken)

	if err := h.svc.ChangePassword(context.Background(), p, "wrong-current", "a-brand-new-pass"); !errors.Is(err, ErrCurrentPasswordInvalid) {
		t.Fatalf("wrong current: err = %v", err)
	}
	var verr *validation.Error
	if err := h.svc.ChangePassword(context.Background(), p, goodPassword, "password123"); !errors.As(err, &verr) {
		t.Fatalf("common new password: err = %v", err)
	}
	if err := h.svc.ChangePassword(context.Background(), p, goodPassword, "a-brand-new-pass"); err != nil {
		t.Fatal(err)
	}
	if _, err := h.svc.Refresh(ctxFrom("198.51.100.2"), other.RefreshToken); !errors.Is(err, ErrUnauthorized) {
		t.Error("other session survived a password change")
	}
	if _, err := h.svc.Refresh(ctxFrom("198.51.100.1"), current.RefreshToken); err != nil {
		t.Errorf("current session revoked by a password change: %v", err)
	}
	if !h.audit.has(audit.ActionPasswordChanged) {
		t.Error("change not audited")
	}
}

func TestChangePasswordUnknownUser(t *testing.T) {
	h := newHarness()
	err := h.svc.ChangePassword(context.Background(), authctx.Principal{}, "x", "y")
	if !errors.Is(err, ErrUnauthorized) {
		t.Errorf("err = %v, want ErrUnauthorized", err)
	}
}
