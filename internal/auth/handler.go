package auth

import (
	"encoding/json"
	"errors"
	"net/http"
	"strings"
	"time"

	"github.com/gofiber/fiber/v3"

	"github.com/mr-keshavraj/avenza-backend/internal/invitation"
	"github.com/mr-keshavraj/avenza-backend/internal/membership"
	"github.com/mr-keshavraj/avenza-backend/internal/platform/authctx"
	"github.com/mr-keshavraj/avenza-backend/internal/platform/httpx"
	"github.com/mr-keshavraj/avenza-backend/internal/platform/reqctx"
	"github.com/mr-keshavraj/avenza-backend/internal/user"
)

// Refresh cookie and CSRF header (docs/AUTH_DESIGN.md).
const (
	RefreshCookieName = "avenza_rt"
	CSRFHeader        = "X-Requested-With"
	CSRFHeaderValue   = "avenza-web"
)

// Domain error codes.
//
//nolint:gosec // G101: these are error code names, not credentials
const (
	CodeInvalidCredentials  = "invalid_credentials"
	CodeEmailNotVerified    = "email_not_verified"
	CodeAccountDisabled     = "account_disabled"
	CodeOTPInvalid          = "otp_invalid"
	CodeOTPExpired          = "otp_expired"
	CodeOTPAttemptsExceeded = "otp_attempts_exceeded"
	CodeOTPResendCooldown   = "otp_resend_cooldown"
	CodeInvitationExpired   = "invitation_expired"
)

// HandlerConfig configures the refresh cookie.
type HandlerConfig struct {
	CookiePath   string // e.g. /api/v1/auth
	CookieSecure bool
}

// Handler serves /auth.
type Handler struct {
	svc       *Service
	validator *httpx.Validator
	authn     fiber.Handler
	cfg       HandlerConfig
}

// NewHandler creates the auth handler. authn is the authentication middleware.
func NewHandler(svc *Service, v *httpx.Validator, authn fiber.Handler, cfg HandlerConfig) *Handler {
	return &Handler{svc: svc, validator: v, authn: authn, cfg: cfg}
}

// RegisterRoutes mounts the /auth routes.
func (h *Handler) RegisterRoutes(r fiber.Router) {
	g := r.Group("/auth")
	g.Post("/register", h.register)
	g.Post("/verify-email", h.verifyEmail)
	g.Post("/resend-otp", h.resendOTP)
	g.Post("/login", h.login)
	g.Post("/refresh", h.refresh)
	g.Post("/logout", h.logout)
	g.Post("/logout-all", h.authn, h.logoutAll)
	g.Post("/forgot-password", h.forgotPassword)
	g.Post("/reset-password", h.resetPassword)
	g.Post("/change-password", h.authn, h.changePassword)
	g.Get("/invitations/:token", h.previewInvitation)
	g.Post("/invitations/accept", h.acceptInvitation)
}

// ---- DTOs ----

type registerRequest struct {
	Name     string `json:"name" validate:"required,max=100"`
	Email    string `json:"email" validate:"required,email,max=254"`
	Phone    string `json:"phone" validate:"required,max=20"`
	Password string `json:"password" validate:"required,max=128"`
}

func (r *registerRequest) Normalize() {
	r.Name = strings.TrimSpace(r.Name)
	r.Email = user.NormalizeEmail(r.Email)
	r.Phone = strings.TrimSpace(r.Phone)
}

type verifyEmailRequest struct {
	Email string `json:"email" validate:"required,email,max=254"`
	Code  string `json:"code" validate:"required,len=6,numeric"`
}

func (r *verifyEmailRequest) Normalize() {
	r.Email = user.NormalizeEmail(r.Email)
	r.Code = strings.TrimSpace(r.Code)
}

type resendOTPRequest struct {
	Email   string `json:"email" validate:"required,email,max=254"`
	Purpose string `json:"purpose" validate:"required,oneof=verify_email reset_password"`
}

func (r *resendOTPRequest) Normalize() { r.Email = user.NormalizeEmail(r.Email) }

type loginRequest struct {
	Identifier string `json:"identifier" validate:"required,max=254"`
	Password   string `json:"password" validate:"required,max=128"`
}

func (r *loginRequest) Normalize() { r.Identifier = strings.TrimSpace(r.Identifier) }

type emailRequest struct {
	Email string `json:"email" validate:"required,email,max=254"`
}

func (r *emailRequest) Normalize() { r.Email = user.NormalizeEmail(r.Email) }

type resetPasswordRequest struct {
	Email       string `json:"email" validate:"required,email,max=254"`
	Code        string `json:"code" validate:"required,len=6,numeric"`
	NewPassword string `json:"newPassword" validate:"required,max=128"`
}

func (r *resetPasswordRequest) Normalize() {
	r.Email = user.NormalizeEmail(r.Email)
	r.Code = strings.TrimSpace(r.Code)
}

type changePasswordRequest struct {
	CurrentPassword string `json:"currentPassword" validate:"required,max=128"`
	NewPassword     string `json:"newPassword" validate:"required,max=128"`
}

type acceptInvitationRequest struct {
	Token    string `json:"token" validate:"required,max=128"`
	Name     string `json:"name" validate:"omitempty,max=100"`
	Phone    string `json:"phone" validate:"omitempty,max=20"`
	Password string `json:"password" validate:"omitempty,max=128"`
}

func (r *acceptInvitationRequest) Normalize() {
	r.Token = strings.TrimSpace(r.Token)
	r.Name = strings.TrimSpace(r.Name)
	r.Phone = strings.TrimSpace(r.Phone)
}

type refreshRequest struct {
	RefreshToken string `json:"refreshToken"`
}

type sessionResponse struct {
	AccessToken  string    `json:"accessToken"`
	ExpiresIn    int64     `json:"expiresIn"`
	User         user.View `json:"user"`
	RefreshToken string    `json:"refreshToken,omitempty"`
}

type otpSentResponse struct {
	OTPSent bool `json:"otpSent"`
}

type invitationPreviewResponse struct {
	Email      string          `json:"email"`
	ShopName   string          `json:"shopName"`
	Role       membership.Role `json:"role"`
	UserExists bool            `json:"userExists"`
	Name       string          `json:"name,omitempty"`
}

// ---- handlers ----

func (h *Handler) register(c fiber.Ctx) error {
	var req registerRequest
	if err := h.validator.BindJSON(c, &req); err != nil {
		return err
	}
	err := h.svc.Register(c.Context(), RegisterInput(req))
	if err != nil {
		return mapError(err)
	}
	return httpx.JSON(c, http.StatusAccepted, otpSentResponse{OTPSent: true}, nil)
}

func (h *Handler) verifyEmail(c fiber.Ctx) error {
	var req verifyEmailRequest
	if err := h.validator.BindJSON(c, &req); err != nil {
		return err
	}
	sess, err := h.svc.VerifyEmail(c.Context(), req.Email, req.Code)
	if err != nil {
		return mapError(err)
	}
	return h.writeSession(c, sess, h.isMobile(c))
}

func (h *Handler) resendOTP(c fiber.Ctx) error {
	var req resendOTPRequest
	if err := h.validator.BindJSON(c, &req); err != nil {
		return err
	}
	if err := h.svc.ResendOTP(c.Context(), req.Email, req.Purpose); err != nil {
		return mapError(err)
	}
	return httpx.JSON(c, http.StatusAccepted, otpSentResponse{OTPSent: true}, nil)
}

func (h *Handler) login(c fiber.Ctx) error {
	var req loginRequest
	if err := h.validator.BindJSON(c, &req); err != nil {
		return err
	}
	sess, err := h.svc.Login(c.Context(), req.Identifier, req.Password)
	if err != nil {
		return mapError(err)
	}
	return h.writeSession(c, sess, h.isMobile(c))
}

func (h *Handler) refresh(c fiber.Ctx) error {
	token, fromBody, err := h.readRefreshToken(c, true)
	if err != nil {
		return err
	}
	if token == "" {
		return httpx.Unauthorized("Your session has expired. Please sign in again.")
	}
	sess, err := h.svc.Refresh(c.Context(), token)
	if err != nil {
		if !fromBody && errors.Is(err, ErrUnauthorized) {
			h.clearCookie(c)
		}
		return mapError(err)
	}
	return h.writeSession(c, sess, fromBody || h.isMobile(c))
}

func (h *Handler) logout(c fiber.Ctx) error {
	token, _, err := h.readRefreshToken(c, false)
	if err != nil {
		return err
	}
	if err := h.svc.Logout(c.Context(), token); err != nil {
		return err
	}
	h.clearCookie(c)
	return httpx.NoContent(c)
}

func (h *Handler) logoutAll(c fiber.Ctx) error {
	p, _ := authctx.PrincipalFrom(c.Context())
	if err := h.svc.LogoutAll(c.Context(), p.UserID); err != nil {
		return err
	}
	h.clearCookie(c)
	return httpx.NoContent(c)
}

func (h *Handler) forgotPassword(c fiber.Ctx) error {
	var req emailRequest
	if err := h.validator.BindJSON(c, &req); err != nil {
		return err
	}
	if err := h.svc.ForgotPassword(c.Context(), req.Email); err != nil {
		return mapError(err)
	}
	return httpx.JSON(c, http.StatusAccepted, otpSentResponse{OTPSent: true}, nil)
}

func (h *Handler) resetPassword(c fiber.Ctx) error {
	var req resetPasswordRequest
	if err := h.validator.BindJSON(c, &req); err != nil {
		return err
	}
	if err := h.svc.ResetPassword(c.Context(), req.Email, req.Code, req.NewPassword); err != nil {
		return mapError(err)
	}
	h.clearCookie(c)
	return httpx.NoContent(c)
}

func (h *Handler) changePassword(c fiber.Ctx) error {
	var req changePasswordRequest
	if err := h.validator.BindJSON(c, &req); err != nil {
		return err
	}
	p, _ := authctx.PrincipalFrom(c.Context())
	if err := h.svc.ChangePassword(c.Context(), p, req.CurrentPassword, req.NewPassword); err != nil {
		return mapError(err)
	}
	return httpx.NoContent(c)
}

func (h *Handler) previewInvitation(c fiber.Ctx) error {
	p, err := h.svc.PreviewInvitation(c.Context(), c.Params("token"))
	if err != nil {
		return mapError(err)
	}
	return httpx.OK(c, invitationPreviewResponse{
		Email: p.Email, ShopName: p.ShopName, Role: p.Role, UserExists: p.UserExists, Name: p.Name,
	})
}

func (h *Handler) acceptInvitation(c fiber.Ctx) error {
	var req acceptInvitationRequest
	if err := h.validator.BindJSON(c, &req); err != nil {
		return err
	}
	in := invitation.AcceptInput{Token: req.Token, Name: req.Name, Phone: req.Phone, Password: req.Password}
	// Optional Bearer: a signed-in user accepting an invite for their own
	// email needs no password. An invalid token is ignored (password required).
	if scheme, tok, ok := strings.Cut(c.Get(fiber.HeaderAuthorization), " "); ok && strings.EqualFold(scheme, "Bearer") {
		if p, err := h.svc.VerifyAccessToken(strings.TrimSpace(tok)); err == nil {
			in.ActorUserID = p.UserID
		}
	}
	sess, err := h.svc.AcceptInvitation(c.Context(), in)
	if err != nil {
		return mapError(err)
	}
	return h.writeSession(c, sess, h.isMobile(c))
}

// ---- session transport ----

func (h *Handler) isMobile(c fiber.Ctx) bool {
	return reqctx.From(c.Context()).Client == reqctx.ClientMobile
}

// writeSession returns the session. Mobile clients (or a refresh made with a
// body token) get the refresh token in the body; others get the cookie.
func (h *Handler) writeSession(c fiber.Ctx, s Session, tokenInBody bool) error {
	resp := sessionResponse{AccessToken: s.AccessToken, ExpiresIn: s.ExpiresIn, User: user.ToView(s.User)}
	if tokenInBody {
		resp.RefreshToken = s.RefreshToken
	} else {
		h.setCookie(c, s.RefreshToken, s.RefreshExpiresAt)
	}
	c.Set(fiber.HeaderCacheControl, "no-store")
	return httpx.OK(c, resp)
}

// readRefreshToken takes the token from a JSON body {refreshToken} or, for
// web clients, from the cookie. With requireCSRF, a cookie token is only
// accepted with the X-Requested-With: avenza-web header.
func (h *Handler) readRefreshToken(c fiber.Ctx, requireCSRF bool) (token string, fromBody bool, err error) {
	if body := c.Body(); len(strings.TrimSpace(string(body))) > 0 {
		var req refreshRequest
		if err := json.Unmarshal(body, &req); err != nil {
			return "", false, httpx.BadRequest("The request body is not valid JSON.")
		}
		if req.RefreshToken != "" {
			return req.RefreshToken, true, nil
		}
	}
	token = c.Cookies(RefreshCookieName)
	if token == "" {
		return "", false, nil
	}
	if requireCSRF && c.Get(CSRFHeader) != CSRFHeaderValue {
		return "", false, httpx.Unauthorized("Missing the X-Requested-With: avenza-web header.")
	}
	return token, false, nil
}

func (h *Handler) setCookie(c fiber.Ctx, value string, expires time.Time) {
	c.Cookie(&fiber.Cookie{
		Name:     RefreshCookieName,
		Value:    value,
		Path:     h.cfg.CookiePath,
		Expires:  expires,
		MaxAge:   max(1, int(time.Until(expires).Seconds())),
		Secure:   h.cfg.CookieSecure,
		HTTPOnly: true,
		SameSite: fiber.CookieSameSiteLaxMode,
	})
}

func (h *Handler) clearCookie(c fiber.Ctx) {
	c.Cookie(&fiber.Cookie{
		Name:     RefreshCookieName,
		Value:    "",
		Path:     h.cfg.CookiePath,
		Expires:  time.Unix(0, 0),
		MaxAge:   -1,
		Secure:   h.cfg.CookieSecure,
		HTTPOnly: true,
		SameSite: fiber.CookieSameSiteLaxMode,
	})
}

// mapError maps service errors to API errors. Unknown errors (and
// validation and rate-limit errors) pass through to the central handler.
func mapError(err error) error {
	var cd *CooldownError
	switch {
	case errors.As(err, &cd):
		return httpx.TooManyRequests(CodeOTPResendCooldown, "Please wait before requesting another code.", cd.RetryAfter)
	case errors.Is(err, ErrInvalidCredentials):
		return httpx.NewError(http.StatusUnauthorized, CodeInvalidCredentials, "The email, phone number or password is incorrect.")
	case errors.Is(err, ErrCurrentPasswordInvalid):
		return httpx.NewError(http.StatusBadRequest, CodeInvalidCredentials, "Your current password is incorrect.")
	case errors.Is(err, ErrEmailNotVerified):
		return httpx.NewError(http.StatusForbidden, CodeEmailNotVerified, "Verify your email address before signing in.")
	case errors.Is(err, ErrAccountDisabled), errors.Is(err, invitation.ErrAccountDisabled):
		return httpx.NewError(http.StatusForbidden, CodeAccountDisabled, "This account has been disabled. Contact AVENZA support.")
	case errors.Is(err, ErrOTPInvalid):
		return httpx.NewError(http.StatusBadRequest, CodeOTPInvalid, "The code is incorrect.")
	case errors.Is(err, ErrOTPExpired):
		return httpx.NewError(http.StatusBadRequest, CodeOTPExpired, "The code has expired. Request a new one.")
	case errors.Is(err, ErrOTPAttemptsExceeded):
		return httpx.NewError(http.StatusBadRequest, CodeOTPAttemptsExceeded, "Too many incorrect attempts. Request a new code.")
	case errors.Is(err, ErrUnauthorized):
		return httpx.Unauthorized("Your session has expired. Please sign in again.")
	case errors.Is(err, user.ErrPhoneTaken):
		return user.PhoneTakenError()
	case errors.Is(err, invitation.ErrNotFound):
		return httpx.NotFound("This invitation link is invalid or has already been used.")
	case errors.Is(err, membership.ErrDuplicate):
		return httpx.Conflict(httpx.CodeConflict, "You are already a member of this shop.")
	case errors.Is(err, invitation.ErrExpired):
		return httpx.NewError(http.StatusBadRequest, CodeInvitationExpired, "This invitation has expired. Ask for a new one.")
	}
	return err
}
