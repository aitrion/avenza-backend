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

// Module is a business module's HTTP handler. It mounts its routes, with
// the auth, tenant and permission middleware each route needs, on the
// versioned API router.
type Module interface {
	RegisterRoutes(r fiber.Router)
}

// Deps are the dependencies the HTTP layer needs.
type Deps struct {
	Config  config.Config
	Logger  *zap.Logger
	Health  *health.Handler
	Modules []Module
}

// New builds the Fiber app with middleware in this order:
// request ID -> request context -> request logger -> panic recovery ->
// security headers -> CORS -> routes (auth, tenant and permission
// middleware are attached per route by each module).
func New(d Deps) *fiber.App {
	fc := fiber.Config{
		AppName:      d.Config.App.Name,
		BodyLimit:    d.Config.HTTP.BodyLimitBytes,
		ReadTimeout:  d.Config.HTTP.ReadTimeout,
		WriteTimeout: d.Config.HTTP.WriteTimeout,
		IdleTimeout:  d.Config.HTTP.IdleTimeout,
		ErrorHandler: httpx.NewErrorHandler(d.Logger),
	}
	if d.Config.HTTP.TrustProxy {
		// The client IP (used for rate limits and audit) comes from
		// X-Forwarded-For, walked right to left past trusted proxy hops.
		fc.ProxyHeader = fiber.HeaderXForwardedFor
		fc.TrustProxy = true
		fc.EnableIPValidation = true
		fc.TrustProxyConfig = fiber.TrustProxyConfig{
			Proxies: d.Config.HTTP.TrustedProxies, Private: true, Loopback: true, LinkLocal: true,
		}
	}
	app := fiber.New(fc)

	app.Use(requestid.New())
	app.Use(middleware.RequestContext())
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
		ExposeHeaders:    []string{fiber.HeaderXRequestID, fiber.HeaderRetryAfter, fiber.HeaderContentDisposition}, // the filename of report CSVs
		AllowCredentials: true,
		MaxAge:           600,
	}))

	api := app.Group(APIPrefix)
	d.Health.RegisterRoutes(api)
	for _, m := range d.Modules {
		m.RegisterRoutes(api)
	}

	if d.Config.Docs.Enabled {
		registerDocs(app)
	}

	return app
}
