package platformsettings

import (
	"github.com/gofiber/fiber/v3"

	"github.com/mr-keshavraj/avenza-backend/internal/audit"
	"github.com/mr-keshavraj/avenza-backend/internal/platform/authctx"
	"github.com/mr-keshavraj/avenza-backend/internal/platform/httpx"
)

// Handler serves /admin/settings.
type Handler struct {
	svc        *Service
	validator  *httpx.Validator
	authn      fiber.Handler
	superAdmin fiber.Handler
}

// NewHandler creates the handler. authn authenticates; superAdmin allows
// only the super_admin platform role.
func NewHandler(svc *Service, v *httpx.Validator, authn, superAdmin fiber.Handler) *Handler {
	return &Handler{svc: svc, validator: v, authn: authn, superAdmin: superAdmin}
}

// RegisterRoutes mounts GET and PATCH /admin/settings.
func (h *Handler) RegisterRoutes(r fiber.Router) {
	r.Get("/admin/settings", h.authn, h.superAdmin, h.get)
	r.Patch("/admin/settings", h.authn, h.superAdmin, h.patch)
}

func (h *Handler) get(c fiber.Ctx) error {
	s, err := h.svc.Get(c.Context())
	if err != nil {
		return err
	}
	return httpx.OK(c, ToView(s))
}

func (h *Handler) patch(c fiber.Ctx) error {
	var req Patch
	if err := h.validator.BindJSON(c, &req); err != nil {
		return err
	}
	p, _ := authctx.PrincipalFrom(c.Context())
	s, err := h.svc.Update(c.Context(), audit.Actor{UserID: p.UserID, PlatformRole: p.PlatformRole}, req)
	if err != nil {
		return err
	}
	return httpx.OK(c, ToView(s))
}
