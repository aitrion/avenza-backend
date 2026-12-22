package customer

import (
	"errors"

	"github.com/gofiber/fiber/v3"
	"go.mongodb.org/mongo-driver/v2/bson"

	"github.com/mr-keshavraj/avenza-backend/internal/membership"
	"github.com/mr-keshavraj/avenza-backend/internal/platform/authctx"
	"github.com/mr-keshavraj/avenza-backend/internal/platform/httpx"
	"github.com/mr-keshavraj/avenza-backend/internal/platform/validation"
)

// CodePhoneTaken is the 409 code for a phone already used by another
// customer of the shop.
const CodePhoneTaken = "phone_taken"

// Handler serves /shops/{shopId}/customers. The customer's bills and
// khata routes are served by the billing and khata handlers.
type Handler struct {
	svc       *Service
	validator *httpx.Validator
	authn     fiber.Handler
	tenant    fiber.Handler
}

// NewHandler creates the handler. authn authenticates; tenant is the
// membership TenantContext middleware.
func NewHandler(svc *Service, v *httpx.Validator, authn, tenant fiber.Handler) *Handler {
	return &Handler{svc: svc, validator: v, authn: authn, tenant: tenant}
}

// RegisterRoutes mounts the routes (Authenticate -> TenantContext -> RequirePermission).
func (h *Handler) RegisterRoutes(r fiber.Router) {
	perm := membership.RequirePermission
	const base = "/shops/:shopId/customers"
	view := perm(membership.PermCustomerView)
	// lookup is registered before /customers/:customerId.
	r.Get(base+"/lookup", h.authn, h.tenant, view, h.lookup)
	r.Get(base, h.authn, h.tenant, view, h.list)
	r.Post(base, h.authn, h.tenant, perm(membership.PermCustomerCreate), h.create)
	r.Get(base+"/:customerId", h.authn, h.tenant, view, h.get)
	r.Patch(base+"/:customerId", h.authn, h.tenant, perm(membership.PermCustomerManage), h.update)
}

func tenant(c fiber.Ctx) authctx.Tenant {
	t, _ := authctx.TenantFrom(c.Context())
	return t
}

// ParseBool reads an optional true/false query value.
func ParseBool(c fiber.Ctx, name string) (bool, error) {
	switch c.Query(name) {
	case "", "false":
		return false, nil
	case "true":
		return true, nil
	}
	return false, validation.Field(name, "boolean", "Must be true or false.")
}

func (h *Handler) list(c fiber.Ctx) error {
	page, err := httpx.ParsePage(c)
	if err != nil {
		return err
	}
	hasBalance, err := ParseBool(c, "hasBalance")
	if err != nil {
		return err
	}
	out, total, err := h.svc.List(c.Context(), tenant(c).ShopID, ListQuery{
		Q: c.Query("q"), HasBalance: hasBalance, Sort: c.Query("sort"), Skip: page.Skip(), Limit: int64(page.PageSize),
	})
	if err != nil {
		return MapError(err)
	}
	return httpx.List(c, ToViews(out), page.Meta(total))
}

func (h *Handler) lookup(c fiber.Ctx) error {
	cu, err := h.svc.Lookup(c.Context(), tenant(c).ShopID, c.Query("phone"))
	if err != nil {
		return MapError(err)
	}
	return httpx.OK(c, ToView(cu))
}

func (h *Handler) create(c fiber.Ctx) error {
	var in Input
	if err := h.validator.BindJSON(c, &in); err != nil {
		return err
	}
	t := tenant(c)
	cu, err := h.svc.Create(c.Context(), t.ShopID, t.UserID, in)
	if err != nil {
		return MapError(err)
	}
	return httpx.Created(c, ToView(cu))
}

func (h *Handler) get(c fiber.Ctx) error {
	id, err := ParseID(c)
	if err != nil {
		return err
	}
	cu, err := h.svc.Get(c.Context(), tenant(c).ShopID, id)
	if err != nil {
		return MapError(err)
	}
	return httpx.OK(c, ToView(cu))
}

func (h *Handler) update(c fiber.Ctx) error {
	id, err := ParseID(c)
	if err != nil {
		return err
	}
	var p Patch
	if err := h.validator.BindJSON(c, &p); err != nil {
		return err
	}
	cu, err := h.svc.Update(c.Context(), tenant(c).ShopID, id, p)
	if err != nil {
		return MapError(err)
	}
	return httpx.OK(c, ToView(cu))
}

// ParseID reads the :customerId path parameter; a malformed ID is a 404.
func ParseID(c fiber.Ctx) (bson.ObjectID, error) {
	id, err := bson.ObjectIDFromHex(c.Params("customerId"))
	if err != nil {
		return bson.ObjectID{}, NotFound()
	}
	return id, nil
}

// NotFound is the API error for a customer that is missing or in another shop.
func NotFound() error {
	return httpx.NotFound("The customer was not found.")
}

// MapError maps customer errors to API errors. Billing and khata reuse it.
func MapError(err error) error {
	switch {
	case errors.Is(err, ErrNotFound):
		return NotFound()
	case errors.Is(err, ErrPhoneTaken):
		return httpx.Conflict(CodePhoneTaken, "Another customer of this shop already has this phone number.").
			WithDetails([]validation.FieldError{{Field: "phone", Rule: "unique", Message: "This phone number is already used."}})
	}
	return err
}
