package notification

import (
	"context"
	"strings"
	"testing"
	"time"

	"github.com/mr-keshavraj/avenza-backend/internal/platform/mailer"
)

func TestEmails(t *testing.T) {
	ctx := context.Background()
	tests := []struct {
		name        string
		send        func(e *Emailer) error
		wantSubject string
		wantBoth    []string // must appear in text and HTML
	}{
		{
			name: "verify",
			send: func(e *Emailer) error {
				return e.SendVerifyOTP(ctx, "asha@example.com", "Asha", "123456", 10*time.Minute)
			},
			wantSubject: "verification code",
			wantBoth:    []string{"123456", "10 minutes", "Hello Asha"},
		},
		{
			name:        "reset",
			send:        func(e *Emailer) error { return e.SendResetOTP(ctx, "asha@example.com", "", "654321", 10*time.Minute) },
			wantSubject: "password reset code",
			wantBoth:    []string{"654321", "Hello,"},
		},
		{
			name:        "already registered",
			send:        func(e *Emailer) error { return e.SendAlreadyRegistered(ctx, "asha@example.com", "Asha") },
			wantSubject: "already have",
			wantBoth:    []string{"https://web.example/login", "https://web.example/forgot-password"},
		},
		{
			name: "invitation",
			send: func(e *Emailer) error {
				return e.SendInvitation(ctx, InvitationEmail{
					To: "ravi@example.com", Name: "Ravi", ShopName: "Sharma <Kirana>", Role: "owner",
					Token: "tok_ABC-123", ExpiresAt: time.Date(2026, 12, 28, 6, 30, 0, 0, time.UTC),
				})
			},
			wantSubject: "invited to Sharma <Kirana>",
			wantBoth:    []string{"https://web.example/invite/tok_ABC-123", "the owner", "28 Dec 2026, 12:00 PM IST"},
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			mem := mailer.NewMemory()
			if err := tt.send(NewEmailer(mem, "https://web.example")); err != nil {
				t.Fatal(err)
			}
			msgs := mem.Messages()
			if len(msgs) != 1 {
				t.Fatalf("messages = %d", len(msgs))
			}
			m := msgs[0]
			if !strings.Contains(m.Subject, tt.wantSubject) {
				t.Errorf("subject %q lacks %q", m.Subject, tt.wantSubject)
			}
			for _, s := range tt.wantBoth {
				if !strings.Contains(m.Text, s) {
					t.Errorf("text lacks %q:\n%s", s, m.Text)
				}
				if !strings.Contains(m.HTML, s) && !strings.Contains(m.HTML, htmlEscaped(s)) {
					t.Errorf("html lacks %q", s)
				}
			}
			if strings.Contains(m.HTML, "<Kirana>") {
				t.Error("shop name not escaped in HTML")
			}
		})
	}
}

func htmlEscaped(s string) string {
	return strings.NewReplacer("<", "&lt;", ">", "&gt;").Replace(s)
}
