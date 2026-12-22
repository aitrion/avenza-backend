package membership

import (
	"github.com/gofiber/fiber/v3"

	"github.com/mr-keshavraj/avenza-backend/internal/platform/authctx"
	"github.com/mr-keshavraj/avenza-backend/internal/platform/httpx"
)

// Handler serves /me/memberships.
type Handler struct {
	svc   *Service
	authn fiber.Handler
}

// NewHandler creates the memberships handler. authn is the authentication middleware.
func NewHandler(svc *Service, authn fiber.Handler) *Handler {
	return &Handler{svc: svc, authn: authn}
}

// RegisterRoutes mounts GET /me/memberships.
func (h *Handler) RegisterRoutes(r fiber.Router) {
	r.Get("/me/memberships", h.authn, h.list)
}

func (h *Handler) list(c fiber.Ctx) error {
	p, _ := authctx.PrincipalFrom(c.Context())
	views, err := h.svc.ListForUser(c.Context(), p.UserID)
	if err != nil {
		return err
	}
	return httpx.OK(c, views)
}
