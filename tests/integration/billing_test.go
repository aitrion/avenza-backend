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
	"sync"
	"testing"
	"time"

	"github.com/gofiber/fiber/v3"
	"go.mongodb.org/mongo-driver/v2/bson"

	"github.com/mr-keshavraj/avenza-backend/internal/audit"
	"github.com/mr-keshavraj/avenza-backend/internal/billing"
)

// ---- helpers ----

func item(productID any, qty int, extra ...any) map[string]any {
	m := map[string]any{"productId": productID, "quantity": qty}
	for i := 0; i+1 < len(extra); i += 2 {
		m[extra[i].(string)] = extra[i+1]
	}
	return m
}

func billBody(paid int64, items ...map[string]any) map[string]any {
	return map[string]any{"items": items, "payment": map[string]any{"method": "cash", "paidPaise": paid}}
}

func with(body map[string]any, kv ...any) map[string]any {
	out := map[string]any{}
	for k, v := range body {
		out[k] = v
	}
	for i := 0; i+1 < len(kv); i += 2 {
		out[kv[i].(string)] = kv[i+1]
	}
	return out
}

func (e *env) bill(shopID, token, key string, body map[string]any) response {
	e.t.Helper()
	return e.do(http.MethodPost, path("/shops/%s/bills", shopID), body, bearer(token), header("Idempotency-Key", key))
}

func (e *env) mustBill(shopID, token string, body map[string]any) map[string]any {
	e.t.Helper()
	r := e.bill(shopID, token, randomHex(16), body)
	if r.status != http.StatusCreated {
		e.t.Fatalf("create bill: %d %s", r.status, r.raw)
	}
	return r.data()
}

func (e *env) preview(shopID, token string, body map[string]any) response {
	e.t.Helper()
	return e.do(http.MethodPost, path("/shops/%s/bills/preview", shopID), body, bearer(token))
}

func (e *env) customer(shopID, token, id string) map[string]any {
	e.t.Helper()
	r := e.do(http.MethodGet, path("/shops/%s/customers/%s", shopID, id), nil, bearer(token))
	if r.status != http.StatusOK {
		e.t.Fatalf("get customer: %d %s", r.status, r.raw)
	}
	return r.data()
}

func (e *env) getBill(shopID, token, id string) map[string]any {
	e.t.Helper()
	r := e.do(http.MethodGet, path("/shops/%s/bills/%s", shopID, id), nil, bearer(token))
	if r.status != http.StatusOK {
		e.t.Fatalf("get bill: %d %s", r.status, r.raw)
	}
	return r.data()
}

func (e *env) khataLedger(shopID, token, customerID string) map[string]any {
	e.t.Helper()
	r := e.do(http.MethodGet, path("/shops/%s/customers/%s/khata", shopID, customerID), nil, bearer(token))
	if r.status != http.StatusOK {
		e.t.Fatalf("khata ledger: %d %s", r.status, r.raw)
	}
	return r.data()
}

func (e *env) countDocs(coll string, filter bson.D) int64 {
	e.t.Helper()
	n, err := e.db.DB().Collection(coll).CountDocuments(context.Background(), filter)
	if err != nil {
		e.t.Fatal(err)
	}
	return n
}

func payStatus(b map[string]any) string { s, _ := getMap(b, "payment", "status").(string); return s }
func paid(b map[string]any) float64     { return num(getMap(b, "payment", "paidPaise")) }
func due(b map[string]any) float64      { return num(getMap(b, "payment", "duePaise")) }
func grand(b map[string]any) float64    { return num(getMap(b, "totals", "grandTotalPaise")) }

// billShop onboards a GST-registered shop (prices include tax) with two products.
func billShop(e *env, admin, name, email string) (shopID, owner, biscuit, tea string) {
	e.t.Helper()
	shopID, owner = e.onboard(admin, name, email)
	biscuit = e.createProduct(shopID, owner, map[string]any{"name": "Biscuit", "sellingPricePaise": 11800, "taxRateBps": 1800, "hsnCode": "1905", "openingStock": 10})["id"].(string)
	tea = e.createProduct(shopID, owner, map[string]any{"name": "Tea", "sellingPricePaise": 5000, "taxRateBps": 500, "openingStock": 2})["id"].(string)
	return shopID, owner, biscuit, tea
}

// ---- tests ----

func TestBillCreateStockInvoiceAndIdempotency(t *testing.T) {
	e := newEnv(t)
	admin := e.superAdmin()
	shopID, owner, biscuit, tea := billShop(e, admin, "Sharma Kirana", "owner@example.com")
	fy := billing.FinancialYearAt(time.Now())

	body := billBody(23600, item(biscuit, 2, "freeQuantity", 1))

	// Preview: same calculation, nothing saved, no invoice number.
	pv := e.preview(shopID, owner, body)
	if pv.status != 200 || pv.data()["invoiceNumber"] != nil || pv.data()["id"] != nil || grand(pv.data()) != 23600 {
		t.Fatalf("preview: %d %s", pv.status, pv.raw)
	}
	if available(e.getProduct(shopID, owner, biscuit)) != 10 {
		t.Fatal("preview changed stock")
	}

	key := randomHex(16)
	r := e.bill(shopID, owner, key, body)
	if r.status != 201 {
		t.Fatalf("create: %d %s", r.status, r.raw)
	}
	b := r.data()
	it := b["items"].([]any)[0].(map[string]any)
	if b["invoiceNumber"] != "INV/"+fy+"/00001" || b["financialYear"] != fy || b["status"] != "completed" || b["billDate"] != today() {
		t.Errorf("bill header: %v %v %v %v", b["invoiceNumber"], b["financialYear"], b["status"], b["billDate"])
	}
	// 2 x 118.00 incl. 18% GST: taxable 200.00, tax 36.00 = 18.00 + 18.00.
	if num(it["taxablePaise"]) != 20000 || num(it["taxPaise"]) != 3600 || num(it["cgstPaise"]) != 1800 || num(it["freeQuantity"]) != 1 || it["hsnCode"] != "1905" {
		t.Errorf("item: %v", it)
	}
	if payStatus(b) != "paid" || due(b) != 0 || getMap(b, "customer", "name") != billing.WalkInName || getMap(b, "createdBy", "name") != "Owner of Sharma Kirana" {
		t.Errorf("payment/customer: %v %v %v", b["payment"], b["customer"], b["createdBy"])
	}
	if getMap(b, "seller", "gstin") != "27AAPFU0939F1ZV" || getMap(b, "seller", "address", "pinCode") != "411001" {
		t.Errorf("seller: %v", b["seller"])
	}
	// Cash only: no UPI or bank details in the snapshot.
	if getMap(b, "seller", "payment", "upiId") != nil || getMap(b, "seller", "payment", "bank") != nil {
		t.Errorf("seller payment (cash only): %v", getMap(b, "seller", "payment"))
	}
	// Stock: quantity + free quantity, one sale movement pointing at the bill.
	if got := available(e.getProduct(shopID, owner, biscuit)); got != 7 {
		t.Errorf("stock after bill = %v, want 7", got)
	}
	billID := oid(t, b["id"].(string))
	if n := e.countDocs("stock_movements", bson.D{{Key: "type", Value: "sale"}, {Key: "source.type", Value: "bill"}, {Key: "source.id", Value: billID}, {Key: "availableDelta", Value: -3}}); n != 1 {
		t.Errorf("sale movements = %d", n)
	}
	if _, _, ok := e.ledgerMatches(shopID, biscuit); !ok {
		t.Error("ledger does not match stock")
	}

	// Replay: the original bill, stock deducted once.
	r2 := e.bill(shopID, owner, key, body)
	if r2.status != 201 || r2.data()["id"] != b["id"] || r2.data()["invoiceNumber"] != b["invoiceNumber"] {
		t.Errorf("replay: %d %s", r2.status, r2.raw)
	}
	if got := available(e.getProduct(shopID, owner, biscuit)); got != 7 {
		t.Errorf("replay deducted again: %v", got)
	}
	// Same key, different payload.
	if r := e.bill(shopID, owner, key, billBody(11800, item(biscuit, 1))); r.status != 409 || r.errorCode() != "idempotency_key_reused" {
		t.Errorf("key reuse: %d %s", r.status, r.raw)
	}
	// Missing key.
	if r := e.do(http.MethodPost, path("/shops/%s/bills", shopID), body, bearer(owner)); r.status != 400 || !hasAll(r.fieldErrors(), "Idempotency-Key") {
		t.Errorf("no key: %d %s", r.status, r.raw)
	}

	// Insufficient stock on the second line: nothing changes, no counter gap.
	r = e.bill(shopID, owner, randomHex(16), billBody(36800, item(biscuit, 1), item(tea, 5)))
	if r.status != 409 || r.errorCode() != "insufficient_stock" || errorDetails(r)["productId"] != tea || num(errorDetails(r)["available"]) != 2 {
		t.Fatalf("insufficient: %d %s", r.status, r.raw)
	}
	if available(e.getProduct(shopID, owner, biscuit)) != 7 || available(e.getProduct(shopID, owner, tea)) != 2 {
		t.Error("failed bill changed stock")
	}
	if n := e.countDocs("bills", bson.D{}); n != 1 {
		t.Errorf("bills = %d", n)
	}
	// Preview still calculates when stock is short (Create checks stock).
	if r := e.preview(shopID, owner, billBody(15000, item(tea, 3))); r.status != 200 || grand(r.data()) != 15000 {
		t.Errorf("preview with short stock: %d %s", r.status, r.raw)
	}
	// The POS previews before the amount paid is known: a due needs no
	// customer, an overpayment is clamped, and payment may be left out.
	if r := e.preview(shopID, owner, billBody(0, item(tea, 1))); r.status != 200 || due(r.data()) != 5000 || payStatus(r.data()) != "pending" {
		t.Errorf("preview due without customer: %d %s", r.status, r.raw)
	}
	if r := e.preview(shopID, owner, billBody(99999, item(tea, 1))); r.status != 200 || paid(r.data()) != 5000 || due(r.data()) != 0 {
		t.Errorf("preview overpaid: %d %s", r.status, r.raw)
	}
	if r := e.preview(shopID, owner, map[string]any{"items": []any{item(tea, 1)}}); r.status != 200 || getMap(r.data(), "payment", "method") != "cash" || paid(r.data()) != 0 {
		t.Errorf("preview without payment: %d %s", r.status, r.raw)
	}
	if r := e.preview(shopID, owner, billBody(0, item(bson.NewObjectID().Hex(), 1))); r.status != 404 {
		t.Errorf("preview unknown product: %d %s", r.status, r.raw)
	}
	// Create keeps the rules: a due needs a customer.
	if r := e.bill(shopID, owner, randomHex(16), billBody(0, item(tea, 1))); r.status != 400 || r.errorCode() != "customer_required_for_due" {
		t.Errorf("create due without customer: %d %s", r.status, r.raw)
	}
	b2 := e.mustBill(shopID, owner, billBody(5000, item(tea, 1)))
	if b2["invoiceNumber"] != "INV/"+fy+"/00002" {
		t.Errorf("second invoice = %v (the aborted bill must not leave a gap)", b2["invoiceNumber"])
	}
	// 50.00 incl. 5%: taxable round(5000/1.05) = 4762, tax 238 = 119 + 119.
	if bd := b2["taxBreakdown"].([]any); len(bd) != 1 || num(bd[0].(map[string]any)["taxablePaise"]) != 4762 || num(bd[0].(map[string]any)["cgstPaise"]) != 119 {
		t.Errorf("breakdown: %v", b2["taxBreakdown"])
	}

	// Validation and product rules.
	if r := e.bill(shopID, owner, randomHex(16), billBody(99999, item(tea, 1))); r.status != 400 || !hasAll(r.fieldErrors(), "payment.paidPaise") {
		t.Errorf("overpaid: %d %s", r.status, r.raw)
	}
	if r := e.bill(shopID, owner, randomHex(16), billBody(0, item(bson.NewObjectID().Hex(), 1))); r.status != 404 {
		t.Errorf("unknown product: %d %s", r.status, r.raw)
	}
	if r := e.do(http.MethodPost, path("/shops/%s/products/%s/deactivate", shopID, tea), nil, bearer(owner)); r.status != 200 {
		t.Fatalf("deactivate: %d", r.status)
	}
	if r := e.bill(shopID, owner, randomHex(16), billBody(5000, item(tea, 1))); r.status != 409 || r.errorCode() != "product_inactive" || errorDetails(r)["productId"] != tea {
		t.Errorf("inactive: %d %s", r.status, r.raw)
	}
	if r := e.bill(shopID, owner, randomHex(16), with(billBody(0, item(biscuit, 1)), "billDate", addDays(1))); r.status != 400 || !hasAll(r.fieldErrors(), "billDate") {
		t.Errorf("future date: %d %s", r.status, r.raw)
	}
	// The owner may backdate (it counts in that date's financial year).
	back := e.mustBill(shopID, owner, with(billBody(11800, item(biscuit, 1)), "billDate", addDays(-1)))
	if back["billDate"] != addDays(-1) {
		t.Errorf("backdated bill: %v", back["billDate"])
	}
}

// rawBill creates a bill from a goroutine without failing the test.
func rawBill(a *fiber.App, shopID, token, key string, body any) (int, string, string, error) {
	b, _ := json.Marshal(body)
	req := httptest.NewRequest(http.MethodPost, path("/shops/%s/bills", shopID), bytes.NewReader(b))
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("Authorization", "Bearer "+token)
	req.Header.Set("Idempotency-Key", key)
	resp, err := a.Test(req, fiber.TestConfig{Timeout: 60 * time.Second})
	if err != nil {
		return 0, "", "", err
	}
	defer resp.Body.Close()
	raw, _ := io.ReadAll(resp.Body)
	var parsed struct {
		Data struct {
			InvoiceNumber string `json:"invoiceNumber"`
		} `json:"data"`
		Error struct {
			Code string `json:"code"`
		} `json:"error"`
	}
	_ = json.Unmarshal(raw, &parsed)
	return resp.StatusCode, parsed.Error.Code, parsed.Data.InvoiceNumber, nil
}

func TestConcurrentBillsForTheLastUnits(t *testing.T) {
	e := newEnv(t)
	admin := e.superAdmin()
	shopID, owner := e.onboard(admin, "Sharma Kirana", "owner@example.com")
	p := e.createProduct(shopID, owner, map[string]any{"name": "Last units", "sellingPricePaise": 1000, "openingStock": 10})["id"].(string)

	const workers = 20
	var wg sync.WaitGroup
	var mu sync.Mutex
	ok, insufficient := 0, 0
	var other []string
	invoices := map[string]bool{}
	start := make(chan struct{})
	for i := 0; i < workers; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			<-start
			status, code, inv, err := rawBill(e.app.HTTP, shopID, owner, randomHex(16), billBody(1000, item(p, 1)))
			mu.Lock()
			defer mu.Unlock()
			switch {
			case err == nil && status == 201:
				ok++
				if invoices[inv] {
					other = append(other, "duplicate invoice "+inv)
				}
				invoices[inv] = true
			case err == nil && status == 409 && code == "insufficient_stock":
				insufficient++
			default:
				other = append(other, fmt.Sprintf("%d %s %v", status, code, err))
			}
		}()
	}
	close(start)
	wg.Wait()

	if ok != 10 || insufficient != 10 || len(other) > 0 {
		t.Fatalf("ok=%d insufficient=%d other=%v", ok, insufficient, other)
	}
	if got := available(e.getProduct(shopID, owner, p)); got != 0 {
		t.Errorf("final stock = %v", got)
	}
	if sum, stock, match := e.ledgerMatches(shopID, p); !match || sum != 0 || stock != 0 {
		t.Errorf("ledger %v stock %v", sum, stock)
	}
	fy := billing.FinancialYearAt(time.Now())
	for i := 1; i <= 10; i++ {
		if inv := fmt.Sprintf("INV/%s/%05d", fy, i); !invoices[inv] {
			t.Errorf("invoice %s missing (numbers must be 1..10 without gaps): %v", inv, invoices)
		}
	}
	if n := e.countDocs("bills", bson.D{}); n != 10 {
		t.Errorf("bills = %d", n)
	}
}

func TestBillDuesAndKhata(t *testing.T) {
	e := newEnv(t)
	admin := e.superAdmin()
	shopID, owner, biscuit, _ := billShop(e, admin, "Sharma Kirana", "owner@example.com")
	khataURL := func(cid, p string) string { return path("/shops/%s/customers/%s/khata%s", shopID, cid, p) }

	// A due needs a shop customer.
	if r := e.bill(shopID, owner, randomHex(16), billBody(1000, item(biscuit, 1))); r.status != 400 || r.errorCode() != "customer_required_for_due" {
		t.Errorf("due without customer: %d %s", r.status, r.raw)
	}
	if r := e.bill(shopID, owner, randomHex(16), with(billBody(1000, item(biscuit, 1)), "customer", map[string]any{"name": "No Phone"})); r.status != 400 || r.errorCode() != "customer_required_for_due" {
		t.Errorf("due with a phoneless walk-in: %d %s", r.status, r.raw)
	}

	// Walk-in with a phone becomes a shop customer; the due goes to khata.
	b1 := e.mustBill(shopID, owner, with(billBody(1800, item(biscuit, 1)), "customer", map[string]any{"name": "Asha Rao", "phone": "98765 43210"}))
	cid, _ := getMap(b1, "customer", "shopCustomerId").(string)
	if cid == "" || payStatus(b1) != "partial" || due(b1) != 10000 || getMap(b1, "customer", "phone") != "+919876543210" {
		t.Fatalf("bill 1: %v %v", b1["customer"], b1["payment"])
	}
	c := e.customer(shopID, owner, cid)
	if num(c["khataBalancePaise"]) != 10000 || num(getMap(c, "stats", "billCount")) != 1 || num(getMap(c, "stats", "totalBilledPaise")) != 11800 || c["hasAvenzaAccount"] != false {
		t.Errorf("customer after bill 1: %v", c)
	}
	// Second bill, nothing paid, by customer ID (and the same phone again finds the record).
	b2 := e.mustBill(shopID, owner, with(billBody(0, item(biscuit, 2)), "customer", map[string]any{"shopCustomerId": cid}))
	if payStatus(b2) != "pending" || due(b2) != 23600 {
		t.Errorf("bill 2 payment: %v", b2["payment"])
	}
	b3 := e.mustBill(shopID, owner, with(billBody(11800, item(biscuit, 1)), "customer", map[string]any{"name": "Asha", "phone": "+919876543210"}))
	if getMap(b3, "customer", "shopCustomerId") != cid {
		t.Errorf("same phone made a new customer: %v", b3["customer"])
	}
	if n := e.countDocs("shop_customers", bson.D{}); n != 1 {
		t.Errorf("shop customers = %d", n)
	}

	// Ledger: two bill debits, newest first, running balance.
	led := e.khataLedger(shopID, owner, cid)
	entries := led["entries"].([]any)
	if num(getMap(led, "account", "balancePaise")) != 33600 || len(entries) != 2 {
		t.Fatalf("ledger: %v", led)
	}
	newest := entries[0].(map[string]any)
	if newest["type"] != "debit" || newest["billId"] != b2["id"] || num(newest["balanceAfterPaise"]) != 33600 || newest["invoiceNumber"] != b2["invoiceNumber"] {
		t.Errorf("newest entry: %v", newest)
	}
	if entries[1].(map[string]any)["billId"] != b1["id"] || num(entries[1].(map[string]any)["balanceAfterPaise"]) != 10000 {
		t.Errorf("oldest entry: %v", entries[1])
	}

	// More than owed.
	if r := e.do(http.MethodPost, khataURL(cid, "/payments"), map[string]any{"amountPaise": 33601, "method": "cash"}, bearer(owner)); r.status != 409 || r.errorCode() != "amount_exceeds_balance" {
		t.Errorf("overpay: %d %s", r.status, r.raw)
	}
	// FIFO across two bills: 100.00 clears bill 1, 50.00 goes to bill 2.
	r := e.do(http.MethodPost, khataURL(cid, "/payments"), map[string]any{"amountPaise": 15000, "method": "upi", "note": "GPay"}, bearer(owner))
	if r.status != 201 {
		t.Fatalf("payment: %d %s", r.status, r.raw)
	}
	pay := r.data()
	if allocs := pay["allocations"].([]any); len(allocs) != 2 || num(allocs[0].(map[string]any)["amountPaise"]) != 10000 || num(allocs[1].(map[string]any)["amountPaise"]) != 5000 || num(pay["balanceAfterPaise"]) != 18600 {
		t.Errorf("payment entry: %v", pay)
	}
	g1, g2 := e.getBill(shopID, owner, b1["id"].(string)), e.getBill(shopID, owner, b2["id"].(string))
	if payStatus(g1) != "paid" || due(g1) != 0 || paid(g1) != 11800 || payStatus(g2) != "partial" || due(g2) != 18600 || paid(g2) != 5000 {
		t.Errorf("after FIFO: %v / %v", g1["payment"], g2["payment"])
	}
	// A payment to a named bill can't exceed its due.
	if r := e.do(http.MethodPost, khataURL(cid, "/payments"), map[string]any{"amountPaise": 18601, "method": "cash", "billId": b2["id"]}, bearer(owner)); r.status != 409 || r.errorCode() != "amount_exceeds_balance" {
		t.Errorf("over the bill due: %d %s", r.status, r.raw)
	}
	r = e.do(http.MethodPost, khataURL(cid, "/payments"), map[string]any{"amountPaise": 600, "method": "cash", "billId": b2["id"]}, bearer(owner))
	if r.status != 201 || r.data()["billId"] != b2["id"] || due(e.getBill(shopID, owner, b2["id"].(string))) != 18000 {
		t.Errorf("payment to bill 2: %d %s", r.status, r.raw)
	}

	// Reversing the FIFO payment re-opens both dues.
	rev := e.do(http.MethodPost, path("/shops/%s/khata/entries/%s/reverse", shopID, pay["id"]), map[string]any{"reason": "UPI failed"}, bearer(owner))
	if rev.status != 201 || rev.data()["type"] != "reversal" || rev.data()["reversedEntryId"] != pay["id"] || num(rev.data()["balanceAfterPaise"]) != 33000 {
		t.Fatalf("reverse: %d %s", rev.status, rev.raw)
	}
	g1, g2 = e.getBill(shopID, owner, b1["id"].(string)), e.getBill(shopID, owner, b2["id"].(string))
	if payStatus(g1) != "partial" || due(g1) != 10000 || payStatus(g2) != "partial" || due(g2) != 23000 {
		t.Errorf("after reversal: %v / %v", g1["payment"], g2["payment"])
	}
	if r := e.do(http.MethodPost, path("/shops/%s/khata/entries/%s/reverse", shopID, pay["id"]), map[string]any{"reason": "again"}, bearer(owner)); r.status != 409 || r.errorCode() != "invalid_state_transition" {
		t.Errorf("double reverse: %d %s", r.status, r.raw)
	}
	// Bill debits and reversals can't be reversed.
	if r := e.do(http.MethodPost, path("/shops/%s/khata/entries/%s/reverse", shopID, newest["id"]), map[string]any{"reason": "x"}, bearer(owner)); r.status != 409 || r.errorCode() != "invalid_state_transition" {
		t.Errorf("reverse bill debit: %d %s", r.status, r.raw)
	}
	if r := e.do(http.MethodPost, path("/shops/%s/khata/entries/%s/reverse", shopID, rev.data()["id"]), map[string]any{"reason": "x"}, bearer(owner)); r.status != 409 {
		t.Errorf("reverse a reversal: %d %s", r.status, r.raw)
	}
	// The reversed payment shows who reversed it.
	led = e.khataLedger(shopID, owner, cid)
	for _, x := range led["entries"].([]any) {
		en := x.(map[string]any)
		if en["id"] == pay["id"] && en["reversedByEntryId"] != rev.data()["id"] {
			t.Errorf("reversedByEntryId: %v", en)
		}
	}

	// Manual credit sale, then its reversal.
	if r := e.do(http.MethodPost, khataURL(cid, "/debits"), map[string]any{"amountPaise": 500}, bearer(owner)); r.status != 400 || !hasAll(r.fieldErrors(), "note") {
		t.Errorf("debit without note: %d %s", r.status, r.raw)
	}
	deb := e.do(http.MethodPost, khataURL(cid, "/debits"), map[string]any{"amountPaise": 500, "note": "Milk on credit", "entryDate": addDays(-2)}, bearer(owner))
	if deb.status != 201 || num(deb.data()["balanceAfterPaise"]) != 33500 || deb.data()["entryDate"] != addDays(-2) || deb.data()["billId"] != nil {
		t.Fatalf("debit: %d %s", deb.status, deb.raw)
	}
	if r := e.do(http.MethodPost, path("/shops/%s/khata/entries/%s/reverse", shopID, deb.data()["id"]), map[string]any{"reason": "Entered twice"}, bearer(owner)); r.status != 201 || num(r.data()["balanceAfterPaise"]) != 33000 {
		t.Errorf("reverse debit: %d %s", r.status, r.raw)
	}

	// Accounts and summary.
	acc := e.do(http.MethodGet, path("/shops/%s/khata?onlyPending=true", shopID), nil, bearer(owner))
	if acc.status != 200 || len(acc.list()) != 1 || num(acc.body["summary"].(map[string]any)["totalPendingPaise"]) != 33000 || num(acc.body["summary"].(map[string]any)["customersWithDue"]) != 1 {
		t.Errorf("accounts: %d %s", acc.status, acc.raw)
	}
	a0 := acc.list()[0].(map[string]any)
	if a0["shopCustomerId"] != cid || a0["customerName"] != "Asha Rao" || num(a0["totalDebitPaise"])-num(a0["totalPaidPaise"]) != num(a0["balancePaise"]) {
		t.Errorf("account row: %v", a0)
	}
	sum := e.do(http.MethodGet, path("/shops/%s/khata/summary", shopID), nil, bearer(owner)).data()
	// Collected this month: 150.00 + 6.00 - 150.00 reversed.
	if num(sum["totalPendingPaise"]) != 33000 || num(sum["customersWithDue"]) != 1 || num(sum["collectedThisMonthPaise"]) != 600 {
		t.Errorf("summary: %v", sum)
	}
	// Customers with a balance; sort by balance.
	if l := e.do(http.MethodGet, path("/shops/%s/customers?hasBalance=true&sort=-khataBalance", shopID), nil, bearer(owner)).list(); len(l) != 1 {
		t.Errorf("hasBalance list: %v", l)
	}
	if n := e.countAudit(audit.ActionKhataPaymentRecorded); n != 2 {
		t.Errorf("payment audits = %d", n)
	}
	if e.countAudit(audit.ActionKhataEntryReversed) != 2 || e.countAudit(audit.ActionKhataDebitRecorded) != 1 {
		t.Error("khata audit entries missing")
	}
	// Bill list summary sums completed bills.
	bl := e.do(http.MethodGet, path("/shops/%s/bills", shopID), nil, bearer(owner))
	s := bl.body["summary"].(map[string]any)
	if num(s["count"]) != 3 || num(s["grandTotalPaise"]) != 11800*4 || num(s["duePaise"]) != 33000 || num(s["paidPaise"]) != 11800*4-33000 {
		t.Errorf("bill summary: %v", s)
	}
	if l := e.do(http.MethodGet, path("/shops/%s/bills?paymentStatus=paid", shopID), nil, bearer(owner)).list(); len(l) != 1 {
		t.Errorf("paid filter: %d", len(l))
	}
	if l := e.do(http.MethodGet, path("/shops/%s/bills?q=asha", shopID), nil, bearer(owner)).list(); len(l) != 3 {
		t.Errorf("q by name: %d", len(l))
	}
	if l := e.do(http.MethodGet, path("/shops/%s/bills?q=%s", shopID, b2["invoiceNumber"]), nil, bearer(owner)).list(); len(l) != 1 {
		t.Errorf("q by invoice: %d", len(l))
	}
	if l := e.do(http.MethodGet, path("/shops/%s/customers/%s/bills", shopID, cid), nil, bearer(owner)).list(); len(l) != 3 {
		t.Errorf("customer bills: %d", len(l))
	}
	// Unpaid bills only (the khata "pay against a bill" picker).
	if l := e.do(http.MethodGet, path("/shops/%s/customers/%s/bills?paymentStatus=pending,partial&status=completed", shopID, cid), nil, bearer(owner)).list(); len(l) != 2 {
		t.Errorf("customer unpaid bills: %d", len(l))
	}
	if l := e.do(http.MethodGet, path("/shops/%s/bills?paymentStatus=pending,%%20partial,pending", shopID), nil, bearer(owner)).list(); len(l) != 2 {
		t.Errorf("unpaid bills: %d", len(l))
	}
	if r := e.do(http.MethodGet, path("/shops/%s/customers/%s/bills?paymentStatus=pending,open", shopID, cid), nil, bearer(owner)); r.status != 400 || !hasAll(r.fieldErrors(), "paymentStatus") {
		t.Errorf("bad paymentStatus: %d %s", r.status, r.raw)
	}
}

func TestBillCancel(t *testing.T) {
	e := newEnv(t)
	admin := e.superAdmin()
	shopID, owner, biscuit, tea := billShop(e, admin, "Sharma Kirana", "owner@example.com")

	b := e.mustBill(shopID, owner, with(billBody(5000, item(biscuit, 2, "freeQuantity", 1), item(tea, 1)), "customer", map[string]any{"name": "Asha", "phone": "9876543210"}))
	cid := getMap(b, "customer", "shopCustomerId").(string)
	total := grand(b) // 236.00 + 50.00
	if total != 28600 || due(b) != 23600 {
		t.Fatalf("bill: %v %v", b["totals"], b["payment"])
	}
	// The customer pays 100.00 against it before it is cancelled.
	pay := e.do(http.MethodPost, path("/shops/%s/customers/%s/khata/payments", shopID, cid), map[string]any{"amountPaise": 10000, "method": "cash"}, bearer(owner))
	if pay.status != 201 {
		t.Fatalf("payment: %d %s", pay.status, pay.raw)
	}
	if available(e.getProduct(shopID, owner, biscuit)) != 7 || available(e.getProduct(shopID, owner, tea)) != 1 {
		t.Fatal("stock after bill")
	}

	if r := e.do(http.MethodPost, path("/shops/%s/bills/%s/cancel", shopID, b["id"]), map[string]any{"reason": ""}, bearer(owner)); r.status != 400 {
		t.Errorf("cancel without reason: %d", r.status)
	}
	r := e.do(http.MethodPost, path("/shops/%s/bills/%s/cancel", shopID, b["id"]), map[string]any{"reason": "Customer returned everything"}, bearer(owner))
	if r.status != 200 || r.data()["status"] != "cancelled" || r.data()["cancelReason"] != "Customer returned everything" || getMap(r.data(), "cancelledBy", "name") != "Owner of Sharma Kirana" || r.data()["cancelledAt"] == nil {
		t.Fatalf("cancel: %d %s", r.status, r.raw)
	}
	if available(e.getProduct(shopID, owner, biscuit)) != 10 || available(e.getProduct(shopID, owner, tea)) != 2 {
		t.Error("stock not restored")
	}
	bid := oid(t, b["id"].(string))
	if n := e.countDocs("stock_movements", bson.D{{Key: "type", Value: "sale_reversal"}, {Key: "source.id", Value: bid}}); n != 2 {
		t.Errorf("sale_reversal movements = %d", n)
	}
	// Remaining due (236.00 - 100.00) reversed; the payment stays recorded.
	c := e.customer(shopID, owner, cid)
	if num(c["khataBalancePaise"]) != 0 || num(getMap(c, "stats", "billCount")) != 0 || num(getMap(c, "stats", "totalBilledPaise")) != 0 {
		t.Errorf("customer after cancel: %v", c)
	}
	led := e.khataLedger(shopID, owner, cid)
	top := led["entries"].([]any)[0].(map[string]any)
	if top["type"] != "reversal" || num(top["amountPaise"]) != 13600 || top["billId"] != b["id"] || len(led["entries"].([]any)) != 3 {
		t.Errorf("ledger after cancel: %v", led["entries"])
	}

	// Cancel again: 409, stock restored once only.
	if r := e.do(http.MethodPost, path("/shops/%s/bills/%s/cancel", shopID, b["id"]), map[string]any{"reason": "again"}, bearer(owner)); r.status != 409 || r.errorCode() != "invalid_state_transition" {
		t.Errorf("second cancel: %d %s", r.status, r.raw)
	}
	if available(e.getProduct(shopID, owner, biscuit)) != 10 {
		t.Error("second cancel restored stock again")
	}
	if _, _, ok := e.ledgerMatches(shopID, biscuit); !ok {
		t.Error("ledger mismatch")
	}
	if n := e.countAudit(audit.ActionBillCancelled); n != 1 {
		t.Errorf("cancel audits = %d", n)
	}
	// A payment made against the cancelled bill can't be reversed.
	if r := e.do(http.MethodPost, path("/shops/%s/khata/entries/%s/reverse", shopID, pay.data()["id"]), map[string]any{"reason": "x"}, bearer(owner)); r.status != 409 || r.errorCode() != "invalid_state_transition" {
		t.Errorf("reverse payment of cancelled bill: %d %s", r.status, r.raw)
	}
	// Cancelled bills are left out of the list summary but still listed.
	bl := e.do(http.MethodGet, path("/shops/%s/bills?status=cancelled", shopID), nil, bearer(owner))
	if len(bl.list()) != 1 || num(bl.body["summary"].(map[string]any)["count"]) != 0 {
		t.Errorf("cancelled list: %s", bl.raw)
	}
	if r := e.do(http.MethodPost, path("/shops/%s/bills/%s/cancel", shopID, bson.NewObjectID().Hex()), map[string]any{"reason": "x"}, bearer(owner)); r.status != 404 {
		t.Errorf("cancel unknown: %d", r.status)
	}
}

func TestEmployeeBillRules(t *testing.T) {
	e := newEnv(t)
	admin := e.superAdmin()
	shopID, owner, biscuit, _ := billShop(e, admin, "Sharma Kirana", "owner@example.com")
	_, emp := e.inviteEmployee(shopID, owner, "Ravi", "ravi@example.com", nil)
	_, limited := e.inviteEmployee(shopID, owner, "Meena", "meena@example.com", map[string]any{"revoke": []string{"customer.create"}})
	_, discounter := e.inviteEmployee(shopID, owner, "Kiran", "kiran@example.com", map[string]any{"grant": []string{"bill.discount"}})

	ownBill := e.mustBill(shopID, emp, billBody(11800, item(biscuit, 1)))
	if getMap(ownBill, "createdBy", "name") != "Ravi" {
		t.Errorf("createdBy: %v", ownBill["createdBy"])
	}
	ownerBill := e.mustBill(shopID, owner, billBody(11800, item(biscuit, 1)))

	// Employees see only their own bills, whatever they filter by.
	for _, q := range []string{"", "?createdBy=" + getMap(ownerBill, "createdBy", "userId").(string)} {
		l := e.do(http.MethodGet, path("/shops/%s/bills%s", shopID, q), nil, bearer(emp))
		if l.status != 200 || len(l.list()) != 1 || l.list()[0].(map[string]any)["id"] != ownBill["id"] || num(l.body["summary"].(map[string]any)["count"]) != 1 {
			t.Errorf("employee list %q: %s", q, l.raw)
		}
	}
	if l := e.do(http.MethodGet, path("/shops/%s/bills", shopID), nil, bearer(owner)).list(); len(l) != 2 {
		t.Errorf("owner sees %d bills", len(l))
	}
	if r := e.do(http.MethodGet, path("/shops/%s/bills/%s", shopID, ownerBill["id"]), nil, bearer(emp)); r.status != 404 {
		t.Errorf("employee reads owner's bill: %d", r.status)
	}
	if r := e.do(http.MethodGet, path("/shops/%s/bills/%s", shopID, ownBill["id"]), nil, bearer(emp)); r.status != 200 {
		t.Errorf("employee reads own bill: %d", r.status)
	}
	// No cancel, discount, price override, other date, khata writes or customer edits.
	if r := e.do(http.MethodPost, path("/shops/%s/bills/%s/cancel", shopID, ownBill["id"]), map[string]any{"reason": "x"}, bearer(emp)); r.status != 403 {
		t.Errorf("employee cancel: %d", r.status)
	}
	disc := with(billBody(0, item(biscuit, 1)), "discount", map[string]any{"type": "amount", "value": 100})
	if r := e.bill(shopID, emp, randomHex(16), disc); r.status != 403 {
		t.Errorf("employee discount: %d %s", r.status, r.raw)
	}
	if r := e.preview(shopID, emp, disc); r.status != 403 {
		t.Errorf("employee discount preview: %d", r.status)
	}
	if r := e.bill(shopID, emp, randomHex(16), billBody(10000, item(biscuit, 1, "unitPricePaise", 10000))); r.status != 403 {
		t.Errorf("employee price override: %d %s", r.status, r.raw)
	}
	if r := e.bill(shopID, emp, randomHex(16), billBody(11800, item(biscuit, 1, "unitPricePaise", 11800))); r.status != 201 {
		t.Errorf("employee sending the list price: %d %s", r.status, r.raw)
	}
	if r := e.bill(shopID, emp, randomHex(16), with(billBody(11800, item(biscuit, 1)), "billDate", addDays(-1))); r.status != 403 {
		t.Errorf("employee backdate: %d %s", r.status, r.raw)
	}
	// With the toggle the discount is allowed: 118.00 - 100.00 = 18.00.
	db := e.bill(shopID, discounter, randomHex(16), with(billBody(1800, item(biscuit, 1)), "discount", map[string]any{"type": "amount", "value": 10000}))
	if db.status != 201 || grand(db.data()) != 1800 || num(getMap(db.data(), "totals", "discountPaise")) != 10000 {
		t.Errorf("toggled discount: %d %s", db.status, db.raw)
	}

	// Walk-in customers: created with customer.create, snapshot only without it.
	wb := e.mustBill(shopID, emp, with(billBody(0, item(biscuit, 1)), "customer", map[string]any{"name": "Asha", "phone": "9876543210"}))
	cid, _ := getMap(wb, "customer", "shopCustomerId").(string)
	if cid == "" {
		t.Fatal("employee with customer.create did not create the customer")
	}
	snap := e.mustBill(shopID, limited, with(billBody(11800, item(biscuit, 1)), "customer", map[string]any{"name": "Gopal", "phone": "9876500000"}))
	if getMap(snap, "customer", "shopCustomerId") != nil || getMap(snap, "customer", "phone") != "+919876500000" {
		t.Errorf("snapshot-only customer: %v", snap["customer"])
	}
	if r := e.bill(shopID, limited, randomHex(16), with(billBody(0, item(biscuit, 1)), "customer", map[string]any{"name": "Gopal", "phone": "9876500000"})); r.errorCode() != "customer_required_for_due" {
		t.Errorf("due without customer.create: %d %s", r.status, r.raw)
	}

	// Khata: employees read, never write.
	if r := e.do(http.MethodGet, path("/shops/%s/customers/%s/khata", shopID, cid), nil, bearer(emp)); r.status != 200 {
		t.Errorf("employee khata view: %d", r.status)
	}
	if r := e.do(http.MethodGet, path("/shops/%s/khata", shopID), nil, bearer(emp)); r.status != 200 {
		t.Errorf("employee khata list: %d", r.status)
	}
	for _, w := range []struct{ p string }{{"/payments"}, {"/debits"}} {
		if r := e.do(http.MethodPost, path("/shops/%s/customers/%s/khata%s", shopID, cid, w.p), map[string]any{"amountPaise": 100, "method": "cash", "note": "x"}, bearer(emp)); r.status != 403 {
			t.Errorf("employee khata %s: %d", w.p, r.status)
		}
	}
	entryID := e.khataLedger(shopID, owner, cid)["entries"].([]any)[0].(map[string]any)["id"]
	if r := e.do(http.MethodPost, path("/shops/%s/khata/entries/%s/reverse", shopID, entryID), map[string]any{"reason": "x"}, bearer(emp)); r.status != 403 {
		t.Errorf("employee reverse: %d", r.status)
	}
	if r := e.do(http.MethodPatch, path("/shops/%s/customers/%s", shopID, cid), map[string]any{"name": "X"}, bearer(emp)); r.status != 403 {
		t.Errorf("employee edits customer: %d", r.status)
	}
	if r := e.do(http.MethodPost, path("/shops/%s/customers", shopID), map[string]any{"name": "New"}, bearer(limited)); r.status != 403 {
		t.Errorf("customer.create revoked: %d", r.status)
	}
	// A customer's bills: employees see only their own.
	e.mustBill(shopID, owner, with(billBody(11800, item(biscuit, 1)), "customer", map[string]any{"shopCustomerId": cid}))
	if l := e.do(http.MethodGet, path("/shops/%s/customers/%s/bills", shopID, cid), nil, bearer(emp)).list(); len(l) != 1 {
		t.Errorf("employee customer bills: %d", len(l))
	}
	if l := e.do(http.MethodGet, path("/shops/%s/customers/%s/bills", shopID, cid), nil, bearer(owner)).list(); len(l) != 2 {
		t.Errorf("owner customer bills: %d", len(l))
	}
}

func TestShopCustomersAndAccountLinking(t *testing.T) {
	e := newEnv(t)
	admin := e.superAdmin()
	shopID, owner, biscuit, _ := billShop(e, admin, "Sharma Kirana", "owner@example.com")
	base := path("/shops/%s/customers", shopID)

	// Registered before the customer record exists.
	e.signUp("Asha Rao", "asha@example.com", "9876543210", pw)
	r := e.do(http.MethodPost, base, map[string]any{"name": "Asha Rao", "phone": "09876543210", "email": "Asha@Example.com", "gstin": "27aapfu0939f1zv", "address": "Flat 4, MG Road"}, bearer(owner))
	if r.status != 201 || r.data()["phone"] != "+919876543210" || r.data()["hasAvenzaAccount"] != true || r.data()["email"] != "asha@example.com" || r.data()["gstin"] != "27AAPFU0939F1ZV" {
		t.Fatalf("create: %d %s", r.status, r.raw)
	}
	asha := r.data()
	if r := e.do(http.MethodPost, base, map[string]any{"name": "Other", "phone": "+91 98765 43210"}, bearer(owner)); r.status != 409 || r.errorCode() != "phone_taken" {
		t.Errorf("duplicate phone: %d %s", r.status, r.raw)
	}
	if r := e.do(http.MethodPost, base, map[string]any{"name": "", "phone": "123", "email": "bad"}, bearer(owner)); r.status != 400 || !hasAll(r.fieldErrors(), "name", "phone", "email") {
		t.Errorf("validation: %d %s", r.status, r.raw)
	}
	if r := e.do(http.MethodGet, base+"/lookup?phone=9876543210", nil, bearer(owner)); r.status != 200 || r.data()["id"] != asha["id"] {
		t.Errorf("lookup: %d %s", r.status, r.raw)
	}
	if r := e.do(http.MethodGet, base+"/lookup?phone=9000000099", nil, bearer(owner)); r.status != 404 {
		t.Errorf("lookup unknown: %d", r.status)
	}
	if r := e.do(http.MethodGet, base+"/lookup?phone=12", nil, bearer(owner)); r.status != 400 {
		t.Errorf("lookup invalid: %d", r.status)
	}
	e.do(http.MethodPost, base, map[string]any{"name": "zeba khan"}, bearer(owner))
	e.do(http.MethodPost, base, map[string]any{"name": "Bharat", "phone": "9123456780"}, bearer(owner))
	if l := e.do(http.MethodGet, base, nil, bearer(owner)).list(); len(l) != 3 || l[0].(map[string]any)["name"] != "Asha Rao" || l[2].(map[string]any)["name"] != "zeba khan" {
		t.Errorf("name sort: %v", l)
	}
	if l := e.do(http.MethodGet, base+"?q=ZEBA", nil, bearer(owner)).list(); len(l) != 1 {
		t.Errorf("q by name: %v", l)
	}
	if l := e.do(http.MethodGet, base+"?q=91234", nil, bearer(owner)).list(); len(l) != 1 || l[0].(map[string]any)["name"] != "Bharat" {
		t.Errorf("q by phone: %v", l)
	}
	if r := e.do(http.MethodGet, base+"?sort=age", nil, bearer(owner)); r.status != 400 {
		t.Errorf("bad sort: %d", r.status)
	}
	// Changing the phone re-links; clearing it unlinks.
	if r := e.do(http.MethodPatch, base+"/"+asha["id"].(string), map[string]any{"phone": "9000000088", "notes": "Prefers UPI"}, bearer(owner)); r.status != 200 || r.data()["hasAvenzaAccount"] != false || r.data()["notes"] != "Prefers UPI" {
		t.Errorf("patch phone: %d %s", r.status, r.raw)
	}
	if r := e.do(http.MethodPatch, base+"/"+asha["id"].(string), map[string]any{"phone": "9876543210", "email": nil}, bearer(owner)); r.status != 200 || r.data()["hasAvenzaAccount"] != true || r.data()["email"] != nil {
		t.Errorf("patch back: %d %s", r.status, r.raw)
	}
	if r := e.do(http.MethodPatch, base+"/"+asha["id"].(string), map[string]any{"name": nil}, bearer(owner)); r.status != 400 {
		t.Errorf("null name: %d", r.status)
	}

	// Registered after the bill: the walk-in customer is linked on verification.
	b := e.mustBill(shopID, owner, with(billBody(0, item(biscuit, 1)), "customer", map[string]any{"name": "Vikram", "phone": "9988776655"}))
	vid := getMap(b, "customer", "shopCustomerId").(string)
	if e.customer(shopID, owner, vid)["hasAvenzaAccount"] != false {
		t.Fatal("linked before registration")
	}
	sess := e.signUp("Vikram Singh", "vikram@example.com", "+919988776655", pw)
	if e.customer(shopID, owner, vid)["hasAvenzaAccount"] != true {
		t.Error("not linked after registration")
	}
	// The same phone in another shop is linked too.
	shop2, owner2 := e.onboard(admin, "Gupta Stores", "gupta@example.com")
	other := e.do(http.MethodPost, path("/shops/%s/customers", shop2), map[string]any{"name": "Vikram", "phone": "9988776655"}, bearer(owner2)).data()
	if other["hasAvenzaAccount"] != true {
		t.Errorf("second shop not linked: %v", other)
	}
	// Removing the phone from the account unlinks every shop's record.
	token := sess.data()["accessToken"].(string)
	if r := e.do(http.MethodPatch, "/api/v1/me", map[string]any{"phone": ""}, bearer(token)); r.status != 200 {
		t.Fatalf("remove phone: %d %s", r.status, r.raw)
	}
	if e.customer(shopID, owner, vid)["hasAvenzaAccount"] != false || e.customer(shop2, owner2, other["id"].(string))["hasAvenzaAccount"] != false {
		t.Error("still linked after the phone was removed")
	}
	if r := e.do(http.MethodPatch, "/api/v1/me", map[string]any{"phone": "9988776655"}, bearer(token)); r.status != 200 || e.customer(shopID, owner, vid)["hasAvenzaAccount"] != true {
		t.Errorf("re-adding the phone did not re-link: %d", r.status)
	}
	// The link is stored as the user's ID.
	uid := oid(t, getMap(sess.data(), "user", "id").(string))
	if n := e.countDocs("shop_customers", bson.D{{Key: "userId", Value: uid}}); n != 2 {
		t.Errorf("linked records = %d", n)
	}
}

func TestBillingCrossShop(t *testing.T) {
	e := newEnv(t)
	admin := e.superAdmin()
	shopA, ownerA, biscuitA, _ := billShop(e, admin, "Sharma Kirana", "a@example.com")
	shopB, ownerB, biscuitB, _ := billShop(e, admin, "Gupta Stores", "b@example.com")

	bB := e.mustBill(shopB, ownerB, with(billBody(0, item(biscuitB, 1)), "customer", map[string]any{"name": "Asha", "phone": "9876543210"}))
	cB := getMap(bB, "customer", "shopCustomerId").(string)
	payB := e.do(http.MethodPost, path("/shops/%s/customers/%s/khata/payments", shopB, cB), map[string]any{"amountPaise": 100, "method": "cash"}, bearer(ownerB)).data()
	billBodyA := billBody(11800, item(biscuitA, 1))

	routes := []struct {
		method, path string
		body         map[string]any
	}{
		{http.MethodGet, "/customers", nil},
		{http.MethodGet, "/customers/lookup?phone=9876543210", nil},
		{http.MethodPost, "/customers", map[string]any{"name": "X"}},
		{http.MethodGet, "/customers/" + cB, nil},
		{http.MethodPatch, "/customers/" + cB, map[string]any{"name": "X"}},
		{http.MethodGet, "/customers/" + cB + "/bills", nil},
		{http.MethodPost, "/bills/preview", billBodyA},
		{http.MethodPost, "/bills", billBodyA},
		{http.MethodGet, "/bills", nil},
		{http.MethodGet, "/bills/" + bB["id"].(string), nil},
		{http.MethodPost, "/bills/" + bB["id"].(string) + "/cancel", map[string]any{"reason": "x"}},
		{http.MethodGet, "/khata", nil},
		{http.MethodGet, "/khata/summary", nil},
		{http.MethodGet, "/customers/" + cB + "/khata", nil},
		{http.MethodPost, "/customers/" + cB + "/khata/debits", map[string]any{"amountPaise": 100, "note": "x"}},
		{http.MethodPost, "/customers/" + cB + "/khata/payments", map[string]any{"amountPaise": 100, "method": "cash"}},
		{http.MethodPost, "/khata/entries/" + payB["id"].(string) + "/reverse", map[string]any{"reason": "x"}},
	}
	// Owner of A on shop B's routes: 404 (no membership).
	for _, rt := range routes {
		r := e.do(rt.method, path("/shops/%s%s", shopB, rt.path), rt.body, bearer(ownerA), header("Idempotency-Key", randomHex(8)))
		if r.status != 404 || r.errorCode() != "not_found" {
			t.Errorf("A on B %s %s: %d %s", rt.method, rt.path, r.status, r.raw)
		}
	}
	// Shop B's IDs under shop A: 404.
	for _, rt := range routes {
		if !bytes.Contains([]byte(rt.path), []byte(cB)) && !bytes.Contains([]byte(rt.path), []byte(bB["id"].(string))) && !bytes.Contains([]byte(rt.path), []byte(payB["id"].(string))) {
			continue
		}
		if r := e.do(rt.method, path("/shops/%s%s", shopA, rt.path), rt.body, bearer(ownerA)); r.status != 404 {
			t.Errorf("B's ID in A %s %s: %d %s", rt.method, rt.path, r.status, r.raw)
		}
	}
	// A bill in A can't use B's customer.
	if r := e.bill(shopA, ownerA, randomHex(16), with(billBodyA, "customer", map[string]any{"shopCustomerId": cB})); r.status != 404 {
		t.Errorf("B's customer on A's bill: %d %s", r.status, r.raw)
	}
	// A's lists don't show B's data; the same phone is a different customer in A.
	if l := e.do(http.MethodGet, path("/shops/%s/bills", shopA), nil, bearer(ownerA)).list(); len(l) != 0 {
		t.Errorf("A sees B's bills: %v", l)
	}
	if r := e.do(http.MethodGet, path("/shops/%s/customers/lookup?phone=9876543210", shopA), nil, bearer(ownerA)); r.status != 404 {
		t.Errorf("A finds B's customer by phone: %d", r.status)
	}
	if l := e.do(http.MethodGet, path("/shops/%s/khata", shopA), nil, bearer(ownerA)).list(); len(l) != 0 {
		t.Errorf("A sees B's khata: %v", l)
	}
	// Same Idempotency-Key in two shops is two bills.
	key := randomHex(16)
	if r := e.bill(shopA, ownerA, key, billBodyA); r.status != 201 {
		t.Fatalf("A bill: %d", r.status)
	}
	if r := e.bill(shopB, ownerB, key, billBody(11800, item(biscuitB, 1))); r.status != 201 {
		t.Errorf("same key in B: %d %s", r.status, r.raw)
	}
	// B's bill is untouched.
	if g := e.getBill(shopB, ownerB, bB["id"].(string)); g["status"] != "completed" || paid(g) != 100 {
		t.Errorf("B's bill changed: %v", g["payment"])
	}
}

func TestBillSellerPaymentSnapshot(t *testing.T) {
	e := newEnv(t)
	admin := e.superAdmin()
	shopID, owner, biscuit, _ := billShop(e, admin, "Sharma Kirana", "owner@example.com")

	r := e.do(http.MethodPatch, path("/shops/%s/settings/payment", shopID), map[string]any{
		"acceptUpi": true, "upiId": "sharma.kirana@okaxis", "upiName": "Sharma Kirana",
		"acceptBankTransfer": true,
		"bank":               map[string]any{"accountName": "Sharma Kirana", "accountNumber": "123456789012", "ifsc": "sbin0001234", "bankName": "State Bank of India"},
	}, bearer(owner))
	if r.status != 200 {
		t.Fatalf("payment settings: %d %s", r.status, r.raw)
	}
	b := e.mustBill(shopID, owner, billBody(11800, item(biscuit, 1)))
	if getMap(b, "seller", "payment", "upiId") != "sharma.kirana@okaxis" || getMap(b, "seller", "payment", "upiName") != "Sharma Kirana" ||
		getMap(b, "seller", "payment", "bank", "ifsc") != "SBIN0001234" || getMap(b, "seller", "payment", "bank", "accountNumber") != "123456789012" {
		t.Errorf("seller payment: %v", getMap(b, "seller", "payment"))
	}

	// UPI switched off: later bills carry only the bank account; the
	// earlier bill keeps its snapshot.
	if r := e.do(http.MethodPatch, path("/shops/%s/settings/payment", shopID), map[string]any{"acceptUpi": false}, bearer(owner)); r.status != 200 {
		t.Fatalf("disable upi: %d %s", r.status, r.raw)
	}
	b2 := e.mustBill(shopID, owner, billBody(11800, item(biscuit, 1)))
	if getMap(b2, "seller", "payment", "upiId") != nil || getMap(b2, "seller", "payment", "hasQrImage") != false || getMap(b2, "seller", "payment", "bank", "ifsc") != "SBIN0001234" {
		t.Errorf("seller payment after UPI off: %v", getMap(b2, "seller", "payment"))
	}
	if old := e.getBill(shopID, owner, b["id"].(string)); getMap(old, "seller", "payment", "upiId") != "sharma.kirana@okaxis" {
		t.Errorf("old snapshot changed: %v", getMap(old, "seller", "payment"))
	}
}
