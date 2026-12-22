//go:build integration

package integration

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"sync"
	"testing"
	"time"

	"github.com/gofiber/fiber/v3"
	"go.mongodb.org/mongo-driver/v2/bson"

	"github.com/mr-keshavraj/avenza-backend/internal/audit"
	"github.com/mr-keshavraj/avenza-backend/internal/inventory"
)

// ---- helpers ----

func (e *env) createCategory(shopID, token, name string, extra map[string]any) map[string]any {
	e.t.Helper()
	body := map[string]any{"name": name}
	for k, v := range extra {
		body[k] = v
	}
	r := e.do(http.MethodPost, path("/shops/%s/categories", shopID), body, bearer(token))
	if r.status != http.StatusCreated {
		e.t.Fatalf("create category %s: %d %s", name, r.status, r.raw)
	}
	return r.data()
}

func (e *env) createProduct(shopID, token string, body map[string]any) map[string]any {
	e.t.Helper()
	r := e.do(http.MethodPost, path("/shops/%s/products", shopID), body, bearer(token))
	if r.status != http.StatusCreated {
		e.t.Fatalf("create product %v: %d %s", body["name"], r.status, r.raw)
	}
	return r.data()
}

func (e *env) getProduct(shopID, token, id string) map[string]any {
	e.t.Helper()
	r := e.do(http.MethodGet, path("/shops/%s/products/%s", shopID, id), nil, bearer(token))
	if r.status != http.StatusOK {
		e.t.Fatalf("get product: %d %s", r.status, r.raw)
	}
	return r.data()
}

func available(p map[string]any) float64 {
	v, _ := getMap(p, "stock", "available").(float64)
	return v
}

func num(v any) float64 {
	f, _ := v.(float64)
	return f
}

// ledgerMatches checks that a product's movements sum to its stock.
func (e *env) ledgerMatches(shopID, productID string) (float64, float64, bool) {
	e.t.Helper()
	sid, _ := bson.ObjectIDFromHex(shopID)
	pid, _ := bson.ObjectIDFromHex(productID)
	sumA, sumR, err := e.app.Inventory.LedgerBalance(context.Background(), sid, pid)
	if err != nil {
		e.t.Fatal(err)
	}
	levels, err := e.app.Inventory.Levels(context.Background(), sid, []bson.ObjectID{pid})
	if err != nil {
		e.t.Fatal(err)
	}
	l := levels[pid]
	return float64(sumA), float64(l.Available), sumA == l.Available && sumR == l.Reserved
}

func errorDetails(r response) map[string]any {
	e, _ := r.body["error"].(map[string]any)
	d, _ := e["details"].(map[string]any)
	return d
}

func oid(t *testing.T, hex string) bson.ObjectID {
	t.Helper()
	id, err := bson.ObjectIDFromHex(hex)
	if err != nil {
		t.Fatal(err)
	}
	return id
}

// ---- tests ----

func TestCategories(t *testing.T) {
	e := newEnv(t)
	admin := e.superAdmin()
	shopID, owner := e.onboard(admin, "Sharma Kirana", "owner@example.com")

	snacks := e.createCategory(shopID, owner, "Snacks & Biscuits", map[string]any{"sortOrder": 2})
	if snacks["slug"] != "snacks-and-biscuits" || snacks["status"] != "active" || snacks["parentId"] != nil || num(snacks["productCount"]) != 0 || num(snacks["sortOrder"]) != 2 {
		t.Fatalf("category: %v", snacks)
	}
	grains := e.createCategory(shopID, owner, "Grains", nil)

	// Sibling names are unique (case-insensitive); the same name under another parent is fine.
	if r := e.do(http.MethodPost, path("/shops/%s/categories", shopID), map[string]any{"name": "snacks & BISCUITS"}, bearer(owner)); r.status != 409 || r.errorCode() != "category_name_taken" {
		t.Errorf("duplicate name: %d %s", r.status, r.raw)
	}
	o1 := e.createCategory(shopID, owner, "Others", map[string]any{"parentId": snacks["id"]})
	o2 := e.createCategory(shopID, owner, "Others", map[string]any{"parentId": grains["id"]})
	if o1["slug"] != "others" || o2["slug"] != "others-2" || o1["parentId"] != snacks["id"] {
		t.Errorf("slugs: %v %v", o1["slug"], o2["slug"])
	}
	// One level of nesting; unknown parent.
	if r := e.do(http.MethodPost, path("/shops/%s/categories", shopID), map[string]any{"name": "Deep", "parentId": o1["id"]}, bearer(owner)); r.status != 400 || !hasAll(r.fieldErrors(), "parentId") {
		t.Errorf("nested too deep: %d %s", r.status, r.raw)
	}
	if r := e.do(http.MethodPost, path("/shops/%s/categories", shopID), map[string]any{"name": ""}, bearer(owner)); r.status != 400 || !hasAll(r.fieldErrors(), "name") {
		t.Errorf("empty name: %d %s", r.status, r.raw)
	}

	// productCount, rename (slug follows), archive, restore.
	e.createProduct(shopID, owner, map[string]any{"name": "Marie Gold", "sellingPricePaise": 3000, "categoryId": snacks["id"]})
	r := e.do(http.MethodPatch, path("/shops/%s/categories/%s", shopID, snacks["id"]), map[string]any{"name": "Snacks", "status": "archived"}, bearer(owner))
	if r.status != 200 || r.data()["slug"] != "snacks" || r.data()["status"] != "archived" || num(r.data()["productCount"]) != 1 {
		t.Fatalf("archive: %d %s", r.status, r.raw)
	}
	// An archived category cannot take new products.
	if r := e.do(http.MethodPost, path("/shops/%s/products", shopID), map[string]any{"name": "Bourbon", "sellingPricePaise": 3000, "categoryId": snacks["id"]}, bearer(owner)); r.status != 400 || !hasAll(r.fieldErrors(), "categoryId") {
		t.Errorf("archived category assignable: %d %s", r.status, r.raw)
	}
	if r := e.do(http.MethodGet, path("/shops/%s/categories?status=archived", shopID), nil, bearer(owner)); r.status != 200 || len(r.list()) != 1 {
		t.Errorf("archived filter: %d %s", r.status, r.raw)
	}
	if r := e.do(http.MethodGet, path("/shops/%s/categories", shopID), nil, bearer(owner)); len(r.list()) != 4 {
		t.Errorf("all categories: %s", r.raw)
	}
	if r := e.do(http.MethodPatch, path("/shops/%s/categories/%s", shopID, snacks["id"]), map[string]any{"status": "active"}, bearer(owner)); r.status != 200 || r.data()["status"] != "active" {
		t.Errorf("restore: %d %s", r.status, r.raw)
	}
	if r := e.do(http.MethodPatch, path("/shops/%s/categories/%s", shopID, snacks["id"]), map[string]any{"status": "deleted"}, bearer(owner)); r.status != 400 {
		t.Errorf("bad status: %d", r.status)
	}
}

func TestProductCreateAndOpeningStock(t *testing.T) {
	e := newEnv(t)
	admin := e.superAdmin()
	shopID, owner := e.onboard(admin, "Sharma Kirana", "owner@example.com")
	if r := e.do(http.MethodPatch, path("/shops/%s/settings/tax", shopID), map[string]any{"defaultTaxRateBps": 1200}, bearer(owner)); r.status != 200 {
		t.Fatalf("tax: %d %s", r.status, r.raw)
	}
	grains := e.createCategory(shopID, owner, "Grains", nil)

	p := e.createProduct(shopID, owner, map[string]any{
		"name": "  Basmati   Rice ", "brand": "India Gate", "categoryId": grains["id"], "barcode": "8901234567890",
		"unit": "kg", "packSize": "5 kg", "sellingPricePaise": 45000, "mrpPaise": 50000, "purchasePricePaise": 38000,
		"hsnCode": "1006", "batchNo": "B12", "expiryDate": "2027-03", "openingStock": 12, "lowStockThreshold": 4,
	})
	if p["name"] != "Basmati Rice" || p["sku"] != "SKU-000001" || p["categoryName"] != "Grains" || num(p["taxRateBps"]) != 1200 ||
		num(p["purchasePricePaise"]) != 38000 || p["status"] != "active" || p["marketplaceVisible"] != true || num(p["version"]) != 1 ||
		available(p) != 12 || num(getMap(p, "stock", "lowStockThreshold")) != 4 || getMap(p, "stock", "isLow") != false || p["expiryDate"] != "2027-03" {
		t.Fatalf("product: %v", p)
	}
	// Opening movement and ledger.
	r := e.do(http.MethodGet, path("/shops/%s/stock-movements?productId=%s", shopID, p["id"]), nil, bearer(owner))
	if r.status != 200 || len(r.list()) != 1 {
		t.Fatalf("movements: %d %s", r.status, r.raw)
	}
	m := r.list()[0].(map[string]any)
	if m["type"] != "opening" || num(m["availableDelta"]) != 12 || num(m["balanceAfter"]) != 12 || m["productName"] != "Basmati Rice" ||
		m["actorName"] != "Owner of Sharma Kirana" || getMap(m, "source", "type") != "product" || getMap(m, "source", "id") != p["id"] {
		t.Errorf("opening movement: %v", m)
	}
	if _, _, ok := e.ledgerMatches(shopID, p["id"].(string)); !ok {
		t.Error("ledger does not match stock")
	}

	// No opening stock: no movement, default threshold; next generated SKU.
	q := e.createProduct(shopID, owner, map[string]any{"name": "Salt", "sellingPricePaise": 2500, "taxRateBps": 0})
	if q["sku"] != "SKU-000002" || available(q) != 0 || getMap(q, "stock", "isOut") != true || num(getMap(q, "stock", "lowStockThreshold")) != 5 || num(q["taxRateBps"]) != 0 || q["unit"] != "pcs" {
		t.Errorf("second product: %v", q)
	}
	if r := e.do(http.MethodGet, path("/shops/%s/stock-movements?productId=%s", shopID, q["id"]), nil, bearer(owner)); len(r.list()) != 0 {
		t.Errorf("zero opening stock wrote a movement: %s", r.raw)
	}
	// A hand-entered SKU in the generated range is skipped by the generator.
	e.createProduct(shopID, owner, map[string]any{"name": "Sugar", "sku": "sku-000003", "sellingPricePaise": 4000})
	if s := e.createProduct(shopID, owner, map[string]any{"name": "Tea", "sellingPricePaise": 4000}); s["sku"] != "SKU-000004" {
		t.Errorf("generated SKU after a taken one: %v", s["sku"])
	}

	// Validation.
	r = e.do(http.MethodPost, path("/shops/%s/products", shopID), map[string]any{
		"name": "", "unit": "litre", "sellingPricePaise": -1, "mrpPaise": 10, "taxRateBps": 300, "hsnCode": "12",
		"expiryDate": "2027-13", "openingStock": -1, "sku": "bad sku", "barcode": "x", "categoryId": bson.NewObjectID().Hex(),
	}, bearer(owner))
	if r.status != 400 || !hasAll(r.fieldErrors(), "name", "unit", "sellingPricePaise", "taxRateBps", "hsnCode", "expiryDate", "openingStock", "sku", "barcode", "categoryId") {
		t.Errorf("validation: %d %v", r.status, r.fieldErrors())
	}
	if r := e.do(http.MethodPost, path("/shops/%s/products", shopID), map[string]any{"name": "X", "sellingPricePaise": 600, "mrpPaise": 500}, bearer(owner)); r.status != 400 || !hasAll(r.fieldErrors(), "sellingPricePaise") {
		t.Errorf("selling above MRP: %d %s", r.status, r.raw)
	}
	if r := e.do(http.MethodPost, path("/shops/%s/products", shopID), map[string]any{"name": "X"}, bearer(owner)); r.status != 400 || !hasAll(r.fieldErrors(), "sellingPricePaise") {
		t.Errorf("missing price: %d %s", r.status, r.raw)
	}

	// Lookup: exact barcode, else SKU (case-insensitive), else 404.
	if r := e.do(http.MethodGet, path("/shops/%s/products/lookup?code=8901234567890", shopID), nil, bearer(owner)); r.status != 200 || r.data()["id"] != p["id"] {
		t.Errorf("lookup barcode: %d %s", r.status, r.raw)
	}
	if r := e.do(http.MethodGet, path("/shops/%s/products/lookup?code=sku-000002", shopID), nil, bearer(owner)); r.status != 200 || r.data()["id"] != q["id"] {
		t.Errorf("lookup sku: %d %s", r.status, r.raw)
	}
	if r := e.do(http.MethodGet, path("/shops/%s/products/lookup?code=89012345", shopID), nil, bearer(owner)); r.status != 404 {
		t.Errorf("lookup partial code: %d", r.status)
	}
	if r := e.do(http.MethodGet, path("/shops/%s/products/lookup", shopID), nil, bearer(owner)); r.status != 400 {
		t.Errorf("lookup without code: %d", r.status)
	}
}

func TestProductEditsDuplicatesAndVersion(t *testing.T) {
	e := newEnv(t)
	admin := e.superAdmin()
	shopID, owner := e.onboard(admin, "Sharma Kirana", "owner@example.com")
	a := e.createProduct(shopID, owner, map[string]any{"name": "Atta", "sku": "ATTA-5", "barcode": "1111", "sellingPricePaise": 30000})
	b := e.createProduct(shopID, owner, map[string]any{"name": "Besan", "barcode": "2222", "sellingPricePaise": 12000, "mrpPaise": 13000})

	// Duplicates on create.
	r := e.do(http.MethodPost, path("/shops/%s/products", shopID), map[string]any{"name": "X", "sku": "atta-5", "sellingPricePaise": 1}, bearer(owner))
	if r.status != 409 || r.errorCode() != "sku_taken" || !hasAll(r.fieldErrors(), "sku") {
		t.Errorf("duplicate sku: %d %s", r.status, r.raw)
	}
	r = e.do(http.MethodPost, path("/shops/%s/products", shopID), map[string]any{"name": "X", "barcode": "1111", "sellingPricePaise": 1}, bearer(owner))
	if r.status != 409 || r.errorCode() != "barcode_taken" || !hasAll(r.fieldErrors(), "barcode") {
		t.Errorf("duplicate barcode: %d %s", r.status, r.raw)
	}
	// Another shop may reuse both.
	shop2, owner2 := e.onboard(admin, "Gupta Stores", "gupta@example.com")
	e.createProduct(shop2, owner2, map[string]any{"name": "Atta", "sku": "ATTA-5", "barcode": "1111", "sellingPricePaise": 30000})

	// Duplicates on edit.
	r = e.do(http.MethodPatch, path("/shops/%s/products/%s", shopID, b["id"]), map[string]any{"version": 1, "barcode": "1111"}, bearer(owner))
	if r.status != 409 || r.errorCode() != "barcode_taken" {
		t.Errorf("patch duplicate barcode: %d %s", r.status, r.raw)
	}
	// Version is required; a stale version is a conflict.
	if r := e.do(http.MethodPatch, path("/shops/%s/products/%s", shopID, b["id"]), map[string]any{"name": "B"}, bearer(owner)); r.status != 400 || !hasAll(r.fieldErrors(), "version") {
		t.Errorf("missing version: %d %s", r.status, r.raw)
	}
	r = e.do(http.MethodPatch, path("/shops/%s/products/%s", shopID, b["id"]), map[string]any{
		"version": 1, "name": "Besan Flour", "barcode": nil, "sellingPricePaise": 12500, "mrpPaise": nil, "lowStockThreshold": 9, "description": "Gram flour",
	}, bearer(owner))
	if r.status != 200 || r.data()["name"] != "Besan Flour" || r.data()["barcode"] != nil || r.data()["mrpPaise"] != nil || num(r.data()["sellingPricePaise"]) != 12500 ||
		num(r.data()["version"]) != 2 || num(getMap(r.data(), "stock", "lowStockThreshold")) != 9 || r.data()["description"] != "Gram flour" {
		t.Fatalf("patch: %d %s", r.status, r.raw)
	}
	if r := e.do(http.MethodPatch, path("/shops/%s/products/%s", shopID, b["id"]), map[string]any{"version": 1, "name": "Stale"}, bearer(owner)); r.status != 409 || r.errorCode() != "conflict" {
		t.Errorf("stale version: %d %s", r.status, r.raw)
	}
	if e.countAudit(audit.ActionProductPriceChanged) != 1 {
		t.Error("price change not audited")
	}
	// A non-price edit is not a price change.
	if r := e.do(http.MethodPatch, path("/shops/%s/products/%s", shopID, a["id"]), map[string]any{"version": 1, "sellingPricePaise": 30000, "brand": "Aashirvaad"}, bearer(owner)); r.status != 200 {
		t.Errorf("brand edit: %d %s", r.status, r.raw)
	}
	if e.countAudit(audit.ActionProductPriceChanged) != 1 {
		t.Error("unchanged price audited as a change")
	}

	// Deactivate / activate.
	if r := e.do(http.MethodPost, path("/shops/%s/products/%s/deactivate", shopID, a["id"]), nil, bearer(owner)); r.status != 200 || r.data()["status"] != "inactive" || num(r.data()["version"]) != 3 {
		t.Errorf("deactivate: %d %s", r.status, r.raw)
	}
	if r := e.do(http.MethodPost, path("/shops/%s/products/%s/deactivate", shopID, a["id"]), nil, bearer(owner)); r.status != 409 || r.errorCode() != "invalid_state_transition" {
		t.Errorf("deactivate twice: %d %s", r.status, r.raw)
	}
	if r := e.do(http.MethodGet, path("/shops/%s/products?status=inactive", shopID), nil, bearer(owner)); len(r.list()) != 1 {
		t.Errorf("inactive filter: %s", r.raw)
	}
	if r := e.do(http.MethodPost, path("/shops/%s/products/%s/activate", shopID, a["id"]), nil, bearer(owner)); r.status != 200 || r.data()["status"] != "active" {
		t.Errorf("activate: %d %s", r.status, r.raw)
	}
	if e.countAudit(audit.ActionProductDeactivated) != 1 || e.countAudit(audit.ActionProductActivated) != 1 {
		t.Error("status changes not audited")
	}

	// Search and sort.
	if r := e.do(http.MethodGet, path("/shops/%s/products?q=aashir", shopID), nil, bearer(owner)); len(r.list()) != 1 {
		t.Errorf("search by brand: %s", r.raw)
	}
	if r := e.do(http.MethodGet, path("/shops/%s/products?q=atta-", shopID), nil, bearer(owner)); len(r.list()) != 1 {
		t.Errorf("search by sku: %s", r.raw)
	}
	if r := e.do(http.MethodGet, path("/shops/%s/products?q=111", shopID), nil, bearer(owner)); len(r.list()) != 1 {
		t.Errorf("search by barcode: %s", r.raw)
	}
	r = e.do(http.MethodGet, path("/shops/%s/products?sort=-sellingPrice&pageSize=1", shopID), nil, bearer(owner))
	if len(r.list()) != 1 || r.list()[0].(map[string]any)["name"] != "Atta" || num(r.meta()["totalItems"]) != 2 || num(r.meta()["totalPages"]) != 2 {
		t.Errorf("sort and page: %s", r.raw)
	}
	if r := e.do(http.MethodGet, path("/shops/%s/products?sort=price", shopID), nil, bearer(owner)); r.status != 400 || !hasAll(r.fieldErrors(), "sort") {
		t.Errorf("bad sort: %d", r.status)
	}
}

func TestEmployeeCatalogAccess(t *testing.T) {
	e := newEnv(t)
	admin := e.superAdmin()
	shopID, owner := e.onboard(admin, "Sharma Kirana", "owner@example.com")
	_, employee := e.inviteEmployee(shopID, owner, "Asha", "asha@example.com", nil)
	cat := e.createCategory(shopID, owner, "Grains", nil)
	p := e.createProduct(shopID, owner, map[string]any{"name": "Rice", "sellingPricePaise": 5000, "purchasePricePaise": 4000, "openingStock": 3})

	// Reads are allowed; the purchase price and stock value are hidden.
	got := e.getProduct(shopID, employee, p["id"].(string))
	if v, present := got["purchasePricePaise"]; !present || v != nil {
		t.Errorf("employee sees purchase price: %v", got)
	}
	if num(e.getProduct(shopID, owner, p["id"].(string))["purchasePricePaise"]) != 4000 {
		t.Error("owner cannot see purchase price")
	}
	r := e.do(http.MethodGet, path("/shops/%s/products", shopID), nil, bearer(employee))
	if r.status != 200 || len(r.list()) != 1 || r.list()[0].(map[string]any)["purchasePricePaise"] != nil {
		t.Errorf("employee list: %d %s", r.status, r.raw)
	}
	for _, p := range []string{"/categories", "/products/lookup?code=SKU-000001", "/stock-movements", "/inventory/low-stock"} {
		if r := e.do(http.MethodGet, path("/shops/%s%s", shopID, p), nil, bearer(employee)); r.status != 200 {
			t.Errorf("employee GET %s: %d %s", p, r.status, r.raw)
		}
	}
	r = e.do(http.MethodGet, path("/shops/%s/inventory/summary", shopID), nil, bearer(employee))
	if v, present := r.data()["stockValuePaise"]; r.status != 200 || !present || v != nil || num(r.data()["totalUnits"]) != 3 {
		t.Errorf("employee summary: %d %s", r.status, r.raw)
	}

	// Writes are forbidden.
	pid := p["id"]
	for _, c := range []struct {
		method, path string
		body         map[string]any
	}{
		{http.MethodPost, "/products", map[string]any{"name": "X", "sellingPricePaise": 1}},
		{http.MethodPatch, fmt.Sprintf("/products/%s", pid), map[string]any{"version": 1, "name": "X"}},
		{http.MethodPost, fmt.Sprintf("/products/%s/deactivate", pid), nil},
		{http.MethodPost, fmt.Sprintf("/products/%s/activate", pid), nil},
		{http.MethodPost, fmt.Sprintf("/products/%s/stock-in", pid), map[string]any{"quantity": 1}},
		{http.MethodPost, fmt.Sprintf("/products/%s/adjust", pid), map[string]any{"reason": "damage", "delta": -1}},
		{http.MethodPost, "/categories", map[string]any{"name": "X"}},
		{http.MethodPatch, fmt.Sprintf("/categories/%s", cat["id"]), map[string]any{"name": "X"}},
	} {
		if r := e.do(c.method, path("/shops/%s%s", shopID, c.path), c.body, bearer(employee)); r.status != 403 || r.errorCode() != "forbidden" {
			t.Errorf("employee %s %s: %d %s", c.method, c.path, r.status, r.raw)
		}
	}
	if available(e.getProduct(shopID, owner, pid.(string))) != 3 {
		t.Error("a forbidden request changed stock")
	}
}

func TestStockInAndAdjust(t *testing.T) {
	e := newEnv(t)
	admin := e.superAdmin()
	shopID, owner := e.onboard(admin, "Sharma Kirana", "owner@example.com")
	p := e.createProduct(shopID, owner, map[string]any{"name": "Rice", "sellingPricePaise": 5000, "purchasePricePaise": 4000, "openingStock": 5})
	pid := p["id"].(string)
	base := path("/shops/%s/products/%s", shopID, pid)

	// Stock-in.
	if r := e.do(http.MethodPost, base+"/stock-in", map[string]any{"quantity": 0}, bearer(owner)); r.status != 400 || !hasAll(r.fieldErrors(), "quantity") {
		t.Errorf("zero stock-in: %d %s", r.status, r.raw)
	}
	if r := e.do(http.MethodPost, base+"/stock-in", map[string]any{"quantity": 2, "expiryDate": "2027/01"}, bearer(owner)); r.status != 400 || !hasAll(r.fieldErrors(), "expiryDate") {
		t.Errorf("bad expiry: %d %s", r.status, r.raw)
	}
	r := e.do(http.MethodPost, base+"/stock-in", map[string]any{"quantity": 10, "purchasePricePaise": 4200, "batchNo": "B7", "expiryDate": "2027-06", "note": "Supplier invoice 77"}, bearer(owner))
	if r.status != 200 || available(r.data()) != 15 || num(r.data()["purchasePricePaise"]) != 4200 || r.data()["batchNo"] != "B7" || r.data()["expiryDate"] != "2027-06" || num(r.data()["version"]) != 2 {
		t.Fatalf("stock-in: %d %s", r.status, r.raw)
	}

	// Adjustments.
	if r := e.do(http.MethodPost, base+"/adjust", map[string]any{"reason": "damage", "delta": -3, "note": "Torn bags"}, bearer(owner)); r.status != 200 || available(r.data()) != 12 {
		t.Fatalf("damage: %d %s", r.status, r.raw)
	}
	r = e.do(http.MethodPost, base+"/adjust", map[string]any{"reason": "other", "delta": -100}, bearer(owner))
	if r.status != 409 || r.errorCode() != "insufficient_stock" || num(errorDetails(r)["available"]) != 12 || errorDetails(r)["productId"] != pid {
		t.Errorf("below zero: %d %s", r.status, r.raw)
	}
	if r := e.do(http.MethodPost, base+"/adjust", map[string]any{"reason": "count", "countedQuantity": 9}, bearer(owner)); r.status != 200 || available(r.data()) != 9 {
		t.Fatalf("count: %d %s", r.status, r.raw)
	}
	if r := e.do(http.MethodPost, base+"/adjust", map[string]any{"reason": "count", "countedQuantity": 9}, bearer(owner)); r.status != 200 || available(r.data()) != 9 {
		t.Errorf("count equal: %d %s", r.status, r.raw)
	}
	if r := e.do(http.MethodPost, base+"/adjust", map[string]any{"reason": "count", "delta": 1}, bearer(owner)); r.status != 400 || !hasAll(r.fieldErrors(), "delta") {
		t.Errorf("count with delta: %d %s", r.status, r.raw)
	}
	if r := e.do(http.MethodPost, base+"/adjust", map[string]any{"reason": "other", "delta": 1, "countedQuantity": 1}, bearer(owner)); r.status != 400 {
		t.Errorf("both delta and count: %d %s", r.status, r.raw)
	}

	// Movements: newest first, with balances, names and filters.
	r = e.do(http.MethodGet, path("/shops/%s/stock-movements", shopID), nil, bearer(owner))
	if r.status != 200 || len(r.list()) != 4 || num(r.meta()["totalItems"]) != 4 {
		t.Fatalf("movements: %d %s", r.status, r.raw)
	}
	wantTypes := []string{"adjust_count", "adjust_damage", "stock_in", "opening"}
	wantBalance := []float64{9, 12, 15, 5}
	for i, raw := range r.list() {
		m := raw.(map[string]any)
		if m["type"] != wantTypes[i] || num(m["balanceAfter"]) != wantBalance[i] || m["productName"] != "Rice" || m["actorName"] != "Owner of Sharma Kirana" {
			t.Errorf("movement %d: %v", i, m)
		}
	}
	count := r.list()[0].(map[string]any)
	if num(count["availableDelta"]) != -3 || count["reason"] != "count" || getMap(count, "source", "type") != "adjustment" {
		t.Errorf("count movement: %v", count)
	}
	stockIn := r.list()[2].(map[string]any)
	if stockIn["note"] != "Supplier invoice 77" || stockIn["batchNo"] != "B7" || getMap(stockIn, "source", "type") != "stock_in" {
		t.Errorf("stock-in movement: %v", stockIn)
	}
	if r := e.do(http.MethodGet, path("/shops/%s/stock-movements?type=adjust_damage", shopID), nil, bearer(owner)); len(r.list()) != 1 {
		t.Errorf("type filter: %s", r.raw)
	}
	if r := e.do(http.MethodGet, path("/shops/%s/stock-movements?from=%s&to=%s", shopID, today(), today()), nil, bearer(owner)); len(r.list()) != 4 {
		t.Errorf("today's movements: %s", r.raw)
	}
	if r := e.do(http.MethodGet, path("/shops/%s/stock-movements?to=%s", shopID, addDays(-1)), nil, bearer(owner)); len(r.list()) != 0 {
		t.Errorf("movements before today: %s", r.raw)
	}
	if r := e.do(http.MethodGet, path("/shops/%s/stock-movements?type=sold&from=2026-02-30", shopID), nil, bearer(owner)); r.status != 400 || !hasAll(r.fieldErrors(), "type", "from") {
		t.Errorf("bad filters: %d %s", r.status, r.raw)
	}
	if _, _, ok := e.ledgerMatches(shopID, pid); !ok {
		t.Error("ledger does not match stock")
	}
	if e.countAudit(audit.ActionInventoryStockIn) != 1 || e.countAudit(audit.ActionInventoryAdjusted) != 2 {
		t.Errorf("audits: stock-in %d, adjusted %d", e.countAudit(audit.ActionInventoryStockIn), e.countAudit(audit.ActionInventoryAdjusted))
	}
}

// rawDo sends a request without failing the test from another goroutine.
func rawDo(a *fiber.App, method, url, token string, body any) (int, string, error) {
	b, _ := json.Marshal(body)
	req := httptest.NewRequest(method, url, bytes.NewReader(b))
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("Authorization", "Bearer "+token)
	resp, err := a.Test(req, fiber.TestConfig{Timeout: 30 * time.Second})
	if err != nil {
		return 0, "", err
	}
	defer resp.Body.Close()
	raw, _ := io.ReadAll(resp.Body)
	var parsed struct {
		Error struct {
			Code string `json:"code"`
		} `json:"error"`
	}
	_ = json.Unmarshal(raw, &parsed)
	return resp.StatusCode, parsed.Error.Code, nil
}

func TestConcurrentAdjustNeverGoesNegative(t *testing.T) {
	e := newEnv(t)
	admin := e.superAdmin()
	shopID, owner := e.onboard(admin, "Sharma Kirana", "owner@example.com")
	p := e.createProduct(shopID, owner, map[string]any{"name": "Last units", "sellingPricePaise": 1000, "openingStock": 20})
	url := path("/shops/%s/products/%s/adjust", shopID, p["id"])

	const workers = 50
	var wg sync.WaitGroup
	var mu sync.Mutex
	ok, insufficient, other := 0, 0, []string{}
	start := make(chan struct{})
	for i := 0; i < workers; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			<-start
			status, code, err := rawDo(e.app.HTTP, http.MethodPost, url, owner, map[string]any{"reason": "other", "delta": -1})
			mu.Lock()
			defer mu.Unlock()
			switch {
			case err == nil && status == 200:
				ok++
			case err == nil && status == 409 && code == "insufficient_stock":
				insufficient++
			default:
				other = append(other, fmt.Sprintf("%d %s %v", status, code, err))
			}
		}()
	}
	close(start)
	wg.Wait()

	if ok != 20 || insufficient != 30 || len(other) > 0 {
		t.Fatalf("ok=%d insufficient=%d other=%v", ok, insufficient, other)
	}
	if got := available(e.getProduct(shopID, owner, p["id"].(string))); got != 0 {
		t.Errorf("final stock = %v, want 0", got)
	}
	sum, stock, match := e.ledgerMatches(shopID, p["id"].(string))
	if !match || sum != 0 || stock != 0 {
		t.Errorf("ledger sum %v, stock %v", sum, stock)
	}
	n, err := e.db.DB().Collection("inventory").CountDocuments(context.Background(), bson.D{{Key: "available", Value: bson.D{{Key: "$lt", Value: 0}}}})
	if err != nil || n != 0 {
		t.Errorf("negative stock records: %d %v", n, err)
	}
}

func TestApplyIsAllOrNothing(t *testing.T) {
	e := newEnv(t)
	admin := e.superAdmin()
	shopID, owner := e.onboard(admin, "Sharma Kirana", "owner@example.com")
	otherShop, otherOwner := e.onboard(admin, "Gupta Stores", "gupta@example.com")
	ctx := context.Background()
	sid := oid(t, shopID)
	ids := make([]bson.ObjectID, 3)
	for i, stock := range []int{10, 10, 1} {
		ids[i] = oid(t, e.createProduct(shopID, owner, map[string]any{"name": fmt.Sprintf("P%d", i+1), "sellingPricePaise": 100, "openingStock": stock})["id"].(string))
	}
	actor := inventory.Actor{UserID: bson.NewObjectID(), Name: "Asha"}
	billID := bson.NewObjectID()
	src := inventory.Source{Type: inventory.SourceBill, ID: &billID, Label: "INV/2026-27/00001"}
	levels := func() []int64 {
		l, err := e.app.Inventory.Levels(ctx, sid, ids)
		if err != nil {
			t.Fatal(err)
		}
		return []int64{l[ids[0]].Available, l[ids[1]].Available, l[ids[2]].Available}
	}

	// Line 3 lacks stock: lines 1 and 2 are left unchanged and nothing is recorded.
	_, err := e.app.Inventory.Apply(ctx, sid, []inventory.Line{{ProductID: ids[0], Quantity: 2}, {ProductID: ids[1], Quantity: 3}, {ProductID: ids[2], Quantity: 5}}, inventory.KindSale, src, actor)
	var se *inventory.StockError
	if !errors.Is(err, inventory.ErrInsufficientStock) || !errors.As(err, &se) || se.ProductID != ids[2] || se.Available != 1 || se.Requested != 5 {
		t.Fatalf("err = %v", err)
	}
	if got := levels(); got[0] != 10 || got[1] != 10 || got[2] != 1 {
		t.Fatalf("partial sale left changes: %v", got)
	}
	n, _ := e.db.DB().Collection("stock_movements").CountDocuments(ctx, bson.D{{Key: "type", Value: "sale"}})
	if n != 0 {
		t.Fatalf("failed sale wrote %d movements", n)
	}

	// A full sale, its reversal, and the order reservation cycle.
	ms, err := e.app.Inventory.Apply(ctx, sid, []inventory.Line{{ProductID: ids[0], Quantity: 2}, {ProductID: ids[2], Quantity: 1}}, inventory.KindSale, src, actor)
	if err != nil || len(ms) != 2 || ms[0].BalanceAfter != 8 || ms[1].BalanceAfter != 0 || ms[0].Source.Label != "INV/2026-27/00001" || ms[0].Actor.Name != "Asha" {
		t.Fatalf("sale: %v %+v", err, ms)
	}
	if _, err := e.app.Inventory.Apply(ctx, sid, []inventory.Line{{ProductID: ids[2], Quantity: 1}}, inventory.KindSaleReversal, src, actor); err != nil {
		t.Fatal(err)
	}
	orderID := bson.NewObjectID()
	osrc := inventory.Source{Type: inventory.SourceOrder, ID: &orderID, Label: "ORD-000001"}
	if _, err := e.app.Inventory.Apply(ctx, sid, []inventory.Line{{ProductID: ids[1], Quantity: 4}}, inventory.KindOrderReserve, osrc, actor); err != nil {
		t.Fatal(err)
	}
	l, _ := e.app.Inventory.Levels(ctx, sid, ids[1:2])
	if l[ids[1]].Available != 6 || l[ids[1]].Reserved != 4 {
		t.Fatalf("reserve: %+v", l[ids[1]])
	}
	_, err = e.app.Inventory.Apply(ctx, sid, []inventory.Line{{ProductID: ids[1], Quantity: 5}}, inventory.KindOrderRelease, osrc, actor)
	if !errors.Is(err, inventory.ErrInsufficientReserved) {
		t.Fatalf("over-release: %v", err)
	}
	if _, err := e.app.Inventory.Apply(ctx, sid, []inventory.Line{{ProductID: ids[1], Quantity: 1}}, inventory.KindOrderRelease, osrc, actor); err != nil {
		t.Fatal(err)
	}
	if _, err := e.app.Inventory.Apply(ctx, sid, []inventory.Line{{ProductID: ids[1], Quantity: 3}}, inventory.KindOrderFulfil, osrc, actor); err != nil {
		t.Fatal(err)
	}
	l, _ = e.app.Inventory.Levels(ctx, sid, ids[1:2])
	if l[ids[1]].Available != 7 || l[ids[1]].Reserved != 0 {
		t.Fatalf("after release and fulfil: %+v", l[ids[1]])
	}
	for _, id := range ids {
		if _, _, ok := e.ledgerMatches(shopID, id.Hex()); !ok {
			t.Errorf("ledger mismatch for %s", id.Hex())
		}
	}

	// Another shop's product, and kinds Apply does not handle.
	foreign := oid(t, e.createProduct(otherShop, otherOwner, map[string]any{"name": "Foreign", "sellingPricePaise": 100, "openingStock": 5})["id"].(string))
	if _, err := e.app.Inventory.Apply(ctx, sid, []inventory.Line{{ProductID: foreign, Quantity: 1}}, inventory.KindSale, src, actor); !errors.Is(err, inventory.ErrProductNotFound) {
		t.Errorf("foreign product: %v", err)
	}
	if _, err := e.app.Inventory.Apply(ctx, sid, []inventory.Line{{ProductID: ids[0], Quantity: 1}}, inventory.KindStockIn, src, actor); !errors.Is(err, inventory.ErrInvalidKind) {
		t.Errorf("stock_in through Apply: %v", err)
	}
}

func TestLowStockAndSummary(t *testing.T) {
	e := newEnv(t)
	admin := e.superAdmin()
	shopID, owner := e.onboard(admin, "Sharma Kirana", "owner@example.com")
	mk := func(name string, stock, threshold, cost int) string {
		body := map[string]any{"name": name, "sellingPricePaise": 1000, "openingStock": stock, "lowStockThreshold": threshold}
		if cost > 0 {
			body["purchasePricePaise"] = cost
		}
		return e.createProduct(shopID, owner, body)["id"].(string)
	}
	mk("Healthy", 50, 5, 100)           // ok: 50 x 100
	low := mk("Lowish", 3, 5, 200)      // low: 3 x 200
	edge := mk("At threshold", 5, 5, 0) // low (at threshold), no cost
	out := mk("Empty", 0, 5, 300)       // out
	gone := mk("Retired", 0, 5, 0)      // out but inactive: not counted as out
	if r := e.do(http.MethodPost, path("/shops/%s/products/%s/deactivate", shopID, gone), nil, bearer(owner)); r.status != 200 {
		t.Fatal(r.raw)
	}

	r := e.do(http.MethodGet, path("/shops/%s/inventory/summary", shopID), nil, bearer(owner))
	d := r.data()
	if r.status != 200 || num(d["products"]) != 5 || num(d["activeProducts"]) != 4 || num(d["totalUnits"]) != 58 ||
		num(d["lowStockCount"]) != 2 || num(d["outOfStockCount"]) != 1 || num(d["stockValuePaise"]) != 50*100+3*200 {
		t.Fatalf("summary: %d %s", r.status, r.raw)
	}

	r = e.do(http.MethodGet, path("/shops/%s/inventory/low-stock", shopID), nil, bearer(owner))
	if r.status != 200 || len(r.list()) != 3 {
		t.Fatalf("low stock: %d %s", r.status, r.raw)
	}
	order := []string{out, low, edge}
	for i, raw := range r.list() {
		if raw.(map[string]any)["id"] != order[i] {
			t.Errorf("low-stock order: %s", r.raw)
			break
		}
	}
	if r := e.do(http.MethodGet, path("/shops/%s/inventory/low-stock?limit=1", shopID), nil, bearer(owner)); len(r.list()) != 1 || r.list()[0].(map[string]any)["id"] != out {
		t.Errorf("limit: %s", r.raw)
	}
	if r := e.do(http.MethodGet, path("/shops/%s/inventory/low-stock?limit=101", shopID), nil, bearer(owner)); r.status != 400 {
		t.Errorf("limit over 100: %d", r.status)
	}

	// The product list's stock filter and stock sort agree.
	for filter, want := range map[string]int{"in": 1, "low": 2, "out": 2} {
		if r := e.do(http.MethodGet, path("/shops/%s/products?stock=%s", shopID, filter), nil, bearer(owner)); r.status != 200 || len(r.list()) != want || num(r.meta()["totalItems"]) != float64(want) {
			t.Errorf("stock=%s: %d items: %s", filter, len(r.list()), r.raw)
		}
	}
	r = e.do(http.MethodGet, path("/shops/%s/products?sort=-stock&status=active", shopID), nil, bearer(owner))
	if len(r.list()) != 4 || r.list()[0].(map[string]any)["name"] != "Healthy" || r.list()[3].(map[string]any)["name"] != "Empty" {
		t.Errorf("sort by stock: %s", r.raw)
	}
}

func TestCatalogCrossShop(t *testing.T) {
	e := newEnv(t)
	admin := e.superAdmin()
	shopA, ownerA := e.onboard(admin, "Sharma Kirana", "a@example.com")
	shopB, ownerB := e.onboard(admin, "Gupta Stores", "b@example.com")
	catB := e.createCategory(shopB, ownerB, "Grains", nil)
	prodB := e.createProduct(shopB, ownerB, map[string]any{"name": "Rice", "barcode": "5555", "sellingPricePaise": 5000, "openingStock": 4, "categoryId": catB["id"]})

	// Owner of A on every shop-B endpoint: 404.
	pb := prodB["id"]
	routes := []struct {
		method, path string
		body         map[string]any
	}{
		{http.MethodGet, "/categories", nil},
		{http.MethodPost, "/categories", map[string]any{"name": "X"}},
		{http.MethodPatch, fmt.Sprintf("/categories/%s", catB["id"]), map[string]any{"name": "X"}},
		{http.MethodGet, "/products", nil},
		{http.MethodGet, "/products/lookup?code=5555", nil},
		{http.MethodPost, "/products", map[string]any{"name": "X", "sellingPricePaise": 1}},
		{http.MethodGet, fmt.Sprintf("/products/%s", pb), nil},
		{http.MethodPatch, fmt.Sprintf("/products/%s", pb), map[string]any{"version": 1, "name": "X"}},
		{http.MethodPost, fmt.Sprintf("/products/%s/deactivate", pb), nil},
		{http.MethodPost, fmt.Sprintf("/products/%s/activate", pb), nil},
		{http.MethodPost, fmt.Sprintf("/products/%s/stock-in", pb), map[string]any{"quantity": 1}},
		{http.MethodPost, fmt.Sprintf("/products/%s/adjust", pb), map[string]any{"reason": "damage", "delta": -1}},
		{http.MethodGet, "/stock-movements", nil},
		{http.MethodGet, "/inventory/summary", nil},
		{http.MethodGet, "/inventory/low-stock", nil},
	}
	for _, rt := range routes {
		if r := e.do(rt.method, path("/shops/%s%s", shopB, rt.path), rt.body, bearer(ownerA)); r.status != 404 || r.errorCode() != "not_found" {
			t.Errorf("A on B %s %s: %d %s", rt.method, rt.path, r.status, r.raw)
		}
	}

	// Shop B's IDs under shop A's path: 404 (or invisible), never B's data.
	for _, rt := range routes {
		if rt.method == http.MethodGet && (rt.path == "/categories" || rt.path == "/products" || rt.path == "/stock-movements" || rt.path == "/inventory/summary" || rt.path == "/inventory/low-stock") {
			continue
		}
		if rt.method == http.MethodPost && (rt.path == "/categories" || rt.path == "/products") {
			continue
		}
		if r := e.do(rt.method, path("/shops/%s%s", shopA, rt.path), rt.body, bearer(ownerA)); r.status != 404 {
			t.Errorf("B's ID in A %s %s: %d %s", rt.method, rt.path, r.status, r.raw)
		}
	}
	if r := e.do(http.MethodGet, path("/shops/%s/stock-movements?productId=%s", shopA, pb), nil, bearer(ownerA)); r.status != 200 || len(r.list()) != 0 {
		t.Errorf("B's movements visible in A: %s", r.raw)
	}
	for _, p := range []string{"/products", "/categories", "/inventory/low-stock"} {
		if r := e.do(http.MethodGet, path("/shops/%s%s", shopA, p), nil, bearer(ownerA)); r.status != 200 || len(r.list()) != 0 {
			t.Errorf("A sees B's data at %s: %s", p, r.raw)
		}
	}
	if r := e.do(http.MethodGet, path("/shops/%s/inventory/summary", shopA), nil, bearer(ownerA)); num(r.data()["products"]) != 0 {
		t.Errorf("A's summary counts B: %s", r.raw)
	}
	// B's category cannot be used in A.
	if r := e.do(http.MethodPost, path("/shops/%s/products", shopA), map[string]any{"name": "X", "sellingPricePaise": 1, "categoryId": catB["id"]}, bearer(ownerA)); r.status != 400 || !hasAll(r.fieldErrors(), "categoryId") {
		t.Errorf("B's category in A: %d %s", r.status, r.raw)
	}
	// B's stock is untouched.
	if available(e.getProduct(shopB, ownerB, pb.(string))) != 4 {
		t.Error("B's stock changed")
	}
}
