package marketplace

import (
	"errors"
	"time"

	"github.com/gofiber/fiber/v3"

	"github.com/mr-keshavraj/avenza-backend/internal/platform/httpx"
	"github.com/mr-keshavraj/avenza-backend/internal/platform/middleware"
	"github.com/mr-keshavraj/avenza-backend/internal/platform/ratelimit"
	"github.com/mr-keshavraj/avenza-backend/internal/shop"
)

// Public rate limit: requests per client IP per window, shared by every
// public marketplace endpoint.
const (
	PublicLimit  = 120
	PublicWindow = time.Minute
)

// NewPublicLimiter creates the per-IP limiter for the public endpoints.
func NewPublicLimiter() *ratelimit.Limiter { return ratelimit.New(PublicLimit, PublicWindow) }

// Handler serves /marketplace.
type Handler struct {
	svc     *Service
	authn   fiber.Handler
	limiter middleware.IPLimiter
}

// NewHandler creates the handler. limiter rate-limits the public routes
// per client IP; authn guards payment-options.
func NewHandler(svc *Service, authn fiber.Handler, limiter middleware.IPLimiter) *Handler {
	return &Handler{svc: svc, authn: authn, limiter: limiter}
}

// RegisterRoutes mounts the routes. The public payment QR image is served
// by the shop module (GET /marketplace/shops/{shopId}/payment-qr).
func (h *Handler) RegisterRoutes(r fiber.Router) {
	limit := middleware.RateLimitByIP(h.limiter, "marketplace")
	r.Get("/marketplace/shops", limit, h.listShops)
	r.Get("/marketplace/shops/:shopIdOrSlug", limit, h.getShop)
	r.Get("/marketplace/shops/:shopId/products", limit, h.shopProducts)
	r.Get("/marketplace/shops/:shopId/payment-options", h.authn, h.paymentOptions)
	r.Get("/marketplace/products/search", limit, h.search)
	r.Get("/marketplace/categories", limit, h.categories)
}

func page(c fiber.Ctx) (Page, httpx.Page, error) {
	p, err := httpx.ParsePage(c)
	if err != nil {
		return Page{}, httpx.Page{}, err
	}
	return Page{Skip: p.Skip(), Limit: int64(p.PageSize)}, p, nil
}

func (h *Handler) listShops(c fiber.Ctx) error {
	pg, p, err := page(c)
	if err != nil {
		return err
	}
	out, total, err := h.svc.ListShops(c.Context(), ShopsQuery{PinCode: c.Query("pinCode"), Q: c.Query("q"), Page: pg})
	if err != nil {
		return MapError(err)
	}
	return httpx.List(c, out, p.Meta(total))
}

func (h *Handler) getShop(c fiber.Ctx) error {
	v, err := h.svc.GetShop(c.Context(), c.Params("shopIdOrSlug"))
	if err != nil {
		return MapError(err)
	}
	return httpx.OK(c, v)
}

func (h *Handler) shopProducts(c fiber.Ctx) error {
	pg, p, err := page(c)
	if err != nil {
		return err
	}
	out, total, err := h.svc.ShopProducts(c.Context(), c.Params("shopId"), ProductsQuery{
		Q: c.Query("q"), CategoryID: c.Query("categoryId"), InStock: c.Query("inStock"), Sort: c.Query("sort"), Page: pg,
	})
	if err != nil {
		return MapError(err)
	}
	return httpx.List(c, out, p.Meta(total))
}

func (h *Handler) search(c fiber.Ctx) error {
	pg, p, err := page(c)
	if err != nil {
		return err
	}
	out, total, err := h.svc.Search(c.Context(), SearchQuery{
		PinCode: c.Query("pinCode"), Q: c.Query("q"), CategoryName: c.Query("categoryName"), Page: pg,
	})
	if err != nil {
		return MapError(err)
	}
	return httpx.List(c, out, p.Meta(total))
}

func (h *Handler) categories(c fiber.Ctx) error {
	out, err := h.svc.Categories(c.Context(), c.Query("pinCode"))
	if err != nil {
		return MapError(err)
	}
	return httpx.OK(c, out)
}

func (h *Handler) paymentOptions(c fiber.Ctx) error {
	v, err := h.svc.PaymentOptions(c.Context(), c.Params("shopId"))
	if err != nil {
		return MapError(err)
	}
	return httpx.OK(c, v)
}

// MapError maps marketplace errors to API errors.
func MapError(err error) error {
	if errors.Is(err, shop.ErrNotFound) {
		return httpx.NotFound("The shop was not found.")
	}
	return err
}
