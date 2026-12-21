package admin

import (
	"errors"
	"net/http"

	"github.com/gofiber/fiber/v3"
	"go.mongodb.org/mongo-driver/v2/bson"

	"github.com/mr-keshavraj/avenza-backend/internal/audit"
	"github.com/mr-keshavraj/avenza-backend/internal/platform/authctx"
	"github.com/mr-keshavraj/avenza-backend/internal/platform/httpx"
	"github.com/mr-keshavraj/avenza-backend/internal/platform/validation"
	"github.com/mr-keshavraj/avenza-backend/internal/shop"
	"github.com/mr-keshavraj/avenza-backend/internal/shop/shophttp"
	"github.com/mr-keshavraj/avenza-backend/internal/staff"
)

// Handler serves /admin/* (except /admin/settings, served by platformsettings).
type Handler struct {
	svc        *Service
	validator  *httpx.Validator
	authn      fiber.Handler
	superAdmin fiber.Handler
}

// NewHandler creates the admin handler. authn authenticates; superAdmin
// allows only the super_admin platform role.
func NewHandler(svc *Service, v *httpx.Validator, authn, superAdmin fiber.Handler) *Handler {
	return &Handler{svc: svc, validator: v, authn: authn, superAdmin: superAdmin}
}

// RegisterRoutes mounts the admin routes. Every route runs
// Authenticate -> RequirePlatformRole(super_admin).
func (h *Handler) RegisterRoutes(r fiber.Router) {
	a, sa := h.authn, h.superAdmin
	r.Get("/admin/dashboard", a, sa, h.dashboard)
	r.Get("/admin/shops", a, sa, h.listShops)
	r.Post("/admin/shops", a, sa, h.createShop)
	r.Get("/admin/shops/:shopId", a, sa, h.getShop)
	r.Patch("/admin/shops/:shopId", a, sa, h.updateShop)
	r.Post("/admin/shops/:shopId/suspend", a, sa, h.suspendShop)
	r.Post("/admin/shops/:shopId/activate", a, sa, h.activateShop)
	r.Post("/admin/shops/:shopId/resend-invite", a, sa, h.resendInvite)
	r.Get("/admin/customers", a, sa, h.listCustomers)
	r.Get("/admin/customers/:userId", a, sa, h.getCustomer)
	r.Get("/admin/audit-logs", a, sa, h.auditLogs)
}

func actor(c fiber.Ctx) Actor {
	p, _ := authctx.PrincipalFrom(c.Context())
	return Actor{UserID: p.UserID, PlatformRole: p.PlatformRole}
}

func shopID(c fiber.Ctx) (bson.ObjectID, error) {
	id, err := bson.ObjectIDFromHex(c.Params("shopId"))
	if err != nil {
		return bson.ObjectID{}, httpx.NotFound("The shop was not found.")
	}
	return id, nil
}

func (h *Handler) dashboard(c fiber.Ctx) error {
	d, err := h.svc.Dashboard(c.Context())
	if err != nil {
		return err
	}
	return httpx.OK(c, d)
}

func (h *Handler) listShops(c fiber.Ctx) error {
	page, err := httpx.ParsePage(c)
	if err != nil {
		return err
	}
	out, total, err := h.svc.ListShops(c.Context(), shop.ListQuery{
		Q: c.Query("q"), Status: c.Query("status"), Sort: c.Query("sort"),
		Skip: page.Skip(), Limit: int64(page.PageSize),
	})
	if err != nil {
		return mapError(err)
	}
	return httpx.List(c, out, page.Meta(total))
}

func (h *Handler) createShop(c fiber.Ctx) error {
	var req shop.CreateInput
	if err := h.validator.BindJSON(c, &req); err != nil {
		return err
	}
	v, err := h.svc.CreateShop(c.Context(), actor(c), req)
	if err != nil {
		return mapError(err)
	}
	return httpx.Created(c, v)
}

func (h *Handler) getShop(c fiber.Ctx) error {
	id, err := shopID(c)
	if err != nil {
		return err
	}
	v, err := h.svc.GetShop(c.Context(), id)
	if err != nil {
		return mapError(err)
	}
	return httpx.OK(c, v)
}

func (h *Handler) updateShop(c fiber.Ctx) error {
	id, err := shopID(c)
	if err != nil {
		return err
	}
	var req shop.AdminPatch
	if err := h.validator.BindJSON(c, &req); err != nil {
		return err
	}
	v, err := h.svc.UpdateShop(c.Context(), actor(c), id, req)
	if err != nil {
		return mapError(err)
	}
	return httpx.OK(c, v)
}

type suspendRequest struct {
	Reason string `json:"reason"`
}

func (h *Handler) suspendShop(c fiber.Ctx) error {
	id, err := shopID(c)
	if err != nil {
		return err
	}
	var req suspendRequest
	if err := h.validator.BindJSON(c, &req); err != nil {
		return err
	}
	v, err := h.svc.SuspendShop(c.Context(), actor(c), id, req.Reason)
	if err != nil {
		return mapError(err)
	}
	return httpx.OK(c, v)
}

func (h *Handler) activateShop(c fiber.Ctx) error {
	id, err := shopID(c)
	if err != nil {
		return err
	}
	v, err := h.svc.ActivateShop(c.Context(), actor(c), id)
	if err != nil {
		return mapError(err)
	}
	return httpx.OK(c, v)
}

type invitationSentResponse struct {
	InvitationSent bool `json:"invitationSent"`
}

func (h *Handler) resendInvite(c fiber.Ctx) error {
	id, err := shopID(c)
	if err != nil {
		return err
	}
	if err := h.svc.ResendOwnerInvite(c.Context(), actor(c), id); err != nil {
		return mapError(err)
	}
	return httpx.JSON(c, http.StatusAccepted, invitationSentResponse{InvitationSent: true}, nil)
}

func (h *Handler) listCustomers(c fiber.Ctx) error {
	page, err := httpx.ParsePage(c)
	if err != nil {
		return err
	}
	out, total, err := h.svc.ListCustomers(c.Context(), c.Query("q"), page.Skip(), int64(page.PageSize))
	if err != nil {
		return mapError(err)
	}
	return httpx.List(c, out, page.Meta(total))
}

func (h *Handler) getCustomer(c fiber.Ctx) error {
	id, err := bson.ObjectIDFromHex(c.Params("userId"))
	if err != nil {
		return customerNotFound()
	}
	v, err := h.svc.GetCustomer(c.Context(), id)
	if err != nil {
		return mapError(err)
	}
	return httpx.OK(c, v)
}

func (h *Handler) auditLogs(c fiber.Ctx) error {
	page, err := httpx.ParsePage(c)
	if err != nil {
		return err
	}
	var f audit.ListFilter
	if raw := c.Query("shopId"); raw != "" {
		id, err := bson.ObjectIDFromHex(raw)
		if err != nil {
			return validation.Field("shopId", "objectid", "Must be a 24-character shop ID.")
		}
		f.ShopID = &id
	}
	out, total, err := h.svc.AuditLogs(c.Context(), f, page.Skip(), int64(page.PageSize))
	if err != nil {
		return err
	}
	return httpx.List(c, out, page.Meta(total))
}

func customerNotFound() error { return httpx.NotFound("The customer was not found.") }

// mapError maps admin, shop and staff errors to API errors.
func mapError(err error) error {
	switch {
	case errors.Is(err, ErrCustomerNotFound):
		return customerNotFound()
	case errors.Is(err, staff.ErrAlreadyAccepted):
		return httpx.Conflict(httpx.CodeConflict, "The owner has already accepted the invitation.")
	case errors.Is(err, staff.ErrEmailTaken):
		return httpx.Conflict(staff.CodeEmailTaken, "This email already belongs to a member of this shop.")
	case errors.Is(err, staff.ErrInvalidTransition):
		return httpx.Conflict(staff.CodeInvalidStateTransition, "The owner's membership is not in a state that allows this action.")
	}
	return shophttp.MapError(err)
}
