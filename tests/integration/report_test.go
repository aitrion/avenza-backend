//go:build integration

package integration

import (
	"context"
	"fmt"
	"net/http"
	"strings"
	"testing"
	"time"

	"go.mongodb.org/mongo-driver/v2/bson"

	"github.com/mr-keshavraj/avenza-backend/internal/shop"
)

// ---- helpers ----

func (e *env) get(token, url string) response {
	e.t.Helper()
	return e.do(http.MethodGet, url, nil, bearer(token))
}

func (e *env) mustGet(token, url string) map[string]any {
	e.t.Helper()
	r := e.get(token, url)
	if r.status != http.StatusOK {
		e.t.Fatalf("GET %s: %d %s", url, r.status, r.raw)
	}
	return r.data()
}

func rows(m map[string]any, key string) []map[string]any {
	l, _ := m[key].([]any)
	out := make([]map[string]any, 0, len(l))
	for _, x := range l {
		out = append(out, x.(map[string]any))
	}
	return out
}

func rowBy(rs []map[string]any, key, value string) map[string]any {
	for _, r := range rs {
		if fmt.Sprint(r[key]) == value {
			return r
		}
	}
	return nil
}

func weekStartOf(date string) string {
	t, _ := time.ParseInLocation(shop.DateLayout, date, shop.Location)
	return t.AddDate(0, 0, -((int(t.Weekday()) + 6) % 7)).Format(shop.DateLayout)
}

func lastMonthToDateOf(date string) (string, string) {
	t, _ := time.ParseInLocation(shop.DateLayout, date, shop.Location)
	first := time.Date(t.Year(), t.Month()-1, 1, 0, 0, 0, 0, shop.Location)
	last := first.AddDate(0, 1, -1)
	end := time.Date(first.Year(), first.Month(), min(t.Day(), last.Day()), 0, 0, 0, 0, shop.Location)
	return first.Format(shop.DateLayout), end.Format(shop.DateLayout)
}

func inRange(d, from, to string) bool { return d >= from && d <= to }

// reportFixture is one shop with bills by the owner and two employees:
//
//	b1 owner today    biscuit×1 11800 cash, paid
//	b2 Ravi  today    tea×2     10000 upi, paid
//	b3 Meena today    biscuit×1 11800 cash, 1800 paid, customer "=Asha Rao";
//	                  later khata 6000 upi (allocated) and 1000 cash (allocated, then reversed)
//	b4 owner −1 day   tea×1      5000 card, paid
//	b5 owner today    biscuit×2 23600 cash, paid, then cancelled
//	b6 owner −40 days tea×1      5000 cash, paid
//
// Biscuit: GST 18% incl., purchase price 80.00, category Snacks, opening 100.
// Tea: GST 5% incl., no purchase price, opening 50. Salt: opening 3 (low).
type reportFixture struct {
	shopID, owner, ravi, meena     string
	ownerID, raviID, meenaID       string
	biscuit, tea, salt, customerID string
	b1, b2, b3, b4, b5, b6         map[string]any
	payment6000At                  time.Time
}

func newReportFixture(e *env, admin string) reportFixture {
	const email = "owner@example.com"
	e.t.Helper()
	var f reportFixture
	f.shopID, f.owner = e.onboard(admin, "Sharma Kirana", email)
	cat := e.createCategory(f.shopID, f.owner, "Snacks", nil)
	f.biscuit = e.createProduct(f.shopID, f.owner, map[string]any{
		"name": "Biscuit", "sellingPricePaise": 11800, "purchasePricePaise": 8000, "taxRateBps": 1800, "openingStock": 100, "categoryId": cat["id"],
	})["id"].(string)
	f.tea = e.createProduct(f.shopID, f.owner, map[string]any{"name": "Tea", "sellingPricePaise": 5000, "taxRateBps": 500, "openingStock": 50})["id"].(string)
	f.salt = e.createProduct(f.shopID, f.owner, map[string]any{"name": "Salt", "sellingPricePaise": 2000, "taxRateBps": 0, "openingStock": 3})["id"].(string)
	_, f.ravi = e.inviteEmployee(f.shopID, f.owner, "Ravi", "ravi."+email, nil)
	_, f.meena = e.inviteEmployee(f.shopID, f.owner, "Meena", "meena."+email, nil)

	f.b1 = e.mustBill(f.shopID, f.owner, billBody(11800, item(f.biscuit, 1)))
	f.b2 = e.mustBill(f.shopID, f.ravi, with(billBody(0, item(f.tea, 2)), "payment", map[string]any{"method": "upi", "paidPaise": 10000}))
	f.b3 = e.mustBill(f.shopID, f.meena, with(billBody(1800, item(f.biscuit, 1)), "customer", map[string]any{"name": "=Asha Rao", "phone": "9876543210"}))
	f.b4 = e.mustBill(f.shopID, f.owner, with(billBody(0, item(f.tea, 1)), "billDate", addDays(-1), "payment", map[string]any{"method": "card", "paidPaise": 5000}))
	f.b5 = e.mustBill(f.shopID, f.owner, billBody(23600, item(f.biscuit, 2)))
	if r := e.do(http.MethodPost, path("/shops/%s/bills/%s/cancel", f.shopID, f.b5["id"]), map[string]any{"reason": "Wrong items"}, bearer(f.owner)); r.status != 200 {
		e.t.Fatalf("cancel: %d %s", r.status, r.raw)
	}
	f.b6 = e.mustBill(f.shopID, f.owner, with(billBody(5000, item(f.tea, 1)), "billDate", addDays(-40)))

	f.ownerID = getMap(f.b1, "createdBy", "userId").(string)
	f.raviID = getMap(f.b2, "createdBy", "userId").(string)
	f.meenaID = getMap(f.b3, "createdBy", "userId").(string)
	f.customerID = getMap(f.b3, "customer", "shopCustomerId").(string)

	pay := func(amount int64, method string) map[string]any {
		r := e.do(http.MethodPost, path("/shops/%s/customers/%s/khata/payments", f.shopID, f.customerID),
			map[string]any{"amountPaise": amount, "method": method}, bearer(f.owner))
		if r.status != 201 {
			e.t.Fatalf("khata payment: %d %s", r.status, r.raw)
		}
		return r.data()
	}
	p1 := pay(6000, "upi")
	f.payment6000At, _ = time.Parse(time.RFC3339Nano, p1["createdAt"].(string))
	p2 := pay(1000, "cash")
	if r := e.do(http.MethodPost, path("/shops/%s/khata/entries/%s/reverse", f.shopID, p2["id"]), map[string]any{"reason": "Bounced"}, bearer(f.owner)); r.status != 201 {
		e.t.Fatalf("reverse: %d %s", r.status, r.raw)
	}
	return f
}

func (f reportFixture) url(p string) string { return path("/shops/%s%s", f.shopID, p) }

// ---- tests ----

func TestOwnerDashboard(t *testing.T) {
	e := newEnv(t)
	f := newReportFixture(e, e.superAdmin())
	d := e.mustGet(f.owner, f.url("/dashboard"))
	td, yd := today(), addDays(-1)
	monthFirst := td[:8] + "01"
	n := func(k ...string) float64 { return num(getMap(d, k...)) }

	// Collected today: at bill 11800 + 10000 + 1800; khata 6000 upi + (1000 − 1000) cash.
	if n("today", "salesPaise") != 33600 || n("today", "billCount") != 3 || n("today", "collectedPaise") != 29600 || n("yesterday", "salesPaise") != 5000 {
		t.Errorf("today/yesterday: %v %v", d["today"], d["yesterday"])
	}
	// Calendar-dependent buckets: compute what they must hold.
	type bill struct {
		date  string
		sales float64
	}
	completed := []bill{{td, 11800}, {td, 10000}, {td, 11800}, {yd, 5000}, {addDays(-40), 5000}}
	sumIn := func(from, to string) (float64, float64) {
		var s, c float64
		for _, x := range completed {
			if inRange(x.date, from, to) {
				s += x.sales
				c++
			}
		}
		return s, c
	}
	ws, wc := sumIn(weekStartOf(td), td)
	ms, mc := sumIn(monthFirst, td)
	ls, _ := sumIn(lastMonthToDateOf(td))
	if n("week", "salesPaise") != ws || n("week", "billCount") != wc || n("month", "salesPaise") != ms || n("month", "billCount") != mc ||
		n("lastMonthToDate", "salesPaise") != ls {
		t.Errorf("week %v (want %v/%v) month %v (want %v/%v) lastMonthToDate %v (want %v)", d["week"], ws, wc, d["month"], ms, mc, d["lastMonthToDate"], ls)
	}
	if n("allTime", "salesPaise") != 43600 || n("allTime", "billCount") != 5 {
		t.Errorf("allTime: %v", d["allTime"])
	}
	if n("customers", "total") != 1 || n("customers", "newThisMonth") != 1 || n("khata", "totalPendingPaise") != 4000 || n("khata", "customersWithDue") != 1 {
		t.Errorf("customers/khata: %v %v", d["customers"], d["khata"])
	}
	// Stock: biscuit 100 − 2, tea 50 − 4, salt 3 (low).
	if n("stock", "products") != 3 || n("stock", "totalUnits") != 147 || n("stock", "lowStockCount") != 1 || n("stock", "outOfStockCount") != 0 {
		t.Errorf("stock: %v", d["stock"])
	}
	if low := rows(d, "lowStock"); len(low) != 1 || low[0]["productId"] != f.salt || low[0]["name"] != "Salt" || num(low[0]["available"]) != 3 || num(low[0]["lowStockThreshold"]) != 5 {
		t.Errorf("lowStock: %v", d["lowStock"])
	}
	recent := rows(d, "recentBills")
	if len(recent) != 6 || recent[0]["id"] != f.b6["id"] || rowBy(recent, "id", f.b5["id"].(string))["status"] != "cancelled" ||
		recent[0]["invoiceNumber"] == nil || getMap(recent[0], "payment", "method") != "cash" || recent[0]["itemCount"] == nil {
		t.Errorf("recentBills: %v", recent)
	}
	if o := d["orders"].(map[string]any); len(o) != 4 || num(o["placed"])+num(o["accepted"])+num(o["preparing"])+num(o["ready"]) != 0 {
		t.Errorf("orders: %v", o)
	}
	if ro, ok := d["recentOrders"].([]any); !ok || len(ro) != 0 {
		t.Errorf("recentOrders: %v", d["recentOrders"])
	}
	daily := rows(d, "daily")
	if len(daily) != 30 || daily[29]["date"] != td || num(daily[29]["salesPaise"]) != 33600 || num(daily[29]["billCount"]) != 3 ||
		daily[28]["date"] != yd || num(daily[28]["salesPaise"]) != 5000 || daily[0]["date"] != addDays(-29) || num(daily[0]["billCount"]) != 0 {
		t.Errorf("daily: first %v, last two %v %v", daily[0], daily[28], daily[29])
	}
	// This month: biscuit ×2 (the cancelled bill excluded); tea ×2 today (+1 yesterday when in this month).
	tp := rows(d, "topProducts")
	teaQty, teaSales := 2.0, 10000.0
	if yd >= monthFirst {
		teaQty, teaSales = 3, 15000
	}
	if len(tp) != 2 || tp[0]["productId"] != f.biscuit || tp[0]["name"] != "Biscuit" || num(tp[0]["quantity"]) != 2 || num(tp[0]["salesPaise"]) != 23600 ||
		num(tp[1]["quantity"]) != teaQty || num(tp[1]["salesPaise"]) != teaSales {
		t.Errorf("topProducts: %v", tp)
	}
	if tc := rows(d, "topCustomers"); len(tc) != 1 || tc[0]["shopCustomerId"] != f.customerID || tc[0]["name"] != "=Asha Rao" ||
		tc[0]["phone"] != "+919876543210" || num(tc[0]["billCount"]) != 1 || num(tc[0]["salesPaise"]) != 11800 {
		t.Errorf("topCustomers: %v", d["topCustomers"])
	}
}

func TestEmployeeDashboardAndPermissions(t *testing.T) {
	e := newEnv(t)
	f := newReportFixture(e, e.superAdmin())

	// Employees: no owner dashboard and no reports, JSON or CSV.
	for _, p := range []string{"/dashboard", "/reports/sales", "/reports/products", "/reports/employees", "/reports/payments",
		"/reports/tax", "/reports/inventory", "/reports/khata", "/reports/sales?format=csv"} {
		if r := e.get(f.ravi, f.url(p)); r.status != 403 || r.errorCode() != "forbidden" {
			t.Errorf("employee %s: %d %s", p, r.status, r.raw)
		}
	}
	// report.view is not an employee toggle.
	r := e.do(http.MethodPost, path("/shops/%s/employees", f.shopID), map[string]any{
		"name": "Kiran", "email": "kiran@example.com", "overrides": map[string]any{"grant": []string{"report.view"}},
	}, bearer(f.owner))
	if r.status != 400 {
		t.Errorf("granting report.view: %d %s", r.status, r.raw)
	}

	me := e.mustGet(f.ravi, f.url("/dashboard/me"))
	if num(getMap(me, "today", "salesPaise")) != 10000 || num(getMap(me, "today", "billCount")) != 1 ||
		num(getMap(me, "month", "salesPaise")) != 10000 || num(getMap(me, "month", "billCount")) != 1 {
		t.Errorf("ravi today/month: %v %v", me["today"], me["month"])
	}
	if rb := rows(me, "recentBills"); len(rb) != 1 || rb[0]["id"] != f.b2["id"] {
		t.Errorf("ravi recentBills: %v", me["recentBills"])
	}
	daily := rows(me, "daily")
	if len(daily) != 14 || daily[13]["date"] != today() || num(daily[13]["salesPaise"]) != 10000 || daily[0]["date"] != addDays(-13) {
		t.Errorf("ravi daily: %v", daily)
	}
	if rb := rows(e.mustGet(f.meena, f.url("/dashboard/me")), "recentBills"); len(rb) != 1 || rb[0]["id"] != f.b3["id"] {
		t.Errorf("meena recentBills: %v", rb)
	}
	// The owner may call it too: only their own bills (b1, b4, b5 cancelled, b6).
	om := e.mustGet(f.owner, f.url("/dashboard/me"))
	if num(getMap(om, "today", "salesPaise")) != 11800 || len(rows(om, "recentBills")) != 4 {
		t.Errorf("owner /me: %v %d", om["today"], len(rows(om, "recentBills")))
	}
}

func TestReports(t *testing.T) {
	e := newEnv(t)
	f := newReportFixture(e, e.superAdmin())
	td := today()
	day := "?from=" + td + "&to=" + td

	// Sales: an explicit 46-day range has 46 rows, zero days included.
	from := addDays(-45)
	s := e.mustGet(f.owner, f.url("/reports/sales?from="+from+"&to="+td))
	srows := rows(s, "rows")
	if len(srows) != 46 || s["from"] != from || s["to"] != td || s["groupBy"] != "day" {
		t.Fatalf("sales rows: %d %v %v", len(srows), s["from"], s["to"])
	}
	// Gross = subtotal; tax 1800 + 476 + 1800; paid/due are current (b3: 1800 + 6000 paid, 4000 due).
	if tr := rowBy(srows, "period", td); num(tr["billCount"]) != 3 || num(tr["grossPaise"]) != 33600 || num(tr["discountPaise"]) != 0 ||
		num(tr["taxPaise"]) != 4076 || num(tr["netPaise"]) != 33600 || num(tr["paidPaise"]) != 29600 || num(tr["duePaise"]) != 4000 {
		t.Errorf("sales today: %v", tr)
	}
	if z := rowBy(srows, "period", addDays(-2)); z == nil || num(z["billCount"]) != 0 || num(z["netPaise"]) != 0 {
		t.Errorf("zero day: %v", z)
	}
	if tot := s["totals"].(map[string]any); len(tot) != 7 || num(tot["billCount"]) != 5 || num(tot["netPaise"]) != 43600 ||
		num(tot["paidPaise"]) != 39600 || num(tot["duePaise"]) != 4000 {
		t.Errorf("sales totals: %v", tot)
	}
	sm := e.mustGet(f.owner, f.url("/reports/sales?groupBy=month&from="+from+"&to="+td))
	if mrows := rows(sm, "rows"); len(mrows) < 2 || mrows[len(mrows)-1]["period"] != td[:7] || num(sm["totals"].(map[string]any)["netPaise"]) != 43600 {
		t.Errorf("sales by month: %v", mrows)
	}
	if def := e.mustGet(f.owner, f.url("/reports/sales")); def["from"] != td[:8]+"01" || !strings.HasPrefix(def["to"].(string), td[:7]) {
		t.Errorf("default range: %v..%v", def["from"], def["to"])
	}

	// Products (today): biscuit ×2 at cost 2 × 80.00; tea has no purchase price.
	p := e.mustGet(f.owner, f.url("/reports/products"+day))
	prows := rows(p, "rows")
	if len(prows) != 2 || prows[0]["productId"] != f.biscuit {
		t.Fatalf("products rows: %v", prows)
	}
	bis, tea := prows[0], prows[1]
	if bis["name"] != "Biscuit" || bis["categoryName"] != "Snacks" || num(bis["quantity"]) != 2 || num(bis["salesPaise"]) != 23600 ||
		num(bis["taxPaise"]) != 3600 || num(bis["costPaise"]) != 16000 || num(bis["profitPaise"]) != 23600-3600-16000 || bis["sku"] == "" {
		t.Errorf("biscuit: %v", bis)
	}
	if tea["categoryName"] != nil || num(tea["quantity"]) != 2 || num(tea["salesPaise"]) != 10000 || tea["costPaise"] != nil || tea["profitPaise"] != nil {
		t.Errorf("tea: %v", tea)
	}
	if pt := p["totals"].(map[string]any); num(pt["salesPaise"]) != 33600 || num(pt["costPaise"]) != 16000 || num(pt["profitPaise"]) != 4000 || num(pt["quantity"]) != 4 {
		t.Errorf("products totals: %v", pt)
	}

	// Employees (today): the owner's cancelled bill counts as cancelled only.
	em := e.mustGet(f.owner, f.url("/reports/employees"+day))
	erows := rows(em, "rows")
	o, rv, mn := rowBy(erows, "userId", f.ownerID), rowBy(erows, "userId", f.raviID), rowBy(erows, "userId", f.meenaID)
	if len(erows) != 3 || num(o["billCount"]) != 1 || num(o["salesPaise"]) != 11800 || num(o["cancelledCount"]) != 1 ||
		rv["name"] != "Ravi" || num(rv["salesPaise"]) != 10000 || num(rv["avgBillPaise"]) != 10000 ||
		mn["name"] != "Meena" || num(mn["billCount"]) != 1 || num(mn["cancelledCount"]) != 0 {
		t.Errorf("employees: %v", erows)
	}
	if et := em["totals"].(map[string]any); num(et["billCount"]) != 3 || num(et["salesPaise"]) != 33600 || num(et["avgBillPaise"]) != 11200 || num(et["cancelledCount"]) != 1 {
		t.Errorf("employees totals: %v", et)
	}

	// Payments (today): collected at bill time, never the current paid amount.
	pm := e.mustGet(f.owner, f.url("/reports/payments"+day))
	bm := rows(pm, "byMethod")
	if len(bm) != 4 || bm[0]["method"] != "cash" || num(bm[0]["billCount"]) != 2 || num(bm[0]["collectedAtBillPaise"]) != 13600 ||
		num(rowBy(bm, "method", "upi")["collectedAtBillPaise"]) != 10000 || num(rowBy(bm, "method", "card")["billCount"]) != 0 {
		t.Errorf("byMethod: %v", bm)
	}
	if kc := rows(pm, "khataCollections"); len(kc) != 4 || num(rowBy(kc, "method", "upi")["amountPaise"]) != 6000 || num(rowBy(kc, "method", "cash")["amountPaise"]) != 0 {
		t.Errorf("khataCollections: %v", kc)
	}
	if pt := pm["totals"].(map[string]any); num(pt["billedPaise"]) != 33600 || num(pt["collectedAtBillPaise"]) != 23600 ||
		num(pt["khataCollectedPaise"]) != 6000 || num(pt["outstandingCreatedPaise"]) != 10000 {
		t.Errorf("payments totals: %v", pt)
	}

	// Tax (today): 5% on tea (9524 + 476), 18% on biscuits (2 × 10000 + 1800).
	tx := e.mustGet(f.owner, f.url("/reports/tax"+day))
	trows := rows(tx, "rows")
	if len(trows) != 2 || num(trows[0]["rateBps"]) != 500 || num(trows[0]["taxablePaise"]) != 9524 || num(trows[0]["taxPaise"]) != 476 ||
		num(trows[0]["cgstPaise"])+num(trows[0]["sgstPaise"]) != 476 || num(trows[1]["rateBps"]) != 1800 || num(trows[1]["taxablePaise"]) != 20000 ||
		num(trows[1]["cgstPaise"]) != 1800 || num(trows[1]["sgstPaise"]) != 1800 {
		t.Errorf("tax rows: %v", trows)
	}
	if tt := tx["totals"].(map[string]any); num(tt["taxPaise"]) != 4076 || num(tt["taxablePaise"]) != 29524 {
		t.Errorf("tax totals: %v", tt)
	}

	// Inventory (today): opening stock and sales are today's movements; the
	// cancelled bill's units went out and came back in.
	inv := e.mustGet(f.owner, f.url("/reports/inventory"+day))
	irows := rows(inv, "rows")
	ib, it, is := rowBy(irows, "productId", f.biscuit), rowBy(irows, "productId", f.tea), rowBy(irows, "productId", f.salt)
	if num(ib["available"]) != 98 || num(ib["inQuantity"]) != 102 || num(ib["outQuantity"]) != 4 || ib["state"] != "ok" ||
		num(ib["purchasePricePaise"]) != 8000 || num(ib["stockValuePaise"]) != 98*8000 || ib["categoryName"] != "Snacks" || ib["status"] != "active" {
		t.Errorf("inventory biscuit: %v", ib)
	}
	// The bill dated 40 days ago was created today, so its movement is today's.
	if num(it["available"]) != 46 || num(it["inQuantity"]) != 50 || num(it["outQuantity"]) != 4 || it["purchasePricePaise"] != nil || it["stockValuePaise"] != nil {
		t.Errorf("inventory tea: %v", it)
	}
	if is["state"] != "low" || num(is["inQuantity"]) != 3 {
		t.Errorf("inventory salt: %v", is)
	}
	if itot := inv["totals"].(map[string]any); num(itot["products"]) != 3 || num(itot["totalUnits"]) != 147 || num(itot["stockValuePaise"]) != 784000 ||
		num(itot["lowStockCount"]) != 1 || num(itot["outOfStockCount"]) != 0 {
		t.Errorf("inventory totals: %v", itot)
	}
	// Movements count by IST creation day: nothing moved yesterday.
	yest := "?from=" + addDays(-1) + "&to=" + addDays(-1)
	if old := rowBy(rows(e.mustGet(f.owner, f.url("/reports/inventory"+yest)), "rows"), "productId", f.biscuit); num(old["inQuantity"]) != 0 || num(old["outQuantity"]) != 0 {
		t.Errorf("inventory yesterday: %v", old)
	}

	// Khata (as of now; from/to ignored).
	k := e.mustGet(f.owner, f.url("/reports/khata?from=2020-01-01&to=2020-01-31"))
	krows := rows(k, "rows")
	if len(krows) != 1 || k["from"] != td || krows[0]["shopCustomerId"] != f.customerID || num(krows[0]["balancePaise"]) != 4000 ||
		krows[0]["phone"] != "+919876543210" || krows[0]["oldestDueDate"] != td {
		t.Fatalf("khata rows: %v", krows)
	}
	// The newer 1000 payment was reversed, so the last payment is the 6000 one.
	if at, err := time.Parse(time.RFC3339Nano, fmt.Sprint(krows[0]["lastPaymentAt"])); err != nil || !at.Equal(f.payment6000At) {
		t.Errorf("lastPaymentAt %v, want %v", krows[0]["lastPaymentAt"], f.payment6000At)
	}
	if kt := k["totals"].(map[string]any); num(kt["totalPendingPaise"]) != 4000 || num(kt["customersWithDue"]) != 1 {
		t.Errorf("khata totals: %v", kt)
	}

	// Validation: 366 days (both ends counted) is the maximum.
	for q, field := range map[string]string{
		"?from=2026-13-01":               "from",
		"?from=2026-12-10&to=2026-12-01": "to",
		"?from=2027-01-01&to=2028-01-02": "to",
		"?to=2026-02-30":                 "to",
		"?groupBy=week":                  "groupBy",
		"?format=xml":                    "format",
	} {
		if r := e.get(f.owner, f.url("/reports/sales"+q)); r.status != 400 || r.errorCode() != "validation_failed" || !hasAll(r.fieldErrors(), field) {
			t.Errorf("sales%s: %d %s", q, r.status, r.raw)
		}
	}
	if r := e.get(f.owner, f.url("/reports/khata?from=nope")); r.status != 400 || !hasAll(r.fieldErrors(), "from") {
		t.Errorf("khata bad from: %d %s", r.status, r.raw)
	}
	for _, q := range []string{"?from=2027-01-01&to=2027-12-31", "?from=2027-01-01&to=2028-01-01"} {
		if r := e.get(f.owner, f.url("/reports/sales"+q)); r.status != 200 {
			t.Errorf("sales%s: %d %s", q, r.status, r.raw)
		}
	}
}

func TestReportCSV(t *testing.T) {
	e := newEnv(t)
	f := newReportFixture(e, e.superAdmin())
	td := today()
	accept := header("Accept", "text/csv, application/json;q=0.9")

	r := e.do(http.MethodGet, f.url("/reports/sales?format=csv&from="+td+"&to="+td), nil, bearer(f.owner), accept)
	if r.status != 200 || r.header.Get("Content-Type") != "text/csv; charset=utf-8" ||
		r.header.Get("Content-Disposition") != `attachment; filename="avenza-sales-`+td+`-to-`+td+`.csv"` {
		t.Fatalf("sales csv: %d %v %s", r.status, r.header, r.raw)
	}
	want := "\ufeffPeriod,Bills,Gross (INR),Discount (INR),Tax (INR),Net (INR),Paid (INR),Due (INR)\r\n" +
		td + ",3,336.00,0.00,40.76,336.00,296.00,40.00\r\n" +
		"Total,3,336.00,0.00,40.76,336.00,296.00,40.00\r\n"
	if string(r.raw) != want {
		t.Errorf("sales csv =\n%q\nwant\n%q", r.raw, want)
	}
	// Errors on a CSV request are the JSON error envelope.
	if r := e.do(http.MethodGet, f.url("/reports/sales?format=csv&from=bad"), nil, bearer(f.owner), accept); r.status != 400 || r.errorCode() != "validation_failed" {
		t.Errorf("csv error: %d %s", r.status, r.raw)
	}

	// Khata with only format=csv: the "=" name and the "+91" phone are guarded.
	r = e.do(http.MethodGet, f.url("/reports/khata?format=csv"), nil, bearer(f.owner), accept)
	if r.status != 200 || r.header.Get("Content-Disposition") != `attachment; filename="avenza-khata-`+td+`-to-`+td+`.csv"` {
		t.Fatalf("khata csv: %d %v", r.status, r.header)
	}
	lines := strings.Split(strings.TrimPrefix(string(r.raw), "\ufeff"), "\r\n")
	if len(lines) != 4 || lines[0] != "Customer,Phone,Balance (INR),Last payment,Oldest due date" ||
		!strings.HasPrefix(lines[1], "'=Asha Rao,'+919876543210,40.00,") || !strings.HasSuffix(lines[1], ","+td) ||
		lines[2] != "Total (1 customers),,40.00,," || lines[3] != "" {
		t.Errorf("khata csv lines: %q", lines)
	}

	// Products: cost and profit in rupees.
	r = e.get(f.owner, f.url("/reports/products?format=csv&from="+td+"&to="+td))
	if !strings.Contains(string(r.raw), "\r\nBiscuit,") || !strings.Contains(string(r.raw), ",Snacks,2,0,236.00,36.00,160.00,40.00\r\n") {
		t.Errorf("products csv: %q", r.raw)
	}
	for _, name := range []string{"employees", "payments", "tax", "inventory"} {
		r := e.get(f.owner, f.url("/reports/"+name+"?format=csv"))
		if r.status != 200 || !strings.HasPrefix(r.header.Get("Content-Disposition"), `attachment; filename="avenza-`+name+`-`) ||
			!strings.HasPrefix(string(r.raw), "\ufeff") || strings.Contains(string(r.raw), "₹") {
			t.Errorf("%s csv: %d %v", name, r.status, r.header)
		}
	}
	if r := e.get(f.owner, f.url("/reports/tax?format=json")); r.status != 200 || r.data()["rows"] == nil {
		t.Errorf("format=json: %d %s", r.status, r.raw)
	}
	// Browsers on another origin can read the filename.
	r = e.do(http.MethodGet, f.url("/reports/tax?format=csv"), nil, bearer(f.owner), header("Origin", "http://localhost:3000"))
	if !strings.Contains(r.header.Get("Access-Control-Expose-Headers"), "Content-Disposition") {
		t.Errorf("expose headers: %q", r.header.Get("Access-Control-Expose-Headers"))
	}
}

func TestReportsCostFieldsNeedCostView(t *testing.T) {
	e := newEnv(t)
	f := newReportFixture(e, e.superAdmin())
	if _, err := e.db.DB().Collection("memberships").UpdateOne(context.Background(),
		bson.D{{Key: "shopId", Value: oid(t, f.shopID)}, {Key: "userId", Value: oid(t, f.ownerID)}},
		bson.D{{Key: "$set", Value: bson.D{{Key: "permissionOverrides.revoke", Value: bson.A{"catalog.cost.view"}}}}}); err != nil {
		t.Fatal(err)
	}
	day := "from=" + today() + "&to=" + today()
	p := e.mustGet(f.owner, f.url("/reports/products?"+day))
	for _, row := range rows(p, "rows") {
		if row["costPaise"] != nil || row["profitPaise"] != nil {
			t.Errorf("product cost visible: %v", row)
		}
	}
	if pt := p["totals"].(map[string]any); pt["costPaise"] != nil || pt["profitPaise"] != nil || num(pt["salesPaise"]) != 33600 {
		t.Errorf("product totals: %v", pt)
	}
	inv := e.mustGet(f.owner, f.url("/reports/inventory?"+day))
	for _, row := range rows(inv, "rows") {
		if row["purchasePricePaise"] != nil || row["stockValuePaise"] != nil {
			t.Errorf("inventory cost visible: %v", row)
		}
	}
	if it := inv["totals"].(map[string]any); it["stockValuePaise"] != nil || num(it["totalUnits"]) != 147 {
		t.Errorf("inventory totals: %v", it)
	}
	if r := e.get(f.owner, f.url("/reports/products?format=csv&"+day)); !strings.Contains(string(r.raw), ",236.00,36.00,,\r\n") {
		t.Errorf("products csv without cost: %q", r.raw)
	}
}

func TestReportsShopIsolation(t *testing.T) {
	e := newEnv(t)
	admin := e.superAdmin()
	a := newReportFixture(e, admin)
	bShop, bOwner, bBiscuit, _ := billShop(e, admin, "Gupta Stores", "gupta@example.com")
	bBill := e.mustBill(bShop, bOwner, with(billBody(0, item(bBiscuit, 3)), "customer", map[string]any{"name": "Other", "phone": "9123456780"}))
	day := "?from=" + today() + "&to=" + today()

	// Shop A's figures are exactly the fixture's; shop B's data is nowhere.
	d := e.mustGet(a.owner, a.url("/dashboard"))
	if num(getMap(d, "today", "salesPaise")) != 33600 || num(getMap(d, "allTime", "billCount")) != 5 || num(getMap(d, "customers", "total")) != 1 ||
		num(getMap(d, "khata", "totalPendingPaise")) != 4000 || num(getMap(d, "stock", "products")) != 3 || rowBy(rows(d, "recentBills"), "id", bBill["id"].(string)) != nil {
		t.Errorf("shop A dashboard sees shop B: %v", d)
	}
	if s := e.mustGet(a.owner, a.url("/reports/sales"+day)); num(s["totals"].(map[string]any)["netPaise"]) != 33600 {
		t.Errorf("shop A sales: %v", s["totals"])
	}
	if p := e.mustGet(a.owner, a.url("/reports/products"+day)); len(rows(p, "rows")) != 2 || rowBy(rows(p, "rows"), "productId", bBiscuit) != nil {
		t.Errorf("shop A products include shop B's: %v", p["rows"])
	}
	if pm := e.mustGet(a.owner, a.url("/reports/payments"+day)); num(pm["totals"].(map[string]any)["billedPaise"]) != 33600 {
		t.Errorf("shop A payments: %v", pm["totals"])
	}
	if tx := e.mustGet(a.owner, a.url("/reports/tax"+day)); num(tx["totals"].(map[string]any)["taxPaise"]) != 4076 {
		t.Errorf("shop A tax: %v", tx["totals"])
	}
	if inv := e.mustGet(a.owner, a.url("/reports/inventory"+day)); len(rows(inv, "rows")) != 3 {
		t.Errorf("shop A inventory rows: %d", len(rows(inv, "rows")))
	}
	if k := e.mustGet(a.owner, a.url("/reports/khata")); len(rows(k, "rows")) != 1 {
		t.Errorf("shop A khata rows: %v", k["rows"])
	}
	if em := e.mustGet(a.owner, a.url("/reports/employees"+day)); len(rows(em, "rows")) != 3 {
		t.Errorf("shop A employees: %v", em["rows"])
	}

	// Shop B sees only its own.
	bs := e.mustGet(bOwner, path("/shops/%s/reports/sales%s", bShop, day))
	if bt := bs["totals"].(map[string]any); num(bt["netPaise"]) != grand(bBill) || num(bt["billCount"]) != 1 {
		t.Errorf("shop B sales: %v", bt)
	}
	if bk := e.mustGet(bOwner, path("/shops/%s/reports/khata", bShop)); len(rows(bk, "rows")) != 1 || rows(bk, "rows")[0]["name"] != "Other" {
		t.Errorf("shop B khata: %v", bk["rows"])
	}

	// Another shop's owner or employee: 404 (no membership), JSON and CSV.
	for _, p := range []string{"/dashboard", "/dashboard/me", "/reports/sales", "/reports/khata?format=csv"} {
		if r := e.get(bOwner, a.url(p)); r.status != 404 {
			t.Errorf("shop B owner on shop A %s: %d", p, r.status)
		}
		if r := e.get(a.ravi, path("/shops/%s%s", bShop, p)); r.status != 404 {
			t.Errorf("shop A employee on shop B %s: %d", p, r.status)
		}
	}
}

func TestPaidAtBillBackfill(t *testing.T) {
	e := newEnv(t)
	f := newReportFixture(e, e.superAdmin())
	bills := e.db.DB().Collection("bills")
	ctx := context.Background()
	want := map[string]int64{}
	for _, b := range []map[string]any{f.b1, f.b2, f.b3, f.b4, f.b5, f.b6} {
		want[b["id"].(string)] = int64(num(getMap(b, "payment", "paidAtBillPaise")))
	}
	// b3 was created with 1800 paid; khata then paid 6000 (and 1000, reversed).
	if want[f.b3["id"].(string)] != 1800 || paid(e.getBill(f.shopID, f.owner, f.b3["id"].(string))) != 7800 {
		t.Fatalf("fixture: b3 at bill %d", want[f.b3["id"].(string)])
	}

	check := func(label string) {
		t.Helper()
		cur, err := bills.Find(ctx, bson.D{{Key: "shopId", Value: oid(t, f.shopID)}})
		if err != nil {
			t.Fatal(err)
		}
		var docs []struct {
			ID      bson.ObjectID `bson:"_id"`
			Payment struct {
				PaidAtBill *int64 `bson:"paidAtBillPaise"`
			} `bson:"payment"`
		}
		if err := cur.All(ctx, &docs); err != nil {
			t.Fatal(err)
		}
		if len(docs) != 6 {
			t.Fatalf("%s: %d bills", label, len(docs))
		}
		for _, d := range docs {
			id := d.ID.Hex()
			if v := d.Payment.PaidAtBill; v == nil || *v != want[id] {
				t.Errorf("%s: bill %s paidAtBillPaise = %v, want %d", label, id, v, want[id])
			}
		}
	}
	unset := func() {
		t.Helper()
		if _, err := bills.UpdateMany(ctx, bson.D{}, bson.D{{Key: "$unset", Value: bson.D{{Key: "payment.paidAtBillPaise", Value: ""}}}}); err != nil {
			t.Fatal(err)
		}
	}

	unset()
	res, err := e.app.Billing.BackfillPaidAtBill(ctx)
	if err != nil || res.Updated != 6 || res.Clamped != 0 || res.Skipped != 0 {
		t.Fatalf("backfill: %+v %v", res, err)
	}
	check("after backfill")
	if res, err := e.app.Billing.BackfillPaidAtBill(ctx); err != nil || res.Updated != 0 {
		t.Errorf("second run: %+v %v", res, err)
	}
	check("after second run")
	// It also runs at startup, and the payments report uses it.
	unset()
	if _, err := newAppOn(t, e); err != nil {
		t.Fatal(err)
	}
	check("after startup")
	if pt := e.mustGet(f.owner, f.url("/reports/payments?from="+today()+"&to="+today()))["totals"].(map[string]any); num(pt["collectedAtBillPaise"]) != 23600 {
		t.Errorf("payments after backfill: %v", pt)
	}
}
