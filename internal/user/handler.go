package user

import (
	"errors"
	"strings"

	"github.com/gofiber/fiber/v3"

	"github.com/mr-keshavraj/avenza-backend/internal/platform/authctx"
	"github.com/mr-keshavraj/avenza-backend/internal/platform/httpx"
)

// Handler serves /me.
type Handler struct {
	svc       *Service
	validator *httpx.Validator
	authn     fiber.Handler
}

// NewHandler creates the /me handler. authn is the authentication middleware.
func NewHandler(svc *Service, v *httpx.Validator, authn fiber.Handler) *Handler {
	return &Handler{svc: svc, validator: v, authn: authn}
}

// RegisterRoutes mounts GET and PATCH /me.
func (h *Handler) RegisterRoutes(r fiber.Router) {
	r.Get("/me", h.authn, h.getMe)
	r.Patch("/me", h.authn, h.patchMe)
}

func (h *Handler) getMe(c fiber.Ctx) error {
	p, _ := authctx.PrincipalFrom(c.Context())
	u, err := h.svc.GetByID(c.Context(), p.UserID)
	if err != nil {
		return mapError(err)
	}
	return httpx.OK(c, ToView(u))
}

type patchMeRequest struct {
	Name  *string `json:"name" validate:"omitempty,max=100"`
	Phone *string `json:"phone" validate:"omitempty,max=20"`
}

func (r *patchMeRequest) Normalize() {
	if r.Name != nil {
		n := strings.TrimSpace(*r.Name)
		r.Name = &n
	}
}

func (h *Handler) patchMe(c fiber.Ctx) error {
	var req patchMeRequest
	if err := h.validator.BindJSON(c, &req); err != nil {
		return err
	}
	p, _ := authctx.PrincipalFrom(c.Context())
	u, err := h.svc.UpdateProfile(c.Context(), p.UserID, ProfileUpdate(req))
	if err != nil {
		return mapError(err)
	}
	return httpx.OK(c, ToView(u))
}

// mapError maps user errors to API errors.
func mapError(err error) error {
	switch {
	case errors.Is(err, ErrNotFound):
		return httpx.NotFound("The account was not found.")
	case errors.Is(err, ErrPhoneTaken):
		return PhoneTakenError()
	}
	return err
}

// PhoneTakenError is the API error for a phone number used by another account.
func PhoneTakenError() *httpx.AppError {
	return httpx.Conflict("phone_taken", "This phone number is already linked to another account.")
}
