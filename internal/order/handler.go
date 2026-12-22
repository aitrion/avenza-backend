package order

import (
	"context"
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
)

// Error codes added by this module.
const (
	CodeEmailNotVerified       = "email_not_verified"
	CodeIdempotencyKeyReused   = "idempotency_key_reused"
	CodeInvalidStateTransition = "invalid_state_transition"
	CodeShopNotAcceptingOrders = "shop_not_accepting_orders"
	CodeCannotOrderOwnShop     = "cannot_order_own_shop"
	CodePaymentModeUnavailable = "payment_mode_unavailable"
	CodeDeliveryUnavailable    = "delivery_unavailable"
	CodeProductUnavailable     = "product_unavailable"
	CodeInsufficientStock      = "insufficient_stock"
)

// IdempotencyHeader is the request header carrying the idempotency key.
const IdempotencyHeader = "Idempotency-Key"

// Handler serves the customer's and the shop's order endpoints.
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

// RegisterRoutes mounts the routes. Customer routes need a Bearer token
// (the service requires a verified email); shop routes run
// Authenticate -> TenantContext -> permission check.
func (h *Handler) RegisterRoutes(r fiber.Router) {
	r.Post("/orders/preview", h.authn, h.preview)
	r.Post("/orders", h.authn, h.place)
	r.Get("/orders", h.authn, h.listMine)
	r.Get("/orders/:orderId", h.authn, h.getMine)
	r.Post("/orders/:orderId/payment-reference", h.authn, h.addReference)
	r.Post("/orders/:orderId/cancel", h.authn, h.cancelMine)

	view := membership.RequirePermission(membership.PermOrderView)
	manage := membership.RequirePermission(membership.PermOrderManage)
	const base = "/shops/:shopId/orders"
	r.Get(base, h.authn, h.tenant, view, h.listShop)
	r.Get(base+"/:orderId", h.authn, h.tenant, view, h.getShop)
	r.Post(base+"/:orderId/accept", h.authn, h.tenant, manage, h.shopAction(h.svc.Accept))
	r.Post(base+"/:orderId/preparing", h.authn, h.tenant, manage, h.shopAction(h.svc.Preparing))
	r.Post(base+"/:orderId/ready", h.authn, h.tenant, manage, h.shopAction(h.svc.Ready))
	r.Post(base+"/:orderId/reject", h.authn, h.tenant, manage, h.shopReason(h.svc.Reject))
	r.Post(base+"/:orderId/cancel", h.authn, h.tenant, manage, h.shopReason(h.svc.Cancel))
	r.Post(base+"/:orderId/confirm-payment", h.authn, h.tenant, manage, h.confirmPayment)
	r.Post(base+"/:orderId/payment-not-received", h.authn, h.tenant, manage, h.paymentNotReceived)
	r.Post(base+"/:orderId/complete", h.authn, h.tenant, manage, h.complete)
}

func userID(c fiber.Ctx) bson.ObjectID {
	p, _ := authctx.PrincipalFrom(c.Context())
	return p.UserID
}

func shopCaller(c fiber.Ctx) ShopCaller {
	t, _ := authctx.TenantFrom(c.Context())
	return ShopCaller{ShopID: t.ShopID, UserID: t.UserID, Role: t.Role}
}

func orderID(c fiber.Ctx) (bson.ObjectID, error) {
	id, err := bson.ObjectIDFromHex(c.Params("orderId"))
	if err != nil {
		return bson.ObjectID{}, orderNotFound()
	}
	return id, nil
}

func orderNotFound() error { return httpx.NotFound("The order was not found.") }

// listQuery reads ?status&q&page&pageSize.
func listQuery(c fiber.Ctx) (ListQuery, httpx.Page, error) {
	p, err := httpx.ParsePage(c)
	if err != nil {
		return ListQuery{}, p, err
	}
	return ListQuery{Status: c.Query("status"), Q: c.Query("q"), Skip: p.Skip(), Limit: int64(p.PageSize)}, p, nil
}

// ---- customer ----

func (h *Handler) preview(c fiber.Ctx) error {
	var in PlaceInput
	if err := h.validator.BindJSON(c, &in); err != nil {
		return err
	}
	o, err := h.svc.Preview(c.Context(), userID(c), in)
	if err != nil {
		return MapError(err)
	}
	return httpx.OK(c, ToView(o))
}

func (h *Handler) place(c fiber.Ctx) error {
	key, err := CheckKey(c.Get(IdempotencyHeader))
	if err != nil {
		return err
	}
	var in PlaceInput
	if err := h.validator.BindJSON(c, &in); err != nil {
		return err
	}
	o, _, err := h.svc.Place(c.Context(), userID(c), key, in)
	if err != nil {
		return MapError(err)
	}
	// A replay returns 201 with the order as it was created.
	return httpx.Created(c, ToView(o))
}

func (h *Handler) listMine(c fiber.Ctx) error {
	q, p, err := listQuery(c)
	if err != nil {
		return err
	}
	orders, total, err := h.svc.ListMine(c.Context(), userID(c), q)
	if err != nil {
		return MapError(err)
	}
	return httpx.List(c, ToViews(orders), p.Meta(total))
}

func (h *Handler) getMine(c fiber.Ctx) error {
	id, err := orderID(c)
	if err != nil {
		return err
	}
	o, err := h.svc.GetMine(c.Context(), userID(c), id)
	if err != nil {
		return MapError(err)
	}
	return httpx.OK(c, ToView(o))
}

func (h *Handler) addReference(c fiber.Ctx) error {
	id, err := orderID(c)
	if err != nil {
		return err
	}
	var in ReferenceInput
	if err := h.validator.BindJSON(c, &in); err != nil {
		return err
	}
	o, err := h.svc.AddReference(c.Context(), userID(c), id, in)
	if err != nil {
		return MapError(err)
	}
	return httpx.OK(c, ToView(o))
}

func (h *Handler) cancelMine(c fiber.Ctx) error {
	id, err := orderID(c)
	if err != nil {
		return err
	}
	var in ReasonInput
	if err := h.validator.BindJSON(c, &in); err != nil {
		return err
	}
	o, err := h.svc.CancelMine(c.Context(), userID(c), id, in)
	if err != nil {
		return MapError(err)
	}
	return httpx.OK(c, ToView(o))
}

// ---- shop ----

// ShopListResponse is the shop order list: the page, its meta and the
// shop's order counts by status.
type ShopListResponse struct {
	Data   []View         `json:"data"`
	Meta   httpx.PageMeta `json:"meta"`
	Counts Counts         `json:"counts"`
}

func (h *Handler) listShop(c fiber.Ctx) error {
	q, p, err := listQuery(c)
	if err != nil {
		return err
	}
	res, err := h.svc.ListShop(c.Context(), shopCaller(c).ShopID, q)
	if err != nil {
		return MapError(err)
	}
	return c.Status(http.StatusOK).JSON(ShopListResponse{Data: ToViews(res.Orders), Meta: p.Meta(res.Total), Counts: ToCounts(res.Counts)})
}

func (h *Handler) getShop(c fiber.Ctx) error {
	id, err := orderID(c)
	if err != nil {
		return err
	}
	o, err := h.svc.GetShop(c.Context(), shopCaller(c).ShopID, id)
	if err != nil {
		return MapError(err)
	}
	return httpx.OK(c, ToView(o))
}

type shopFn func(ctx context.Context, c ShopCaller, id bson.ObjectID) (Order, error)

func (h *Handler) shopAction(fn shopFn) fiber.Handler {
	return func(c fiber.Ctx) error {
		id, err := orderID(c)
		if err != nil {
			return err
		}
		o, err := fn(c.Context(), shopCaller(c), id)
		if err != nil {
			return MapError(err)
		}
		return httpx.OK(c, ToView(o))
	}
}

type reasonFn func(ctx context.Context, c ShopCaller, id bson.ObjectID, in ReasonInput) (Order, error)

func (h *Handler) shopReason(fn reasonFn) fiber.Handler {
	return func(c fiber.Ctx) error {
		id, err := orderID(c)
		if err != nil {
			return err
		}
		var in ReasonInput
		if err := h.validator.BindJSON(c, &in); err != nil {
			return err
		}
		o, err := fn(c.Context(), shopCaller(c), id, in)
		if err != nil {
			return MapError(err)
		}
		return httpx.OK(c, ToView(o))
	}
}

func (h *Handler) confirmPayment(c fiber.Ctx) error {
	id, err := orderID(c)
	if err != nil {
		return err
	}
	var in ConfirmInput
	if len(c.Body()) > 0 {
		if err := h.validator.BindJSON(c, &in); err != nil {
			return err
		}
	}
	o, err := h.svc.ConfirmPayment(c.Context(), shopCaller(c), id, in)
	if err != nil {
		return MapError(err)
	}
	return httpx.OK(c, ToView(o))
}

func (h *Handler) paymentNotReceived(c fiber.Ctx) error {
	id, err := orderID(c)
	if err != nil {
		return err
	}
	var in NoteInput
	if err := h.validator.BindJSON(c, &in); err != nil {
		return err
	}
	o, err := h.svc.PaymentNotReceived(c.Context(), shopCaller(c), id, in)
	if err != nil {
		return MapError(err)
	}
	return httpx.OK(c, ToView(o))
}

func (h *Handler) complete(c fiber.Ctx) error {
	id, err := orderID(c)
	if err != nil {
		return err
	}
	var in CompleteInput
	if len(c.Body()) > 0 {
		if err := h.validator.BindJSON(c, &in); err != nil {
			return err
		}
	}
	o, err := h.svc.Complete(c.Context(), shopCaller(c), id, in)
	if err != nil {
		return MapError(err)
	}
	return httpx.OK(c, ToView(o))
}

// ---- errors ----

// StatusDetails is the details object of invalid_state_transition.
type StatusDetails struct {
	CurrentStatus string  `json:"currentStatus"`
	PaymentStatus *string `json:"paymentStatus,omitempty"`
	PaymentMode   *string `json:"paymentMode,omitempty"`
}

// ProductDetails is the details object of product_unavailable.
type ProductDetails struct {
	ProductID string `json:"productId"`
}

// StockDetails is the details object of insufficient_stock on order
// endpoints (no exact counts beyond what is available to order).
type StockDetails struct {
	ProductID string `json:"productId"`
	Available int64  `json:"available"`
}

// MapError maps order errors to API errors.
func MapError(err error) error {
	var se *StatusError
	var pe *PaymentStatusError
	var pu *ProductUnavailableError
	var is *InsufficientStockError
	switch {
	case errors.Is(err, ErrNotFound):
		return orderNotFound()
	case errors.Is(err, ErrEmailNotVerified):
		return httpx.NewError(http.StatusForbidden, CodeEmailNotVerified, "Verify your email address to place and view orders.")
	case errors.Is(err, ErrIdempotencyKeyReused):
		return httpx.Conflict(CodeIdempotencyKeyReused, "This Idempotency-Key was already used for a different order.")
	case errors.Is(err, ErrShopNotFound):
		return httpx.NotFound("The shop was not found.")
	case errors.Is(err, ErrNotAcceptingOrders):
		return httpx.Conflict(CodeShopNotAcceptingOrders, "This shop is not taking online orders right now.")
	case errors.Is(err, ErrCannotOrderOwnShop):
		return httpx.NewError(http.StatusForbidden, CodeCannotOrderOwnShop, "You can't order from a shop where you work.")
	case errors.Is(err, ErrPaymentModeUnavailable):
		return httpx.Conflict(CodePaymentModeUnavailable, "This shop doesn't accept that payment mode.").
			WithDetails([]validation.FieldError{{Field: "payment.mode", Rule: "available", Message: "Choose a payment mode the shop accepts."}})
	case errors.Is(err, ErrDeliveryUnavailable):
		return httpx.Conflict(CodeDeliveryUnavailable, "This shop doesn't deliver. Choose pickup.").
			WithDetails([]validation.FieldError{{Field: "fulfilment", Rule: "available", Message: "This shop offers pickup only."}})
	case errors.As(err, &pu):
		return httpx.Conflict(CodeProductUnavailable, "A product in the order is no longer available.").
			WithDetails(ProductDetails{ProductID: pu.ProductID.Hex()})
	case errors.As(err, &is):
		return httpx.Conflict(CodeInsufficientStock, "Not enough stock for a product in the order.").
			WithDetails(StockDetails{ProductID: is.ProductID.Hex(), Available: is.Available})
	case errors.As(err, &se):
		return httpx.Conflict(CodeInvalidStateTransition, "The order is "+string(se.Current)+"; this action is not possible now.").
			WithDetails(StatusDetails{CurrentStatus: string(se.Current)})
	case errors.As(err, &pe):
		return httpx.Conflict(CodeInvalidStateTransition, paymentMessage(pe)).
			WithDetails(StatusDetails{CurrentStatus: string(pe.Status), PaymentStatus: &pe.Current, PaymentMode: &pe.Mode})
	case errors.Is(err, ErrConflict):
		return httpx.Conflict(httpx.CodeConflict, "The order could not be saved because of a concurrent change. Please try again.")
	}
	if mapped := inventory.MapError(err); mapped != err { //nolint:errorlint // identity check: was it mapped?
		return mapped
	}
	return customer.MapError(err)
}

func paymentMessage(pe *PaymentStatusError) string {
	switch {
	case pe.Mode == "cash":
		return "This order is paid in cash at the shop; there is no online payment to record."
	case pe.Current == PaymentPaid:
		return "The payment for this order is already confirmed."
	default:
		return "The payment for this order is not awaiting confirmation."
	}
}
