package user

import (
	"errors"
	"testing"
)

func TestNormalizePhone(t *testing.T) {
	tests := []struct {
		in   string
		want string
	}{
		{"9876543210", "+919876543210"},
		{"98765 43210", "+919876543210"},
		{"98765-43210", "+919876543210"},
		{"(987) 654.3210", "+919876543210"},
		{"09876543210", "+919876543210"},
		{"919876543210", "+919876543210"},
		{"+919876543210", "+919876543210"},
		{"+91 98765 43210", "+919876543210"},
		{" 6000000000 ", "+916000000000"},
		{"+14155552671", "+14155552671"},
		{"+447911123456", "+447911123456"},
		// invalid
		{"", ""},
		{"5876543210", ""},        // Indian mobiles start with 6-9
		{"987654321", ""},         // 9 digits
		{"98765432100", ""},       // 11 digits without leading 0
		{"+915876543210", ""},     // +91 with an invalid national number
		{"+9198765432", ""},       // +91 too short
		{"+0123456789", ""},       // E.164 cannot start with 0
		{"+1234567", ""},          // too short for E.164
		{"+1234567890123456", ""}, // too long
		{"98765x43210", ""},
		{"98+76543210", ""},
		{"abc@example.com", ""},
	}
	for _, tt := range tests {
		t.Run(tt.in, func(t *testing.T) {
			got, err := NormalizePhone(tt.in)
			if tt.want == "" {
				if !errors.Is(err, ErrInvalidPhone) {
					t.Fatalf("NormalizePhone(%q) = %q, %v; want ErrInvalidPhone", tt.in, got, err)
				}
				return
			}
			if err != nil || got != tt.want {
				t.Fatalf("NormalizePhone(%q) = %q, %v; want %q", tt.in, got, err, tt.want)
			}
		})
	}
}

func TestNormalizeIdentifier(t *testing.T) {
	tests := []struct {
		in       string
		wantKind string
		want     string
		wantOK   bool
	}{
		{" Asha@Example.COM ", IdentifierEmail, "asha@example.com", true},
		{"9876543210", IdentifierPhone, "+919876543210", true},
		{"+91 98765 43210", IdentifierPhone, "+919876543210", true},
		{"asha", "", "", false},
		{"12345", "", "", false},
	}
	for _, tt := range tests {
		kind, v, ok := NormalizeIdentifier(tt.in)
		if kind != tt.wantKind || v != tt.want || ok != tt.wantOK {
			t.Errorf("NormalizeIdentifier(%q) = %q, %q, %v; want %q, %q, %v", tt.in, kind, v, ok, tt.wantKind, tt.want, tt.wantOK)
		}
	}
}
