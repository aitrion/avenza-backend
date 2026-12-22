package user

import (
	"errors"
	"strings"
)

// ErrInvalidPhone is returned for a phone number that cannot be normalised.
var ErrInvalidPhone = errors.New("user: invalid phone number")

// NormalizePhone converts an Indian mobile number or any E.164 number to
// E.164 (decision D5). Accepted inputs, ignoring spaces, dashes, dots and
// parentheses:
//
//	9876543210, 09876543210, 919876543210, +919876543210  ->  +919876543210
//	+14155552671                                          ->  +14155552671
//
// Indian numbers must be 10 digits starting with 6-9.
func NormalizePhone(raw string) (string, error) {
	var b strings.Builder
	for i, r := range strings.TrimSpace(raw) {
		switch {
		case r >= '0' && r <= '9':
			b.WriteRune(r)
		case r == '+' && i == 0:
			b.WriteRune(r)
		case r == ' ' || r == '-' || r == '.' || r == '(' || r == ')':
		default:
			return "", ErrInvalidPhone
		}
	}
	s := b.String()

	if rest, ok := strings.CutPrefix(s, "+"); ok {
		if national, isIndia := strings.CutPrefix(rest, "91"); isIndia {
			if validIndianMobile(national) {
				return "+91" + national, nil
			}
			return "", ErrInvalidPhone
		}
		// Generic E.164: 8 to 15 digits, no leading zero.
		if len(rest) >= 8 && len(rest) <= 15 && rest[0] != '0' {
			return "+" + rest, nil
		}
		return "", ErrInvalidPhone
	}

	switch {
	case len(s) == 10 && validIndianMobile(s):
		return "+91" + s, nil
	case len(s) == 11 && s[0] == '0' && validIndianMobile(s[1:]):
		return "+91" + s[1:], nil
	case len(s) == 12 && strings.HasPrefix(s, "91") && validIndianMobile(s[2:]):
		return "+91" + s[2:], nil
	}
	return "", ErrInvalidPhone
}

func validIndianMobile(s string) bool {
	if len(s) != 10 || s[0] < '6' || s[0] > '9' {
		return false
	}
	for _, r := range s {
		if r < '0' || r > '9' {
			return false
		}
	}
	return true
}

// NormalizeEmail lowercases and trims an email address.
func NormalizeEmail(email string) string {
	return strings.ToLower(strings.TrimSpace(email))
}

// Identifier kinds returned by NormalizeIdentifier.
const (
	IdentifierEmail = "email"
	IdentifierPhone = "phone"
)

// NormalizeIdentifier interprets a login identifier (decision D3): anything
// containing "@" is an email, otherwise it must be a phone number. ok is
// false when it is neither.
func NormalizeIdentifier(identifier string) (kind, value string, ok bool) {
	identifier = strings.TrimSpace(identifier)
	if strings.Contains(identifier, "@") {
		return IdentifierEmail, NormalizeEmail(identifier), true
	}
	phone, err := NormalizePhone(identifier)
	if err != nil {
		return "", "", false
	}
	return IdentifierPhone, phone, true
}
