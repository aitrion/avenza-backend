package staff

import (
	"context"
	"errors"
	"net/http"

	"github.com/gofiber/fiber/v3"
	"go.mongodb.org/mongo-driver/v2/bson"

	"github.com/mr-keshavraj/avenza-backend/internal/invitation"
	"github.com/mr-keshavraj/avenza-backend/internal/membership"
	"github.com/mr-keshavraj/avenza-backend/internal/platform/authctx"
	"github.com/mr-keshavraj/avenza-backend/internal/platform/httpx"
	"github.com/mr-keshavraj/avenza-backend/internal/platform/validation"
)

// Error codes added by this module.
const (
	CodeEmailTaken             = "email_taken"
	CodeInvalidStateTransition = "invalid_state_transition"
)

// Handler serves /shops/{shopId}/employees.
type Handler struct {
	svc       *Service
	validator *httpx.Validator
	authn     fiber.Handler
	tenant    fiber.Handler
}

// NewHandler creates the employees handler. authn authenticates; tenant is
// the membership TenantContext middleware.
func NewHandler(svc *Service, v *httpx.Validator, authn, tenant fiber.Handler) *Handler {
	return &Handler{svc: svc, validator: v, authn: authn, tenant: tenant}
}

// RegisterRoutes mounts the employee routes. Every route runs
// Authenticate -> TenantContext -> RequirePermission.
func (h *Handler) RegisterRoutes(r fiber.Router) {
	view := membership.RequirePermission(membership.PermStaffView)
	manage := membership.RequirePermission(membership.PermStaffManage)
	const base = "/shops/:shopId/employees"
	r.Get(base+"/permission-options", h.authn, h.tenant, view, h.options)
	r.Get(base, h.authn, h.tenant, view, h.list)
	r.Post(base, h.authn, h.tenant, manage, h.invite)
	r.Patch(base+"/:membershipId", h.authn, h.tenant, manage, h.updateOverrides)
	r.Post(base+"/:membershipId/disable", h.authn, h.tenant, manage, h.disable)
	r.Post(base+"/:membershipId/enable", h.authn, h.tenant, manage, h.enable)
	r.Post(base+"/:membershipId/resend-invite", h.authn, h.tenant, manage, h.resend)
}

func tenantActor(c fiber.Ctx) (authctx.Tenant, Actor) {
	t, _ := authctx.TenantFrom(c.Context())
	p, _ := authctx.PrincipalFrom(c.Context())
	return t, Actor{UserID: t.UserID, MembershipID: t.MembershipID, Role: t.Role, PlatformRole: p.PlatformRole}
}

func (h *Handler) options(c fiber.Ctx) error {
	return httpx.OK(c, h.svc.PermissionOptions())
}

func (h *Handler) list(c fiber.Ctx) error {
	t, _ := tenantActor(c)
	out, err := h.svc.List(c.Context(), t.ShopID, c.Query("status"))
	if err != nil {
		return mapError(err)
	}
	return httpx.OK(c, out)
}

func (h *Handler) invite(c fiber.Ctx) error {
	var req InviteInput
	if err := h.validator.BindJSON(c, &req); err != nil {
		return err
	}
	t, actor := tenantActor(c)
	e, err := h.svc.Invite(c.Context(), actor, t.ShopID, req)
	if err != nil {
		return mapError(err)
	}
	return httpx.Created(c, e)
}

func (h *Handler) updateOverrides(c fiber.Ctx) error {
	id, err := membershipID(c)
	if err != nil {
		return err
	}
	var req OverridesInput
	if err := h.validator.BindJSON(c, &req); err != nil {
		return err
	}
	if req.Overrides == nil {
		return validation.Field("overrides", "required", "This field is required.")
	}
	t, actor := tenantActor(c)
	e, err := h.svc.UpdateOverrides(c.Context(), actor, t.ShopID, id, *req.Overrides)
	if err != nil {
		return mapError(err)
	}
	return httpx.OK(c, e)
}

func (h *Handler) disable(c fiber.Ctx) error {
	return h.action(c, h.svc.Disable, http.StatusOK)
}

func (h *Handler) enable(c fiber.Ctx) error {
	return h.action(c, h.svc.Enable, http.StatusOK)
}

func (h *Handler) resend(c fiber.Ctx) error {
	return h.action(c, h.svc.ResendInvite, http.StatusAccepted)
}

type actionFunc func(ctx context.Context, actor Actor, shopID, id bson.ObjectID) (Employee, error)

func (h *Handler) action(c fiber.Ctx, fn actionFunc, status int) error {
	id, err := membershipID(c)
	if err != nil {
		return err
	}
	t, actor := tenantActor(c)
	e, err := fn(c.Context(), actor, t.ShopID, id)
	if err != nil {
		return mapError(err)
	}
	return httpx.JSON(c, status, e, nil)
}

func membershipID(c fiber.Ctx) (bson.ObjectID, error) {
	id, err := bson.ObjectIDFromHex(c.Params("membershipId"))
	if err != nil {
		return bson.ObjectID{}, employeeNotFound()
	}
	return id, nil
}

func employeeNotFound() error {
	return httpx.NotFound("The employee was not found.")
}

// mapError maps staff errors to API errors.
func mapError(err error) error {
	switch {
	case errors.Is(err, ErrNotFound), errors.Is(err, membership.ErrNotFound):
		return employeeNotFound()
	case errors.Is(err, ErrEmailTaken):
		return httpx.Conflict(CodeEmailTaken, "This email already belongs to a member of this shop.")
	case errors.Is(err, ErrOwnerProtected):
		return httpx.Forbidden("Shop owners cannot be changed here.")
	case errors.Is(err, ErrSelf):
		return httpx.Forbidden("You cannot change your own access.")
	case errors.Is(err, ErrInvalidTransition):
		return httpx.Conflict(CodeInvalidStateTransition, "The employee is not in a state that allows this action.")
	case errors.Is(err, ErrAlreadyAccepted):
		return httpx.Conflict(httpx.CodeConflict, "The invitation has already been accepted.")
	case errors.Is(err, invitation.ErrShopNotFound):
		return httpx.NotFound("The shop was not found.")
	}
	return err
}
