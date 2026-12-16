// Package server assembles the Fiber application: global middleware, the
// versioned API router and module routes.
package server

import (
	"strings"

	"github.com/gofiber/fiber/v3"
	"github.com/gofiber/fiber/v3/middleware/cors"
	"github.com/gofiber/fiber/v3/middleware/helmet"
	"github.com/gofiber/fiber/v3/middleware/requestid"
	"go.uber.org/zap"

	"github.com/mr-keshavraj/avenza-backend/internal/health"
	"github.com/mr-keshavraj/avenza-backend/internal/platform/config"
	"github.com/mr-keshavraj/avenza-backend/internal/platform/httpx"
	"github.com/mr-keshavraj/avenza-backend/internal/platform/middleware"
)

// APIPrefix is the base path for version 1 of the API.
const APIPrefix = "/api/v1"

// Deps are the dependencies the HTTP layer needs. Add module handlers here
// as modules are implemented.
type Deps struct {
	Config config.Config
	Logger *zap.Logger
	Health *health.Handler
}

// New builds the Fiber app with middleware in this order:
// request ID -> request logger -> panic recovery -> security headers -> CORS -> routes.
func New(d Deps) *fiber.App {
	app := fiber.New(fiber.Config{
		AppName:      d.Config.App.Name,
		BodyLimit:    d.Config.HTTP.BodyLimitBytes,
		ReadTimeout:  d.Config.HTTP.ReadTimeout,
		WriteTimeout: d.Config.HTTP.WriteTimeout,
		IdleTimeout:  d.Config.HTTP.IdleTimeout,
		ErrorHandler: httpx.NewErrorHandler(d.Logger),
	})

	app.Use(requestid.New())
	app.Use(middleware.RequestLogger(d.Logger))
	app.Use(middleware.Recover(d.Logger))
	app.Use(helmet.New(helmet.Config{
		// The docs page loads Swagger UI assets from a CDN; it is disabled in production.
		Next: func(c fiber.Ctx) bool { return strings.HasPrefix(c.Path(), docsPath) },
	}))
	app.Use(cors.New(cors.Config{
		AllowOrigins:     d.Config.CORS.AllowedOrigins,
		AllowMethods:     []string{fiber.MethodGet, fiber.MethodPost, fiber.MethodPut, fiber.MethodPatch, fiber.MethodDelete, fiber.MethodOptions},
		AllowHeaders:     []string{fiber.HeaderAuthorization, fiber.HeaderContentType, fiber.HeaderXRequestID, "Idempotency-Key", "X-Client", "X-Requested-With"},
		ExposeHeaders:    []string{fiber.HeaderXRequestID},
		AllowCredentials: true,
		MaxAge:           600,
	}))

	api := app.Group(APIPrefix)
	d.Health.RegisterRoutes(api)

	if d.Config.Docs.Enabled {
		registerDocs(app)
	}

	return app
}
