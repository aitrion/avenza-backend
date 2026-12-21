package membership

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"slices"
	"testing"
	"time"

	"github.com/gofiber/fiber/v3"
	"go.mongodb.org/mongo-driver/v2/bson"
	"go.uber.org/zap"

	"github.com/mr-keshavraj/avenza-backend/internal/platform/authctx"
	"github.com/mr-keshavraj/avenza-backend/internal/platform/httpx"
	"github.com/mr-keshavraj/avenza-backend/internal/shop"
)

type fakeStore struct {
	Store // methods not used by these tests panic if called
	ms    []Membership
}

func (f *fakeStore) FindActive(_ context.Context, userID, shopID bson.ObjectID) (Membership, error) {
	for _, m := range f.ms {
		if m.UserID == userID && m.ShopID == shopID && m.Status == StatusActive {
			return m, nil
		}
	}
	return Membership{}, ErrNotFound
}

func (f *fakeStore) ListActiveByUser(_ context.Context, userID bson.ObjectID) ([]Membership, error) {
	var out []Membership
	for _, m := range f.ms {
		if m.UserID == userID && m.Status == StatusActive {
			out = append(out, m)
		}
	}
	return out, nil
}

func (f *fakeStore) Upsert(_ context.Context, in AddInput, now time.Time) (Membership, error) {
	m := Membership{ID: bson.NewObjectID(), ShopID: in.ShopID, UserID: in.UserID, Role: in.Role, PermissionOverrides: in.Overrides, Status: StatusActive, JoinedAt: &now}
	f.ms = append(f.ms, m)
	return m, nil
}

type fakeShops map[bson.ObjectID]shop.Summary

func (f fakeShops) Summaries(_ context.Context, ids []bson.ObjectID) (map[bson.ObjectID]shop.Summary, error) {
	out := map[bson.ObjectID]shop.Summary{}
	for _, id := range ids {
		if s, ok := f[id]; ok {
			out[id] = s
		}
	}
	return out, nil
}

type fixture struct {
	svc                                    *Service
	alice, bob                             bson.ObjectID
	shopA, shopB, suspended, expired, gone bson.ObjectID
}

func newFixture() fixture {
	f := fixture{
		alice: bson.NewObjectID(), bob: bson.NewObjectID(),
		shopA: bson.NewObjectID(), shopB: bson.NewObjectID(), suspended: bson.NewObjectID(), expired: bson.NewObjectID(), gone: bson.NewObjectID(),
	}
	shops := fakeShops{
		f.shopA:     {ID: f.shopA, Name: "Shop A", Status: shop.StatusActive, Valid: true, Access: shop.AccessOK},
		f.shopB:     {ID: f.shopB, Name: "Shop B", Status: shop.StatusActive, Valid: true, Access: shop.AccessOK},
		f.suspended: {ID: f.suspended, Name: "Suspended", Status: shop.StatusSuspended, Valid: true, Access: shop.AccessInactive},
		f.expired:   {ID: f.expired, Name: "Expired", Status: shop.StatusActive, Valid: false, Access: shop.AccessExpired},
	}
	store := &fakeStore{ms: []Membership{
		{ID: bson.NewObjectID(), UserID: f.alice, ShopID: f.shopA, Role: RoleOwner, Status: StatusActive},
		{ID: bson.NewObjectID(), UserID: f.alice, ShopID: f.suspended, Role: RoleOwner, Status: StatusActive},
		{ID: bson.NewObjectID(), UserID: f.alice, ShopID: f.expired, Role: RoleEmployee, Status: StatusActive},
		{ID: bson.NewObjectID(), UserID: f.alice, ShopID: f.gone, Role: RoleOwner, Status: StatusActive},
		{ID: bson.NewObjectID(), UserID: f.bob, ShopID: f.shopB, Role: RoleEmployee, Status: StatusActive, PermissionOverrides: Overrides{Revoke: []string{PermCustomerCreate}}},
		{ID: bson.NewObjectID(), UserID: f.bob, ShopID: f.shopA, Role: RoleEmployee, Status: StatusDisabled},
	}}
	f.svc = NewService(store, shops)
	return f
}

func TestResolveTenant(t *testing.T) {
	f := newFixture()
	tests := []struct {
		name    string
		user    bson.ObjectID
		shop    bson.ObjectID
		wantErr error
	}{
		{"owner of shop A", f.alice, f.shopA, nil},
		{"cross-shop is not found", f.alice, f.shopB, ErrNotFound},
		{"disabled membership is not found", f.bob, f.shopA, ErrNotFound},
		{"suspended shop", f.alice, f.suspended, ErrShopInactive},
		{"expired shop", f.alice, f.expired, ErrShopExpired},
		{"membership of a deleted shop", f.alice, f.gone, ErrNotFound},
		{"unknown shop", f.alice, bson.NewObjectID(), ErrNotFound},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			ten, err := f.svc.ResolveTenant(context.Background(), tt.user, tt.shop)
			if !errors.Is(err, tt.wantErr) {
				t.Fatalf("err = %v, want %v", err, tt.wantErr)
			}
			if err == nil && (ten.ShopID != tt.shop || ten.UserID != tt.user || !ten.Has(PermStaffManage)) {
				t.Errorf("tenant = %+v", ten)
			}
		})
	}
}

func TestListForUser(t *testing.T) {
	f := newFixture()
	views, err := f.svc.ListForUser(context.Background(), f.alice)
	if err != nil {
		t.Fatal(err)
	}
	if len(views) != 3 {
		t.Fatalf("views = %+v, want 3 (deleted shop skipped)", views)
	}
	byName := map[string]View{}
	for _, v := range views {
		byName[v.ShopName] = v
	}
	if v := byName["Expired"]; v.ShopValid || v.Role != RoleEmployee || slices.Contains(v.Permissions, PermStaffManage) {
		t.Errorf("expired membership view = %+v", v)
	}
	if v := byName["Suspended"]; v.ShopStatus != shop.StatusSuspended || !v.ShopValid {
		t.Errorf("suspended membership view = %+v", v)
	}

	bobViews, _ := f.svc.ListForUser(context.Background(), f.bob)
	if len(bobViews) != 1 || slices.Contains(bobViews[0].Permissions, PermCustomerCreate) {
		t.Errorf("bob's views = %+v, want one membership without customer.create", bobViews)
	}
}

func TestAddMemberValidates(t *testing.T) {
	f := newFixture()
	if _, err := f.svc.AddMember(context.Background(), AddInput{ShopID: f.shopB, UserID: f.alice, Role: "manager"}); !errors.Is(err, ErrInvalidRole) {
		t.Errorf("err = %v, want ErrInvalidRole", err)
	}
	if _, err := f.svc.AddMember(context.Background(), AddInput{ShopID: f.shopB, UserID: f.alice, Role: RoleEmployee, Overrides: Overrides{Grant: []string{"x.y"}}}); err == nil {
		t.Error("unknown permission accepted")
	}
	m, err := f.svc.AddMember(context.Background(), AddInput{ShopID: f.shopB, UserID: f.alice, Role: RoleEmployee})
	if err != nil {
		t.Fatal(err)
	}
	if m.PermissionOverrides.Grant == nil || m.PermissionOverrides.Revoke == nil {
		t.Error("overrides should be stored as empty arrays, not null")
	}
}

// TestTenantMiddleware exercises TenantContext and RequirePermission over HTTP.
func TestTenantMiddleware(t *testing.T) {
	f := newFixture()
	app := fiber.New(fiber.Config{ErrorHandler: httpx.NewErrorHandler(zap.NewNop())})
	principal := func(id bson.ObjectID) fiber.Handler {
		return func(c fiber.Ctx) error {
			if !id.IsZero() {
				c.SetContext(authctx.WithPrincipal(c.Context(), authctx.Principal{UserID: id}))
			}
			return c.Next()
		}
	}
	ok := func(c fiber.Ctx) error {
		ten, _ := authctx.TenantFrom(c.Context())
		return httpx.OK(c, fiber.Map{"shopId": ten.ShopID.Hex()})
	}
	for name, uid := range map[string]bson.ObjectID{"alice": f.alice, "bob": f.bob, "anon": {}} {
		g := app.Group("/"+name+"/shops/:shopId", principal(uid), TenantContext(f.svc))
		g.Get("/view", RequirePermission(PermShopView), ok)
		g.Get("/staff", RequirePermission(PermStaffManage), ok)
		g.Post("/customers", RequirePermission(PermCustomerCreate), ok)
	}

	tests := []struct {
		name       string
		method     string
		path       string
		wantStatus int
		wantCode   string
	}{
		{"owner reads own shop", http.MethodGet, "/alice/shops/" + f.shopA.Hex() + "/view", 200, ""},
		{"owner manages staff", http.MethodGet, "/alice/shops/" + f.shopA.Hex() + "/staff", 200, ""},
		{"owner of A cannot see B", http.MethodGet, "/alice/shops/" + f.shopB.Hex() + "/view", 404, httpx.CodeNotFound},
		{"malformed shop id", http.MethodGet, "/alice/shops/not-an-id/view", 404, httpx.CodeNotFound},
		{"suspended shop", http.MethodGet, "/alice/shops/" + f.suspended.Hex() + "/view", 403, CodeShopInactive},
		{"expired shop", http.MethodGet, "/alice/shops/" + f.expired.Hex() + "/view", 403, CodeShopExpired},
		{"employee view", http.MethodGet, "/bob/shops/" + f.shopB.Hex() + "/view", 200, ""},
		{"employee lacks staff.manage", http.MethodGet, "/bob/shops/" + f.shopB.Hex() + "/staff", 403, httpx.CodeForbidden},
		{"revoked customer.create", http.MethodPost, "/bob/shops/" + f.shopB.Hex() + "/customers", 403, httpx.CodeForbidden},
		{"disabled membership", http.MethodGet, "/bob/shops/" + f.shopA.Hex() + "/view", 404, httpx.CodeNotFound},
		{"no principal", http.MethodGet, "/anon/shops/" + f.shopA.Hex() + "/view", 401, httpx.CodeUnauthorized},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			resp, err := app.Test(httptest.NewRequest(tt.method, tt.path, nil))
			if err != nil {
				t.Fatal(err)
			}
			defer resp.Body.Close()
			raw, _ := io.ReadAll(resp.Body)
			if resp.StatusCode != tt.wantStatus {
				t.Fatalf("status = %d, want %d: %s", resp.StatusCode, tt.wantStatus, raw)
			}
			if tt.wantCode != "" {
				var body httpx.ErrorResponse
				_ = json.Unmarshal(raw, &body)
				if body.Error.Code != tt.wantCode {
					t.Errorf("code = %q, want %q", body.Error.Code, tt.wantCode)
				}
			}
		})
	}
}

func TestRequirePermissionWithoutTenantIsAWiringError(t *testing.T) {
	app := fiber.New(fiber.Config{ErrorHandler: httpx.NewErrorHandler(zap.NewNop())})
	app.Get("/x", RequirePermission(PermShopView), func(c fiber.Ctx) error { return c.SendStatus(200) })
	resp, err := app.Test(httptest.NewRequest(http.MethodGet, "/x", nil))
	if err != nil {
		t.Fatal(err)
	}
	resp.Body.Close()
	if resp.StatusCode != http.StatusInternalServerError {
		t.Errorf("status = %d, want 500", resp.StatusCode)
	}
}
