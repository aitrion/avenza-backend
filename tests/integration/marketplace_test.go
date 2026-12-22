//go:build integration

package integration

import (
	"context"
	"net/http"
	"strings"
	"testing"

	"go.mongodb.org/mongo-driver/v2/bson"

	"github.com/mr-keshavraj/avenza-backend/internal/catalog"
	"github.com/mr-keshavraj/avenza-backend/internal/marketplace"
)

// marketShop onboards a shop at pinCode and puts it on the marketplace.
func marketShop(e *env, admin, name, email, pinCode string, visible bool) (string, string) {
	e.t.Helper()
	body := shopBody(name, email)
	body["owner"] = map[string]any{"email": email}
	body["address"].(map[string]any)["pinCode"] = pinCode
	sh := e.createShop(admin, body)
	owner := e.acceptNew(email, "Owner of "+name)
	if r := e.do(http.MethodPatch, path("/shops/%s/settings/marketplace", sh["id"]), map[string]any{"visible": visible, "acceptsOrders": true}, bearer(owner)); r.status != 200 {
		e.t.Fatalf("marketplace settings: %d %s", r.status, r.raw)
	}
	return sh["id"].(string), owner
}

// noPrivateFields fails when a public response carries stock counts,
// purchase prices or bank details.
func noPrivateFields(t *testing.T, what string, raw []byte) {
	t.Helper()
	for _, f := range []string{`"available"`, `"reserved"`, `"purchasePricePaise"`, `"accountNumber"`, `"stock"`, `"lowStockThreshold"`, `"ifsc"`, `"upiId"`} {
		if strings.Contains(string(raw), f) {
			t.Errorf("%s exposes %s: %s", what, f, raw)
		}
	}
}

func names(l []any) []string {
	out := make([]string, 0, len(l))
	for _, x := range l {
		out = append(out, x.(map[string]any)["name"].(string))
	}
	return out
}

func TestMarketplaceShopsAndProducts(t *testing.T) {
	e := newEnv(t)
	admin := e.superAdmin()
	shopA, ownerA := marketShop(e, admin, "Sharma Kirana", "a@example.com", "411001", true)
	marketShop(e, admin, "Hidden Mart", "b@example.com", "411001", false)
	shopC, _ := marketShop(e, admin, "Bangalore Stores", "c@example.com", "560001", true)

	snacks := e.do(http.MethodPost, path("/shops/%s/categories", shopA), map[string]any{"name": "Snacks"}, bearer(ownerA)).data()["id"].(string)
	e.createProduct(shopA, ownerA, map[string]any{"name": "Parle-G Biscuit", "brand": "Parle", "categoryId": snacks, "sellingPricePaise": 1000, "mrpPaise": 1200, "purchasePricePaise": 800, "openingStock": 3})
	e.createProduct(shopA, ownerA, map[string]any{"name": "Amul Butter", "sellingPricePaise": 5600, "openingStock": 40, "unit": "pack", "packSize": "100 g"})
	e.createProduct(shopA, ownerA, map[string]any{"name": "Zero Stock Chips", "categoryId": snacks, "sellingPricePaise": 2000, "openingStock": 0})
	e.createProduct(shopA, ownerA, map[string]any{"name": "Secret Item", "sellingPricePaise": 100, "openingStock": 5, "marketplaceVisible": false})
	e.createProduct(shopA, ownerA, map[string]any{"name": "Old Item", "sellingPricePaise": 100, "openingStock": 5, "status": "inactive"})

	// Shops by PIN code.
	if r := e.do(http.MethodGet, path("/marketplace/shops"), nil); r.status != 400 || !hasAll(r.fieldErrors(), "pinCode") {
		t.Errorf("missing pinCode: %d %s", r.status, r.raw)
	}
	if r := e.do(http.MethodGet, path("/marketplace/shops?pinCode=12"), nil); r.status != 400 {
		t.Errorf("bad pinCode: %d", r.status)
	}
	r := e.do(http.MethodGet, path("/marketplace/shops?pinCode=411001"), nil)
	if r.status != 200 || len(r.list()) != 1 || num(r.meta()["totalItems"]) != 1 {
		t.Fatalf("shops: %d %s", r.status, r.raw)
	}
	s := r.list()[0].(map[string]any)
	if s["id"] != shopA || s["name"] != "Sharma Kirana" || s["slug"] == nil || getMap(s, "address", "pinCode") != "411001" || getMap(s, "address", "city") != "Pune" ||
		s["acceptsOrders"] != true || s["acceptsRequests"] != true || s["offersDelivery"] != false || num(s["productCount"]) != 3 || s["location"] == nil {
		t.Errorf("market shop: %v", s)
	}
	noPrivateFields(t, "shops", r.raw)
	if r := e.do(http.MethodGet, path("/marketplace/shops?pinCode=411001&q=sharma"), nil); len(r.list()) != 1 {
		t.Errorf("q: %s", r.raw)
	}
	if r := e.do(http.MethodGet, path("/marketplace/shops?pinCode=411001&q=zzz"), nil); len(r.list()) != 0 {
		t.Errorf("q miss: %s", r.raw)
	}
	if l := e.do(http.MethodGet, path("/marketplace/shops?pinCode=560001"), nil).list(); len(l) != 1 || l[0].(map[string]any)["id"] != shopC {
		t.Errorf("other pin: %v", l)
	}

	// Shop detail by ID and by slug, with categories.
	for _, key := range []string{shopA, s["slug"].(string)} {
		d := e.do(http.MethodGet, path("/marketplace/shops/%s", key), nil)
		cats, _ := d.data()["categories"].([]any)
		if d.status != 200 || d.data()["id"] != shopA || len(cats) != 1 || cats[0].(map[string]any)["name"] != "Snacks" ||
			num(cats[0].(map[string]any)["productCount"]) != 2 || cats[0].(map[string]any)["id"] != snacks {
			t.Errorf("detail %s: %d %s", key, d.status, d.raw)
		}
		noPrivateFields(t, "detail", d.raw)
	}

	// Products: only active and visible ones, stock as flags only.
	pr := e.do(http.MethodGet, path("/marketplace/shops/%s/products", shopA), nil)
	if pr.status != 200 || !hasAll(names(pr.list()), "Amul Butter", "Parle-G Biscuit", "Zero Stock Chips") || len(pr.list()) != 3 {
		t.Fatalf("products: %d %s", pr.status, pr.raw)
	}
	noPrivateFields(t, "products", pr.raw)
	for _, x := range pr.list() {
		p := x.(map[string]any)
		switch p["name"] {
		case "Parle-G Biscuit":
			if p["inStock"] != true || p["lowStock"] != true || p["brand"] != "Parle" || p["categoryName"] != "Snacks" || num(p["mrpPaise"]) != 1200 || p["shopId"] != shopA {
				t.Errorf("biscuit: %v", p)
			}
		case "Amul Butter":
			if p["inStock"] != true || p["lowStock"] != false || p["unit"] != "pack" || p["packSize"] != "100 g" || p["categoryName"] != nil {
				t.Errorf("butter: %v", p)
			}
		case "Zero Stock Chips":
			if p["inStock"] != false || p["lowStock"] != false {
				t.Errorf("chips: %v", p)
			}
		}
	}
	if l := e.do(http.MethodGet, path("/marketplace/shops/%s/products?inStock=true", shopA), nil).list(); len(l) != 2 {
		t.Errorf("inStock: %v", names(l))
	}
	if l := e.do(http.MethodGet, path("/marketplace/shops/%s/products?categoryId=%s", shopA, snacks), nil).list(); len(l) != 2 {
		t.Errorf("category: %v", names(l))
	}
	if l := e.do(http.MethodGet, path("/marketplace/shops/%s/products?sort=-price", shopA), nil).list(); len(l) != 3 || l[0].(map[string]any)["name"] != "Amul Butter" {
		t.Errorf("sort -price: %v", names(l))
	}
	if l := e.do(http.MethodGet, path("/marketplace/shops/%s/products?q=parle", shopA), nil).list(); len(l) != 1 {
		t.Errorf("q: %v", names(l))
	}
	if r := e.do(http.MethodGet, path("/marketplace/shops/%s/products?sort=stock", shopA), nil); r.status != 400 {
		t.Errorf("bad sort: %d", r.status)
	}

	// Categories near a PIN code.
	c := e.do(http.MethodGet, path("/marketplace/categories?pinCode=411001"), nil)
	if c.status != 200 {
		t.Fatalf("categories: %d %s", c.status, c.raw)
	}
	var found bool
	for _, x := range c.list() {
		m := x.(map[string]any)
		if m["name"] == "Snacks" && num(m["productCount"]) == 2 && num(m["shopCount"]) == 1 {
			found = true
		}
	}
	if !found {
		t.Errorf("categories: %s", c.raw)
	}

	// Hidden, suspended and expired shops, and the platform switch.
	hidden := e.do(http.MethodGet, path("/marketplace/shops?pinCode=411001"), nil).list()
	for _, x := range hidden {
		if x.(map[string]any)["name"] == "Hidden Mart" {
			t.Error("hidden shop listed")
		}
	}
	e.do(http.MethodPatch, path("/admin/settings"), map[string]any{"marketplaceEnabled": false}, bearer(admin))
	if l := e.do(http.MethodGet, path("/marketplace/shops?pinCode=411001"), nil).list(); len(l) != 0 {
		t.Errorf("marketplace off lists shops: %v", l)
	}
	for _, p := range []string{"/marketplace/shops/%s", "/marketplace/shops/%s/products"} {
		if r := e.do(http.MethodGet, path(p, shopA), nil); r.status != 404 {
			t.Errorf("marketplace off %s: %d", p, r.status)
		}
	}
	if l := e.do(http.MethodGet, path("/marketplace/products/search?pinCode=411001&q=parle"), nil).list(); len(l) != 0 {
		t.Errorf("marketplace off search: %v", l)
	}
	e.do(http.MethodPatch, path("/admin/settings"), map[string]any{"marketplaceEnabled": true}, bearer(admin))
	e.do(http.MethodPost, path("/admin/shops/%s/suspend", shopA), map[string]any{"reason": "Check"}, bearer(admin))
	if l := e.do(http.MethodGet, path("/marketplace/shops?pinCode=411001"), nil).list(); len(l) != 0 {
		t.Errorf("suspended shop listed: %v", l)
	}
	if r := e.do(http.MethodGet, path("/marketplace/shops/%s/products", shopA), nil); r.status != 404 {
		t.Errorf("suspended shop products: %d", r.status)
	}
	e.do(http.MethodPost, path("/admin/shops/%s/activate", shopA), nil, bearer(admin))
	if _, err := e.db.DB().Collection("shops").UpdateOne(context.Background(), bson.D{{Key: "_id", Value: oid(t, shopA)}},
		bson.D{{Key: "$set", Value: bson.D{{Key: "validTo", Value: addDays(-1)}}}}); err != nil {
		t.Fatal(err)
	}
	if l := e.do(http.MethodGet, path("/marketplace/shops?pinCode=411001"), nil).list(); len(l) != 0 {
		t.Errorf("expired shop listed: %v", l)
	}
	if r := e.do(http.MethodGet, path("/marketplace/shops/%s", shopA), nil); r.status != 404 {
		t.Errorf("expired shop detail: %d", r.status)
	}
	if r := e.do(http.MethodGet, path("/marketplace/shops/%s", bson.NewObjectID().Hex()), nil); r.status != 404 {
		t.Errorf("unknown shop: %d", r.status)
	}
}

func TestMarketplacePriceComparison(t *testing.T) {
	e := newEnv(t)
	admin := e.superAdmin()
	shopA, ownerA := marketShop(e, admin, "Sharma Kirana", "a@example.com", "411001", true)
	shopB, ownerB := marketShop(e, admin, "Gupta Stores", "b@example.com", "411001", true)
	shopC, ownerC := marketShop(e, admin, "Far Away", "c@example.com", "560001", true)

	// Same barcode, different names: one group.
	e.createProduct(shopA, ownerA, map[string]any{"name": "Maggi Noodles", "barcode": "8901058000290", "sellingPricePaise": 1400, "openingStock": 10})
	e.createProduct(shopB, ownerB, map[string]any{"name": "Maggi 2-Minute Noodles", "barcode": "8901058000290", "sellingPricePaise": 1200, "openingStock": 0})
	e.createProduct(shopC, ownerC, map[string]any{"name": "Maggi Noodles", "barcode": "8901058000290", "sellingPricePaise": 1000, "openingStock": 5})
	// No barcode: normalised name + unit + pack size.
	e.createProduct(shopA, ownerA, map[string]any{"name": "Tata Salt", "unit": "pack", "packSize": "1 kg", "sellingPricePaise": 2800, "openingStock": 5})
	e.createProduct(shopB, ownerB, map[string]any{"name": "TATA  salt!", "unit": "pack", "packSize": "1KG", "sellingPricePaise": 2500, "openingStock": 5})
	e.createProduct(shopB, ownerB, map[string]any{"name": "Tata Salt", "unit": "pack", "packSize": "500 g", "sellingPricePaise": 1500, "openingStock": 5})

	r := e.do(http.MethodGet, path("/marketplace/products/search?pinCode=411001"), nil)
	if r.status != 200 || len(r.list()) != 3 || num(r.meta()["totalItems"]) != 3 {
		t.Fatalf("search: %d %s", r.status, r.raw)
	}
	noPrivateFields(t, "search", r.raw)
	groups := map[string]map[string]any{}
	for _, x := range r.list() {
		g := x.(map[string]any)
		groups[g["key"].(string)] = g
	}
	maggi := groups["8901058000290"]
	if maggi == nil || num(maggi["minPricePaise"]) != 1200 || num(maggi["maxPricePaise"]) != 1400 || len(maggi["offers"].([]any)) != 2 {
		t.Fatalf("maggi: %v", groups)
	}
	first := maggi["offers"].([]any)[0].(map[string]any)
	if first["shopId"] != shopB || first["shopName"] != "Gupta Stores" || first["inStock"] != false || num(first["sellingPricePaise"]) != 1200 || first["city"] != "Pune" || first["productId"] == nil {
		t.Errorf("cheapest first: %v", maggi["offers"])
	}
	saltKey := catalog.CompareKey("", "Tata Salt", "pack", "1 kg")
	if saltKey != catalog.CompareKey("", "TATA  salt!", "pack", "1KG") {
		t.Fatalf("Go keys differ")
	}
	salt := groups[saltKey]
	if salt == nil || len(salt["offers"].([]any)) != 2 || num(salt["minPricePaise"]) != 2500 || salt["offers"].([]any)[0].(map[string]any)["shopId"] != shopB {
		t.Errorf("salt (Mongo key must equal catalog.CompareKey %q): %v", saltKey, groups)
	}
	if groups[catalog.CompareKey("", "Tata Salt", "pack", "500 g")] == nil {
		t.Errorf("500 g salt is its own group: %v", groups)
	}
	if l := e.do(http.MethodGet, path("/marketplace/products/search?pinCode=411001&q=salt"), nil).list(); len(l) != 2 {
		t.Errorf("q: %v", l)
	}
	if r := e.do(http.MethodGet, path("/marketplace/products/search?q=salt"), nil); r.status != 400 {
		t.Errorf("search without pinCode: %d", r.status)
	}
}

func TestMarketplacePaymentOptionsAndRateLimit(t *testing.T) {
	e := newEnv(t)
	admin := e.superAdmin()
	shopID, owner := marketShop(e, admin, "Sharma Kirana", "a@example.com", "411001", true)
	opts := path("/marketplace/shops/%s/payment-options", shopID)
	if r := e.do(http.MethodGet, opts, nil); r.status != 401 {
		t.Errorf("anonymous payment options: %d", r.status)
	}
	ravi := e.customerToken("Ravi", "ravi@example.com", "9876500001")
	r := e.do(http.MethodGet, opts, nil, bearer(ravi))
	if d := r.data(); r.status != 200 || d["acceptCash"] != true || d["acceptUpi"] != false || d["acceptBankTransfer"] != false || d["upiId"] != nil || d["bank"] != nil || d["hasQrImage"] != false || d["qrImageUrl"] != nil {
		t.Errorf("cash only: %d %s", r.status, r.raw)
	}
	e.do(http.MethodPatch, path("/shops/%s/settings/payment", shopID), map[string]any{
		"acceptUpi": true, "upiId": "shop@okaxis", "upiName": "Sharma Kirana", "acceptCash": false,
		"bank": map[string]any{"accountName": "Sharma Kirana", "accountNumber": "123456789012", "ifsc": "SBIN0001234", "bankName": "SBI"},
	}, bearer(owner))
	r = e.do(http.MethodGet, opts, nil, bearer(ravi))
	// Bank details are filled in but bank transfer is off: not shown.
	if d := r.data(); r.status != 200 || d["acceptCash"] != false || d["acceptUpi"] != true || d["upiId"] != "shop@okaxis" || d["upiName"] != "Sharma Kirana" || d["acceptBankTransfer"] != false || d["bank"] != nil {
		t.Errorf("upi: %d %s", r.status, r.raw)
	}
	e.do(http.MethodPatch, path("/shops/%s/settings/payment", shopID), map[string]any{"acceptBankTransfer": true}, bearer(owner))
	r = e.do(http.MethodGet, opts, nil, bearer(ravi))
	if d := r.data(); d["acceptBankTransfer"] != true || getMap(d, "bank", "accountNumber") != "123456789012" || getMap(d, "bank", "ifsc") != "SBIN0001234" {
		t.Errorf("bank: %s", r.raw)
	}
	e.do(http.MethodPatch, path("/shops/%s/settings/marketplace", shopID), map[string]any{"visible": false}, bearer(owner))
	if r := e.do(http.MethodGet, opts, nil, bearer(ravi)); r.status != 404 {
		t.Errorf("hidden shop payment options: %d", r.status)
	}

	// Public endpoints are rate-limited per IP.
	limited := false
	for i := 0; i <= marketplace.PublicLimit; i++ {
		if r := e.do(http.MethodGet, path("/marketplace/categories"), nil); r.status == http.StatusTooManyRequests {
			limited = r.errorCode() == "rate_limited"
			break
		}
	}
	if !limited {
		t.Error("public marketplace not rate-limited")
	}
}
