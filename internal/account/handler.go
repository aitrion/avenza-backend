package account

import (
	"strings"

	"github.com/gofiber/fiber/v3"
	"go.mongodb.org/mongo-driver/v2/bson"

	"github.com/mr-keshavraj/avenza-backend/internal/platform/authctx"
	"github.com/mr-keshavraj/avenza-backend/internal/platform/httpx"
	"github.com/mr-keshavraj/avenza-backend/internal/platform/validation"
)

// Handler serves /me/bills and /me/khata.
type Handler struct {
	svc   *Service
	authn fiber.Handler
}

// NewHandler creates the handler. authn authenticates.
func NewHandler(svc *Service, authn fiber.Handler) *Handler {
	return &Handler{svc: svc, authn: authn}
}

// RegisterRoutes mounts the routes (Bearer; the service requires a verified email).
func (h *Handler) RegisterRoutes(r fiber.Router) {
	r.Get("/me/bills", h.authn, h.bills)
	r.Get("/me/bills/:billId", h.authn, h.bill)
	r.Get("/me/khata", h.authn, h.khataOverview)
	r.Get("/me/khata/:shopId", h.authn, h.khataLedger)
}

func userID(c fiber.Ctx) bson.ObjectID {
	p, _ := authctx.PrincipalFrom(c.Context())
	return p.UserID
}

func notFound() error { return httpx.NotFound("The record was not found.") }

func (h *Handler) bills(c fiber.Ctx) error {
	p, err := httpx.ParsePage(c)
	if err != nil {
		return err
	}
	var shopID *bson.ObjectID
	if raw := strings.TrimSpace(c.Query("shopId")); raw != "" {
		id, err := bson.ObjectIDFromHex(raw)
		if err != nil {
			return validation.Field("shopId", "objectid", "Must be a shop ID.")
		}
		shopID = &id
	}
	out, total, err := h.svc.Bills(c.Context(), userID(c), shopID, p.Skip(), int64(p.PageSize))
	if err != nil {
		return MapError(err)
	}
	return httpx.List(c, out, p.Meta(total))
}

func (h *Handler) bill(c fiber.Ctx) error {
	id, err := bson.ObjectIDFromHex(c.Params("billId"))
	if err != nil {
		return notFound()
	}
	v, err := h.svc.Bill(c.Context(), userID(c), id)
	if err != nil {
		return MapError(err)
	}
	return httpx.OK(c, v)
}

func (h *Handler) khataOverview(c fiber.Ctx) error {
	v, err := h.svc.KhataOverview(c.Context(), userID(c))
	if err != nil {
		return MapError(err)
	}
	return httpx.OK(c, v)
}

func (h *Handler) khataLedger(c fiber.Ctx) error {
	shopID, err := bson.ObjectIDFromHex(c.Params("shopId"))
	if err != nil {
		return notFound()
	}
	p, err := httpx.ParsePage(c)
	if err != nil {
		return err
	}
	v, total, err := h.svc.KhataLedger(c.Context(), userID(c), shopID, p.Skip(), int64(p.PageSize))
	if err != nil {
		return MapError(err)
	}
	return httpx.List(c, v, p.Meta(total))
}
