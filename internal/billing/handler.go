package billing

import (
	"errors"
	"net/http"

	"github.com/gofiber/fiber/v3"
	"go.mongodb.org/mongo-driver/v2/bson"

	"github.com/mr-keshavraj/avenza-backend/internal/customer"
	"github.com/mr-keshavraj/avenza-backend/internal/inventory"
	"github.com/mr-keshavraj/avenza-backend/internal/membership"
	"github.com/mr-keshavraj/avenza-backend/internal/platform/authctx"
	"github.com/mr-keshavraj/avenza-backend/internal/platform/httpx"
	"github.com/mr-keshavraj/avenza-backend/internal/platform/validation"
	"github.com/mr-keshavraj/avenza-backend/internal/shop"
)

// Error codes added by this module.
const (
	CodeIdempotencyKeyReused   = "idempotency_key_reused"
	CodeInvalidStateTransition = "invalid_state_transition"
	CodeCustomerRequiredForDue = "customer_required_for_due"
	CodeProductInactive        = "product_inactive"
)

// IdempotencyHeader is the request header carrying the idempotency key.
const IdempotencyHeader = "Idempotency-Key"

// Handler serves bills.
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

// RegisterRoutes mounts the routes (Authenticate -> TenantContext -> permission check).
func (h *Handler) RegisterRoutes(r fiber.Router) {
	perm := membership.RequirePermission
	create := perm(membership.PermBillCreate)
	view := requireAny(membership.PermBillViewOwn, membership.PermBillViewAll)
	const base = "/shops/:shopId"
	r.Post(base+"/bills/preview", h.authn, h.tenant, create, h.preview)
	r.Post(base+"/bills", h.authn, h.tenant, create, h.create)
	r.Get(base+"/bills", h.authn, h.tenant, view, h.list)
	r.Get(base+"/bills/:billId", h.authn, h.tenant, view, h.get)
	r.Post(base+"/bills/:billId/cancel", h.authn, h.tenant, perm(membership.PermBillCancel), h.cancel)
	r.Get(base+"/customers/:customerId/bills", h.authn, h.tenant, perm(membership.PermCustomerView), h.customerBills)
}

// requireAny allows the request when the tenant has at least one of perms.
func requireAny(perms ...string) fiber.Handler {
	return func(c fiber.Ctx) error {
		t, ok := authctx.TenantFrom(c.Context())
		if !ok {
			return httpx.Internal(errors.New("billing: permission check without TenantContext"))
		}
		for _, p := range perms {
			if t.Has(p) {
				return c.Next()
			}
		}
		return httpx.Forbidden("You do not have permission to perform this action.")
	}
}

// CallerFrom builds the billing caller from the tenant.
func CallerFrom(t authctx.Tenant) Caller {
	return Caller{
		ShopID: t.ShopID, UserID: t.UserID, Role: t.Role,
		CanDiscount:       t.Has(membership.PermBillDiscount),
		CanViewAll:        t.Has(membership.PermBillViewAll),
		CanCreateCustomer: t.Has(membership.PermCustomerCreate),
	}
}

func caller(c fiber.Ctx) Caller {
	t, _ := authctx.TenantFrom(c.Context())
	return CallerFrom(t)
}

func (h *Handler) preview(c fiber.Ctx) error {
	var in CreateInput
	if err := h.validator.BindJSON(c, &in); err != nil {
		return err
	}
	b, err := h.svc.Preview(c.Context(), caller(c), in)
	if err != nil {
		return MapError(err)
	}
	return httpx.OK(c, ToView(b))
}

func (h *Handler) create(c fiber.Ctx) error {
	key, err := CheckKey(c.Get(IdempotencyHeader))
	if err != nil {
		return err
	}
	var in CreateInput
	if err := h.validator.BindJSON(c, &in); err != nil {
		return err
	}
	b, _, err := h.svc.Create(c.Context(), caller(c), key, in)
	if err != nil {
		return MapError(err)
	}
	// A replay returns the original status and the bill as it is now.
	return httpx.Created(c, ToView(b))
}

func (h *Handler) list(c fiber.Ctx) error {
	page, err := httpx.ParsePage(c)
	if err != nil {
		return err
	}
	bills, total, sum, err := h.svc.List(c.Context(), caller(c), ListQuery{
		Q: c.Query("q"), From: c.Query("from"), To: c.Query("to"), Status: c.Query("status"),
		PaymentStatus: c.Query("paymentStatus"), PaymentMethod: c.Query("paymentMethod"), CreatedBy: c.Query("createdBy"),
		Sort: c.Query("sort"), Skip: page.Skip(), Limit: int64(page.PageSize),
	})
	if err != nil {
		return MapError(err)
	}
	return httpx.ListWithSummary(c, ToSummaryViews(bills), page.Meta(total), sum)
}

func (h *Handler) get(c fiber.Ctx) error {
	id, err := billID(c)
	if err != nil {
		return err
	}
	b, err := h.svc.Get(c.Context(), caller(c), id)
	if err != nil {
		return MapError(err)
	}
	return httpx.OK(c, ToView(b))
}

func (h *Handler) cancel(c fiber.Ctx) error {
	id, err := billID(c)
	if err != nil {
		return err
	}
	var in CancelInput
	if err := h.validator.BindJSON(c, &in); err != nil {
		return err
	}
	b, err := h.svc.Cancel(c.Context(), caller(c), id, in)
	if err != nil {
		return MapError(err)
	}
	return httpx.OK(c, ToView(b))
}

func (h *Handler) customerBills(c fiber.Ctx) error {
	id, err := customer.ParseID(c)
	if err != nil {
		return err
	}
	page, err := httpx.ParsePage(c)
	if err != nil {
		return err
	}
	bills, total, err := h.svc.ListForCustomer(c.Context(), caller(c), id, CustomerBillsQuery{
		Status: c.Query("status"), PaymentStatus: c.Query("paymentStatus"), Skip: page.Skip(), Limit: int64(page.PageSize),
	})
	if err != nil {
		return MapError(err)
	}
	return httpx.List(c, ToSummaryViews(bills), page.Meta(total))
}

func billID(c fiber.Ctx) (bson.ObjectID, error) {
	id, err := bson.ObjectIDFromHex(c.Params("billId"))
	if err != nil {
		return bson.ObjectID{}, billNotFound()
	}
	return id, nil
}

func billNotFound() error {
	return httpx.NotFound("The bill was not found.")
}

// ProductDetails is the details object of product_inactive and of a
// missing product.
type ProductDetails struct {
	ProductID string `json:"productId"`
}

// MapError maps billing errors to API errors.
func MapError(err error) error {
	var inactive *ProductInactiveError
	var missing *ProductMissingError
	switch {
	case errors.Is(err, ErrNotFound):
		return billNotFound()
	case errors.Is(err, ErrIdempotencyKeyReused):
		return httpx.Conflict(CodeIdempotencyKeyReused, "This Idempotency-Key was already used for a different bill.")
	case errors.Is(err, ErrInvalidTransition):
		return httpx.Conflict(CodeInvalidStateTransition, "Only a completed bill can be cancelled.")
	case errors.Is(err, ErrCustomerRequiredForDue):
		return httpx.NewError(http.StatusBadRequest, CodeCustomerRequiredForDue,
			"A bill with an amount due needs a customer with a phone number (for the khata).").
			WithDetails([]validation.FieldError{{Field: "customer", Rule: "required", Message: "Choose or add the customer to record the due."}})
	case errors.Is(err, ErrDiscountForbidden):
		return httpx.Forbidden("You do not have permission to give discounts or change prices.")
	case errors.Is(err, ErrBillDateForbidden):
		return httpx.Forbidden("Only the owner can bill on another date.")
	case errors.As(err, &inactive):
		return httpx.Conflict(CodeProductInactive, "A product on the bill is inactive.").WithDetails(ProductDetails{ProductID: inactive.ProductID.Hex()})
	case errors.As(err, &missing):
		return httpx.NotFound("A product on the bill was not found.").WithDetails(ProductDetails{ProductID: missing.ProductID.Hex()})
	case errors.Is(err, ErrConflict):
		return httpx.Conflict(httpx.CodeConflict, "The bill could not be saved because of a concurrent change. Please try again.")
	case errors.Is(err, shop.ErrNotFound):
		return httpx.NotFound("The shop was not found.")
	}
	if mapped := inventory.MapError(err); mapped != err { //nolint:errorlint // identity check: was it mapped?
		return mapped
	}
	return customer.MapError(err)
}
