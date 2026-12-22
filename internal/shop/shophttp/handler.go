// Package shophttp serves the shop module's shop-scoped routes
// (/shops/{shopId} profile and settings) and the public payment QR image.
// It is a separate package because it uses the membership permission
// middleware, and membership already depends on package shop.
package shophttp

import (
	"errors"
	"net/http"
	"strconv"

	"github.com/gofiber/fiber/v3"
	"go.mongodb.org/mongo-driver/v2/bson"

	"github.com/mr-keshavraj/avenza-backend/internal/audit"
	"github.com/mr-keshavraj/avenza-backend/internal/membership"
	"github.com/mr-keshavraj/avenza-backend/internal/platform/authctx"
	"github.com/mr-keshavraj/avenza-backend/internal/platform/httpx"
	"github.com/mr-keshavraj/avenza-backend/internal/shop"
)

// Handler serves the shop-scoped shop routes.
type Handler struct {
	svc       *shop.Service
	validator *httpx.Validator
	authn     fiber.Handler
	tenant    fiber.Handler
	public    fiber.Handler
}

// NewHandler creates the handler. authn authenticates; tenant is the
// membership TenantContext middleware; public guards the public QR image
// route (the marketplace's per-IP rate limit; nil for none).
func NewHandler(svc *shop.Service, v *httpx.Validator, authn, tenant, public fiber.Handler) *Handler {
	if public == nil {
		public = func(c fiber.Ctx) error { return c.Next() }
	}
	return &Handler{svc: svc, validator: v, authn: authn, tenant: tenant, public: public}
}

// RegisterRoutes mounts the routes. Shop-scoped routes run
// Authenticate -> TenantContext -> RequirePermission; the shop ID used by
// the service always comes from the tenant.
func (h *Handler) RegisterRoutes(r fiber.Router) {
	perm := membership.RequirePermission
	const base = "/shops/:shopId"
	r.Get(base, h.authn, h.tenant, perm(membership.PermShopView), h.get)
	r.Patch(base, h.authn, h.tenant, perm(membership.PermShopUpdate), h.updateProfile)
	r.Patch(base+"/settings/tax", h.authn, h.tenant, perm(membership.PermShopSettingsTax), h.updateTax)
	r.Patch(base+"/settings/invoice", h.authn, h.tenant, perm(membership.PermShopSettingsInvoice), h.updateInvoice)
	r.Patch(base+"/settings/marketplace", h.authn, h.tenant, perm(membership.PermShopUpdate), h.updateMarketplace)
	r.Patch(base+"/settings/payment", h.authn, h.tenant, perm(membership.PermShopSettingsPayment), h.updatePayment)
	r.Get(base+"/settings/payment/qr", h.authn, h.tenant, perm(membership.PermShopView), h.getQR)
	r.Put(base+"/settings/payment/qr", h.authn, h.tenant, perm(membership.PermShopSettingsPayment), h.putQR)
	r.Delete(base+"/settings/payment/qr", h.authn, h.tenant, perm(membership.PermShopSettingsPayment), h.deleteQR)

	r.Get("/marketplace/shops/:shopId/payment-qr", h.public, h.publicQR)
}

func tenant(c fiber.Ctx) (bson.ObjectID, audit.Actor) {
	t, _ := authctx.TenantFrom(c.Context())
	return t.ShopID, audit.Actor{UserID: t.UserID, MembershipRole: t.Role}
}

func (h *Handler) get(c fiber.Ctx) error {
	shopID, _ := tenant(c)
	v, err := h.svc.View(c.Context(), shopID)
	return respond(c, v, err)
}

func (h *Handler) updateProfile(c fiber.Ctx) error {
	var req shop.ProfilePatch
	if err := h.validator.BindJSON(c, &req); err != nil {
		return err
	}
	shopID, actor := tenant(c)
	v, err := h.svc.UpdateProfile(c.Context(), actor, shopID, req)
	return respond(c, v, err)
}

func (h *Handler) updateTax(c fiber.Ctx) error {
	var req shop.TaxPatch
	if err := h.validator.BindJSON(c, &req); err != nil {
		return err
	}
	shopID, actor := tenant(c)
	v, err := h.svc.UpdateTax(c.Context(), actor, shopID, req)
	return respond(c, v, err)
}

func (h *Handler) updateInvoice(c fiber.Ctx) error {
	var req shop.InvoicePatch
	if err := h.validator.BindJSON(c, &req); err != nil {
		return err
	}
	shopID, actor := tenant(c)
	v, err := h.svc.UpdateInvoice(c.Context(), actor, shopID, req)
	return respond(c, v, err)
}

func (h *Handler) updateMarketplace(c fiber.Ctx) error {
	var req shop.MarketplacePatch
	if err := h.validator.BindJSON(c, &req); err != nil {
		return err
	}
	shopID, actor := tenant(c)
	v, err := h.svc.UpdateMarketplace(c.Context(), actor, shopID, req)
	return respond(c, v, err)
}

func (h *Handler) updatePayment(c fiber.Ctx) error {
	var req shop.PaymentPatch
	if err := h.validator.BindJSON(c, &req); err != nil {
		return err
	}
	shopID, actor := tenant(c)
	v, err := h.svc.UpdatePayment(c.Context(), actor, shopID, req)
	return respond(c, v, err)
}

func (h *Handler) putQR(c fiber.Ctx) error {
	var req shop.QRUpload
	if err := h.validator.BindJSON(c, &req); err != nil {
		return err
	}
	shopID, actor := tenant(c)
	v, err := h.svc.SetPaymentQR(c.Context(), actor, shopID, req)
	return respond(c, v, err)
}

func (h *Handler) deleteQR(c fiber.Ctx) error {
	shopID, actor := tenant(c)
	v, err := h.svc.DeletePaymentQR(c.Context(), actor, shopID)
	return respond(c, v, err)
}

func (h *Handler) getQR(c fiber.Ctx) error {
	shopID, _ := tenant(c)
	a, err := h.svc.PaymentQR(c.Context(), shopID)
	if err != nil {
		return MapError(err)
	}
	c.Set(fiber.HeaderCacheControl, "private, no-cache")
	return sendImage(c, a)
}

func (h *Handler) publicQR(c fiber.Ctx) error {
	id, err := bson.ObjectIDFromHex(c.Params("shopId"))
	if err != nil {
		return qrNotFound()
	}
	a, err := h.svc.PublicPaymentQR(c.Context(), id)
	if err != nil {
		return MapError(err)
	}
	c.Set(fiber.HeaderCacheControl, "public, max-age=300")
	// Web pages on another origin may show the image.
	c.Set("Cross-Origin-Resource-Policy", "cross-origin")
	return sendImage(c, a)
}

func sendImage(c fiber.Ctx, a shop.Asset) error {
	c.Set(fiber.HeaderContentType, a.ContentType)
	c.Set(fiber.HeaderContentLength, strconv.Itoa(len(a.Data)))
	c.Set("X-Content-Type-Options", "nosniff")
	return c.Status(http.StatusOK).Send(a.Data)
}

func respond(c fiber.Ctx, v shop.View, err error) error {
	if err != nil {
		return MapError(err)
	}
	return httpx.OK(c, v)
}

func qrNotFound() error { return httpx.NotFound("No payment QR image was found.") }

// MapError maps shop errors to API errors.
func MapError(err error) error {
	switch {
	case errors.Is(err, shop.ErrNotFound):
		return httpx.NotFound("The shop was not found.")
	case errors.Is(err, shop.ErrAssetNotFound):
		return qrNotFound()
	case errors.Is(err, shop.ErrInvalidTransition):
		return httpx.Conflict("invalid_state_transition", "The shop is not in a state that allows this action.")
	case errors.Is(err, shop.ErrConflict):
		return httpx.Conflict(httpx.CodeConflict, "The shop was changed by someone else. Reload and try again.")
	}
	return err
}
