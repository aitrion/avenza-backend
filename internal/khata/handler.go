package khata

import (
	"errors"

	"github.com/gofiber/fiber/v3"
	"go.mongodb.org/mongo-driver/v2/bson"

	"github.com/mr-keshavraj/avenza-backend/internal/customer"
	"github.com/mr-keshavraj/avenza-backend/internal/membership"
	"github.com/mr-keshavraj/avenza-backend/internal/platform/authctx"
	"github.com/mr-keshavraj/avenza-backend/internal/platform/httpx"
)

// Error codes added by this module.
const (
	CodeAmountExceedsBalance   = "amount_exceeds_balance"
	CodeInvalidStateTransition = "invalid_state_transition"
)

// Handler serves the khata routes.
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

// RegisterRoutes mounts the routes (Authenticate -> TenantContext ->
// RequirePermission). Reads need khata.view; writes khata.manage.
func (h *Handler) RegisterRoutes(r fiber.Router) {
	perm := membership.RequirePermission
	view, manage := perm(membership.PermKhataView), perm(membership.PermKhataManage)
	const base = "/shops/:shopId"
	r.Get(base+"/khata", h.authn, h.tenant, view, h.accounts)
	r.Get(base+"/khata/summary", h.authn, h.tenant, view, h.summary)
	r.Post(base+"/khata/entries/:entryId/reverse", h.authn, h.tenant, manage, h.reverse)
	r.Get(base+"/customers/:customerId/khata", h.authn, h.tenant, view, h.ledger)
	r.Post(base+"/customers/:customerId/khata/debits", h.authn, h.tenant, manage, h.debit)
	r.Post(base+"/customers/:customerId/khata/payments", h.authn, h.tenant, manage, h.payment)
}

func caller(c fiber.Ctx) Caller {
	t, _ := authctx.TenantFrom(c.Context())
	return Caller{ShopID: t.ShopID, UserID: t.UserID, Role: t.Role}
}

// AccountsSummary is the summary block of the accounts list.
type AccountsSummary struct {
	TotalPendingPaise int64 `json:"totalPendingPaise"`
	CustomersWithDue  int64 `json:"customersWithDue"`
}

func (h *Handler) accounts(c fiber.Ctx) error {
	page, err := httpx.ParsePage(c)
	if err != nil {
		return err
	}
	pending, err := customer.ParseBool(c, "onlyPending")
	if err != nil {
		return err
	}
	res, err := h.svc.ListAccounts(c.Context(), caller(c).ShopID, customer.ListQuery{
		Q: c.Query("q"), HasBalance: pending, Sort: c.Query("sort"), Skip: page.Skip(), Limit: int64(page.PageSize),
	})
	if err != nil {
		return MapError(err)
	}
	return httpx.ListWithSummary(c, res.Accounts, page.Meta(res.Total),
		AccountsSummary{TotalPendingPaise: res.TotalPendingPaise, CustomersWithDue: res.CustomersWithDue})
}

func (h *Handler) summary(c fiber.Ctx) error {
	out, err := h.svc.Summary(c.Context(), caller(c).ShopID)
	if err != nil {
		return MapError(err)
	}
	return httpx.OK(c, out)
}

func (h *Handler) ledger(c fiber.Ctx) error {
	id, err := customer.ParseID(c)
	if err != nil {
		return err
	}
	page, err := httpx.ParsePage(c)
	if err != nil {
		return err
	}
	out, total, err := h.svc.CustomerLedger(c.Context(), caller(c).ShopID, id, page.Skip(), int64(page.PageSize))
	if err != nil {
		return MapError(err)
	}
	return httpx.List(c, out, page.Meta(total))
}

func (h *Handler) debit(c fiber.Ctx) error {
	id, err := customer.ParseID(c)
	if err != nil {
		return err
	}
	var in DebitInput
	if err := h.validator.BindJSON(c, &in); err != nil {
		return err
	}
	out, err := h.svc.Debit(c.Context(), caller(c), id, in)
	if err != nil {
		return MapError(err)
	}
	return httpx.Created(c, out)
}

func (h *Handler) payment(c fiber.Ctx) error {
	id, err := customer.ParseID(c)
	if err != nil {
		return err
	}
	var in PaymentInput
	if err := h.validator.BindJSON(c, &in); err != nil {
		return err
	}
	out, err := h.svc.Payment(c.Context(), caller(c), id, in)
	if err != nil {
		return MapError(err)
	}
	return httpx.Created(c, out)
}

func (h *Handler) reverse(c fiber.Ctx) error {
	id, err := bson.ObjectIDFromHex(c.Params("entryId"))
	if err != nil {
		return entryNotFound()
	}
	var in ReverseInput
	if err := h.validator.BindJSON(c, &in); err != nil {
		return err
	}
	out, err := h.svc.Reverse(c.Context(), caller(c), id, in)
	if err != nil {
		return MapError(err)
	}
	return httpx.Created(c, out)
}

func entryNotFound() error {
	return httpx.NotFound("The khata entry was not found.")
}

// MapError maps khata errors to API errors.
func MapError(err error) error {
	switch {
	case errors.Is(err, ErrEntryNotFound):
		return entryNotFound()
	case errors.Is(err, ErrBillNotFound):
		return httpx.NotFound("The bill was not found.")
	case errors.Is(err, ErrExceedsBalance), errors.Is(err, customer.ErrInsufficientBalance):
		return httpx.Conflict(CodeAmountExceedsBalance, "The amount is more than the customer owes.")
	case errors.Is(err, ErrBillNotOpen):
		return httpx.Conflict(CodeInvalidStateTransition, "The bill is cancelled or has nothing due.")
	case errors.Is(err, ErrNotReversible):
		return httpx.Conflict(CodeInvalidStateTransition, "Only manual debits and payments can be reversed, and not payments made against a cancelled bill.")
	case errors.Is(err, ErrAlreadyReversed):
		return httpx.Conflict(CodeInvalidStateTransition, "This entry has already been reversed.")
	}
	return customer.MapError(err)
}
