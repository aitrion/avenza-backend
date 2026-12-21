package catalog

import (
	"errors"
	"net/http"
	"strconv"

	"github.com/gofiber/fiber/v3"
	"go.mongodb.org/mongo-driver/v2/bson"

	"github.com/mr-keshavraj/avenza-backend/internal/inventory"
	"github.com/mr-keshavraj/avenza-backend/internal/membership"
	"github.com/mr-keshavraj/avenza-backend/internal/platform/authctx"
	"github.com/mr-keshavraj/avenza-backend/internal/platform/httpx"
	"github.com/mr-keshavraj/avenza-backend/internal/platform/validation"
)

// Error codes added by this module.
const (
	CodeSKUTaken          = "sku_taken"
	CodeBarcodeTaken      = "barcode_taken"
	CodeCategoryNameTaken = "category_name_taken"
)

// Handler serves categories, products and the product-centric inventory
// routes (stock-in, adjust, summary, low stock).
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

// RegisterRoutes mounts the routes. Every route runs Authenticate ->
// TenantContext -> RequirePermission; the shop ID always comes from the tenant.
func (h *Handler) RegisterRoutes(r fiber.Router) {
	perm := membership.RequirePermission
	const base = "/shops/:shopId"
	view, manage := perm(membership.PermCatalogView), perm(membership.PermCatalogManage)

	r.Get(base+"/categories", h.authn, h.tenant, view, h.listCategories)
	r.Post(base+"/categories", h.authn, h.tenant, manage, h.createCategory)
	r.Patch(base+"/categories/:categoryId", h.authn, h.tenant, manage, h.updateCategory)

	// lookup is registered before /products/:productId.
	r.Get(base+"/products/lookup", h.authn, h.tenant, view, h.lookup)
	r.Get(base+"/products", h.authn, h.tenant, view, h.listProducts)
	r.Post(base+"/products", h.authn, h.tenant, manage, h.createProduct)
	r.Get(base+"/products/:productId", h.authn, h.tenant, view, h.getProduct)
	r.Patch(base+"/products/:productId", h.authn, h.tenant, manage, h.updateProduct)
	r.Post(base+"/products/:productId/deactivate", h.authn, h.tenant, manage, h.deactivate)
	r.Post(base+"/products/:productId/activate", h.authn, h.tenant, manage, h.activate)
	r.Post(base+"/products/:productId/stock-in", h.authn, h.tenant, perm(membership.PermInventoryStockIn), h.stockIn)
	r.Post(base+"/products/:productId/adjust", h.authn, h.tenant, perm(membership.PermInventoryAdjust), h.adjust)

	invView := perm(membership.PermInventoryView)
	r.Get(base+"/inventory/summary", h.authn, h.tenant, invView, h.summary)
	r.Get(base+"/inventory/low-stock", h.authn, h.tenant, invView, h.lowStock)
}

func caller(c fiber.Ctx) Caller {
	t, _ := authctx.TenantFrom(c.Context())
	return CallerFrom(t)
}

// ---- categories ----

func (h *Handler) listCategories(c fiber.Ctx) error {
	out, err := h.svc.ListCategories(c.Context(), caller(c), c.Query("status"))
	if err != nil {
		return mapError(err)
	}
	return httpx.OK(c, out)
}

func (h *Handler) createCategory(c fiber.Ctx) error {
	var req CategoryInput
	if err := h.validator.BindJSON(c, &req); err != nil {
		return err
	}
	v, err := h.svc.CreateCategory(c.Context(), caller(c), req)
	if err != nil {
		return mapError(err)
	}
	return httpx.Created(c, v)
}

func (h *Handler) updateCategory(c fiber.Ctx) error {
	id, err := bson.ObjectIDFromHex(c.Params("categoryId"))
	if err != nil {
		return categoryNotFound()
	}
	var req CategoryPatch
	if err := h.validator.BindJSON(c, &req); err != nil {
		return err
	}
	v, err := h.svc.UpdateCategory(c.Context(), caller(c), id, req)
	if err != nil {
		return mapError(err)
	}
	return httpx.OK(c, v)
}

// ---- products ----

func (h *Handler) listProducts(c fiber.Ctx) error {
	page, err := httpx.ParsePage(c)
	if err != nil {
		return err
	}
	out, total, err := h.svc.ListProducts(c.Context(), caller(c), ProductQuery{
		Q: c.Query("q"), CategoryID: c.Query("categoryId"), Status: c.Query("status"), Stock: c.Query("stock"),
		Sort: c.Query("sort"), Skip: page.Skip(), Limit: int64(page.PageSize),
	})
	if err != nil {
		return mapError(err)
	}
	return httpx.List(c, out, page.Meta(total))
}

func (h *Handler) lookup(c fiber.Ctx) error {
	v, err := h.svc.Lookup(c.Context(), caller(c), c.Query("code"))
	if err != nil {
		return mapError(err)
	}
	return httpx.OK(c, v)
}

func (h *Handler) getProduct(c fiber.Ctx) error {
	id, err := productID(c)
	if err != nil {
		return err
	}
	v, err := h.svc.GetProduct(c.Context(), caller(c), id)
	if err != nil {
		return mapError(err)
	}
	return httpx.OK(c, v)
}

func (h *Handler) createProduct(c fiber.Ctx) error {
	var req ProductInput
	if err := h.validator.BindJSON(c, &req); err != nil {
		return err
	}
	v, err := h.svc.CreateProduct(c.Context(), caller(c), req)
	if err != nil {
		return mapError(err)
	}
	return httpx.Created(c, v)
}

func (h *Handler) updateProduct(c fiber.Ctx) error {
	id, err := productID(c)
	if err != nil {
		return err
	}
	var req ProductPatch
	if err := h.validator.BindJSON(c, &req); err != nil {
		return err
	}
	v, err := h.svc.UpdateProduct(c.Context(), caller(c), id, req)
	if err != nil {
		return mapError(err)
	}
	return httpx.OK(c, v)
}

func (h *Handler) deactivate(c fiber.Ctx) error {
	id, err := productID(c)
	if err != nil {
		return err
	}
	v, err := h.svc.Deactivate(c.Context(), caller(c), id)
	if err != nil {
		return mapError(err)
	}
	return httpx.OK(c, v)
}

func (h *Handler) activate(c fiber.Ctx) error {
	id, err := productID(c)
	if err != nil {
		return err
	}
	v, err := h.svc.Activate(c.Context(), caller(c), id)
	if err != nil {
		return mapError(err)
	}
	return httpx.OK(c, v)
}

func (h *Handler) stockIn(c fiber.Ctx) error {
	id, err := productID(c)
	if err != nil {
		return err
	}
	var req StockInInput
	if err := h.validator.BindJSON(c, &req); err != nil {
		return err
	}
	v, err := h.svc.StockIn(c.Context(), caller(c), id, req)
	if err != nil {
		return mapError(err)
	}
	return httpx.OK(c, v)
}

func (h *Handler) adjust(c fiber.Ctx) error {
	id, err := productID(c)
	if err != nil {
		return err
	}
	var req AdjustInput
	if err := h.validator.BindJSON(c, &req); err != nil {
		return err
	}
	v, err := h.svc.Adjust(c.Context(), caller(c), id, req)
	if err != nil {
		return mapError(err)
	}
	return httpx.OK(c, v)
}

// ---- inventory views ----

func (h *Handler) summary(c fiber.Ctx) error {
	v, err := h.svc.Summary(c.Context(), caller(c))
	if err != nil {
		return mapError(err)
	}
	return httpx.OK(c, v)
}

func (h *Handler) lowStock(c fiber.Ctx) error {
	limit := 0
	if raw := c.Query("limit"); raw != "" {
		n, err := strconv.Atoi(raw)
		if err != nil || n < 1 || n > MaxLowStockLimit {
			return validation.Field("limit", "max", "Must be a whole number from 1 to 100.")
		}
		limit = n
	}
	out, err := h.svc.LowStock(c.Context(), caller(c), limit)
	if err != nil {
		return mapError(err)
	}
	return httpx.OK(c, out)
}

func productID(c fiber.Ctx) (bson.ObjectID, error) {
	id, err := bson.ObjectIDFromHex(c.Params("productId"))
	if err != nil {
		return bson.ObjectID{}, productNotFound()
	}
	return id, nil
}

func productNotFound() error  { return httpx.NotFound("The product was not found.") }
func categoryNotFound() error { return httpx.NotFound("The category was not found.") }

func takenDetails(field, message string) []validation.FieldError {
	return []validation.FieldError{{Field: field, Rule: "unique", Message: message}}
}

// mapError maps catalogue and inventory errors to API errors.
func mapError(err error) error {
	switch {
	case errors.Is(err, ErrProductNotFound):
		return productNotFound()
	case errors.Is(err, ErrCategoryNotFound):
		return categoryNotFound()
	case errors.Is(err, ErrSKUTaken):
		const msg = "Another product in this shop already uses this SKU."
		return httpx.Conflict(CodeSKUTaken, msg).WithDetails(takenDetails("sku", msg))
	case errors.Is(err, ErrBarcodeTaken):
		const msg = "Another product in this shop already uses this barcode."
		return httpx.Conflict(CodeBarcodeTaken, msg).WithDetails(takenDetails("barcode", msg))
	case errors.Is(err, ErrCategoryNameTaken):
		const msg = "A category with this name already exists here."
		return httpx.Conflict(CodeCategoryNameTaken, msg).WithDetails(takenDetails("name", msg))
	case errors.Is(err, ErrConflict):
		return httpx.Conflict(httpx.CodeConflict, "The product was changed by someone else. Reload it and try again.")
	case errors.Is(err, ErrInvalidTransition):
		return httpx.NewError(http.StatusConflict, "invalid_state_transition", "The product is not in a state that allows this action.")
	case errors.Is(err, ErrPriceForbidden):
		return httpx.Forbidden("You do not have permission to change prices or tax.")
	}
	return inventory.MapError(err)
}
