package auth

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"time"

	"go.mongodb.org/mongo-driver/v2/bson"
	"go.uber.org/zap"

	"github.com/mr-keshavraj/avenza-backend/internal/audit"
	"github.com/mr-keshavraj/avenza-backend/internal/invitation"
	"github.com/mr-keshavraj/avenza-backend/internal/platform/authctx"
	"github.com/mr-keshavraj/avenza-backend/internal/platform/password"
	"github.com/mr-keshavraj/avenza-backend/internal/platform/ratelimit"
	"github.com/mr-keshavraj/avenza-backend/internal/platform/reqctx"
	"github.com/mr-keshavraj/avenza-backend/internal/platform/validation"
	"github.com/mr-keshavraj/avenza-backend/internal/user"
)

// SessionStore persists refresh sessions (implemented by SessionRepository).
type SessionStore interface {
	Insert(ctx context.Context, s SessionRecord) error
	FindByTokenHash(ctx context.Context, hash string) (SessionRecord, error)
	MarkReplaced(ctx context.Context, id, newID bson.ObjectID, now time.Time) (bool, error)
	RevokeFamily(ctx context.Context, familyID bson.ObjectID, now time.Time) error
	RevokeAllForUser(ctx context.Context, userID bson.ObjectID, now time.Time) error
	RevokeAllForUserExcept(ctx context.Context, userID, keepFamily bson.ObjectID, now time.Time) error
}

// OTPStore persists one-time codes (implemented by OTPRepository).
type OTPStore interface {
	Insert(ctx context.Context, o OTPRecord) error
	Latest(ctx context.Context, destination, purpose string) (OTPRecord, error)
	CountSince(ctx context.Context, destination string, since time.Time) (int64, error)
	IncrementAttempts(ctx context.Context, id bson.ObjectID) (OTPRecord, bool, error)
	Consume(ctx context.Context, id bson.ObjectID, now time.Time) (bool, error)
}

// Users is what auth needs from the user module.
type Users interface {
	GetByID(ctx context.Context, id bson.ObjectID) (user.User, error)
	FindByEmail(ctx context.Context, email string) (user.User, error)
	FindByIdentifier(ctx context.Context, identifier string) (user.User, error)
	CreatePending(ctx context.Context, a user.NewAccount) (user.User, error)
	ReplacePending(ctx context.Context, id bson.ObjectID, a user.NewAccount) (user.User, error)
	MarkEmailVerified(ctx context.Context, id bson.ObjectID) (user.User, error)
	SetPassword(ctx context.Context, id bson.ObjectID, hash string, verifyEmail bool) (user.User, error)
	RecordLogin(ctx context.Context, id bson.ObjectID) error
}

// Invitations previews and accepts invitations (implemented by invitation.Service).
type Invitations interface {
	Preview(ctx context.Context, token string) (invitation.Preview, error)
	Accept(ctx context.Context, in invitation.AcceptInput) (user.User, error)
}

// Hasher hashes and verifies passwords (implemented by password.Hasher).
type Hasher interface {
	Hash(ctx context.Context, pw string) (string, error)
	Verify(ctx context.Context, pw, encoded string) (ok, needsRehash bool, err error)
	VerifyDummy(ctx context.Context, pw string)
}

// Mailer sends auth emails (implemented by notification.Emailer).
type Mailer interface {
	SendVerifyOTP(ctx context.Context, to, name, code string, validFor time.Duration) error
	SendResetOTP(ctx context.Context, to, name, code string, validFor time.Duration) error
	SendAlreadyRegistered(ctx context.Context, to, name string) error
}

// Auditor records audit entries.
type Auditor interface {
	Record(ctx context.Context, e audit.Entry) error
}

// Config holds token lifetimes and OTP rules. DefaultConfig matches docs/AUTH_DESIGN.md.
type Config struct {
	AccessSecret         string
	PreviousAccessSecret string
	OTPSecret            string

	AccessTTL  time.Duration // access token lifetime
	RefreshTTL time.Duration // sliding refresh lifetime
	FamilyTTL  time.Duration // absolute lifetime of a session family
	// ReuseGrace is how long after rotation a replayed refresh token only
	// fails (two tabs refreshing at once) instead of revoking the family.
	ReuseGrace time.Duration

	OTPTTL         time.Duration
	OTPMaxAttempts int
	OTPCooldown    time.Duration
	OTPHourlyCap   int64 // codes per email per hour
	EmailTimeout   time.Duration
}

// DefaultConfig returns the documented defaults for the given secrets.
func DefaultConfig(accessSecret, previousAccessSecret, otpSecret string) Config {
	return Config{
		AccessSecret: accessSecret, PreviousAccessSecret: previousAccessSecret, OTPSecret: otpSecret,
		AccessTTL: 15 * time.Minute, RefreshTTL: 30 * 24 * time.Hour, FamilyTTL: 90 * 24 * time.Hour, ReuseGrace: 10 * time.Second,
		OTPTTL: 10 * time.Minute, OTPMaxAttempts: 5, OTPCooldown: 60 * time.Second, OTPHourlyCap: 5,
		EmailTimeout: 15 * time.Second,
	}
}

// Limits are the in-memory rate limits (docs/AUTH_DESIGN.md).
type Limits struct {
	LoginIP        *ratelimit.Limiter
	LoginLock      *ratelimit.Lockout
	RegisterIP     *ratelimit.Limiter
	OTPSendIP      *ratelimit.Limiter
	OTPVerifyIP    *ratelimit.Limiter
	ResendEmail    *ratelimit.Limiter // uniform resend cooldown for every address
	NoticeEmail    *ratelimit.Limiter // "already registered" emails per address
	InvitationIP   *ratelimit.Limiter
	RefreshIP      *ratelimit.Limiter
	ChangePassword *ratelimit.Limiter
}

// DefaultLimits returns the documented limits.
func DefaultLimits(opts ...ratelimit.Option) Limits {
	return Limits{
		LoginIP:        ratelimit.New(20, 15*time.Minute, opts...),
		LoginLock:      ratelimit.NewLockout(10, 15*time.Minute, 15*time.Minute, opts...),
		RegisterIP:     ratelimit.New(10, time.Hour, opts...),
		OTPSendIP:      ratelimit.New(20, time.Hour, opts...),
		OTPVerifyIP:    ratelimit.New(30, 15*time.Minute, opts...),
		ResendEmail:    ratelimit.New(1, 60*time.Second, opts...),
		NoticeEmail:    ratelimit.New(3, time.Hour, opts...),
		InvitationIP:   ratelimit.New(30, 15*time.Minute, opts...),
		RefreshIP:      ratelimit.New(60, time.Minute, opts...),
		ChangePassword: ratelimit.New(10, 15*time.Minute, opts...),
	}
}

// Deps are the service's collaborators.
type Deps struct {
	Config      Config
	Limits      Limits
	Sessions    SessionStore
	OTPs        OTPStore
	Users       Users
	Invitations Invitations
	Hasher      Hasher
	Mailer      Mailer
	Audit       Auditor
	Logger      *zap.Logger
	// Now overrides the clock (tests). Defaults to time.Now.
	Now func() time.Time
}

// Service implements the auth flows.
type Service struct {
	Deps
	tokens *TokenIssuer
	otp    otpHasher
}

// NewService creates the auth service.
func NewService(d Deps) *Service {
	if d.Now == nil {
		d.Now = time.Now
	}
	tokens := NewTokenIssuer(d.Config.AccessSecret, d.Config.PreviousAccessSecret, d.Config.AccessTTL)
	tokens.now = d.Now
	return &Service{Deps: d, tokens: tokens, otp: otpHasher{secret: []byte(d.Config.OTPSecret)}}
}

func (s *Service) now() time.Time { return s.Now().UTC().Truncate(time.Millisecond) }

// Session is the result of a successful sign-in or refresh.
type Session struct {
	AccessToken      string
	ExpiresIn        int64 // seconds
	RefreshToken     string
	RefreshExpiresAt time.Time
	User             user.User
}

// VerifyAccessToken validates a Bearer token (used by the middleware).
func (s *Service) VerifyAccessToken(token string) (authctx.Principal, error) {
	return s.tokens.Parse(token)
}

func ipKey(ctx context.Context, prefix string) string {
	return prefix + ":" + reqctx.From(ctx).IP
}

// passwordError turns a policy violation into a field validation error.
func passwordError(field string, err error) error {
	var pe *password.PolicyError
	if errors.As(err, &pe) {
		return validation.Field(field, pe.Rule, pe.Message)
	}
	return err
}

// ---- registration and email verification ----

// RegisterInput is a customer registration (decision D4).
type RegisterInput struct {
	Name     string
	Email    string
	Phone    string
	Password string
}

// Register creates (or refreshes) a pending account and emails a code. The
// outcome is the same for new and existing emails; see docs/AUTH_DESIGN.md.
func (s *Service) Register(ctx context.Context, in RegisterInput) error {
	if err := s.Limits.RegisterIP.Allow(ipKey(ctx, "register")); err != nil {
		return err
	}
	if err := s.Limits.OTPSendIP.Allow(ipKey(ctx, "otp-send")); err != nil {
		return err
	}
	if err := password.Validate(in.Password); err != nil {
		return passwordError("password", err)
	}
	if _, err := user.NormalizePhone(in.Phone); err != nil {
		return validation.Field("phone", "phone", "Enter a 10-digit mobile number or a number in +country format.")
	}
	// Always hash, so timing does not reveal whether the email exists.
	hash, err := s.Hasher.Hash(ctx, in.Password)
	if err != nil {
		return err
	}
	email := user.NormalizeEmail(in.Email)
	account := user.NewAccount{Name: in.Name, Email: email, Phone: in.Phone, PasswordHash: hash}

	existing, err := s.Users.FindByEmail(ctx, email)
	switch {
	case errors.Is(err, user.ErrNotFound):
		u, err := s.Users.CreatePending(ctx, account)
		if errors.Is(err, user.ErrEmailTaken) {
			return nil // registered concurrently; respond identically
		}
		if err != nil {
			return err
		}
		s.sendCode(ctx, u, PurposeVerifyEmail)
		return nil
	case err != nil:
		return err
	}

	switch existing.Status {
	case user.StatusPendingVerification:
		// Latest registrant wins, so nobody can squat an unverified address.
		u, err := s.Users.ReplacePending(ctx, existing.ID, account)
		if errors.Is(err, user.ErrNotFound) {
			return nil // verified in the meantime
		}
		if err != nil {
			return err
		}
		s.sendCode(ctx, u, PurposeVerifyEmail)
	case user.StatusActive:
		if s.Limits.NoticeEmail.Allow("notice:"+email) == nil {
			s.deliver(ctx, "already_registered", func(ctx context.Context) error {
				return s.Mailer.SendAlreadyRegistered(ctx, existing.Email, existing.Name)
			})
		}
	}
	return nil
}

// sendCode issues and emails a code, silently skipping it during the
// cooldown or over the hourly cap (callers respond identically either way).
func (s *Service) sendCode(ctx context.Context, u user.User, purpose string) {
	code, err := s.issueOTP(ctx, purpose, u.Email, u.ID)
	if err != nil {
		var cd *CooldownError
		if !errors.As(err, &cd) && !errors.Is(err, errOTPSendCap) {
			s.Logger.Error("otp issue failed", zap.String("purpose", purpose), zap.Error(err))
		}
		return
	}
	s.emailCode(ctx, u, purpose, code)
}

func (s *Service) emailCode(ctx context.Context, u user.User, purpose, code string) {
	s.deliver(ctx, purpose, func(ctx context.Context) error {
		if purpose == PurposeResetPassword {
			return s.Mailer.SendResetOTP(ctx, u.Email, u.Name, code, s.Config.OTPTTL)
		}
		return s.Mailer.SendVerifyOTP(ctx, u.Email, u.Name, code, s.Config.OTPTTL)
	})
}

// deliver sends an email after the database work, detached from client
// cancellation. Failures are logged without the content; the user can resend.
func (s *Service) deliver(ctx context.Context, kind string, send func(context.Context) error) {
	ctx, cancel := context.WithTimeout(context.WithoutCancel(ctx), s.Config.EmailTimeout)
	defer cancel()
	if err := send(ctx); err != nil {
		s.Logger.Error("email delivery failed", zap.String("kind", kind), zap.String("requestId", reqctx.From(ctx).RequestID), zap.Error(err))
	}
}

// issueOTP enforces the cooldown and hourly cap, then stores a new code.
func (s *Service) issueOTP(ctx context.Context, purpose, email string, userID bson.ObjectID) (string, error) {
	now := s.now()
	latest, err := s.OTPs.Latest(ctx, email, purpose)
	switch {
	case err == nil:
		if wait := latest.CreatedAt.Add(s.Config.OTPCooldown).Sub(now); wait > 0 {
			return "", &CooldownError{RetryAfter: wait}
		}
	case !errors.Is(err, errNotFound):
		return "", err
	}
	sent, err := s.OTPs.CountSince(ctx, email, now.Add(-time.Hour))
	if err != nil {
		return "", err
	}
	if sent >= s.Config.OTPHourlyCap {
		return "", errOTPSendCap
	}

	code, err := newCode()
	if err != nil {
		return "", err
	}
	uid := userID
	rec := OTPRecord{
		ID: bson.NewObjectID(), Purpose: purpose, Destination: email, UserID: &uid,
		CodeHash: s.otp.hash(purpose, email, code), ExpiresAt: now.Add(s.Config.OTPTTL),
		MaxAttempts: s.Config.OTPMaxAttempts, CreatedAt: now,
	}
	if err := s.OTPs.Insert(ctx, rec); err != nil {
		return "", err
	}
	return code, nil
}

// checkOTP verifies and consumes the newest code for the email and purpose.
func (s *Service) checkOTP(ctx context.Context, purpose, email, code string) error {
	if !validCodeFormat(code) {
		return fmt.Errorf("%w: %w", ErrOTPInvalid, errInvalidCode)
	}
	rec, err := s.OTPs.Latest(ctx, email, purpose)
	if errors.Is(err, errNotFound) {
		return ErrOTPInvalid
	}
	if err != nil {
		return err
	}
	now := s.now()
	switch {
	case rec.ConsumedAt != nil:
		return ErrOTPInvalid
	case !now.Before(rec.ExpiresAt):
		return ErrOTPExpired
	case rec.Attempts >= rec.MaxAttempts:
		return ErrOTPAttemptsExceeded
	}

	updated, ok, err := s.OTPs.IncrementAttempts(ctx, rec.ID)
	if err != nil {
		return err
	}
	if !ok {
		return ErrOTPAttemptsExceeded
	}
	if !s.otp.matches(purpose, email, code, rec.CodeHash) {
		if updated.Attempts >= updated.MaxAttempts {
			return ErrOTPAttemptsExceeded
		}
		return ErrOTPInvalid
	}
	consumed, err := s.OTPs.Consume(ctx, rec.ID, now)
	if err != nil {
		return err
	}
	if !consumed {
		return ErrOTPInvalid
	}
	return nil
}

// VerifyEmail checks a verify_email code, activates the account and signs in.
func (s *Service) VerifyEmail(ctx context.Context, email, code string) (Session, error) {
	if err := s.Limits.OTPVerifyIP.Allow(ipKey(ctx, "otp-verify")); err != nil {
		return Session{}, err
	}
	email = user.NormalizeEmail(email)
	if err := s.checkOTP(ctx, PurposeVerifyEmail, email, code); err != nil {
		return Session{}, err
	}
	u, err := s.Users.FindByEmail(ctx, email)
	if errors.Is(err, user.ErrNotFound) {
		return Session{}, ErrOTPInvalid
	}
	if err != nil {
		return Session{}, err
	}
	if u.Status == user.StatusDisabled {
		return Session{}, ErrAccountDisabled
	}
	u, err = s.Users.MarkEmailVerified(ctx, u.ID)
	if err != nil {
		return Session{}, err
	}
	return s.startSession(ctx, u)
}

// ResendOTP sends a new code. The response does not reveal whether the
// account exists; the cooldown applies to every address.
func (s *Service) ResendOTP(ctx context.Context, email, purpose string) error {
	if err := s.Limits.OTPSendIP.Allow(ipKey(ctx, "otp-send")); err != nil {
		return err
	}
	email = user.NormalizeEmail(email)
	var ex *ratelimit.ExceededError
	if err := s.Limits.ResendEmail.Allow("resend:" + purpose + ":" + email); errors.As(err, &ex) {
		return &CooldownError{RetryAfter: ex.RetryAfter}
	}

	u, err := s.Users.FindByEmail(ctx, email)
	if errors.Is(err, user.ErrNotFound) {
		return nil
	}
	if err != nil {
		return err
	}
	eligible := (purpose == PurposeVerifyEmail && u.Status == user.StatusPendingVerification) ||
		(purpose == PurposeResetPassword && u.Status != user.StatusDisabled)
	if !eligible {
		return nil
	}
	code, err := s.issueOTP(ctx, purpose, u.Email, u.ID)
	var cd *CooldownError
	switch {
	case errors.As(err, &cd):
		return cd
	case errors.Is(err, errOTPSendCap):
		return nil
	case err != nil:
		return err
	}
	s.emailCode(ctx, u, purpose, code)
	return nil
}

// ---- login, refresh, logout ----

// Login signs in with an email or phone and a password (decision D3).
func (s *Service) Login(ctx context.Context, identifier, pw string) (Session, error) {
	if err := s.Limits.LoginIP.Allow(ipKey(ctx, "login")); err != nil {
		return Session{}, err
	}
	_, key, ok := user.NormalizeIdentifier(identifier)
	if !ok {
		key = strings.ToLower(strings.TrimSpace(identifier))
	}
	lockKey := "login:" + key
	if err := s.Limits.LoginLock.Check(lockKey); err != nil {
		return Session{}, err
	}

	u, err := s.Users.FindByIdentifier(ctx, identifier)
	if err != nil && !errors.Is(err, user.ErrNotFound) {
		return Session{}, err
	}
	if errors.Is(err, user.ErrNotFound) {
		s.Hasher.VerifyDummy(ctx, pw)
		s.loginFailed(ctx, lockKey, nil)
		return Session{}, ErrInvalidCredentials
	}
	match, rehash, err := s.Hasher.Verify(ctx, pw, u.PasswordHash)
	if err != nil {
		return Session{}, err
	}
	if !match {
		s.loginFailed(ctx, lockKey, &u)
		return Session{}, ErrInvalidCredentials
	}
	s.Limits.LoginLock.Reset(lockKey)

	switch u.Status {
	case user.StatusPendingVerification:
		return Session{}, ErrEmailNotVerified
	case user.StatusDisabled:
		return Session{}, ErrAccountDisabled
	}
	if rehash {
		if h, err := s.Hasher.Hash(ctx, pw); err == nil {
			if _, err := s.Users.SetPassword(ctx, u.ID, h, false); err != nil {
				s.Logger.Warn("password rehash failed", zap.Error(err))
			}
		}
	}
	if err := s.Users.RecordLogin(ctx, u.ID); err != nil {
		s.Logger.Warn("record login failed", zap.Error(err))
	}
	return s.startSession(ctx, u)
}

func (s *Service) loginFailed(ctx context.Context, lockKey string, u *user.User) {
	if !s.Limits.LoginLock.Fail(lockKey) {
		return
	}
	e := audit.Entry{Action: audit.ActionLoginLocked, Summary: map[string]any{"reason": "too_many_failed_logins"}}
	if u != nil {
		e.Actor = &audit.Actor{UserID: u.ID, PlatformRole: u.PlatformRole}
		e.Entity = &audit.Entity{Type: "user", ID: u.ID}
	}
	_ = s.Audit.Record(ctx, e)
}

// startSession creates a new session family and signs the user in.
func (s *Service) startSession(ctx context.Context, u user.User) (Session, error) {
	now := s.now()
	return s.createSession(ctx, u, bson.NewObjectID(), bson.NewObjectID(), now.Add(s.Config.FamilyTTL))
}

// createSession stores a refresh record in the family and issues tokens.
func (s *Service) createSession(ctx context.Context, u user.User, id, familyID bson.ObjectID, familyExpiresAt time.Time) (Session, error) {
	token, err := newRefreshToken()
	if err != nil {
		return Session{}, err
	}
	now := s.now()
	expires := now.Add(s.Config.RefreshTTL)
	if familyExpiresAt.Before(expires) {
		expires = familyExpiresAt
	}
	meta := reqctx.From(ctx)
	rec := SessionRecord{
		ID: id, UserID: u.ID, FamilyID: familyID, TokenHash: hashRefreshToken(token),
		ExpiresAt: expires, FamilyExpiresAt: familyExpiresAt,
		Client: meta.Client, UserAgent: meta.UserAgent, IP: meta.IP, CreatedAt: now, LastUsedAt: now,
	}
	if err := s.Sessions.Insert(ctx, rec); err != nil {
		return Session{}, err
	}
	access, err := s.tokens.Issue(u.ID, familyID, u.PlatformRole)
	if err != nil {
		return Session{}, err
	}
	return Session{
		AccessToken: access, ExpiresIn: int64(s.Config.AccessTTL.Seconds()),
		RefreshToken: token, RefreshExpiresAt: expires, User: u,
	}, nil
}

// Refresh rotates a refresh token. Replaying a rotated token after the grace
// period revokes the whole family (theft detection).
func (s *Service) Refresh(ctx context.Context, token string) (Session, error) {
	if err := s.Limits.RefreshIP.Allow(ipKey(ctx, "refresh")); err != nil {
		return Session{}, err
	}
	if token == "" {
		return Session{}, ErrUnauthorized
	}
	rec, err := s.Sessions.FindByTokenHash(ctx, hashRefreshToken(token))
	if errors.Is(err, errNotFound) {
		return Session{}, ErrUnauthorized
	}
	if err != nil {
		return Session{}, err
	}
	now := s.now()
	switch {
	case rec.RevokedAt != nil:
		return Session{}, ErrUnauthorized
	case rec.ReplacedBy != nil:
		if rec.ReplacedAt != nil && now.Sub(*rec.ReplacedAt) <= s.Config.ReuseGrace {
			return Session{}, ErrUnauthorized
		}
		s.reuseDetected(ctx, rec, now)
		return Session{}, ErrUnauthorized
	case !now.Before(rec.ExpiresAt), !now.Before(rec.FamilyExpiresAt):
		return Session{}, ErrUnauthorized
	}

	u, err := s.Users.GetByID(ctx, rec.UserID)
	if err != nil || u.Status != user.StatusActive {
		if revokeErr := s.Sessions.RevokeFamily(ctx, rec.FamilyID, now); revokeErr != nil {
			return Session{}, revokeErr
		}
		if err != nil && !errors.Is(err, user.ErrNotFound) {
			return Session{}, err
		}
		return Session{}, ErrUnauthorized
	}

	newID := bson.NewObjectID()
	rotated, err := s.Sessions.MarkReplaced(ctx, rec.ID, newID, now)
	if err != nil {
		return Session{}, err
	}
	if !rotated {
		return Session{}, ErrUnauthorized // a concurrent refresh won
	}
	return s.createSession(ctx, u, newID, rec.FamilyID, rec.FamilyExpiresAt)
}

func (s *Service) reuseDetected(ctx context.Context, rec SessionRecord, now time.Time) {
	if err := s.Sessions.RevokeFamily(ctx, rec.FamilyID, now); err != nil {
		s.Logger.Error("revoke family after reuse failed", zap.Error(err))
	}
	_ = s.Audit.Record(ctx, audit.Entry{
		Actor:   &audit.Actor{UserID: rec.UserID},
		Action:  audit.ActionRefreshReuseDetected,
		Entity:  &audit.Entity{Type: "session_family", ID: rec.FamilyID},
		Summary: map[string]any{"client": rec.Client},
	})
}

// Logout revokes the refresh token's session family. Unknown tokens are ignored.
func (s *Service) Logout(ctx context.Context, token string) error {
	if token == "" {
		return nil
	}
	rec, err := s.Sessions.FindByTokenHash(ctx, hashRefreshToken(token))
	if errors.Is(err, errNotFound) {
		return nil
	}
	if err != nil {
		return err
	}
	return s.Sessions.RevokeFamily(ctx, rec.FamilyID, s.now())
}

// LogoutAll revokes every session of the user.
func (s *Service) LogoutAll(ctx context.Context, userID bson.ObjectID) error {
	return s.Sessions.RevokeAllForUser(ctx, userID, s.now())
}

// ---- passwords ----

// ForgotPassword emails a reset code if the account exists and is not
// disabled. It always succeeds from the caller's point of view.
func (s *Service) ForgotPassword(ctx context.Context, email string) error {
	if err := s.Limits.OTPSendIP.Allow(ipKey(ctx, "otp-send")); err != nil {
		return err
	}
	u, err := s.Users.FindByEmail(ctx, email)
	if errors.Is(err, user.ErrNotFound) {
		return nil
	}
	if err != nil {
		return err
	}
	if u.Status != user.StatusDisabled {
		s.sendCode(ctx, u, PurposeResetPassword)
	}
	return nil
}

// ResetPassword sets a new password with a reset code, verifies the email
// and revokes every session.
func (s *Service) ResetPassword(ctx context.Context, email, code, newPassword string) error {
	if err := s.Limits.OTPVerifyIP.Allow(ipKey(ctx, "otp-verify")); err != nil {
		return err
	}
	// Check the policy first so a weak password doesn't burn the code.
	if err := password.Validate(newPassword); err != nil {
		return passwordError("newPassword", err)
	}
	email = user.NormalizeEmail(email)
	if err := s.checkOTP(ctx, PurposeResetPassword, email, code); err != nil {
		return err
	}
	u, err := s.Users.FindByEmail(ctx, email)
	if errors.Is(err, user.ErrNotFound) {
		return ErrOTPInvalid
	}
	if err != nil {
		return err
	}
	if u.Status == user.StatusDisabled {
		return ErrOTPInvalid
	}
	hash, err := s.Hasher.Hash(ctx, newPassword)
	if err != nil {
		return err
	}
	if _, err := s.Users.SetPassword(ctx, u.ID, hash, true); err != nil {
		return err
	}
	if err := s.Sessions.RevokeAllForUser(ctx, u.ID, s.now()); err != nil {
		return err
	}
	_ = s.Audit.Record(ctx, audit.Entry{
		Actor: &audit.Actor{UserID: u.ID, PlatformRole: u.PlatformRole}, Action: audit.ActionPasswordReset,
		Entity: &audit.Entity{Type: "user", ID: u.ID},
	})
	return nil
}

// ChangePassword replaces the password after checking the current one and
// revokes every other session.
func (s *Service) ChangePassword(ctx context.Context, p authctx.Principal, current, newPassword string) error {
	if err := s.Limits.ChangePassword.Allow("change-password:" + p.UserID.Hex()); err != nil {
		return err
	}
	u, err := s.Users.GetByID(ctx, p.UserID)
	if errors.Is(err, user.ErrNotFound) {
		return ErrUnauthorized
	}
	if err != nil {
		return err
	}
	ok, _, err := s.Hasher.Verify(ctx, current, u.PasswordHash)
	if err != nil {
		return err
	}
	if !ok {
		return ErrCurrentPasswordInvalid
	}
	if err := password.Validate(newPassword); err != nil {
		return passwordError("newPassword", err)
	}
	hash, err := s.Hasher.Hash(ctx, newPassword)
	if err != nil {
		return err
	}
	if _, err := s.Users.SetPassword(ctx, u.ID, hash, false); err != nil {
		return err
	}
	if err := s.Sessions.RevokeAllForUserExcept(ctx, u.ID, p.SessionID, s.now()); err != nil {
		return err
	}
	_ = s.Audit.Record(ctx, audit.Entry{
		Actor: &audit.Actor{UserID: u.ID, PlatformRole: u.PlatformRole}, Action: audit.ActionPasswordChanged,
		Entity: &audit.Entity{Type: "user", ID: u.ID},
	})
	return nil
}

// ---- invitations ----

// PreviewInvitation describes an open invitation.
func (s *Service) PreviewInvitation(ctx context.Context, token string) (invitation.Preview, error) {
	if err := s.Limits.InvitationIP.Allow(ipKey(ctx, "invitation")); err != nil {
		return invitation.Preview{}, err
	}
	return s.Invitations.Preview(ctx, token)
}

// AcceptInvitation accepts an invitation and signs the user in. When the
// invited email already has a verified account and the caller is not
// signed in as that account, its password is checked with the same rate
// limit and lockout as login.
func (s *Service) AcceptInvitation(ctx context.Context, in invitation.AcceptInput) (Session, error) {
	if err := s.Limits.InvitationIP.Allow(ipKey(ctx, "invitation")); err != nil {
		return Session{}, err
	}
	preview, err := s.Invitations.Preview(ctx, in.Token)
	if err != nil {
		return Session{}, err
	}
	if !in.ActorUserID.IsZero() {
		actor, err := s.Users.GetByID(ctx, in.ActorUserID)
		if err != nil || actor.Email != preview.Email {
			in.ActorUserID = bson.ObjectID{} // signed in as someone else: fall back to the password
		}
	}

	lockKey := ""
	if preview.UserExists && in.ActorUserID.IsZero() {
		if err := s.Limits.LoginIP.Allow(ipKey(ctx, "login")); err != nil {
			return Session{}, err
		}
		lockKey = "login:" + preview.Email
		if err := s.Limits.LoginLock.Check(lockKey); err != nil {
			return Session{}, err
		}
	}

	u, err := s.Invitations.Accept(ctx, in)
	if errors.Is(err, invitation.ErrInvalidCredentials) {
		s.loginFailed(ctx, lockKey, nil)
		return Session{}, ErrInvalidCredentials
	}
	if err != nil {
		return Session{}, err
	}
	if lockKey != "" {
		s.Limits.LoginLock.Reset(lockKey)
	}
	return s.startSession(ctx, u)
}
