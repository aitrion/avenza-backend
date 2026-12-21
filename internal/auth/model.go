// Package auth implements registration, email OTP, login, rotating refresh
// sessions, logout, password reset and change, the invitation accept flow
// and the authentication middleware. It owns the sessions and
// otp_verifications collections. See docs/AUTH_DESIGN.md.
package auth

import (
	"errors"
	"fmt"
	"time"

	"go.mongodb.org/mongo-driver/v2/bson"
)

// Collections owned by this module.
const (
	SessionsCollection = "sessions"
	OTPCollection      = "otp_verifications"
)

// OTP purposes. A code for one purpose never works for the other.
const (
	PurposeVerifyEmail   = "verify_email"
	PurposeResetPassword = "reset_password"
)

// SessionRecord is one refresh token in a session family. Each rotation
// inserts a new record; the old one keeps its hash for reuse detection.
type SessionRecord struct {
	ID              bson.ObjectID  `bson:"_id"`
	UserID          bson.ObjectID  `bson:"userId"`
	FamilyID        bson.ObjectID  `bson:"familyId"`
	TokenHash       string         `bson:"tokenHash"`
	ExpiresAt       time.Time      `bson:"expiresAt"`
	FamilyExpiresAt time.Time      `bson:"familyExpiresAt"`
	RevokedAt       *time.Time     `bson:"revokedAt,omitempty"`
	ReplacedBy      *bson.ObjectID `bson:"replacedBy,omitempty"`
	ReplacedAt      *time.Time     `bson:"replacedAt,omitempty"`
	Client          string         `bson:"client"`
	UserAgent       string         `bson:"userAgent,omitempty"`
	IP              string         `bson:"ip,omitempty"`
	CreatedAt       time.Time      `bson:"createdAt"`
	LastUsedAt      time.Time      `bson:"lastUsedAt"`
}

// OTPRecord is one emailed code. Only the HMAC of the code is stored.
type OTPRecord struct {
	ID          bson.ObjectID  `bson:"_id"`
	Purpose     string         `bson:"purpose"`
	Destination string         `bson:"destination"`
	UserID      *bson.ObjectID `bson:"userId,omitempty"`
	CodeHash    string         `bson:"codeHash"`
	ExpiresAt   time.Time      `bson:"expiresAt"`
	Attempts    int            `bson:"attempts"`
	MaxAttempts int            `bson:"maxAttempts"`
	ConsumedAt  *time.Time     `bson:"consumedAt,omitempty"`
	CreatedAt   time.Time      `bson:"createdAt"`
}

// Errors returned by the service. The handler maps them to API codes.
var (
	ErrInvalidCredentials     = errors.New("auth: invalid credentials")
	ErrCurrentPasswordInvalid = errors.New("auth: current password is incorrect")
	ErrEmailNotVerified       = errors.New("auth: email not verified")
	ErrAccountDisabled        = errors.New("auth: account disabled")
	ErrOTPInvalid             = errors.New("auth: otp invalid")
	ErrOTPExpired             = errors.New("auth: otp expired")
	ErrOTPAttemptsExceeded    = errors.New("auth: otp attempts exceeded")
	ErrUnauthorized           = errors.New("auth: unauthorized")

	errNotFound    = errors.New("auth: record not found")
	errOTPSendCap  = errors.New("auth: otp send cap reached")
	errInvalidCode = errors.New("auth: malformed code")
)

// CooldownError means a new code was requested too soon.
type CooldownError struct {
	RetryAfter time.Duration
}

func (e *CooldownError) Error() string {
	return fmt.Sprintf("auth: otp resend cooldown; retry after %s", e.RetryAfter)
}
