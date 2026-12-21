package inventory

import (
	"errors"
	"net/http"

	"github.com/gofiber/fiber/v3"

	"github.com/mr-keshavraj/avenza-backend/internal/membership"
	"github.com/mr-keshavraj/avenza-backend/internal/platform/authctx"
	"github.com/mr-keshavraj/avenza-backend/internal/platform/httpx"
)

// CodeInsufficientStock is the error code (409) for a stock change that
// would take stock below zero.
const CodeInsufficientStock = "insufficient_stock"

// Handler serves GET /shops/{shopId}/stock-movements. Stock-in, adjust,
// the stock summary and the low-stock list are product views served by
// the catalogue handler.
type Handler struct {
	svc    *Service
	authn  fiber.Handler
	tenant fiber.Handler
}

// NewHandler creates the handler. authn authenticates; tenant is the
// membership TenantContext middleware.
func NewHandler(svc *Service, authn, tenant fiber.Handler) *Handler {
	return &Handler{svc: svc, authn: authn, tenant: tenant}
}

// RegisterRoutes mounts the routes (Authenticate -> TenantContext -> RequirePermission).
func (h *Handler) RegisterRoutes(r fiber.Router) {
	r.Get("/shops/:shopId/stock-movements", h.authn, h.tenant, membership.RequirePermission(membership.PermInventoryView), h.list)
}

func (h *Handler) list(c fiber.Ctx) error {
	page, err := httpx.ParsePage(c)
	if err != nil {
		return err
	}
	t, _ := authctx.TenantFrom(c.Context())
	out, total, err := h.svc.Movements(c.Context(), t.ShopID, MovementQuery{
		ProductID: c.Query("productId"), Type: c.Query("type"), From: c.Query("from"), To: c.Query("to"),
		Skip: page.Skip(), Limit: int64(page.PageSize),
	})
	if err != nil {
		return MapError(err)
	}
	return httpx.List(c, out, page.Meta(total))
}

// InsufficientDetails is the details object of an insufficient_stock error.
type InsufficientDetails struct {
	ProductID string `json:"productId"`
	Available int64  `json:"available"`
	Reserved  int64  `json:"reserved"`
	Requested int64  `json:"requested"`
}

// MapError maps inventory errors to API errors. Other modules that call
// the inventory service (bills, orders) can reuse it.
func MapError(err error) error {
	var se *StockError
	switch {
	case errors.As(err, &se):
		msg := "Not enough stock is available."
		if errors.Is(err, ErrInsufficientReserved) {
			msg = "Not enough stock is reserved."
		}
		return httpx.NewError(http.StatusConflict, CodeInsufficientStock, msg).WithDetails(InsufficientDetails{
			ProductID: se.ProductID.Hex(), Available: se.Available, Reserved: se.Reserved, Requested: se.Requested,
		})
	case errors.Is(err, ErrProductNotFound):
		return httpx.NotFound("The product was not found.")
	case errors.Is(err, ErrConflict):
		return httpx.Conflict(httpx.CodeConflict, "The stock changed while it was being updated. Please try again.")
	}
	return err
}
