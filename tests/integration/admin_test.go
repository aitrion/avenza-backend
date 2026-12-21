//go:build integration

package integration

import (
	"context"
	"net/http"
	"testing"

	"go.mongodb.org/mongo-driver/v2/bson"
	"go.mongodb.org/mongo-driver/v2/mongo"
	"go.mongodb.org/mongo-driver/v2/mongo/options"

	"github.com/mr-keshavraj/avenza-backend/internal/audit"
	"github.com/mr-keshavraj/avenza-backend/internal/membership"
)

func TestAdminRequiresSuperAdmin(t *testing.T) {
	e := newEnv(t)
	cust := e.signUp("Asha", "asha@example.com", "9876543210", pw).data()["accessToken"].(string)
	routes := []struct{ method, path string }{
		{http.MethodGet, "/admin/dashboard"},
		{http.MethodGet, "/admin/shops"},
		{http.MethodPost, "/admin/shops"},
		{http.MethodGet, "/admin/shops/" + bson.NewObjectID().Hex()},
		{http.MethodPost, "/admin/shops/" + bson.NewObjectID().Hex() + "/suspend"},
		{http.MethodGet, "/admin/customers"},
		{http.MethodGet, "/admin/settings"},
		{http.MethodPatch, "/admin/settings"},
		{http.MethodGet, "/admin/audit-logs"},
	}
	for _, rt := range routes {
		if r := e.do(rt.method, path("%s", rt.path), map[string]any{}, bearer(cust)); r.status != http.StatusForbidden || r.errorCode() != "forbidden" {
			t.Errorf("customer %s %s: %d %s", rt.method, rt.path, r.status, r.raw)
		}
		if r := e.do(rt.method, path("%s", rt.path), map[string]any{}); r.status != http.StatusUnauthorized {
			t.Errorf("anonymous %s %s: %d", rt.method, rt.path, r.status)
		}
	}
	// A shop owner is not a platform admin either.
	admin := e.superAdmin()
	_, owner := e.onboard(admin, "Sharma Kirana", "owner@example.com")
	if r := e.do(http.MethodGet, path("/admin/dashboard"), nil, bearer(owner)); r.status != http.StatusForbidden {
		t.Errorf("owner on /admin: %d", r.status)
	}
}

func TestShopOnboardingLifecycle(t *testing.T) {
	e := newEnv(t)
	admin := e.superAdmin()

	// Validation: every problem is reported with its field.
	r := e.do(http.MethodPost, path("/admin/shops"), map[string]any{
		"name": "", "gstin": "27AAPFU0939F1Z", "address": map[string]any{"pinCode": "01100"},
		"location": map[string]any{"lat": 95, "lng": 10}, "owner": map[string]any{"email": "nope"},
	}, bearer(admin))
	if r.status != 400 || r.errorCode() != "validation_failed" ||
		!hasAll(r.fieldErrors(), "name", "ownerName", "owner.email", "gstin", "address.pinCode", "location.lat") {
		t.Fatalf("invalid create: %d %s", r.status, r.raw)
	}
	past := shopBody("Old Shop", "old@example.com")
	past["validFrom"], past["validTo"] = "2020-01-01", "2020-12-31"
	if r := e.do(http.MethodPost, path("/admin/shops"), past, bearer(admin)); r.status != 400 || !hasAll(r.fieldErrors(), "validTo") {
		t.Fatalf("past window: %d %s", r.status, r.raw)
	}
	reversed := shopBody("Odd Shop", "odd@example.com")
	reversed["validFrom"], reversed["validTo"] = addDays(10), addDays(5)
	if r := e.do(http.MethodPost, path("/admin/shops"), reversed, bearer(admin)); r.status != 400 || !hasAll(r.fieldErrors(), "validTo") {
		t.Fatalf("validTo before validFrom: %d %s", r.status, r.raw)
	}
	if n, _ := e.db.DB().Collection("shops").CountDocuments(context.Background(), bson.D{}); n != 0 {
		t.Fatalf("rejected shops were stored: %d", n)
	}

	// Create: defaults, slug and owner invitation.
	sh := e.createShop(admin, shopBody("Sharma Kirana & Sons", "Owner@Example.com"))
	shopID := sh["id"].(string)
	checks := map[string]bool{
		"slug":             sh["slug"] == "sharma-kirana-and-sons",
		"status":           sh["status"] == "active",
		"validFrom":        sh["validFrom"] == today(),
		"validTo":          sh["validTo"] == addDays(365),
		"isAccessible":     sh["isAccessible"] == true && sh["isExpired"] == false,
		"owner":            getMap(sh, "owner", "email") == "owner@example.com" && getMap(sh, "owner", "invitationStatus") == "pending" && getMap(sh, "owner", "userId") == nil,
		"ownerPhone":       getMap(sh, "owner", "phone") == "+919000000011",
		"gstRegistered":    getMap(sh, "settings", "tax", "gstRegistered") == true,
		"pricesIncludeTax": getMap(sh, "settings", "tax", "pricesIncludeTax") == true,
		"taxRate":          getMap(sh, "settings", "tax", "defaultTaxRateBps") == float64(0),
		"invoice":          getMap(sh, "settings", "invoice", "prefix") == "INV" && getMap(sh, "settings", "invoice", "showGstBreakup") == true,
		"payment":          getMap(sh, "settings", "payment", "acceptCash") == true && getMap(sh, "settings", "payment", "acceptUpi") == false,
		"marketplace":      getMap(sh, "marketplace", "visible") == false && getMap(sh, "marketplace", "acceptsOrders") == false && getMap(sh, "marketplace", "offersDelivery") == false,
		"location":         getMap(sh, "location", "lat") == 18.52 && getMap(sh, "location", "lng") == 73.85,
		"address":          getMap(sh, "address", "pinCode") == "411001" && getMap(sh, "address", "line2") == nil,
		"suspendedReason":  sh["suspendedReason"] == nil,
	}
	for name, ok := range checks {
		if !ok {
			t.Errorf("created shop: %s wrong in %v", name, sh)
		}
	}
	if second := e.createShop(admin, shopBody("Sharma Kirana & Sons", "other@example.com")); second["slug"] != "sharma-kirana-and-sons-2" {
		t.Errorf("second slug = %v", second["slug"])
	}
	if e.countAudit(audit.ActionShopCreated) != 2 {
		t.Error("shop creation not audited")
	}

	// The owner accepts: membership, owner state and resend conflict.
	ownerToken := e.acceptNew("owner@example.com", "Mohan Sharma")
	ms := e.do(http.MethodGet, path("/me/memberships"), nil, bearer(ownerToken)).list()
	if len(ms) != 1 || ms[0].(map[string]any)["shopId"] != shopID || ms[0].(map[string]any)["role"] != "owner" || ms[0].(map[string]any)["shopStatus"] != "active" {
		t.Fatalf("owner memberships = %v", ms)
	}
	got := e.do(http.MethodGet, path("/admin/shops/%s", shopID), nil, bearer(admin)).data()
	if getMap(got, "owner", "invitationStatus") != "accepted" || getMap(got, "owner", "userId") == nil {
		t.Errorf("owner after accept = %v", got["owner"])
	}
	if r := e.do(http.MethodPost, path("/admin/shops/%s/resend-invite", shopID), nil, bearer(admin)); r.status != 409 || r.errorCode() != "conflict" {
		t.Errorf("resend after accept: %d %s", r.status, r.raw)
	}
	if r := e.do(http.MethodGet, path("/shops/%s", shopID), nil, bearer(ownerToken)); r.status != 200 || r.data()["id"] != shopID {
		t.Fatalf("owner GET shop: %d %s", r.status, r.raw)
	}

	// Suspend → shop_inactive; activate → usable again.
	if r := e.do(http.MethodPost, path("/admin/shops/%s/suspend", shopID), map[string]any{"reason": ""}, bearer(admin)); r.status != 400 || !hasAll(r.fieldErrors(), "reason") {
		t.Errorf("suspend without reason: %d %s", r.status, r.raw)
	}
	r = e.do(http.MethodPost, path("/admin/shops/%s/suspend", shopID), map[string]any{"reason": "Renewal unpaid"}, bearer(admin))
	if r.status != 200 || r.data()["status"] != "suspended" || r.data()["suspendedReason"] != "Renewal unpaid" || r.data()["isAccessible"] != false {
		t.Fatalf("suspend: %d %s", r.status, r.raw)
	}
	if r := e.do(http.MethodGet, path("/shops/%s", shopID), nil, bearer(ownerToken)); r.status != 403 || r.errorCode() != "shop_inactive" {
		t.Errorf("owner on suspended shop: %d %s", r.status, r.raw)
	}
	if r := e.do(http.MethodPost, path("/admin/shops/%s/suspend", shopID), map[string]any{"reason": "Again"}, bearer(admin)); r.status != 409 || r.errorCode() != "invalid_state_transition" {
		t.Errorf("double suspend: %d %s", r.status, r.raw)
	}
	if m := e.do(http.MethodGet, path("/me/memberships"), nil, bearer(ownerToken)).list(); m[0].(map[string]any)["shopStatus"] != "suspended" {
		t.Errorf("membership after suspend = %v", m)
	}
	if r := e.do(http.MethodPost, path("/admin/shops/%s/activate", shopID), nil, bearer(admin)); r.status != 200 || r.data()["status"] != "active" || r.data()["suspendedReason"] != nil {
		t.Fatalf("activate: %d %s", r.status, r.raw)
	}
	if r := e.do(http.MethodPost, path("/admin/shops/%s/activate", shopID), nil, bearer(admin)); r.status != 409 {
		t.Errorf("activate an active shop: %d", r.status)
	}
	if r := e.do(http.MethodGet, path("/shops/%s", shopID), nil, bearer(ownerToken)); r.status != 200 {
		t.Errorf("owner after activate: %d %s", r.status, r.raw)
	}

	// Validity in the past → shop_expired, counted on the dashboard.
	r = e.do(http.MethodPatch, path("/admin/shops/%s", shopID), map[string]any{"validFrom": "2025-01-01", "validTo": addDays(-1)}, bearer(admin))
	if r.status != 200 || r.data()["isExpired"] != true || r.data()["isAccessible"] != false {
		t.Fatalf("expire: %d %s", r.status, r.raw)
	}
	if r := e.do(http.MethodGet, path("/shops/%s", shopID), nil, bearer(ownerToken)); r.status != 403 || r.errorCode() != "shop_expired" {
		t.Errorf("owner on expired shop: %d %s", r.status, r.raw)
	}
	dash := e.do(http.MethodGet, path("/admin/dashboard"), nil, bearer(admin)).data()
	if getMap(dash, "shops", "total") != float64(2) || getMap(dash, "shops", "expired") != float64(1) || getMap(dash, "shops", "active") != float64(1) {
		t.Errorf("dashboard shops = %v", dash["shops"])
	}
	if l := e.do(http.MethodGet, path("/admin/shops?status=expired"), nil, bearer(admin)).list(); len(l) != 1 || l[0].(map[string]any)["id"] != shopID || l[0].(map[string]any)["isExpired"] != true {
		t.Errorf("expired filter = %v", l)
	}
	if r := e.do(http.MethodPatch, path("/admin/shops/%s", shopID), map[string]any{"validTo": "2024-01-01"}, bearer(admin)); r.status != 400 || !hasAll(r.fieldErrors(), "validTo") {
		t.Errorf("validTo before validFrom on patch: %d %s", r.status, r.raw)
	}
	r = e.do(http.MethodPatch, path("/admin/shops/%s", shopID), map[string]any{"validTo": addDays(10), "name": "Sharma Kirana", "gstin": nil}, bearer(admin))
	if r.status != 200 || r.data()["isAccessible"] != true || r.data()["name"] != "Sharma Kirana" || r.data()["gstin"] != nil ||
		getMap(r.data(), "settings", "tax", "gstRegistered") != false || r.data()["slug"] != "sharma-kirana-and-sons" {
		t.Fatalf("restore validity: %d %s", r.status, r.raw)
	}
	if e.countAudit(audit.ActionShopSuspended) != 1 || e.countAudit(audit.ActionShopActivated) != 1 || e.countAudit(audit.ActionShopUpdated) != 2 {
		t.Error("lifecycle not audited")
	}
	dash = e.do(http.MethodGet, path("/admin/dashboard"), nil, bearer(admin)).data()
	if getMap(dash, "shops", "expiringSoon") != float64(1) || getMap(dash, "shops", "expired") != float64(0) {
		t.Errorf("expiring soon = %v", dash["shops"])
	}
	if recent := dash["recentShops"].([]any); len(recent) != 2 {
		t.Errorf("recentShops = %v", recent)
	}
	activity := dash["recentActivity"].([]any)
	if len(activity) == 0 || len(activity) > 10 {
		t.Fatalf("recentActivity = %v", activity)
	}
	first := activity[0].(map[string]any)
	if first["actorName"] != "Platform Admin" || first["shopName"] != "Sharma Kirana" || first["summary"] == "" {
		t.Errorf("newest activity = %v", first)
	}

	// Resend before acceptance: a fresh link replaces the old one.
	otherID := e.do(http.MethodGet, path("/admin/shops?q=other@example"), nil, bearer(admin)).list()[0].(map[string]any)["id"].(string)
	oldTok := e.lastInviteToken("other@example.com")
	if r := e.do(http.MethodPost, path("/admin/shops/%s/resend-invite", otherID), nil, bearer(admin)); r.status != 202 {
		t.Fatalf("resend: %d %s", r.status, r.raw)
	}
	if newTok := e.lastInviteToken("other@example.com"); newTok == oldTok {
		t.Error("resend did not send a new link")
	}
	if r := e.do(http.MethodGet, path("/auth/invitations/%s", oldTok), nil); r.status != 404 {
		t.Errorf("old link still works: %d", r.status)
	}
	if e.countAudit(audit.ActionShopOwnerInviteResent) != 1 {
		t.Error("resend not audited")
	}
	if r := e.do(http.MethodGet, path("/admin/shops/%s", bson.NewObjectID().Hex()), nil, bearer(admin)); r.status != 404 {
		t.Errorf("unknown shop: %d", r.status)
	}
	if r := e.do(http.MethodGet, path("/admin/shops/not-an-id"), nil, bearer(admin)); r.status != 404 {
		t.Errorf("malformed shop id: %d", r.status)
	}
}

func TestAdminShopSearch(t *testing.T) {
	e := newEnv(t)
	admin := e.superAdmin()
	mk := func(name, ownerName, email, phone, pin, district string) string {
		b := shopBody(name, email)
		b["ownerName"] = ownerName
		b["owner"] = map[string]any{"email": email, "phone": phone}
		b["address"] = map[string]any{"pinCode": pin, "district": district, "state": "Karnataka"}
		return e.createShop(admin, b)["id"].(string)
	}
	a := mk("Annapurna Stores", "Ravi Kumar", "ravi@example.com", "9811111111", "560001", "Bengaluru Urban")
	b := mk("bharat medicals", "Sunita Rao", "sunita@example.com", "9822222222", "570001", "Mysuru")
	c := mk("Chandra General", "Imran Khan", "imran@example.com", "9833333333", "560002", "Bengaluru Urban")
	_ = e.do(http.MethodPost, path("/admin/shops/%s/suspend", c), map[string]any{"reason": "Test"}, bearer(admin))

	ids := func(r response) []string {
		var out []string
		for _, x := range r.list() {
			out = append(out, x.(map[string]any)["id"].(string))
		}
		return out
	}
	tests := []struct {
		query string
		want  []string
	}{
		{"q=ANNAPURNA", []string{a}},
		{"q=sunita", []string{b}},
		{"q=98222", []string{b}},
		{"q=98222%2022222", []string{b}},
		{"q=IMRAN@EXAMPLE.COM", []string{c}},
		{"q=560001", []string{a}},
		{"q=bengaluru", []string{c, a}},
		{"q=.*", nil},
		{"status=suspended", []string{c}},
		{"status=active", []string{b, a}},
		{"sort=name", []string{a, b, c}},
		{"sort=-name", []string{c, b, a}},
		{"q=bengaluru&status=active", []string{a}},
	}
	for _, tt := range tests {
		r := e.do(http.MethodGet, path("/admin/shops?%s", tt.query), nil, bearer(admin))
		got := ids(r)
		if r.status != 200 || len(got) != len(tt.want) {
			t.Errorf("%s: %d got %v want %v", tt.query, r.status, got, tt.want)
			continue
		}
		for i := range got {
			if got[i] != tt.want[i] {
				t.Errorf("%s: got %v want %v", tt.query, got, tt.want)
				break
			}
		}
	}
	r := e.do(http.MethodGet, path("/admin/shops?page=2&pageSize=2"), nil, bearer(admin))
	if m := r.meta(); len(r.list()) != 1 || m["page"] != float64(2) || m["pageSize"] != float64(2) || m["totalItems"] != float64(3) || m["totalPages"] != float64(2) {
		t.Errorf("pagination: %s", r.raw)
	}
	for _, bad := range []string{"sort=password", "status=deleted", "pageSize=500", "page=0"} {
		if r := e.do(http.MethodGet, path("/admin/shops?%s", bad), nil, bearer(admin)); r.status != 400 || r.errorCode() != "validation_failed" {
			t.Errorf("%s: %d %s", bad, r.status, r.raw)
		}
	}
	row := e.do(http.MethodGet, path("/admin/shops?q=annapurna"), nil, bearer(admin)).list()[0].(map[string]any)
	if getMap(row, "owner", "invitationStatus") != "pending" || getMap(row, "address", "district") != "Bengaluru Urban" || row["ownerName"] != "Ravi Kumar" {
		t.Errorf("summary row = %v", row)
	}
}

func TestAdminCustomers(t *testing.T) {
	e := newEnv(t)
	admin := e.superAdmin()
	asha := e.signUp("Asha Verma", "asha@example.com", "9876543210", pw).data()["user"].(map[string]any)["id"].(string)
	e.signUp("Bilal", "bilal@example.com", "9876543211", pw)
	shopID, owner := e.onboard(admin, "Sharma Kirana", "owner@example.com")
	// An employee who was a customer before is staff now.
	e.signUp("Chetan", "chetan@example.com", "9876543212", pw)
	if r := e.do(http.MethodPost, path("/shops/%s/employees", shopID), map[string]any{"name": "Chetan", "email": "chetan@example.com"}, bearer(owner)); r.status != 201 {
		t.Fatalf("invite: %d %s", r.status, r.raw)
	}
	tok := e.lastInviteToken("chetan@example.com")
	if r := e.do(http.MethodPost, path("/auth/invitations/accept"), map[string]any{"token": tok, "password": pw}); r.status != 200 {
		t.Fatalf("accept: %d %s", r.status, r.raw)
	}

	r := e.do(http.MethodGet, path("/admin/customers"), nil, bearer(admin))
	var emails []string
	for _, x := range r.list() {
		emails = append(emails, x.(map[string]any)["email"].(string))
	}
	if r.status != 200 || len(emails) != 2 || emails[0] != "bilal@example.com" || emails[1] != "asha@example.com" || r.meta()["totalItems"] != float64(2) {
		t.Fatalf("customers = %v %s", emails, r.raw)
	}
	row := r.list()[1].(map[string]any)
	if row["phone"] != "+919876543210" || row["emailVerified"] != true || row["status"] != "active" || row["createdAt"] == nil {
		t.Errorf("customer row = %v", row)
	}
	for q, want := range map[string]int{"VERMA": 1, "bilal@": 1, "98765%2043211": 1, "chetan": 0, "owner": 0, "admin": 0} {
		if n := len(e.do(http.MethodGet, path("/admin/customers?q=%s", q), nil, bearer(admin)).list()); n != want {
			t.Errorf("q=%s: %d results, want %d", q, n, want)
		}
	}
	if r := e.do(http.MethodGet, path("/admin/customers/%s", asha), nil, bearer(admin)); r.status != 200 || r.data()["email"] != "asha@example.com" {
		t.Errorf("customer detail: %d %s", r.status, r.raw)
	}
	ownerID := e.do(http.MethodGet, path("/me"), nil, bearer(owner)).data()["id"].(string)
	adminID := e.do(http.MethodGet, path("/me"), nil, bearer(admin)).data()["id"].(string)
	for _, id := range []string{ownerID, adminID, bson.NewObjectID().Hex(), "nope"} {
		if r := e.do(http.MethodGet, path("/admin/customers/%s", id), nil, bearer(admin)); r.status != 404 {
			t.Errorf("non-customer %s: %d", id, r.status)
		}
	}
	dash := e.do(http.MethodGet, path("/admin/dashboard"), nil, bearer(admin)).data()
	if getMap(dash, "customers", "total") != float64(2) || getMap(dash, "customers", "newThisMonth") != float64(2) {
		t.Errorf("dashboard customers = %v", dash["customers"])
	}
}

func TestPlatformSettings(t *testing.T) {
	e := newEnv(t)
	admin := e.superAdmin()
	r := e.do(http.MethodGet, path("/admin/settings"), nil, bearer(admin))
	if r.status != 200 || r.data()["platformName"] != "AVENZA" || r.data()["defaultValidityDays"] != float64(365) ||
		r.data()["marketplaceEnabled"] != true || r.data()["supportEmail"] != nil {
		t.Fatalf("defaults: %d %s", r.status, r.raw)
	}
	if r := e.do(http.MethodPatch, path("/admin/settings"), map[string]any{"defaultValidityDays": 0, "supportEmail": "x"}, bearer(admin)); r.status != 400 ||
		!hasAll(r.fieldErrors(), "defaultValidityDays", "supportEmail") {
		t.Fatalf("invalid patch: %d %s", r.status, r.raw)
	}
	r = e.do(http.MethodPatch, path("/admin/settings"), map[string]any{"defaultValidityDays": 30, "supportEmail": "Help@Avenza.example", "supportPhone": "9000000099"}, bearer(admin))
	if r.status != 200 || r.data()["defaultValidityDays"] != float64(30) || r.data()["supportEmail"] != "help@avenza.example" || r.data()["supportPhone"] != "+919000000099" || r.data()["platformName"] != "AVENZA" {
		t.Fatalf("patch: %d %s", r.status, r.raw)
	}
	if sh := e.createShop(admin, shopBody("Thirty Day Shop", "t@example.com")); sh["validTo"] != addDays(30) {
		t.Errorf("default validity not applied: %v", sh["validTo"])
	}
	if r := e.do(http.MethodPatch, path("/admin/settings"), map[string]any{"supportPhone": nil}, bearer(admin)); r.data()["supportPhone"] != nil || r.data()["supportEmail"] != "help@avenza.example" {
		t.Errorf("clear phone: %s", r.raw)
	}
	if e.countAudit(audit.ActionPlatformSettingsUpdated) != 2 {
		t.Error("settings changes not audited")
	}
	logs := e.do(http.MethodGet, path("/admin/audit-logs?pageSize=2"), nil, bearer(admin))
	if len(logs.list()) != 2 || logs.meta()["totalItems"].(float64) < 3 || logs.list()[0].(map[string]any)["action"] != audit.ActionPlatformSettingsUpdated {
		t.Errorf("audit logs: %s", logs.raw)
	}
}

// TestMembershipIndexMigration checks that the M1 user_shop_unique index
// (not partial) is replaced, so invited memberships without a user fit.
func TestMembershipIndexMigration(t *testing.T) {
	db := connect(t)
	ctx := context.Background()
	coll := db.DB().Collection(membership.CollectionName)
	if _, err := coll.Indexes().CreateOne(ctx, mongoIndex("user_shop_unique")); err != nil {
		t.Fatal(err)
	}
	repo := membership.NewRepository(db.DB())
	if err := repo.EnsureIndexes(ctx); err != nil {
		t.Fatalf("migrate: %v", err)
	}
	if pf := listIndexes(t, coll)["user_shop_unique"]["partialFilterExpression"]; pf == nil {
		t.Fatal("user_shop_unique is still not partial")
	}
	shopID := bson.NewObjectID()
	for _, email := range []string{"a@example.com", "b@example.com"} {
		if err := repo.InsertInvited(ctx, membership.Membership{ID: bson.NewObjectID(), ShopID: shopID, Email: email, Role: membership.RoleEmployee, Status: membership.StatusInvited}); err != nil {
			t.Fatalf("invited %s: %v", email, err)
		}
	}
	if err := repo.InsertInvited(ctx, membership.Membership{ID: bson.NewObjectID(), ShopID: shopID, Email: "a@example.com", Role: membership.RoleEmployee, Status: membership.StatusInvited}); err != membership.ErrDuplicate {
		t.Fatalf("duplicate email: %v", err)
	}
	if err := repo.EnsureIndexes(ctx); err != nil {
		t.Fatalf("second run: %v", err)
	}
}

func mongoIndex(name string) mongo.IndexModel {
	return mongo.IndexModel{
		Keys:    bson.D{{Key: "userId", Value: 1}, {Key: "shopId", Value: 1}},
		Options: options.Index().SetName(name).SetUnique(true),
	}
}
