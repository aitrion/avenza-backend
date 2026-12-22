// Package middleware contains cross-cutting HTTP middleware. It holds no
// business logic; auth, tenant and permission middleware live with the auth
// and membership modules.
package middleware

import (
	"fmt"
	"runtime/debug"
	"strings"
	"time"

	"github.com/gofiber/fiber/v3"
	"github.com/gofiber/fiber/v3/middleware/recover"
	"github.com/gofiber/fiber/v3/middleware/requestid"
	"go.uber.org/zap"
	"go.uber.org/zap/zapcore"

	"github.com/mr-keshavraj/avenza-backend/internal/platform/httpx"
	"github.com/mr-keshavraj/avenza-backend/internal/platform/reqctx"
)

// maxUserAgent bounds the user agent stored with sessions and audit entries.
const maxUserAgent = 256

// RequestContext stores request metadata (request ID, client IP, user agent,
// X-Client type) in the request's context.Context for services and audit.
// It must run after the requestid middleware.
func RequestContext() fiber.Handler {
	return func(c fiber.Ctx) error {
		client := reqctx.ClientWeb
		if strings.EqualFold(strings.TrimSpace(c.Get("X-Client")), reqctx.ClientMobile) {
			client = reqctx.ClientMobile
		}
		ua := c.Get(fiber.HeaderUserAgent)
		if len(ua) > maxUserAgent {
			ua = ua[:maxUserAgent]
		}
		c.SetContext(reqctx.With(c.Context(), reqctx.Meta{
			RequestID: requestid.FromContext(c),
			IP:        c.IP(),
			UserAgent: ua,
			Client:    client,
		}))
		return c.Next()
	}
}

// RequestLogger logs one structured line per request. It resolves errors
// through the app's error handler first so the logged status is the status
// the client actually received.
//
// Request/response bodies, headers and query strings are deliberately not
// logged: they can contain passwords, OTPs, tokens and personal data. Paths
// with a :token parameter are logged as the route pattern (httpx.SafePath).
func RequestLogger(log *zap.Logger) fiber.Handler {
	return func(c fiber.Ctx) error {
		start := time.Now()

		if chainErr := c.Next(); chainErr != nil {
			if err := c.App().ErrorHandler(c, chainErr); err != nil {
				_ = c.SendStatus(fiber.StatusInternalServerError)
			}
		}

		status := c.Response().StatusCode()
		level := zapcore.InfoLevel
		switch {
		case status >= fiber.StatusInternalServerError:
			level = zapcore.ErrorLevel
		case status >= fiber.StatusBadRequest:
			level = zapcore.WarnLevel
		}

		log.Log(level, "http request",
			zap.String("requestId", requestid.FromContext(c)),
			zap.String("method", c.Method()),
			zap.String("path", httpx.SafePath(c)),
			zap.String("route", c.Route().Path),
			zap.Int("status", status),
			zap.Duration("latency", time.Since(start)),
			zap.String("ip", c.IP()),
			zap.Int("bytesOut", len(c.Response().Body())),
		)
		return nil
	}
}

// Recover converts panics into errors handled by the central error handler
// (a generic 500 for the client) and logs the panic with its real stack.
func Recover(log *zap.Logger) fiber.Handler {
	return recover.New(recover.Config{
		EnableStackTrace: true,
		StackTraceHandler: func(c fiber.Ctx, r any) {
			log.Error("panic recovered",
				zap.String("requestId", requestid.FromContext(c)),
				zap.String("method", c.Method()),
				zap.String("path", httpx.SafePath(c)),
				zap.String("panic", fmt.Sprint(r)),
				zap.ByteString("stack", debug.Stack()),
			)
		},
	})
}

// IPLimiter is a per-key rate limiter (implemented by *ratelimit.Limiter).
type IPLimiter interface {
	Allow(key string) error
}

// RateLimitByIP allows each client IP at most the limiter's budget for
// the routes it is mounted on; over the budget the request fails with
// 429 rate_limited and a Retry-After header. scope separates budgets
// that share one limiter.
func RateLimitByIP(l IPLimiter, scope string) fiber.Handler {
	return func(c fiber.Ctx) error {
		if err := l.Allow(scope + ":" + c.IP()); err != nil {
			return err
		}
		return c.Next()
	}
}
