package membership

import (
	"context"
	"errors"
	"net/http"

	"github.com/gofiber/fiber/v3"
	"go.mongodb.org/mongo-driver/v2/bson"

	"github.com/mr-keshavraj/avenza-backend/internal/platform/authctx"
	"github.com/mr-keshavraj/avenza-backend/internal/platform/httpx"
)

// TenantResolver resolves the caller's tenant for a shop (implemented by Service).
type TenantResolver interface {
	ResolveTenant(ctx context.Context, userID, shopID bson.ObjectID) (authctx.Tenant, error)
}

// Error codes for unusable shops.
const (
	CodeShopInactive = "shop_inactive"
	CodeShopExpired  = "shop_expired"
)

// TenantContext authorises the :shopId path parameter for the authenticated
// caller and stores the tenant in the request context. Mount it after the
// auth middleware on every /shops/:shopId route group:
//
//	no active membership, unknown or malformed shop ID -> 404 not_found
//	shop suspended or not yet valid                    -> 403 shop_inactive
//	shop past validTo                                  -> 403 shop_expired
func TenantContext(resolver TenantResolver) fiber.Handler {
	return func(c fiber.Ctx) error {
		p, ok := authctx.PrincipalFrom(c.Context())
		if !ok {
			return httpx.Unauthorized("Authentication is required.")
		}
		shopID, err := bson.ObjectIDFromHex(c.Params("shopId"))
		if err != nil {
			return shopNotFound()
		}
		t, err := resolver.ResolveTenant(c.Context(), p.UserID, shopID)
		switch {
		case errors.Is(err, ErrNotFound):
			return shopNotFound()
		case errors.Is(err, ErrShopInactive):
			return httpx.NewError(http.StatusForbidden, CodeShopInactive, "This shop is not active. Contact AVENZA support.")
		case errors.Is(err, ErrShopExpired):
			return httpx.NewError(http.StatusForbidden, CodeShopExpired, "This shop's AVENZA validity has ended. Contact AVENZA support to renew.")
		case err != nil:
			return err
		}
		c.SetContext(authctx.WithTenant(c.Context(), t))
		return c.Next()
	}
}

// RequirePermission allows the request only if the tenant (set by
// TenantContext) has perm; otherwise 403 forbidden.
func RequirePermission(perm string) fiber.Handler {
	return func(c fiber.Ctx) error {
		t, ok := authctx.TenantFrom(c.Context())
		if !ok {
			// A route that checks permissions without TenantContext is a wiring bug.
			return httpx.Internal(errors.New("membership: RequirePermission used without TenantContext"))
		}
		if !t.Has(perm) {
			return httpx.Forbidden("You do not have permission to perform this action.")
		}
		return c.Next()
	}
}

func shopNotFound() error {
	return httpx.NotFound("The shop was not found.")
}
