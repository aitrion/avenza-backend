//go:build integration

package integration

import (
	"context"
	"net/http"
	"testing"
	"time"

	"github.com/gofiber/fiber/v3"
	"go.mongodb.org/mongo-driver/v2/bson"
	"go.mongodb.org/mongo-driver/v2/mongo"
	"go.uber.org/zap"

	"github.com/mr-keshavraj/avenza-backend/internal/membership"
	"github.com/mr-keshavraj/avenza-backend/internal/platform/authctx"
	"github.com/mr-keshavraj/avenza-backend/internal/platform/httpx"
	"github.com/mr-keshavraj/avenza-backend/internal/shop"
)

// fakeShopSource stands in for the shops collection, which M2 builds.
type fakeShopSource map[bson.ObjectID]shop.Summary

func (f fakeShopSource) Summaries(_ context.Context, ids []bson.ObjectID) (map[bson.ObjectID]shop.Summary, error) {
	out := map[bson.ObjectID]shop.Summary{}
	for _, id := range ids {
		if s, ok := f[id]; ok {
			out[id] = s
		}
	}
	return out, nil
}

// TestTenantContextCrossShop runs TenantContext against real memberships in
// MongoDB with a fake shop source.
func TestTenantContextCrossShop(t *testing.T) {
	db := connect(t)
	ctx := context.Background()
	repo := membership.NewRepository(db.DB())
	if err := repo.EnsureIndexes(ctx); err != nil {
		t.Fatal(err)
	}

	shopA, shopB, suspended, expired := bson.NewObjectID(), bson.NewObjectID(), bson.NewObjectID(), bson.NewObjectID()
	today := shop.Today(time.Now())
	shops := fakeShopSource{}
	for id, s := range map[bson.ObjectID]shop.Shop{
		shopA:     {ID: shopA, Name: "A", Status: shop.StatusActive},
		shopB:     {ID: shopB, Name: "B", Status: shop.StatusActive},
		suspended: {ID: suspended, Name: "S", Status: shop.StatusSuspended},
		expired:   {ID: expired, Name: "E", Status: shop.StatusActive, ValidTo: "2020-01-01"},
	} {
		shops[id] = shop.Evaluate(s, today)
	}
	svc := membership.NewService(repo, shops)

	owner, employee := bson.NewObjectID(), bson.NewObjectID()
	for _, in := range []membership.AddInput{
		{ShopID: shopA, UserID: owner, Role: membership.RoleOwner},
		{ShopID: suspended, UserID: owner, Role: membership.RoleOwner},
		{ShopID: expired, UserID: owner, Role: membership.RoleOwner},
		{ShopID: shopB, UserID: employee, Role: membership.RoleEmployee, Overrides: membership.Overrides{Grant: []string{membership.PermBillDiscount}}},
	} {
		if _, err := svc.AddMember(ctx, in); err != nil {
			t.Fatal(err)
		}
	}
	// Re-adding upserts (one membership per user per shop).
	if _, err := svc.AddMember(ctx, membership.AddInput{ShopID: shopA, UserID: owner, Role: membership.RoleOwner}); err != nil {
		t.Fatal(err)
	}
	if n, _ := db.DB().Collection(membership.CollectionName).CountDocuments(ctx, bson.D{{Key: "userId", Value: owner}, {Key: "shopId", Value: shopA}}); n != 1 {
		t.Fatalf("memberships for owner/shopA = %d, want 1", n)
	}
	// A disabled membership is refused.
	disabledUser := bson.NewObjectID()
	_, _ = svc.AddMember(ctx, membership.AddInput{ShopID: shopA, UserID: disabledUser, Role: membership.RoleEmployee})
	_, _ = db.DB().Collection(membership.CollectionName).UpdateOne(ctx, bson.D{{Key: "userId", Value: disabledUser}}, bson.D{{Key: "$set", Value: bson.D{{Key: "status", Value: "disabled"}}}})

	app := fiber.New(fiber.Config{ErrorHandler: httpx.NewErrorHandler(zap.NewNop())})
	asUser := func(c fiber.Ctx) error {
		uid, _ := bson.ObjectIDFromHex(c.Get("X-Test-User"))
		c.SetContext(authctx.WithPrincipal(c.Context(), authctx.Principal{UserID: uid}))
		return c.Next()
	}
	g := app.Group("/shops/:shopId", asUser, membership.TenantContext(svc))
	ok := func(c fiber.Ctx) error {
		ten, _ := authctx.TenantFrom(c.Context())
		return httpx.OK(c, fiber.Map{"shopId": ten.ShopID.Hex()})
	}
	g.Get("/profile", membership.RequirePermission(membership.PermShopView), ok)
	g.Get("/reports", membership.RequirePermission(membership.PermReportView), ok)
	g.Post("/discounts", membership.RequirePermission(membership.PermBillDiscount), ok)

	tests := []struct {
		name   string
		user   bson.ObjectID
		method string
		path   string
		status int
		code   string
	}{
		{"owner reads own shop", owner, http.MethodGet, "/shops/" + shopA.Hex() + "/profile", 200, ""},
		{"owner of A gets 404 for B's valid ID", owner, http.MethodGet, "/shops/" + shopB.Hex() + "/profile", 404, "not_found"},
		{"owner of A gets 404 for B's reports", owner, http.MethodGet, "/shops/" + shopB.Hex() + "/reports", 404, "not_found"},
		{"employee of B gets 404 for A", employee, http.MethodGet, "/shops/" + shopA.Hex() + "/profile", 404, "not_found"},
		{"employee lacks report.view", employee, http.MethodGet, "/shops/" + shopB.Hex() + "/reports", 403, "forbidden"},
		{"employee granted bill.discount", employee, http.MethodPost, "/shops/" + shopB.Hex() + "/discounts", 200, ""},
		{"suspended shop", owner, http.MethodGet, "/shops/" + suspended.Hex() + "/profile", 403, "shop_inactive"},
		{"expired shop", owner, http.MethodGet, "/shops/" + expired.Hex() + "/profile", 403, "shop_expired"},
		{"disabled membership", disabledUser, http.MethodGet, "/shops/" + shopA.Hex() + "/profile", 404, "not_found"},
		{"unknown shop", owner, http.MethodGet, "/shops/" + bson.NewObjectID().Hex() + "/profile", 404, "not_found"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			r := doOn(t, app, tt.method, tt.path, nil, header("X-Test-User", tt.user.Hex()))
			if r.status != tt.status || (tt.code != "" && r.errorCode() != tt.code) {
				t.Fatalf("got %d %s, want %d %s", r.status, r.raw, tt.status, tt.code)
			}
		})
	}
}

// TestIndexes checks that startup created every index (and that a second
// startup is a no-op).
func TestIndexes(t *testing.T) {
	e := newEnv(t)
	// A second wiring on the same database must succeed (idempotent indexes).
	if _, err := newAppOn(t, e); err != nil {
		t.Fatalf("second startup: %v", err)
	}

	type idx struct {
		unique bool
		ttl    bool
	}
	want := map[string]map[string]idx{
		"users":             {"email_unique": {unique: true}, "phone_unique": {unique: true}, "created": {}},
		"sessions":          {"token_unique": {unique: true}, "user_revoked": {}, "family": {}, "expires_ttl": {ttl: true}},
		"otp_verifications": {"destination_purpose_created": {}, "destination_created": {}, "expires_ttl": {ttl: true}},
		"memberships":       {"user_shop_unique": {unique: true}, "shop_email_unique": {unique: true}, "shop_status": {}, "shop_role": {}},
		"invitations":       {"token_unique": {unique: true}, "shop_email_created": {}, "membership_created": {}},
		"audit_logs":        {"shop_created": {}, "actor_created": {}, "created": {}},
		"shops":             {"slug_unique": {unique: true}, "created": {}, "status_created": {}, "valid_to": {}, "name_ci": {}, "pin_status_visible": {}},
		"shop_assets":       {"shop_kind_unique": {unique: true}},
		"categories":        {"shop_slug_unique": {unique: true}, "shop_status_sort": {}, "shop_parent_name_ci": {}},
		"products": {
			"shop_sku_unique": {unique: true}, "shop_barcode_unique": {unique: true}, "shop_status_category_name": {},
			"shop_name_ci": {}, "shop_updated": {}, "shop_category": {}, "shop_price": {},
		},
		"inventory":       {"shop_product_unique": {unique: true}, "shop_available": {}},
		"stock_movements": {"shop_created": {}, "shop_product_created": {}, "shop_type_created": {}, "shop_source": {}},
		"counters":        {"shop": {}},
		"shop_customers": {
			"shop_phone_unique": {unique: true}, "phone": {}, "user_shop": {}, "shop_name_ci": {}, "shop_last_purchase": {},
			"shop_balance": {}, "shop_last_entry": {}, "shop_created": {},
		},
		"bills": {
			"shop_invoice_unique": {unique: true}, "shop_idempotency_unique": {unique: true}, "shop_created": {},
			"shop_creator_created": {}, "shop_customer_date": {}, "shop_bill_date": {}, "shop_grand_total": {}, "shop_order": {},
		},
		"khata_entries": {
			"shop_customer_created": {}, "shop_bill": {}, "shop_reversed_unique": {unique: true}, "shop_type_date": {}, "shop_created": {},
		},
	}
	for coll, indexes := range want {
		got := listIndexes(t, e.db.DB().Collection(coll))
		for name, w := range indexes {
			spec, ok := got[name]
			if !ok {
				t.Errorf("%s: index %s missing (have %v)", coll, name, keys(got))
				continue
			}
			if unique, _ := spec["unique"].(bool); unique != w.unique {
				t.Errorf("%s.%s unique = %v, want %v", coll, name, unique, w.unique)
			}
			if _, hasTTL := spec["expireAfterSeconds"]; hasTTL != w.ttl {
				t.Errorf("%s.%s TTL = %v, want %v", coll, name, hasTTL, w.ttl)
			}
		}
	}
	// The phone index is partial so users without a phone don't collide.
	if pf := listIndexes(t, e.db.DB().Collection("users"))["phone_unique"]["partialFilterExpression"]; pf == nil {
		t.Error("users.phone_unique is not partial")
	}
	// Products without a barcode must not collide.
	if pf := listIndexes(t, e.db.DB().Collection("products"))["shop_barcode_unique"]["partialFilterExpression"]; pf == nil {
		t.Error("products.shop_barcode_unique is not partial")
	}
	// Customers without a phone must not collide; an entry is reversed once.
	if pf := listIndexes(t, e.db.DB().Collection("shop_customers"))["shop_phone_unique"]["partialFilterExpression"]; pf == nil {
		t.Error("shop_customers.shop_phone_unique is not partial")
	}
	if pf := listIndexes(t, e.db.DB().Collection("khata_entries"))["shop_reversed_unique"]["partialFilterExpression"]; pf == nil {
		t.Error("khata_entries.shop_reversed_unique is not partial")
	}
	// Invited memberships have no userId, so the user/shop index is partial.
	if pf := listIndexes(t, e.db.DB().Collection("memberships"))["user_shop_unique"]["partialFilterExpression"]; pf == nil {
		t.Error("memberships.user_shop_unique is not partial")
	}
}

func listIndexes(t *testing.T, c *mongo.Collection) map[string]bson.M {
	t.Helper()
	cur, err := c.Indexes().List(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	var specs []bson.M
	if err := cur.All(context.Background(), &specs); err != nil {
		t.Fatal(err)
	}
	out := map[string]bson.M{}
	for _, s := range specs {
		out[s["name"].(string)] = s
	}
	return out
}

func keys(m map[string]bson.M) []string {
	var out []string
	for k := range m {
		out = append(out, k)
	}
	return out
}
