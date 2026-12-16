package health

import (
	"net/http"

	"github.com/gofiber/fiber/v3"
	"github.com/gofiber/fiber/v3/middleware/requestid"
	"go.uber.org/zap"

	"github.com/mr-keshavraj/avenza-backend/internal/platform/httpx"
)

// Handler exposes health endpoints over HTTP.
type Handler struct {
	svc *Service
	log *zap.Logger
}

// NewHandler creates a health HTTP handler.
func NewHandler(svc *Service, log *zap.Logger) *Handler {
	return &Handler{svc: svc, log: log}
}

// RegisterRoutes mounts health routes on the versioned API router.
func (h *Handler) RegisterRoutes(r fiber.Router) {
	r.Get("/health", h.readiness)
	r.Get("/health/live", h.liveness)
}

// readiness reports API and database status: 200 when every dependency is
// up, 503 otherwise. Load balancers use this to route traffic.
func (h *Handler) readiness(c fiber.Ctx) error {
	report, err := h.svc.Check(c.Context())
	if err != nil {
		h.log.Warn("health check failed",
			zap.String("requestId", requestid.FromContext(c)),
			zap.Error(err),
		)
		return httpx.JSON(c, http.StatusServiceUnavailable, report, nil)
	}
	return httpx.OK(c, report)
}

// liveness reports only that the process is serving requests. It does not
// touch dependencies, so a database outage does not cause restarts.
func (h *Handler) liveness(c fiber.Ctx) error {
	return httpx.OK(c, fiber.Map{"status": StatusOK})
}
