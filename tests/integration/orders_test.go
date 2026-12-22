//go:build integration

package integration

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/gofiber/fiber/v3"
	"go.mongodb.org/mongo-driver/v2/bson"

	"github.com/mr-keshavraj/avenza-backend/internal/audit"
	"github.com/mr-keshavraj/avenza-backend/internal/platform/mailer"
)

// ---- helpers ----

// orderShop onboards a GST shop (prices include tax) that is on the
// marketplace, takes orders and accepts cash, UPI and bank transfer, with
// Biscuit (₹118, 18%, 10 in stock) and Tea (₹50, 5%, 2 in stock).
func orderShop(e *env, admin, name, email string) (shopID, owner, biscuit, tea string) {
	e.t.Helper()
	shopID, owner, biscuit, tea = billShop(e, admin, name, email)
	if r := e.do(http.MethodPatch, path("/shops/%s/settings/marketplace", shopID), map[string]any{"visible": true, "acceptsOrders": true}, bearer(owner)); r.status != 200 {
		e.t.Fatalf("marketplace settings: %d %s", r.status, r.raw)
	}
	if r := e.do(http.MethodPatch, path("/shops/%s/settings/payment", shopID), map[string]any{
		"acceptUpi": true, "upiId": "shop@okaxis", "upiName": name, "acceptBankTransfer": true,
		"bank": map[string]any{"accountName": name, "accountNumber": "123456789012", "ifsc": "SBIN0001234", "bankName": "State Bank of India"},
	}, bearer(owner)); r.status != 200 {
		e.t.Fatalf("payment settings: %d %s", r.status, r.raw)
	}
	return shopID, owner, biscuit, tea
}

// customerToken registers and verifies a customer and returns the token.
func (e *env) customerToken(name, email, phone string) string {
	e.t.Helper()
	return e.signUp(name, email, phone, pw).data()["accessToken"].(string)
}

func orderBody(shopID, mode string, items ...map[string]any) map[string]any {
	return map[string]any{"shopId": shopID, "fulfilment": "pickup", "items": items, "payment": map[string]any{"mode": mode}}
}

func (e *env) placeOrder(token, key string, body map[string]any) response {
	e.t.Helper()
	return e.do(http.MethodPost, path("/orders"), body, bearer(token), header("Idempotency-Key", key))
}

func (e *env) mustOrder(token string, body map[string]any) map[string]any {
	e.t.Helper()
	r := e.placeOrder(token, randomHex(16), body)
	if r.status != http.StatusCreated {
		e.t.Fatalf("place order: %d %s", r.status, r.raw)
	}
	return r.data()
}

// shopOrder posts a shop action and returns the response.
func (e *env) shopOrder(shopID, token, orderID, action string, body any) response {
	e.t.Helper()
	return e.do(http.MethodPost, path("/shops/%s/orders/%s/%s", shopID, orderID, action), body, bearer(token))
}

func (e *env) mustShopOrder(shopID, token, orderID, action string, body any) map[string]any {
	e.t.Helper()
	r := e.shopOrder(shopID, token, orderID, action, body)
	if r.status != http.StatusOK {
		e.t.Fatalf("%s: %d %s", action, r.status, r.raw)
	}
	return r.data()
}

func reserved(p map[string]any) float64 { return num(getMap(p, "stock", "reserved")) }

// movements counts an order's stock movements of a kind.
func (e *env) movements(orderID, kind string) int64 {
	e.t.Helper()
	return e.countDocs("stock_movements", bson.D{{Key: "source.id", Value: oid(e.t, orderID)}, {Key: "type", Value: kind}})
}

func (e *env) mailTo(addr, subjectPart string) bool {
	for _, m := range e.mail.Messages() {
		if m.To == addr && strings.Contains(m.Subject, subjectPart) {
			return true
		}
	}
	return false
}

// ---- tests ----

func TestOrderPreviewPlaceAndIdempotency(t *testing.T) {
	e := newEnv(t)
	admin := e.superAdmin()
	shopID, owner, biscuit, tea := orderShop(e, admin, "Sharma Kirana", "owner@example.com")
	ravi := e.customerToken("Ravi Kumar", "ravi@example.com", "9876500001")

	body := orderBody(shopID, "cash", item(biscuit, 2), item(tea, 1))
	body["note"] = "Ring the bell"
	pr := e.do(http.MethodPost, path("/orders/preview"), body, bearer(ravi))
	p := pr.data()
	if pr.status != 200 || p["id"] != nil || p["orderNumber"] != nil || p["status"] != nil || p["reservationExpiresAt"] != nil ||
		num(getMap(p, "totals", "grandTotalPaise")) != 28600 || num(getMap(p, "totals", "taxPaise")) != 3600+238 ||
		num(getMap(p, "totals", "subtotalPaise")) != 28600 || p["shopName"] != "Sharma Kirana" {
		t.Fatalf("preview: %d %s", pr.status, pr.raw)
	}
	if got := available(e.getProduct(shopID, owner, biscuit)); got != 10 {
		t.Fatalf("preview reserved stock: %v", got)
	}
	if n := e.countDocs("orders", bson.D{}); n != 0 {
		t.Fatalf("preview saved an order")
	}

	if r := e.do(http.MethodPost, path("/orders"), body, bearer(ravi)); r.status != 400 {
		t.Errorf("missing Idempotency-Key: %d %s", r.status, r.raw)
	}
	key := randomHex(16)
	r := e.placeOrder(ravi, key, body)
	o := r.data()
	if r.status != 201 || o["orderNumber"] != "ORD-000001" || o["status"] != "placed" || o["fulfilment"] != "pickup" || o["note"] != "Ring the bell" ||
		num(getMap(o, "totals", "grandTotalPaise")) != num(getMap(p, "totals", "grandTotalPaise")) ||
		num(getMap(o, "totals", "taxPaise")) != num(getMap(p, "totals", "taxPaise")) ||
		getMap(o, "payment", "mode") != "cash" || getMap(o, "payment", "status") != "pending" || getMap(o, "payment", "reference") != nil ||
		getMap(o, "customer", "email") != "ravi@example.com" || getMap(o, "customer", "phone") != "+919876500001" || o["billId"] != nil {
		t.Fatalf("place: %d %s", r.status, r.raw)
	}
	exp, err := time.Parse(time.RFC3339, o["reservationExpiresAt"].(string))
	if err != nil || exp.Before(time.Now().Add(23*time.Hour)) || exp.After(time.Now().Add(25*time.Hour)) {
		t.Errorf("reservationExpiresAt = %v", o["reservationExpiresAt"])
	}
	items := o["items"].([]any)
	if len(items) != 2 || items[0].(map[string]any)["name"] != "Biscuit" || num(items[0].(map[string]any)["unitPricePaise"]) != 11800 ||
		num(items[0].(map[string]any)["totalPaise"]) != 23600 || num(items[0].(map[string]any)["taxRateBps"]) != 1800 {
		t.Errorf("items: %v", items)
	}
	if h := o["statusHistory"].([]any); len(h) != 1 || h[0].(map[string]any)["status"] != "placed" || h[0].(map[string]any)["byName"] != "Ravi Kumar" {
		t.Errorf("history: %v", h)
	}
	bp := e.getProduct(shopID, owner, biscuit)
	if available(bp) != 8 || reserved(bp) != 2 {
		t.Errorf("biscuit stock after placing: %v", bp["stock"])
	}
	for _, pid := range []string{biscuit, tea} {
		if _, _, ok := e.ledgerMatches(shopID, pid); !ok {
			t.Errorf("ledger mismatch for %s", pid)
		}
	}
	if !e.mailTo("owner@example.com", "New order ORD-000001 from Ravi Kumar") {
		t.Errorf("owner not emailed: %v", e.mail.Messages())
	}
	if e.countAudit(audit.ActionOrderPlaced) != 1 {
		t.Error("placement not audited")
	}

	// Replays return the stored order without reserving again.
	r2 := e.placeOrder(ravi, key, body)
	if r2.status != 201 || r2.data()["id"] != o["id"] {
		t.Fatalf("replay: %d %s", r2.status, r2.raw)
	}
	if bp := e.getProduct(shopID, owner, biscuit); available(bp) != 8 || reserved(bp) != 2 {
		t.Errorf("replay reserved again: %v", bp["stock"])
	}
	if r := e.placeOrder(ravi, key, orderBody(shopID, "cash", item(biscuit, 1))); r.status != 409 || r.errorCode() != "idempotency_key_reused" {
		t.Errorf("reused key: %d %s", r.status, r.raw)
	}
	// Keys are per customer: another customer may use the same key.
	asha := e.customerToken("Asha", "asha@example.com", "9876500002")
	if r := e.placeOrder(asha, key, orderBody(shopID, "upi", item(biscuit, 1))); r.status != 201 || r.data()["orderNumber"] != "ORD-000002" {
		t.Errorf("same key, other customer: %d %s", r.status, r.raw)
	}
	if n := e.countDocs("orders", bson.D{}); n != 2 {
		t.Errorf("orders = %d", n)
	}

	// The customer's list and detail.
	if l := e.do(http.MethodGet, path("/orders"), nil, bearer(ravi)); l.status != 200 || len(l.list()) != 1 || num(l.meta()["totalItems"]) != 1 {
		t.Errorf("my orders: %d %s", l.status, l.raw)
	}
	if l := e.do(http.MethodGet, path("/orders?status=accepted,ready"), nil, bearer(ravi)); l.status != 200 || len(l.list()) != 0 {
		t.Errorf("status filter: %d %s", l.status, l.raw)
	}
	if l := e.do(http.MethodGet, path("/orders?status=bogus"), nil, bearer(ravi)); l.status != 400 {
		t.Errorf("bad status filter: %d", l.status)
	}
	if g := e.do(http.MethodGet, path("/orders/%s", o["id"]), nil, bearer(ravi)); g.status != 200 || g.data()["orderNumber"] != "ORD-000001" {
		t.Errorf("my order: %d %s", g.status, g.raw)
	}
	if r := e.do(http.MethodGet, path("/orders"), nil); r.status != 401 {
		t.Errorf("anonymous orders: %d", r.status)
	}
}

func TestOrderPlacementRules(t *testing.T) {
	e := newEnv(t)
	admin := e.superAdmin()
	shopID, owner, biscuit, tea := orderShop(e, admin, "Sharma Kirana", "owner@example.com")
	ravi := e.customerToken("Ravi Kumar", "ravi@example.com", "9876500001")
	place := func(body map[string]any) response { return e.placeOrder(ravi, randomHex(16), body) }
	prev := func(body map[string]any) response {
		return e.do(http.MethodPost, path("/orders/preview"), body, bearer(ravi))
	}

	// Validation.
	if r := place(map[string]any{"shopId": "x", "fulfilment": "drone", "items": []any{}, "payment": map[string]any{"mode": "card"}}); r.status != 400 ||
		!hasAll(r.fieldErrors(), "shopId", "fulfilment", "items", "payment.mode") {
		t.Errorf("validation: %d %s", r.status, r.raw)
	}
	if r := place(orderBody(shopID, "cash", item(biscuit, 0), item(biscuit, 1000))); r.status != 400 {
		t.Errorf("quantities: %d %s", r.status, r.raw)
	}
	if r := place(with(orderBody(shopID, "cash", item(biscuit, 1)), "payment", map[string]any{"mode": "cash", "reference": "UTR1"})); r.status != 400 ||
		!hasAll(r.fieldErrors(), "payment.reference") {
		t.Errorf("reference with cash: %d %s", r.status, r.raw)
	}

	// Insufficient stock and unavailable products (preview and place).
	for name, fn := range map[string]func(map[string]any) response{"preview": prev, "place": place} {
		r := fn(orderBody(shopID, "cash", item(biscuit, 1), item(tea, 3)))
		if d := errorDetails(r); r.status != 409 || r.errorCode() != "insufficient_stock" || d["productId"] != tea || num(d["available"]) != 2 || d["reserved"] != nil {
			t.Errorf("%s insufficient: %d %s", name, r.status, r.raw)
		}
	}
	if bp := e.getProduct(shopID, owner, biscuit); available(bp) != 10 || reserved(bp) != 0 {
		t.Errorf("failed order left stock reserved: %v", bp["stock"])
	}
	hidden := e.createProduct(shopID, owner, map[string]any{"name": "Hidden", "sellingPricePaise": 100, "openingStock": 5, "marketplaceVisible": false})["id"].(string)
	inactive := e.createProduct(shopID, owner, map[string]any{"name": "Old", "sellingPricePaise": 100, "openingStock": 5, "status": "inactive"})["id"].(string)
	for _, pid := range []string{hidden, inactive, bson.NewObjectID().Hex()} {
		for name, fn := range map[string]func(map[string]any) response{"preview": prev, "place": place} {
			if r := fn(orderBody(shopID, "cash", item(pid, 1))); r.status != 409 || r.errorCode() != "product_unavailable" || errorDetails(r)["productId"] != pid {
				t.Errorf("%s unavailable %s: %d %s", name, pid, r.status, r.raw)
			}
		}
	}

	// Delivery only when offered, and it needs an address.
	if r := place(with(orderBody(shopID, "cash", item(biscuit, 1)), "fulfilment", "delivery", "deliveryAddress", "Flat 2, MG Road")); r.status != 409 || r.errorCode() != "delivery_unavailable" {
		t.Errorf("delivery not offered: %d %s", r.status, r.raw)
	}
	e.do(http.MethodPatch, path("/shops/%s/settings/marketplace", shopID), map[string]any{"offersDelivery": true}, bearer(owner))
	if r := place(with(orderBody(shopID, "cash", item(biscuit, 1)), "fulfilment", "delivery")); r.status != 400 || !hasAll(r.fieldErrors(), "deliveryAddress") {
		t.Errorf("delivery without address: %d %s", r.status, r.raw)
	}
	if r := place(with(orderBody(shopID, "cash", item(biscuit, 1)), "fulfilment", "delivery", "deliveryAddress", strings.Repeat("a", 501))); r.status != 400 || !hasAll(r.fieldErrors(), "deliveryAddress") {
		t.Errorf("address over 500: %d %s", r.status, r.raw)
	}
	if r := place(with(orderBody(shopID, "cash", item(biscuit, 1)), "fulfilment", "delivery", "deliveryAddress", strings.Repeat("a", 500))); r.status != 201 {
		t.Errorf("address of 500: %d %s", r.status, r.raw)
	}
	r := place(with(orderBody(shopID, "cash", item(biscuit, 1)), "fulfilment", "delivery", "deliveryAddress", "Flat 2, MG Road"))
	if r.status != 201 || r.data()["fulfilment"] != "delivery" || r.data()["deliveryAddress"] != "Flat 2, MG Road" {
		t.Errorf("delivery: %d %s", r.status, r.raw)
	}
	if r := place(with(orderBody(shopID, "cash", item(biscuit, 1)), "deliveryAddress", "ignored")); r.status != 201 || r.data()["deliveryAddress"] != nil {
		t.Errorf("pickup keeps no address: %d %s", r.status, r.raw)
	}

	// Payment modes: only what the shop accepts and has filled in.
	e.do(http.MethodPatch, path("/shops/%s/settings/payment", shopID), map[string]any{"acceptBankTransfer": false, "acceptCash": false}, bearer(owner))
	for _, mode := range []string{"bank_transfer", "cash"} {
		if r := place(orderBody(shopID, mode, item(biscuit, 1))); r.status != 409 || r.errorCode() != "payment_mode_unavailable" {
			t.Errorf("mode %s: %d %s", mode, r.status, r.raw)
		}
	}
	r = place(with(orderBody(shopID, "upi", item(biscuit, 1)), "payment", map[string]any{"mode": "upi", "reference": "UTR123456"}))
	if r.status != 201 || getMap(r.data(), "payment", "status") != "awaiting_confirmation" || getMap(r.data(), "payment", "reference") != "UTR123456" {
		t.Errorf("upi with reference: %d %s", r.status, r.raw)
	}

	// Not accepting orders, not on the marketplace.
	e.do(http.MethodPatch, path("/shops/%s/settings/marketplace", shopID), map[string]any{"acceptsOrders": false}, bearer(owner))
	if r := place(orderBody(shopID, "upi", item(biscuit, 1))); r.status != 409 || r.errorCode() != "shop_not_accepting_orders" {
		t.Errorf("not accepting: %d %s", r.status, r.raw)
	}
	e.do(http.MethodPatch, path("/shops/%s/settings/marketplace", shopID), map[string]any{"acceptsOrders": true, "visible": false}, bearer(owner))
	if r := place(orderBody(shopID, "upi", item(biscuit, 1))); r.status != 404 {
		t.Errorf("hidden shop: %d %s", r.status, r.raw)
	}
	e.do(http.MethodPatch, path("/shops/%s/settings/marketplace", shopID), map[string]any{"visible": true}, bearer(owner))
	e.do(http.MethodPatch, path("/admin/settings"), map[string]any{"marketplaceEnabled": false}, bearer(admin))
	if r := place(orderBody(shopID, "upi", item(biscuit, 1))); r.status != 404 {
		t.Errorf("marketplace off: %d %s", r.status, r.raw)
	}
	e.do(http.MethodPatch, path("/admin/settings"), map[string]any{"marketplaceEnabled": true}, bearer(admin))
	if r := place(orderBody(bson.NewObjectID().Hex(), "upi", item(biscuit, 1))); r.status != 404 {
		t.Errorf("unknown shop: %d %s", r.status, r.raw)
	}

	// Staff can't order from their own shop (owner and employee), but can
	// order elsewhere.
	_, employee := e.inviteEmployee(shopID, owner, "Asha", "asha@example.com", nil)
	for name, tok := range map[string]string{"owner": owner, "employee": employee} {
		if r := e.placeOrder(tok, randomHex(16), orderBody(shopID, "upi", item(biscuit, 1))); r.status != 403 || r.errorCode() != "cannot_order_own_shop" {
			t.Errorf("%s orders own shop: %d %s", name, r.status, r.raw)
		}
	}
	shop2, _, biscuit2, _ := orderShop(e, admin, "Gupta Stores", "gupta@example.com")
	if r := e.placeOrder(owner, randomHex(16), orderBody(shop2, "cash", item(biscuit2, 1))); r.status != 201 {
		t.Errorf("owner orders at another shop: %d %s", r.status, r.raw)
	}
	// A product from another shop is unavailable here.
	if r := place(orderBody(shopID, "upi", item(biscuit2, 1))); r.status != 409 || r.errorCode() != "product_unavailable" {
		t.Errorf("other shop's product: %d %s", r.status, r.raw)
	}
}

func rawOrder(a *fiber.App, token, key string, body any) (int, string, error) {
	b, _ := json.Marshal(body)
	req := httptest.NewRequest(http.MethodPost, path("/orders"), bytes.NewReader(b))
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("Authorization", "Bearer "+token)
	req.Header.Set("Idempotency-Key", key)
	resp, err := a.Test(req, fiber.TestConfig{Timeout: 60 * time.Second})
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

func TestConcurrentOrdersForTheLastUnits(t *testing.T) {
	e := newEnv(t)
	admin := e.superAdmin()
	shopID, owner, _, _ := orderShop(e, admin, "Sharma Kirana", "owner@example.com")
	p := e.createProduct(shopID, owner, map[string]any{"name": "Last units", "sellingPricePaise": 1000, "openingStock": 3})["id"].(string)
	// Registration is rate-limited per IP (10 per window), so 8 buyers.
	const workers = 8
	tokens := make([]string, workers)
	for i := range tokens {
		tokens[i] = e.customerToken(fmt.Sprintf("Buyer %d", i), fmt.Sprintf("buyer%d@example.com", i), fmt.Sprintf("98765%05d", 10+i))
	}

	var wg sync.WaitGroup
	var mu sync.Mutex
	ok, insufficient := 0, 0
	var other []string
	start := make(chan struct{})
	for i := 0; i < workers; i++ {
		wg.Add(1)
		go func(tok string) {
			defer wg.Done()
			<-start
			status, code, err := rawOrder(e.app.HTTP, tok, randomHex(16), orderBody(shopID, "cash", item(p, 1)))
			mu.Lock()
			defer mu.Unlock()
			switch {
			case err == nil && status == 201:
				ok++
			case err == nil && status == 409 && code == "insufficient_stock":
				insufficient++
			default:
				other = append(other, fmt.Sprintf("%d %s %v", status, code, err))
			}
		}(tokens[i])
	}
	close(start)
	wg.Wait()
	if ok != 3 || insufficient != workers-3 || len(other) > 0 {
		t.Fatalf("ok=%d insufficient=%d other=%v", ok, insufficient, other)
	}
	if pr := e.getProduct(shopID, owner, p); available(pr) != 0 || reserved(pr) != 3 {
		t.Errorf("stock: %v", pr["stock"])
	}
	if _, _, match := e.ledgerMatches(shopID, p); !match {
		t.Error("ledger mismatch")
	}
	nums := map[string]bool{}
	for _, o := range e.do(http.MethodGet, path("/shops/%s/orders?pageSize=50", shopID), nil, bearer(owner)).list() {
		nums[o.(map[string]any)["orderNumber"].(string)] = true
	}
	for i := 1; i <= 3; i++ {
		if n := fmt.Sprintf("ORD-%06d", i); !nums[n] {
			t.Errorf("order number %s missing (1..3 without gaps): %v", n, nums)
		}
	}
}

func TestOrderReleaseExactlyOnce(t *testing.T) {
	e := newEnv(t)
	admin := e.superAdmin()
	shopID, owner, biscuit, _ := orderShop(e, admin, "Sharma Kirana", "owner@example.com")
	ravi := e.customerToken("Ravi Kumar", "ravi@example.com", "9876500001")
	stock := func() (float64, float64) {
		p := e.getProduct(shopID, owner, biscuit)
		return available(p), reserved(p)
	}

	// Shop rejects a placed order.
	o1 := e.mustOrder(ravi, orderBody(shopID, "cash", item(biscuit, 2)))
	if r := e.shopOrder(shopID, owner, o1["id"].(string), "reject", map[string]any{}); r.status != 400 || !hasAll(r.fieldErrors(), "reason") {
		t.Errorf("reject without reason: %d %s", r.status, r.raw)
	}
	rej := e.mustShopOrder(shopID, owner, o1["id"].(string), "reject", map[string]any{"reason": "Out of stock today"})
	if rej["status"] != "rejected" || rej["reservationExpiresAt"] != nil {
		t.Errorf("rejected: %v", rej)
	}
	h := rej["statusHistory"].([]any)
	if last := h[len(h)-1].(map[string]any); last["status"] != "rejected" || last["note"] != "Out of stock today" || last["byName"] != "Owner of Sharma Kirana" {
		t.Errorf("history: %v", h)
	}
	if a, r := stock(); a != 10 || r != 0 {
		t.Errorf("after reject: %v/%v", a, r)
	}
	for _, act := range []string{"reject", "accept", "cancel"} {
		r := e.shopOrder(shopID, owner, o1["id"].(string), act, map[string]any{"reason": "again"})
		if r.status != 409 || r.errorCode() != "invalid_state_transition" || errorDetails(r)["currentStatus"] != "rejected" {
			t.Errorf("%s a rejected order: %d %s", act, r.status, r.raw)
		}
	}
	if n := e.movements(o1["id"].(string), "order_release"); n != 1 {
		t.Errorf("release movements after reject = %d", n)
	}
	if !e.mailTo("ravi@example.com", "Order "+o1["orderNumber"].(string)+" was not accepted") {
		t.Error("customer not emailed on reject")
	}

	// Customer cancels while placed; not after acceptance.
	o2 := e.mustOrder(ravi, orderBody(shopID, "cash", item(biscuit, 3)))
	if r := e.do(http.MethodPost, path("/orders/%s/cancel", o2["id"]), map[string]any{"reason": "Changed my mind"}, bearer(ravi)); r.status != 200 || r.data()["status"] != "cancelled" {
		t.Fatalf("customer cancel: %d %s", r.status, r.raw)
	}
	if r := e.do(http.MethodPost, path("/orders/%s/cancel", o2["id"]), map[string]any{"reason": "again"}, bearer(ravi)); r.status != 409 {
		t.Errorf("cancel twice: %d %s", r.status, r.raw)
	}
	if a, r := stock(); a != 10 || r != 0 {
		t.Errorf("after customer cancel: %v/%v", a, r)
	}
	o3 := e.mustOrder(ravi, orderBody(shopID, "cash", item(biscuit, 1)))
	acc := e.mustShopOrder(shopID, owner, o3["id"].(string), "accept", nil)
	if acc["status"] != "accepted" || acc["reservationExpiresAt"] != nil {
		t.Errorf("accepted: %v", acc)
	}
	if !e.mailTo("ravi@example.com", "Order "+o3["orderNumber"].(string)+" accepted by Sharma Kirana") {
		t.Error("customer not emailed on accept")
	}
	if r := e.do(http.MethodPost, path("/orders/%s/cancel", o3["id"]), map[string]any{"reason": "late"}, bearer(ravi)); r.status != 409 || errorDetails(r)["currentStatus"] != "accepted" {
		t.Errorf("customer cancels accepted: %d %s", r.status, r.raw)
	}
	// The shop may not skip states, and cancels an accepted order.
	if r := e.shopOrder(shopID, owner, o3["id"].(string), "ready", nil); r.status != 409 {
		t.Errorf("accepted -> ready: %d %s", r.status, r.raw)
	}
	e.mustShopOrder(shopID, owner, o3["id"].(string), "preparing", nil)
	if c := e.mustShopOrder(shopID, owner, o3["id"].(string), "cancel", map[string]any{"reason": "Shop closing early"}); c["status"] != "cancelled" {
		t.Errorf("shop cancel: %v", c)
	}
	if a, r := stock(); a != 10 || r != 0 {
		t.Errorf("after shop cancel: %v/%v", a, r)
	}
	if !e.mailTo("ravi@example.com", "Order "+o3["orderNumber"].(string)+" cancelled") {
		t.Error("customer not emailed on cancel")
	}

	// Expiry: only placed orders past their reservation, released once even
	// with two sweepers racing.
	o4 := e.mustOrder(ravi, orderBody(shopID, "cash", item(biscuit, 4)))
	o5 := e.mustOrder(ravi, orderBody(shopID, "cash", item(biscuit, 1)))
	o6 := e.mustOrder(ravi, orderBody(shopID, "cash", item(biscuit, 1)))
	e.mustShopOrder(shopID, owner, o6["id"].(string), "accept", nil)
	if n, err := e.app.Orders.ExpireDue(context.Background()); err != nil || n != 0 {
		t.Fatalf("nothing is due yet: %d %v", n, err)
	}
	past := time.Now().Add(-time.Minute)
	if _, err := e.db.DB().Collection("orders").UpdateMany(context.Background(),
		bson.D{{Key: "_id", Value: bson.D{{Key: "$in", Value: bson.A{oid(t, o4["id"].(string)), oid(t, o6["id"].(string))}}}}},
		bson.D{{Key: "$set", Value: bson.D{{Key: "reservationExpiresAt", Value: past}}}}); err != nil {
		t.Fatal(err)
	}
	other, err := newAppOn(t, e)
	if err != nil {
		t.Fatal(err)
	}
	var wg sync.WaitGroup
	counts := make([]int, 2)
	for i, svc := range []interface {
		ExpireDue(context.Context) (int, error)
	}{e.app.Orders, other.Orders} {
		wg.Add(1)
		go func() {
			defer wg.Done()
			n, err := svc.ExpireDue(context.Background())
			if err != nil {
				t.Errorf("sweeper %d: %v", i, err)
			}
			counts[i] = n
		}()
	}
	wg.Wait()
	if counts[0]+counts[1] != 1 {
		t.Errorf("expired %v (want exactly one in total: o6 is accepted, o5 not due)", counts)
	}
	if n, _ := e.app.Orders.ExpireDue(context.Background()); n != 0 {
		t.Errorf("second sweep expired %d", n)
	}
	g := e.do(http.MethodGet, path("/orders/%s", o4["id"]), nil, bearer(ravi)).data()
	if g["status"] != "expired" || g["reservationExpiresAt"] != nil {
		t.Errorf("o4: %v", g["status"])
	}
	if s := e.do(http.MethodGet, path("/orders/%s", o5["id"]), nil, bearer(ravi)).data()["status"]; s != "placed" {
		t.Errorf("o5 = %v", s)
	}
	if n := e.movements(o4["id"].(string), "order_release"); n != 1 {
		t.Errorf("o4 release movements = %d", n)
	}
	if a, r := stock(); a != 8 || r != 2 {
		t.Errorf("after expiry: %v/%v (o5 and o6 still hold 1 each)", a, r)
	}
	if _, _, ok := e.ledgerMatches(shopID, biscuit); !ok {
		t.Error("ledger mismatch")
	}
	// Whichever instance expired the order sent the email.
	expiredMail := e.mailTo("ravi@example.com", "Order "+o4["orderNumber"].(string)+" expired")
	if mem, ok := other.Sender.(*mailer.Memory); ok {
		if m, ok := mem.LastTo("ravi@example.com"); ok && strings.Contains(m.Subject, "expired") {
			expiredMail = true
		}
	}
	if !expiredMail {
		t.Error("customer not emailed on expiry")
	}
	if e.countAudit(audit.ActionOrderExpired) != 1 || e.countAudit(audit.ActionOrderRejected) != 1 || e.countAudit(audit.ActionOrderCancelled) != 2 {
		t.Error("transitions not audited")
	}
}

func TestOrderPaymentAndCompletion(t *testing.T) {
	e := newEnv(t)
	admin := e.superAdmin()
	shopID, owner, biscuit, tea := orderShop(e, admin, "Sharma Kirana", "owner@example.com")
	ravi := e.customerToken("Ravi Kumar", "ravi@example.com", "9876500001")
	advance := func(id string) {
		for _, a := range []string{"accept", "preparing", "ready"} {
			e.mustShopOrder(shopID, owner, id, a, nil)
		}
	}

	// UPI: reference, confirmation, not received, confirmation again.
	o := e.mustOrder(ravi, orderBody(shopID, "upi", item(biscuit, 1)))
	id := o["id"].(string)
	if r := e.mustShopOrder(shopID, owner, id, "confirm-payment", nil); getMap(r, "payment", "status") != "paid" {
		// Confirming without a reference is allowed (the shop checked its app).
		t.Errorf("confirm without reference: %v", r["payment"])
	}
	if r := e.do(http.MethodPost, path("/orders/%s/payment-reference", id), map[string]any{"reference": "UTR1"}, bearer(ravi)); r.status != 409 || r.errorCode() != "invalid_state_transition" ||
		errorDetails(r)["paymentStatus"] != "paid" {
		t.Errorf("reference after paid: %d %s", r.status, r.raw)
	}
	r := e.shopOrder(shopID, owner, id, "payment-not-received", map[string]any{"note": "No credit in our account"})
	if r.status != 200 || getMap(r.data(), "payment", "status") != "pending" || getMap(r.data(), "payment", "method") != nil || getMap(r.data(), "payment", "confirmedAt") != nil {
		t.Fatalf("not received: %d %s", r.status, r.raw)
	}
	if m, ok := e.mail.LastTo("ravi@example.com"); !ok || !strings.Contains(m.Subject, "not received") || !strings.Contains(m.Text, "No credit in our account") ||
		strings.Contains(m.Text, "123456789012") || strings.Contains(m.HTML, "123456789012") {
		t.Errorf("not-received email: %+v", m)
	}
	if r := e.shopOrder(shopID, owner, id, "payment-not-received", map[string]any{"note": "again"}); r.status != 409 {
		t.Errorf("not received twice: %d %s", r.status, r.raw)
	}
	if r := e.do(http.MethodPost, path("/orders/%s/payment-reference", id), map[string]any{"reference": ""}, bearer(ravi)); r.status != 400 {
		t.Errorf("empty reference: %d %s", r.status, r.raw)
	}
	r = e.do(http.MethodPost, path("/orders/%s/payment-reference", id), map[string]any{"reference": "UTR998877"}, bearer(ravi))
	if r.status != 200 || getMap(r.data(), "payment", "status") != "awaiting_confirmation" || getMap(r.data(), "payment", "reference") != "UTR998877" {
		t.Fatalf("reference: %d %s", r.status, r.raw)
	}
	if r := e.shopOrder(shopID, owner, id, "confirm-payment", map[string]any{"method": "cash"}); r.status != 400 {
		t.Errorf("confirm with cash: %d %s", r.status, r.raw)
	}
	c := e.mustShopOrder(shopID, owner, id, "confirm-payment", map[string]any{})
	if getMap(c, "payment", "status") != "paid" || getMap(c, "payment", "method") != "upi" || getMap(c, "payment", "confirmedByName") != "Owner of Sharma Kirana" ||
		getMap(c, "payment", "confirmedAt") == nil || getMap(c, "payment", "paidAt") == nil {
		t.Errorf("confirmed: %v", c["payment"])
	}
	if e.countAudit(audit.ActionOrderPaymentConfirmed) != 2 || e.countAudit(audit.ActionOrderPaymentNotReceived) != 1 || e.countAudit(audit.ActionOrderPaymentReferenceAdded) != 1 {
		t.Error("payment actions not audited")
	}
	if r := e.shopOrder(shopID, owner, id, "complete", nil); r.status != 409 || errorDetails(r)["currentStatus"] != "placed" {
		t.Errorf("complete a placed order: %d %s", r.status, r.raw)
	}
	advance(id)
	if !e.mailTo("ravi@example.com", "Order "+o["orderNumber"].(string)+" is ready") {
		t.Error("customer not emailed when ready")
	}
	done := e.mustShopOrder(shopID, owner, id, "complete", nil)
	if done["status"] != "completed" || done["billId"] == nil || getMap(done, "payment", "status") != "paid" {
		t.Fatalf("complete paid UPI: %v", done)
	}
	bill := e.getBill(shopID, owner, done["billId"].(string))
	if bill["orderId"] != id || payStatus(bill) != "paid" || getMap(bill, "payment", "method") != "upi" || grand(bill) != 11800 || due(bill) != 0 ||
		getMap(bill, "customer", "shopCustomerId") == nil {
		t.Errorf("bill of paid order: %v", bill)
	}
	bp := e.getProduct(shopID, owner, biscuit)
	if available(bp) != 9 || reserved(bp) != 0 {
		t.Errorf("stock after completion (no double deduction): %v", bp["stock"])
	}
	if n := e.movements(id, "order_fulfil"); n != 1 {
		t.Errorf("fulfil movements = %d", n)
	}
	if n := e.countDocs("stock_movements", bson.D{{Key: "type", Value: "sale"}}); n != 0 {
		t.Errorf("sale movements = %d (the order's bill must not deduct stock again)", n)
	}
	if r := e.shopOrder(shopID, owner, id, "complete", nil); r.status != 409 {
		t.Errorf("complete twice: %d %s", r.status, r.raw)
	}
	if r := e.shopOrder(shopID, owner, id, "cancel", map[string]any{"reason": "x"}); r.status != 409 {
		t.Errorf("cancel completed: %d %s", r.status, r.raw)
	}
	if r := e.shopOrder(shopID, owner, id, "confirm-payment", nil); r.status != 409 || errorDetails(r)["currentStatus"] != "completed" {
		t.Errorf("confirm completed: %d %s", r.status, r.raw)
	}

	// Cash: the shop records the amount collected; a due goes to the khata.
	o2 := e.mustOrder(ravi, orderBody(shopID, "cash", item(biscuit, 2), item(tea, 1)))
	id2 := o2["id"].(string)
	if r := e.shopOrder(shopID, owner, id2, "confirm-payment", nil); r.status != 409 || errorDetails(r)["paymentMode"] != "cash" {
		t.Errorf("confirm cash order: %d %s", r.status, r.raw)
	}
	if r := e.do(http.MethodPost, path("/orders/%s/payment-reference", id2), map[string]any{"reference": "X1"}, bearer(ravi)); r.status != 409 {
		t.Errorf("reference on cash order: %d %s", r.status, r.raw)
	}
	advance(id2)
	if r := e.shopOrder(shopID, owner, id2, "complete", map[string]any{}); r.status != 400 || !hasAll(r.fieldErrors(), "paymentMethod", "paidPaise") {
		t.Errorf("complete without payment: %d %s", r.status, r.raw)
	}
	if r := e.shopOrder(shopID, owner, id2, "complete", map[string]any{"paymentMethod": "cash", "paidPaise": 99999999}); r.status != 400 {
		t.Errorf("overpaid: %d %s", r.status, r.raw)
	}
	done2 := e.mustShopOrder(shopID, owner, id2, "complete", map[string]any{"paymentMethod": "cash", "paidPaise": 20000})
	if done2["status"] != "completed" || getMap(done2, "payment", "status") != "pending" || getMap(done2, "payment", "method") != "cash" {
		t.Errorf("complete with due: %v", done2)
	}
	bill2 := e.getBill(shopID, owner, done2["billId"].(string))
	// 2 x 118 + 50 = 286 (prices include tax, no round-off needed).
	if grand(bill2) != 28600 || paid(bill2) != 20000 || due(bill2) != 8600 || payStatus(bill2) != "partial" || bill2["orderId"] != id2 {
		t.Errorf("bill with due: %v %v", bill2["totals"], bill2["payment"])
	}
	cust := getMap(bill2, "customer", "shopCustomerId").(string)
	if cust != getMap(bill, "customer", "shopCustomerId") {
		t.Error("the same account got two shop customers")
	}
	if c := e.customer(shopID, owner, cust); c["hasAvenzaAccount"] != true || c["phone"] != "+919876500001" || num(c["khataBalancePaise"]) != 8600 {
		t.Errorf("shop customer: %v", c)
	}
	if l := e.khataLedger(shopID, owner, cust); num(getMap(l, "account", "balancePaise")) != 8600 {
		t.Errorf("khata: %v", l["account"])
	}
	for _, pid := range []string{biscuit, tea} {
		if _, _, ok := e.ledgerMatches(shopID, pid); !ok {
			t.Errorf("ledger mismatch for %s", pid)
		}
	}

	// The customer sees both bills and the khata.
	mb := e.do(http.MethodGet, path("/me/bills"), nil, bearer(ravi))
	if mb.status != 200 || len(mb.list()) != 2 || mb.list()[0].(map[string]any)["shopName"] != "Sharma Kirana" || mb.list()[0].(map[string]any)["shopId"] != shopID {
		t.Errorf("me/bills: %d %s", mb.status, mb.raw)
	}
	if r := e.do(http.MethodGet, path("/me/bills/%s", done2["billId"]), nil, bearer(ravi)); r.status != 200 || r.data()["shopName"] != "Sharma Kirana" || r.data()["orderId"] != id2 {
		t.Errorf("me/bill: %d %s", r.status, r.raw)
	}
	if r := e.do(http.MethodGet, path("/me/khata"), nil, bearer(ravi)); r.status != 200 || num(r.data()["totalPendingPaise"]) != 8600 ||
		len(r.data()["shops"].([]any)) != 1 {
		t.Errorf("me/khata: %d %s", r.status, r.raw)
	}
	if r := e.do(http.MethodGet, path("/me/khata/%s", shopID), nil, bearer(ravi)); r.status != 200 || num(getMap(r.data(), "account", "balancePaise")) != 8600 {
		t.Errorf("me/khata/shop: %d %s", r.status, r.raw)
	}
	asha := e.customerToken("Asha", "asha@example.com", "9876500002")
	if r := e.do(http.MethodGet, path("/me/bills/%s", done2["billId"]), nil, bearer(asha)); r.status != 404 {
		t.Errorf("another customer's bill: %d", r.status)
	}
	if r := e.do(http.MethodGet, path("/me/khata/%s", shopID), nil, bearer(asha)); r.status != 404 {
		t.Errorf("another customer's khata: %d", r.status)
	}
	if e.countAudit(audit.ActionOrderCompleted) != 2 || e.countAudit(audit.ActionOrderBillCreated) != 2 {
		t.Error("completion not audited")
	}
}

func TestOrderPermissionsAndIsolation(t *testing.T) {
	e := newEnv(t)
	admin := e.superAdmin()
	shopID, owner, biscuit, _ := orderShop(e, admin, "Sharma Kirana", "owner@example.com")
	shop2, owner2, _, _ := orderShop(e, admin, "Gupta Stores", "gupta@example.com")
	ravi := e.customerToken("Ravi Kumar", "ravi@example.com", "9876500001")
	asha := e.customerToken("Asha", "asha@example.com", "9876500002")
	o := e.mustOrder(ravi, orderBody(shopID, "cash", item(biscuit, 1)))
	id := o["id"].(string)

	// Employees: no order toggles by default; view and manage are separate.
	_, plain := e.inviteEmployee(shopID, owner, "Plain", "plain@example.com", nil)
	_, viewer := e.inviteEmployee(shopID, owner, "Viewer", "viewer@example.com", map[string]any{"grant": []string{"order.view"}})
	_, manager := e.inviteEmployee(shopID, owner, "Manager", "manager@example.com", map[string]any{"grant": []string{"order.view", "order.manage"}})
	if r := e.do(http.MethodGet, path("/shops/%s/orders", shopID), nil, bearer(plain)); r.status != 403 {
		t.Errorf("employee without order.view: %d", r.status)
	}
	if r := e.do(http.MethodGet, path("/shops/%s/orders/%s", shopID, id), nil, bearer(viewer)); r.status != 200 {
		t.Errorf("viewer detail: %d %s", r.status, r.raw)
	}
	if r := e.shopOrder(shopID, viewer, id, "accept", nil); r.status != 403 {
		t.Errorf("viewer accepts: %d", r.status)
	}
	if r := e.shopOrder(shopID, manager, id, "accept", nil); r.status != 200 || r.data()["status"] != "accepted" {
		t.Errorf("manager accepts: %d %s", r.status, r.raw)
	}

	// The owner's list: filters and counts.
	e.mustOrder(asha, orderBody(shopID, "upi", item(biscuit, 1)))
	l := e.do(http.MethodGet, path("/shops/%s/orders", shopID), nil, bearer(owner))
	counts, _ := l.body["counts"].(map[string]any)
	if l.status != 200 || len(l.list()) != 2 || num(counts["placed"]) != 1 || num(counts["accepted"]) != 1 || num(counts["completed"]) != 0 ||
		counts["cancelled"] == nil || counts["expired"] == nil || num(l.meta()["totalItems"]) != 2 {
		t.Errorf("list: %d %s", l.status, l.raw)
	}
	if l := e.do(http.MethodGet, path("/shops/%s/orders?status=placed", shopID), nil, bearer(owner)); len(l.list()) != 1 || num(l.body["counts"].(map[string]any)["accepted"]) != 1 {
		t.Errorf("status filter: %s", l.raw)
	}
	if l := e.do(http.MethodGet, path("/shops/%s/orders?q=ravi", shopID), nil, bearer(owner)); len(l.list()) != 1 {
		t.Errorf("q by customer: %s", l.raw)
	}
	if l := e.do(http.MethodGet, path("/shops/%s/orders?q=ORD-000002", shopID), nil, bearer(owner)); len(l.list()) != 1 {
		t.Errorf("q by number: %s", l.raw)
	}

	// Another shop can't see or act on the order, even with its own shop ID in the path.
	if r := e.do(http.MethodGet, path("/shops/%s/orders/%s", shop2, id), nil, bearer(owner2)); r.status != 404 {
		t.Errorf("cross-shop detail: %d", r.status)
	}
	for _, act := range []string{"preparing", "cancel", "confirm-payment", "complete"} {
		if r := e.shopOrder(shop2, owner2, id, act, map[string]any{"reason": "x"}); r.status != 404 {
			t.Errorf("cross-shop %s: %d %s", act, r.status, r.raw)
		}
	}
	if r := e.do(http.MethodGet, path("/shops/%s/orders/%s", shopID, id), nil, bearer(owner2)); r.status != 403 && r.status != 404 {
		t.Errorf("other owner on this shop: %d", r.status)
	}
	if l := e.do(http.MethodGet, path("/shops/%s/orders", shop2), nil, bearer(owner2)); len(l.list()) != 0 {
		t.Errorf("other shop lists this order: %s", l.raw)
	}
	// Another customer can't see, cancel or pay for it.
	if r := e.do(http.MethodGet, path("/orders/%s", id), nil, bearer(asha)); r.status != 404 {
		t.Errorf("other customer's order: %d", r.status)
	}
	if r := e.do(http.MethodPost, path("/orders/%s/cancel", id), map[string]any{"reason": "x"}, bearer(asha)); r.status != 404 {
		t.Errorf("other customer cancels: %d", r.status)
	}
	if r := e.do(http.MethodPost, path("/orders/%s/payment-reference", id), map[string]any{"reference": "X"}, bearer(asha)); r.status != 404 {
		t.Errorf("other customer adds reference: %d", r.status)
	}
	if l := e.do(http.MethodGet, path("/orders"), nil, bearer(asha)); len(l.list()) != 1 {
		t.Errorf("asha's orders: %s", l.raw)
	}
	if r := e.do(http.MethodGet, path("/orders/not-an-id"), nil, bearer(ravi)); r.status != 404 {
		t.Errorf("bad order id: %d", r.status)
	}

	// The dashboard's order card.
	d := e.do(http.MethodGet, path("/shops/%s/dashboard", shopID), nil, bearer(owner))
	if d.status != 200 || num(getMap(d.data(), "orders", "placed")) != 1 || num(getMap(d.data(), "orders", "accepted")) != 1 ||
		len(d.data()["recentOrders"].([]any)) != 2 {
		t.Fatalf("dashboard: %d %s", d.status, d.raw)
	}
	ro := d.data()["recentOrders"].([]any)[0].(map[string]any)
	if ro["orderNumber"] != "ORD-000002" || ro["customerName"] != "Asha" || ro["status"] != "placed" || num(ro["grandTotalPaise"]) != 11800 || ro["createdAt"] == nil {
		t.Errorf("recent order: %v", ro)
	}
}

func TestMyBillsAndKhataFromShopBills(t *testing.T) {
	e := newEnv(t)
	admin := e.superAdmin()
	shopID, owner, biscuit, _ := billShop(e, admin, "Sharma Kirana", "owner@example.com")
	shop2, owner2, biscuit2, _ := billShop(e, admin, "Gupta Stores", "gupta@example.com")
	ravi := e.customerToken("Ravi Kumar", "ravi@example.com", "9876500001")

	if r := e.do(http.MethodGet, path("/me/bills"), nil, bearer(ravi)); r.status != 200 || len(r.list()) != 0 {
		t.Errorf("no bills yet: %d %s", r.status, r.raw)
	}
	if r := e.do(http.MethodGet, path("/me/khata"), nil, bearer(ravi)); r.status != 200 || num(r.data()["totalPendingPaise"]) != 0 || len(r.data()["shops"].([]any)) != 0 {
		t.Errorf("empty khata: %d %s", r.status, r.raw)
	}
	// POS bills with the customer's phone are linked (D12).
	cust := map[string]any{"name": "Ravi", "phone": "9876500001"}
	b1 := e.mustBill(shopID, owner, with(billBody(1800, item(biscuit, 1)), "customer", cust))
	e.mustBill(shop2, owner2, with(billBody(11800, item(biscuit2, 1)), "customer", cust))
	e.mustBill(shopID, owner, billBody(11800, item(biscuit, 1))) // walk-in, not Ravi's

	r := e.do(http.MethodGet, path("/me/bills"), nil, bearer(ravi))
	if r.status != 200 || len(r.list()) != 2 || num(r.meta()["totalItems"]) != 2 {
		t.Fatalf("me/bills: %d %s", r.status, r.raw)
	}
	if r := e.do(http.MethodGet, path("/me/bills?shopId=%s", shop2), nil, bearer(ravi)); len(r.list()) != 1 || r.list()[0].(map[string]any)["shopName"] != "Gupta Stores" {
		t.Errorf("shop filter: %s", r.raw)
	}
	if r := e.do(http.MethodGet, path("/me/bills?shopId=nope"), nil, bearer(ravi)); r.status != 400 {
		t.Errorf("bad shopId: %d", r.status)
	}
	if r := e.do(http.MethodGet, path("/me/bills/%s", b1["id"]), nil, bearer(ravi)); r.status != 200 || r.data()["shopName"] != "Sharma Kirana" || r.data()["shopId"] != shopID {
		t.Errorf("me/bill: %d %s", r.status, r.raw)
	}
	k := e.do(http.MethodGet, path("/me/khata"), nil, bearer(ravi))
	shops, _ := k.data()["shops"].([]any)
	// Every linked shop is listed, zero balances included (the shop with entries first).
	if k.status != 200 || num(k.data()["totalPendingPaise"]) != 10000 || len(shops) != 2 || shops[0].(map[string]any)["shopId"] != shopID ||
		num(shops[0].(map[string]any)["balancePaise"]) != 10000 || shops[0].(map[string]any)["shopName"] != "Sharma Kirana" ||
		shops[0].(map[string]any)["lastEntryAt"] == nil || shops[1].(map[string]any)["shopId"] != shop2 ||
		num(shops[1].(map[string]any)["balancePaise"]) != 0 || shops[1].(map[string]any)["lastEntryAt"] != nil {
		t.Errorf("me/khata: %d %s", k.status, k.raw)
	}
	l := e.do(http.MethodGet, path("/me/khata/%s", shopID), nil, bearer(ravi))
	if l.status != 200 || len(getMap(l.data(), "entries").([]any)) != 1 || num(getMap(l.data(), "account", "balancePaise")) != 10000 {
		t.Errorf("me/khata/shop: %d %s", l.status, l.raw)
	}
	if r := e.do(http.MethodGet, path("/me/khata/%s", shop2), nil, bearer(ravi)); r.status != 200 {
		t.Errorf("khata of a shop with no due: %d %s", r.status, r.raw)
	}
	if r := e.do(http.MethodGet, path("/me/khata/%s", bson.NewObjectID().Hex()), nil, bearer(ravi)); r.status != 404 {
		t.Errorf("khata of an unrelated shop: %d", r.status)
	}
	// Another account sees nothing.
	asha := e.customerToken("Asha", "asha@example.com", "9876500002")
	if r := e.do(http.MethodGet, path("/me/bills"), nil, bearer(asha)); len(r.list()) != 0 {
		t.Errorf("asha's bills: %s", r.raw)
	}
	if r := e.do(http.MethodGet, path("/me/bills/%s", b1["id"]), nil, bearer(asha)); r.status != 404 {
		t.Errorf("asha reads ravi's bill: %d", r.status)
	}
	if r := e.do(http.MethodGet, path("/me/bills"), nil); r.status != 401 {
		t.Errorf("anonymous: %d", r.status)
	}

	// The saved PIN code.
	if r := e.do(http.MethodPatch, path("/me"), map[string]any{"savedPinCode": "012345"}, bearer(ravi)); r.status != 400 || !hasAll(r.fieldErrors(), "savedPinCode") {
		t.Errorf("bad pin: %d %s", r.status, r.raw)
	}
	if r := e.do(http.MethodPatch, path("/me"), map[string]any{"savedPinCode": "411001"}, bearer(ravi)); r.status != 200 || r.data()["savedPinCode"] != "411001" {
		t.Errorf("save pin: %d %s", r.status, r.raw)
	}
	if r := e.do(http.MethodGet, path("/me"), nil, bearer(ravi)); r.data()["savedPinCode"] != "411001" {
		t.Errorf("me: %s", r.raw)
	}
	if r := e.do(http.MethodPatch, path("/me"), map[string]any{"savedPinCode": nil}, bearer(ravi)); r.status != 200 || r.data()["savedPinCode"] != nil {
		t.Errorf("clear pin: %d %s", r.status, r.raw)
	}
}

func TestOrderCompletionPaidInFullAcrossRoundOff(t *testing.T) {
	e := newEnv(t)
	admin := e.superAdmin()
	shopID, owner, _, _ := orderShop(e, admin, "Sharma Kirana", "owner@example.com")
	ravi := e.customerToken("Ravi Kumar", "ravi@example.com", "9876500001")
	odd := e.createProduct(shopID, owner, map[string]any{"name": "Odd price", "sellingPricePaise": 10050, "taxRateBps": 0, "openingStock": 5})["id"].(string)
	low := e.createProduct(shopID, owner, map[string]any{"name": "Low price", "sellingPricePaise": 10040, "taxRateBps": 0, "openingStock": 5})["id"].(string)

	for _, tc := range []struct {
		product string
		billTo  float64
	}{{odd, 10100}, {low, 10000}} {
		o := e.mustOrder(ravi, orderBody(shopID, "cash", item(tc.product, 1)))
		id := o["id"].(string)
		for _, a := range []string{"accept", "preparing", "ready"} {
			e.mustShopOrder(shopID, owner, id, a, nil)
		}
		// The web's "paid in full" sends the order total; the bill rounds to the rupee.
		done := e.mustShopOrder(shopID, owner, id, "complete", map[string]any{"paymentMethod": "cash", "paidPaise": num(getMap(o, "totals", "grandTotalPaise"))})
		b := e.getBill(shopID, owner, done["billId"].(string))
		if grand(b) != tc.billTo || payStatus(b) != "paid" || due(b) != 0 || paid(b) != tc.billTo || getMap(done, "payment", "status") != "paid" {
			t.Errorf("order total %v, bill %v: %v %v (order payment %v)", getMap(o, "totals", "grandTotalPaise"), tc.billTo, b["totals"], b["payment"], done["payment"])
		}
	}
}
