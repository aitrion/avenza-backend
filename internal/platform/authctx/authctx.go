// Package authctx carries the authenticated principal and the resolved shop
// tenant in a context.Context. The auth middleware sets the principal; the
// membership tenant middleware sets the tenant. It holds no business logic.
package authctx

import (
	"context"
	"slices"

	"go.mongodb.org/mongo-driver/v2/bson"
)

// Principal is the authenticated caller, taken from a verified access token.
type Principal struct {
	UserID bson.ObjectID
	// SessionID is the refresh-session family the access token belongs to.
	SessionID bson.ObjectID
	// PlatformRole is "super_admin" or empty.
	PlatformRole string
}

// Tenant is the shop the request acts on, resolved from the caller's active
// membership. Shop-scoped services must filter by ShopID taken from here,
// never from client input.
type Tenant struct {
	ShopID       bson.ObjectID
	MembershipID bson.ObjectID
	UserID       bson.ObjectID
	Role         string
	// Permissions is the sorted effective permission list.
	Permissions []string
}

// Has reports whether the tenant grants perm.
func (t Tenant) Has(perm string) bool {
	_, found := slices.BinarySearch(t.Permissions, perm)
	return found
}

type principalKey struct{}
type tenantKey struct{}

// WithPrincipal returns a copy of ctx carrying p.
func WithPrincipal(ctx context.Context, p Principal) context.Context {
	return context.WithValue(ctx, principalKey{}, p)
}

// PrincipalFrom returns the principal in ctx, if any.
func PrincipalFrom(ctx context.Context) (Principal, bool) {
	p, ok := ctx.Value(principalKey{}).(Principal)
	return p, ok
}

// WithTenant returns a copy of ctx carrying t.
func WithTenant(ctx context.Context, t Tenant) context.Context {
	return context.WithValue(ctx, tenantKey{}, t)
}

// TenantFrom returns the tenant in ctx, if any.
func TenantFrom(ctx context.Context) (Tenant, bool) {
	t, ok := ctx.Value(tenantKey{}).(Tenant)
	return t, ok
}
