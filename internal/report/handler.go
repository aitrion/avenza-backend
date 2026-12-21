package report

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"strings"

	"github.com/gofiber/fiber/v3"

	"github.com/mr-keshavraj/avenza-backend/internal/membership"
	"github.com/mr-keshavraj/avenza-backend/internal/platform/authctx"
	"github.com/mr-keshavraj/avenza-backend/internal/platform/httpx"
	"github.com/mr-keshavraj/avenza-backend/internal/platform/validation"
)

// Handler serves the dashboards and reports.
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

// RegisterRoutes mounts the routes (Authenticate -> TenantContext ->
// RequirePermission). The owner dashboard and every report need
// report.view; the caller's own dashboard needs bill.create.
func (h *Handler) RegisterRoutes(r fiber.Router) {
	perm := membership.RequirePermission
	reports := perm(membership.PermReportView)
	const base = "/shops/:shopId"
	r.Get(base+"/dashboard", h.authn, h.tenant, reports, h.dashboard)
	r.Get(base+"/dashboard/me", h.authn, h.tenant, perm(membership.PermBillCreate), h.myDashboard)
	for name, build := range map[string]func(context.Context, Caller, Query) (Report, error){
		"sales":     wrap(h.svc.Sales),
		"products":  wrap(h.svc.Products),
		"employees": wrap(h.svc.Employees),
		"payments":  wrap(h.svc.Payments),
		"tax":       wrap(h.svc.Tax),
		"inventory": wrap(h.svc.Inventory),
		"khata":     wrap(h.svc.Khata),
	} {
		r.Get(base+"/reports/"+name, h.authn, h.tenant, reports, h.report(build))
	}
}

func wrap[R Report](f func(context.Context, Caller, Query) (R, error)) func(context.Context, Caller, Query) (Report, error) {
	return func(ctx context.Context, c Caller, q Query) (Report, error) {
		r, err := f(ctx, c, q)
		if err != nil {
			return nil, err
		}
		return r, nil
	}
}

func caller(c fiber.Ctx) (Caller, error) {
	t, ok := authctx.TenantFrom(c.Context())
	if !ok {
		return Caller{}, httpx.Internal(errors.New("report: route without TenantContext"))
	}
	return CallerFrom(t), nil
}

func (h *Handler) dashboard(c fiber.Ctx) error {
	cl, err := caller(c)
	if err != nil {
		return err
	}
	out, err := h.svc.Dashboard(c.Context(), cl)
	if err != nil {
		return err
	}
	return httpx.OK(c, out)
}

func (h *Handler) myDashboard(c fiber.Ctx) error {
	cl, err := caller(c)
	if err != nil {
		return err
	}
	out, err := h.svc.MyDashboard(c.Context(), cl)
	if err != nil {
		return err
	}
	return httpx.OK(c, out)
}

// report serves a report as JSON, or as a CSV download with ?format=csv.
func (h *Handler) report(build func(context.Context, Caller, Query) (Report, error)) fiber.Handler {
	return func(c fiber.Ctx) error {
		format := strings.TrimSpace(c.Query("format"))
		if format != "" && format != "json" && format != "csv" {
			return validation.Field("format", "oneof", "Must be json or csv.")
		}
		cl, err := caller(c)
		if err != nil {
			return err
		}
		rep, err := build(c.Context(), cl, Query{From: c.Query("from"), To: c.Query("to"), GroupBy: c.Query("groupBy")})
		if err != nil {
			return err
		}
		if format != "csv" {
			return httpx.OK(c, rep)
		}
		body, err := rep.Table().Bytes()
		if err != nil {
			return httpx.Internal(fmt.Errorf("report: encode csv: %w", err))
		}
		c.Set(fiber.HeaderContentType, "text/csv; charset=utf-8")
		c.Set(fiber.HeaderContentDisposition, `attachment; filename="`+Filename(rep.Name(), rep.Period())+`"`)
		c.Set(fiber.HeaderCacheControl, "no-store")
		return c.Status(http.StatusOK).Send(body)
	}
}
