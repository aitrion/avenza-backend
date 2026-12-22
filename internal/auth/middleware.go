package auth

import (
	"strings"

	"github.com/gofiber/fiber/v3"

	"github.com/mr-keshavraj/avenza-backend/internal/platform/authctx"
	"github.com/mr-keshavraj/avenza-backend/internal/platform/httpx"
)

// TokenVerifier validates access tokens (implemented by Service).
type TokenVerifier interface {
	VerifyAccessToken(token string) (authctx.Principal, error)
}

// Middleware holds the authentication middleware.
type Middleware struct {
	verifier TokenVerifier
}

// NewMiddleware creates the authentication middleware.
func NewMiddleware(v TokenVerifier) *Middleware {
	return &Middleware{verifier: v}
}

// Authenticate requires a valid Bearer access token and stores the principal
// in the request context. It is stateless: a disabled user's token works
// until it expires (at most 15 minutes); refresh fails immediately.
func (m *Middleware) Authenticate(c fiber.Ctx) error {
	scheme, token, ok := strings.Cut(c.Get(fiber.HeaderAuthorization), " ")
	if !ok || !strings.EqualFold(scheme, "Bearer") || strings.TrimSpace(token) == "" {
		return httpx.Unauthorized("Authentication is required.")
	}
	p, err := m.verifier.VerifyAccessToken(strings.TrimSpace(token))
	if err != nil {
		return httpx.Unauthorized("The access token is invalid or has expired.")
	}
	c.SetContext(authctx.WithPrincipal(c.Context(), p))
	return c.Next()
}

// RequirePlatformRole allows only principals with the given platform role
// (403 forbidden otherwise). Mount it after Authenticate.
func RequirePlatformRole(role string) fiber.Handler {
	return func(c fiber.Ctx) error {
		p, ok := authctx.PrincipalFrom(c.Context())
		if !ok {
			return httpx.Unauthorized("Authentication is required.")
		}
		if p.PlatformRole != role {
			return httpx.Forbidden("You do not have permission to perform this action.")
		}
		return c.Next()
	}
}
