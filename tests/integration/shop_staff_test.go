//go:build integration

package integration

import (
	"bytes"
	"encoding/base64"
	"net/http"
	"slices"
	"testing"

	"go.mongodb.org/mongo-driver/v2/bson"

	"github.com/mr-keshavraj/avenza-backend/internal/audit"
	"github.com/mr-keshavraj/avenza-backend/internal/membership"
)

var tinyPNG = append([]byte("\x89PNG\r\n\x1a\n"), bytes.Repeat([]byte{7}, 64)...)

func qrBody(contentType string, data []byte) map[string]any {
	return map[string]any{"contentType": contentType, "dataBase64": base64.StdEncoding.EncodeToString(data)}
}

// inviteEmployee invites an employee as the owner and has them accept as
// a new account; it returns the membership ID and the employee's token.
func (e *env) inviteEmployee(shopID, owner, name, email string, overrides map[string]any) (string, string) {
	e.t.Helper()
	body := map[string]any{"name": name, "email": email}
	if overrides != nil {
		body["overrides"] = overrides
	}
	r := e.do(http.MethodPost, path("/shops/%s/employees", shopID), body, bearer(owner))
	if r.status != http.StatusCreated {
		e.t.Fatalf("invite %s: %d %s", email, r.status, r.raw)
	}
	return r.data()["membershipId"].(string), e.acceptNew(email, name)
}

func TestShopProfileAndSettings(t *testing.T) {
	e := newEnv(t)
	admin := e.superAdmin()
	shopID, owner := e.onboard(admin, "Sharma Kirana", "owner@example.com")
	_, employee := e.inviteEmployee(shopID, owner, "Asha", "asha@example.com", nil)

	// Profile.
	r := e.do(http.MethodPatch, path("/shops/%s", shopID), map[string]any{
		"name": "Sharma Kirana Store", "businessType": "Grocery",
		"contact":  map[string]any{"phone": "9000000044", "email": nil},
		"address":  map[string]any{"line2": "Near the temple", "pinCode": "411002"},
		"location": nil,
	}, bearer(owner))
	d := r.data()
	if r.status != 200 || d["name"] != "Sharma Kirana Store" || d["businessType"] != "Grocery" || getMap(d, "contact", "phone") != "+919000000044" ||
		getMap(d, "contact", "email") != nil || getMap(d, "address", "line2") != "Near the temple" || getMap(d, "address", "pinCode") != "411002" ||
		getMap(d, "address", "city") != "Pune" || d["location"] != nil || d["slug"] != "sharma-kirana" {
		t.Fatalf("profile: %d %s", r.status, r.raw)
	}
	if r := e.do(http.MethodPatch, path("/shops/%s", shopID), map[string]any{"address": map[string]any{"pinCode": "12"}, "contact": map[string]any{"email": "bad"}}, bearer(owner)); r.status != 400 ||
		!hasAll(r.fieldErrors(), "address.pinCode", "contact.email") {
		t.Errorf("invalid profile: %d %s", r.status, r.raw)
	}
	// Fields the owner may not change through the profile are ignored.
	if r := e.do(http.MethodPatch, path("/shops/%s", shopID), map[string]any{"validTo": "2099-12-31", "status": "suspended"}, bearer(owner)); r.data()["validTo"] == "2099-12-31" || r.data()["status"] != "active" {
		t.Errorf("owner changed admin-only fields: %s", r.raw)
	}

	// Tax.
	if r := e.do(http.MethodPatch, path("/shops/%s/settings/tax", shopID), map[string]any{"gstin": nil}, bearer(owner)); getMap(r.data(), "settings", "tax", "gstRegistered") != false || r.data()["gstin"] != nil {
		t.Errorf("clearing the GSTIN must turn off GST registration: %s", r.raw)
	}
	if r := e.do(http.MethodPatch, path("/shops/%s/settings/tax", shopID), map[string]any{"gstRegistered": true, "defaultTaxRateBps": 300}, bearer(owner)); r.status != 400 ||
		!hasAll(r.fieldErrors(), "gstRegistered", "defaultTaxRateBps") {
		t.Errorf("invalid tax: %d %s", r.status, r.raw)
	}
	r = e.do(http.MethodPatch, path("/shops/%s/settings/tax", shopID), map[string]any{"gstin": "29abcde1234f1z5", "gstRegistered": true, "pricesIncludeTax": false, "defaultTaxRateBps": 1800}, bearer(owner))
	if r.status != 200 || r.data()["gstin"] != "29ABCDE1234F1Z5" || getMap(r.data(), "settings", "tax", "defaultTaxRateBps") != float64(1800) || getMap(r.data(), "settings", "tax", "pricesIncludeTax") != false {
		t.Fatalf("tax: %d %s", r.status, r.raw)
	}

	// Invoice.
	if r := e.do(http.MethodPatch, path("/shops/%s/settings/invoice", shopID), map[string]any{"prefix": "INV 2026!"}, bearer(owner)); r.status != 400 || !hasAll(r.fieldErrors(), "prefix") {
		t.Errorf("invalid prefix: %d %s", r.status, r.raw)
	}
	r = e.do(http.MethodPatch, path("/shops/%s/settings/invoice", shopID), map[string]any{"prefix": "sk/26", "footerNote": "Thank you!", "showGstBreakup": false}, bearer(owner))
	if r.status != 200 || getMap(r.data(), "settings", "invoice", "prefix") != "SK/26" || getMap(r.data(), "settings", "invoice", "footerNote") != "Thank you!" ||
		getMap(r.data(), "settings", "invoice", "showGstBreakup") != false || getMap(r.data(), "settings", "invoice", "termsText") != nil {
		t.Fatalf("invoice: %d %s", r.status, r.raw)
	}
	if e.countAudit(audit.ActionShopTaxSettingsUpdated) != 2 || e.countAudit(audit.ActionShopInvoiceSettingsUpdated) != 1 {
		t.Error("tax/invoice changes not audited")
	}

	// Marketplace.
	r = e.do(http.MethodPatch, path("/shops/%s/settings/marketplace", shopID), map[string]any{"visible": true, "acceptsOrders": true, "offersDelivery": true}, bearer(owner))
	if r.status != 200 || getMap(r.data(), "marketplace", "visible") != true || getMap(r.data(), "marketplace", "acceptsRequests") != false || getMap(r.data(), "marketplace", "offersDelivery") != true {
		t.Fatalf("marketplace: %d %s", r.status, r.raw)
	}

	// Employees can read the shop but change nothing.
	if r := e.do(http.MethodGet, path("/shops/%s", shopID), nil, bearer(employee)); r.status != 200 {
		t.Errorf("employee GET shop: %d", r.status)
	}
	for _, p := range []string{"", "/settings/tax", "/settings/invoice", "/settings/marketplace", "/settings/payment"} {
		if r := e.do(http.MethodPatch, path("/shops/%s%s", shopID, p), map[string]any{}, bearer(employee)); r.status != 403 || r.errorCode() != "forbidden" {
			t.Errorf("employee PATCH %s: %d %s", p, r.status, r.raw)
		}
	}
	if r := e.do(http.MethodGet, path("/shops/%s/employees", shopID), nil, bearer(employee)); r.status != 403 {
		t.Errorf("employee lists employees: %d", r.status)
	}
	if r := e.do(http.MethodPost, path("/shops/%s/employees", shopID), map[string]any{"name": "X", "email": "x@example.com"}, bearer(employee)); r.status != 403 {
		t.Errorf("employee invites: %d", r.status)
	}
}

func TestShopPaymentSettings(t *testing.T) {
	e := newEnv(t)
	admin := e.superAdmin()
	shopID, owner := e.onboard(admin, "Sharma Kirana", "owner@example.com")
	_, employee := e.inviteEmployee(shopID, owner, "Asha", "asha@example.com", nil)
	pay := func(r response) map[string]any { return getMap(r.data(), "settings", "payment").(map[string]any) }

	if r := e.do(http.MethodPatch, path("/shops/%s/settings/payment", shopID), map[string]any{"acceptUpi": true, "acceptBankTransfer": true}, bearer(owner)); r.status != 400 ||
		!hasAll(r.fieldErrors(), "acceptUpi", "acceptBankTransfer") {
		t.Fatalf("modes without details: %d %s", r.status, r.raw)
	}
	if r := e.do(http.MethodPatch, path("/shops/%s/settings/payment", shopID), map[string]any{
		"upiId": "no-handle", "bank": map[string]any{"accountName": "Sharma Kirana", "accountNumber": "12", "ifsc": "SBIN1234567", "bankName": "SBI"},
	}, bearer(owner)); r.status != 400 || !hasAll(r.fieldErrors(), "upiId", "bank.accountNumber", "bank.ifsc") {
		t.Fatalf("bad details: %d %s", r.status, r.raw)
	}
	r := e.do(http.MethodPatch, path("/shops/%s/settings/payment", shopID), map[string]any{
		"acceptUpi": true, "upiId": "sharma.kirana@okaxis", "upiName": "Sharma Kirana",
		"acceptBankTransfer": true,
		"bank":               map[string]any{"accountName": "Sharma Kirana", "accountNumber": "123456789012", "ifsc": "sbin0001234", "bankName": "State Bank of India"},
	}, bearer(owner))
	if p := pay(r); r.status != 200 || p["acceptUpi"] != true || p["upiId"] != "sharma.kirana@okaxis" || getMap(p, "bank", "ifsc") != "SBIN0001234" ||
		getMap(p, "bank", "branch") != nil || p["hasQrImage"] != false || p["qrImageUrl"] != nil || p["acceptCash"] != true {
		t.Fatalf("payment: %d %s", r.status, r.raw)
	}
	// Clearing the bank while bank transfer is on is refused.
	if r := e.do(http.MethodPatch, path("/shops/%s/settings/payment", shopID), map[string]any{"bank": nil}, bearer(owner)); r.status != 400 || !hasAll(r.fieldErrors(), "acceptBankTransfer") {
		t.Errorf("clear bank: %d %s", r.status, r.raw)
	}
	if e.countAudit(audit.ActionShopPaymentSettingsUpdated) != 1 {
		t.Error("payment change not audited")
	}

	// QR upload validation.
	for name, body := range map[string]map[string]any{
		"wrong type":    qrBody("image/jpeg", tinyPNG),
		"gif":           qrBody("image/gif", tinyPNG),
		"oversize":      qrBody("image/png", append(append([]byte{}, tinyPNG...), make([]byte, 300*1024)...)),
		"not base64":    {"contentType": "image/png", "dataBase64": "%%%"},
		"missing field": {"contentType": "image/png"},
	} {
		if r := e.do(http.MethodPut, path("/shops/%s/settings/payment/qr", shopID), body, bearer(owner)); r.status != 400 || r.errorCode() != "validation_failed" {
			t.Errorf("qr %s: %d %s", name, r.status, r.raw)
		}
	}
	if r := e.do(http.MethodPut, path("/shops/%s/settings/payment/qr", shopID), qrBody("image/png", tinyPNG), bearer(employee)); r.status != 403 {
		t.Errorf("employee uploads QR: %d", r.status)
	}
	if r := e.do(http.MethodGet, path("/shops/%s/settings/payment/qr", shopID), nil, bearer(owner)); r.status != 404 {
		t.Errorf("QR before upload: %d", r.status)
	}
	r = e.do(http.MethodPut, path("/shops/%s/settings/payment/qr", shopID), qrBody("image/png", tinyPNG), bearer(owner))
	if p := pay(r); r.status != 200 || p["hasQrImage"] != true || p["qrImageUrl"] != "/api/v1/marketplace/shops/"+shopID+"/payment-qr" {
		t.Fatalf("upload: %d %s", r.status, r.raw)
	}
	for _, tok := range []string{owner, employee} {
		r := e.do(http.MethodGet, path("/shops/%s/settings/payment/qr", shopID), nil, bearer(tok))
		if r.status != 200 || r.header.Get("Content-Type") != "image/png" || !bytes.Equal(r.raw, tinyPNG) {
			t.Errorf("staff QR: %d %q", r.status, r.header.Get("Content-Type"))
		}
	}

	// Public QR only while the shop is on the marketplace.
	public := path("/marketplace/shops/%s/payment-qr", shopID)
	if r := e.do(http.MethodGet, public, nil); r.status != 404 {
		t.Errorf("public QR of a hidden shop: %d", r.status)
	}
	e.do(http.MethodPatch, path("/shops/%s/settings/marketplace", shopID), map[string]any{"visible": true}, bearer(owner))
	r = e.do(http.MethodGet, public, nil)
	if r.status != 200 || r.header.Get("Content-Type") != "image/png" || r.header.Get("Cache-Control") != "public, max-age=300" || !bytes.Equal(r.raw, tinyPNG) {
		t.Fatalf("public QR: %d %v", r.status, r.header)
	}
	e.do(http.MethodPatch, path("/admin/settings"), map[string]any{"marketplaceEnabled": false}, bearer(admin))
	if r := e.do(http.MethodGet, public, nil); r.status != 404 {
		t.Errorf("public QR with the marketplace off: %d", r.status)
	}
	e.do(http.MethodPatch, path("/admin/settings"), map[string]any{"marketplaceEnabled": true}, bearer(admin))
	e.do(http.MethodPost, path("/admin/shops/%s/suspend", shopID), map[string]any{"reason": "Check"}, bearer(admin))
	if r := e.do(http.MethodGet, public, nil); r.status != 404 {
		t.Errorf("public QR of a suspended shop: %d", r.status)
	}
	e.do(http.MethodPost, path("/admin/shops/%s/activate", shopID), nil, bearer(admin))
	if r := e.do(http.MethodGet, path("/marketplace/shops/%s/payment-qr", bson.NewObjectID().Hex()), nil); r.status != 404 {
		t.Errorf("public QR of an unknown shop: %d", r.status)
	}

	// Removing the QR: refused while UPI depends on it alone.
	e.do(http.MethodPatch, path("/shops/%s/settings/payment", shopID), map[string]any{"upiId": nil}, bearer(owner))
	if r := e.do(http.MethodDelete, path("/shops/%s/settings/payment/qr", shopID), nil, bearer(owner)); r.status != 400 || !hasAll(r.fieldErrors(), "acceptUpi") {
		t.Errorf("delete the only UPI detail: %d %s", r.status, r.raw)
	}
	e.do(http.MethodPatch, path("/shops/%s/settings/payment", shopID), map[string]any{"acceptUpi": false}, bearer(owner))
	if r := e.do(http.MethodDelete, path("/shops/%s/settings/payment/qr", shopID), nil, bearer(owner)); r.status != 200 || pay(r)["hasQrImage"] != false {
		t.Fatalf("delete QR: %d %s", r.status, r.raw)
	}
	if r := e.do(http.MethodGet, public, nil); r.status != 404 {
		t.Errorf("public QR after delete: %d", r.status)
	}
	if e.countAudit(audit.ActionShopPaymentQRUpdated) != 1 || e.countAudit(audit.ActionShopPaymentQRRemoved) != 1 {
		t.Error("QR changes not audited")
	}
}

func TestEmployees(t *testing.T) {
	e := newEnv(t)
	admin := e.superAdmin()
	shopID, owner := e.onboard(admin, "Sharma Kirana", "owner@example.com")
	emp := func(id string) string { return path("/shops/%s/employees/%s", shopID, id) }

	opts := e.do(http.MethodGet, path("/shops/%s/employees/permission-options", shopID), nil, bearer(owner)).list()
	keys := map[string]bool{}
	for _, o := range opts {
		m := o.(map[string]any)
		keys[m["key"].(string)] = m["defaultOn"].(bool)
		if m["label"] == "" || m["description"] == "" {
			t.Errorf("option without text: %v", m)
		}
	}
	if def, ok := keys["customer.create"]; !ok || !def {
		t.Errorf("customer.create option = %v", opts)
	}
	if def, ok := keys["bill.discount"]; !ok || def {
		t.Errorf("bill.discount option = %v", opts)
	}

	// Invite validation and duplicates.
	if r := e.do(http.MethodPost, path("/shops/%s/employees", shopID), map[string]any{"name": "", "email": "bad", "overrides": map[string]any{"grant": []string{"staff.manage"}}}, bearer(owner)); r.status != 400 ||
		!hasAll(r.fieldErrors(), "name", "email", "overrides.grant") {
		t.Fatalf("invalid invite: %d %s", r.status, r.raw)
	}
	r := e.do(http.MethodPost, path("/shops/%s/employees", shopID), map[string]any{
		"name": "Asha Verma", "email": "Asha@Example.com", "phone": "9876500001",
		"overrides": map[string]any{"grant": []string{"bill.discount"}, "revoke": []string{}},
	}, bearer(owner))
	asha := r.data()
	if r.status != 201 || asha["status"] != "invited" || asha["userId"] != nil || asha["role"] != "employee" || asha["email"] != "asha@example.com" ||
		asha["phone"] != "+919876500001" || asha["invitationStatus"] != "pending" || asha["joinedAt"] != nil || !contains(strs(asha["permissions"]), "bill.discount") {
		t.Fatalf("invite: %d %s", r.status, r.raw)
	}
	ashaID := asha["membershipId"].(string)
	for _, email := range []string{"asha@example.com", "owner@example.com"} {
		if r := e.do(http.MethodPost, path("/shops/%s/employees", shopID), map[string]any{"name": "Dup", "email": email}, bearer(owner)); r.status != 409 || r.errorCode() != "email_taken" {
			t.Errorf("duplicate %s: %d %s", email, r.status, r.raw)
		}
	}
	// Overrides can change before acceptance; acceptance uses the stored ones.
	if r := e.do(http.MethodPatch, emp(ashaID), map[string]any{"overrides": map[string]any{"grant": []string{"bill.discount"}, "revoke": []string{"customer.create"}}}, bearer(owner)); r.status != 200 ||
		contains(strs(r.data()["permissions"]), "customer.create") {
		t.Fatalf("overrides before accept: %d %s", r.status, r.raw)
	}
	if r := e.do(http.MethodPatch, emp(ashaID), map[string]any{"overrides": map[string]any{"grant": []string{"report.view"}}}, bearer(owner)); r.status != 400 || r.errorCode() != "validation_failed" {
		t.Errorf("escalation: %d %s", r.status, r.raw)
	}
	if r := e.do(http.MethodPatch, emp(ashaID), map[string]any{}, bearer(owner)); r.status != 400 {
		t.Errorf("missing overrides: %d", r.status)
	}
	ashaToken := e.acceptNew("asha@example.com", "Asha Verma")
	ms := e.do(http.MethodGet, path("/me/memberships"), nil, bearer(ashaToken)).list()
	want := membership.Effective(membership.RoleEmployee, membership.Overrides{Grant: []string{"bill.discount"}, Revoke: []string{"customer.create"}})
	if len(ms) != 1 || !slices.Equal(strs(ms[0].(map[string]any)["permissions"]), want) || ms[0].(map[string]any)["role"] != "employee" {
		t.Fatalf("employee membership = %v, want permissions %v", ms, want)
	}

	// The list: owner first, then the employee, both active.
	list := e.do(http.MethodGet, path("/shops/%s/employees", shopID), nil, bearer(owner)).list()
	if len(list) != 2 {
		t.Fatalf("list = %v", list)
	}
	ownerRow, ashaRow := list[0].(map[string]any), list[1].(map[string]any)
	if ownerRow["role"] != "owner" || ownerRow["status"] != "active" || ownerRow["email"] != "owner@example.com" || ownerRow["invitationStatus"] != "accepted" {
		t.Errorf("owner row = %v", ownerRow)
	}
	if ashaRow["status"] != "active" || ashaRow["userId"] == nil || ashaRow["joinedAt"] == nil || ashaRow["name"] != "Asha Verma" || ashaRow["invitationStatus"] != "accepted" {
		t.Errorf("employee row = %v", ashaRow)
	}
	ownerMID := ownerRow["membershipId"].(string)

	// Owner rows are protected.
	for _, rq := range []struct{ method, path string }{
		{http.MethodPatch, emp(ownerMID)}, {http.MethodPost, emp(ownerMID) + "/disable"},
		{http.MethodPost, emp(ownerMID) + "/enable"}, {http.MethodPost, emp(ownerMID) + "/resend-invite"},
	} {
		if r := e.do(rq.method, rq.path, map[string]any{"overrides": map[string]any{}}, bearer(owner)); r.status != 403 || r.errorCode() != "forbidden" {
			t.Errorf("%s %s on owner: %d %s", rq.method, rq.path, r.status, r.raw)
		}
	}
	if r := e.do(http.MethodPost, emp(ashaID)+"/resend-invite", nil, bearer(owner)); r.status != 409 || r.errorCode() != "conflict" {
		t.Errorf("resend to a joined employee: %d %s", r.status, r.raw)
	}

	// Disable → the employee's next request fails; enable → works again.
	if r := e.do(http.MethodGet, path("/shops/%s", shopID), nil, bearer(ashaToken)); r.status != 200 {
		t.Fatalf("employee before disable: %d", r.status)
	}
	if r := e.do(http.MethodPost, emp(ashaID)+"/disable", nil, bearer(owner)); r.status != 200 || r.data()["status"] != "disabled" {
		t.Fatalf("disable: %d %s", r.status, r.raw)
	}
	if r := e.do(http.MethodGet, path("/shops/%s", shopID), nil, bearer(ashaToken)); r.status != 404 {
		t.Errorf("disabled employee: %d %s", r.status, r.raw)
	}
	if r := e.do(http.MethodPost, emp(ashaID)+"/disable", nil, bearer(owner)); r.status != 409 || r.errorCode() != "invalid_state_transition" {
		t.Errorf("double disable: %d %s", r.status, r.raw)
	}
	if r := e.do(http.MethodPost, emp(ashaID)+"/enable", nil, bearer(owner)); r.status != 200 || r.data()["status"] != "active" {
		t.Fatalf("enable: %d %s", r.status, r.raw)
	}
	if r := e.do(http.MethodGet, path("/shops/%s", shopID), nil, bearer(ashaToken)); r.status != 200 {
		t.Errorf("re-enabled employee: %d", r.status)
	}

	// Cancelling an open invitation: its link stops working; enabling re-invites.
	r = e.do(http.MethodPost, path("/shops/%s/employees", shopID), map[string]any{"name": "Ravi", "email": "ravi@example.com"}, bearer(owner))
	raviID := r.data()["membershipId"].(string)
	firstTok := e.lastInviteToken("ravi@example.com")
	if r := e.do(http.MethodPost, emp(raviID)+"/resend-invite", nil, bearer(owner)); r.status != 202 || r.data()["status"] != "invited" {
		t.Fatalf("resend: %d %s", r.status, r.raw)
	}
	secondTok := e.lastInviteToken("ravi@example.com")
	if secondTok == firstTok {
		t.Fatal("resend did not send a new link")
	}
	if r := e.do(http.MethodGet, path("/auth/invitations/%s", firstTok), nil); r.status != 404 {
		t.Errorf("old link after resend: %d", r.status)
	}
	if l := e.do(http.MethodGet, path("/shops/%s/employees?status=invited", shopID), nil, bearer(owner)).list(); len(l) != 1 || l[0].(map[string]any)["membershipId"] != raviID {
		t.Errorf("status filter = %v", l)
	}
	if r := e.do(http.MethodGet, path("/shops/%s/employees?status=gone", shopID), nil, bearer(owner)); r.status != 400 {
		t.Errorf("bad status filter: %d", r.status)
	}
	if r := e.do(http.MethodPost, emp(raviID)+"/disable", nil, bearer(owner)); r.status != 200 || r.data()["invitationStatus"] != "expired" {
		t.Fatalf("cancel invite: %d %s", r.status, r.raw)
	}
	if r := e.do(http.MethodPost, path("/auth/invitations/accept"), map[string]any{"token": secondTok, "name": "Ravi", "password": pw}); r.status != 404 {
		t.Errorf("accept a cancelled invite: %d %s", r.status, r.raw)
	}
	if r := e.do(http.MethodPost, emp(raviID)+"/enable", nil, bearer(owner)); r.status != 200 || r.data()["status"] != "invited" || r.data()["invitationStatus"] != "pending" {
		t.Fatalf("re-invite via enable: %d %s", r.status, r.raw)
	}
	raviToken := e.acceptNew("ravi@example.com", "Ravi")
	if m := e.do(http.MethodGet, path("/me/memberships"), nil, bearer(raviToken)).list(); len(m) != 1 ||
		!slices.Equal(strs(m[0].(map[string]any)["permissions"]), membership.DefaultPermissions(membership.RoleEmployee)) {
		t.Errorf("ravi memberships = %v", m)
	}

	// An existing account accepting with its password.
	e.signUp("Meera", "meera@example.com", "9876500003", pw)
	e.do(http.MethodPost, path("/shops/%s/employees", shopID), map[string]any{"name": "Meera", "email": "meera@example.com"}, bearer(owner))
	if r := e.do(http.MethodPost, path("/auth/invitations/accept"), map[string]any{"token": e.lastInviteToken("meera@example.com"), "password": pw}); r.status != 200 {
		t.Fatalf("existing user accepts: %d %s", r.status, r.raw)
	}
	if r := e.do(http.MethodPost, path("/shops/%s/employees", shopID), map[string]any{"name": "Meera", "email": "meera@example.com"}, bearer(owner)); r.status != 409 || r.errorCode() != "email_taken" {
		t.Errorf("re-invite a member: %d %s", r.status, r.raw)
	}

	if r := e.do(http.MethodPatch, emp(bson.NewObjectID().Hex()), map[string]any{"overrides": map[string]any{}}, bearer(owner)); r.status != 404 {
		t.Errorf("unknown membership: %d", r.status)
	}
	for _, a := range []string{audit.ActionStaffInvited, audit.ActionStaffPermissionsUpdated, audit.ActionStaffDisabled, audit.ActionStaffEnabled, audit.ActionStaffInviteResent} {
		if e.countAudit(a) == 0 {
			t.Errorf("%s not audited", a)
		}
	}
}

// TestShopCrossTenant: the owner of shop A gets 404 on every shop B
// endpoint, including with valid shop B membership IDs.
func TestShopCrossTenant(t *testing.T) {
	e := newEnv(t)
	admin := e.superAdmin()
	shopA, ownerA := e.onboard(admin, "Shop A", "a@example.com")
	shopB, ownerB := e.onboard(admin, "Shop B", "b@example.com")
	bEmp, _ := e.inviteEmployee(shopB, ownerB, "Bina", "bina@example.com", nil)
	// The super admin uses /admin, not the shop routes.
	if r := e.do(http.MethodGet, path("/shops/%s", shopB), nil, bearer(admin)); r.status != 404 {
		t.Errorf("super admin on shop routes: %d", r.status)
	}

	routes := []struct{ method, path string }{
		{http.MethodGet, "/shops/%s"},
		{http.MethodPatch, "/shops/%s"},
		{http.MethodPatch, "/shops/%s/settings/tax"},
		{http.MethodPatch, "/shops/%s/settings/invoice"},
		{http.MethodPatch, "/shops/%s/settings/marketplace"},
		{http.MethodPatch, "/shops/%s/settings/payment"},
		{http.MethodGet, "/shops/%s/settings/payment/qr"},
		{http.MethodPut, "/shops/%s/settings/payment/qr"},
		{http.MethodDelete, "/shops/%s/settings/payment/qr"},
		{http.MethodGet, "/shops/%s/employees"},
		{http.MethodGet, "/shops/%s/employees/permission-options"},
		{http.MethodPost, "/shops/%s/employees"},
		{http.MethodPatch, "/shops/%s/employees/" + bEmp},
		{http.MethodPost, "/shops/%s/employees/" + bEmp + "/disable"},
		{http.MethodPost, "/shops/%s/employees/" + bEmp + "/enable"},
		{http.MethodPost, "/shops/%s/employees/" + bEmp + "/resend-invite"},
	}
	body := map[string]any{"name": "X", "email": "x@example.com", "overrides": map[string]any{}, "contentType": "image/png", "dataBase64": base64.StdEncoding.EncodeToString(tinyPNG)}
	for _, rt := range routes {
		if r := e.do(rt.method, path(rt.path, shopB), body, bearer(ownerA)); r.status != 404 || r.errorCode() != "not_found" {
			t.Errorf("owner A %s %s: %d %s", rt.method, rt.path, r.status, r.raw)
		}
	}
	// Shop B's membership ID through shop A's path is not found either.
	for _, p := range []string{"/disable", "/enable", "/resend-invite"} {
		if r := e.do(http.MethodPost, path("/shops/%s/employees/%s%s", shopA, bEmp, p), nil, bearer(ownerA)); r.status != 404 {
			t.Errorf("B's employee via A %s: %d %s", p, r.status, r.raw)
		}
	}
	if r := e.do(http.MethodPatch, path("/shops/%s/employees/%s", shopA, bEmp), map[string]any{"overrides": map[string]any{}}, bearer(ownerA)); r.status != 404 {
		t.Errorf("B's employee overrides via A: %d", r.status)
	}
	// Nothing changed in shop B.
	if r := e.do(http.MethodGet, path("/shops/%s/employees", shopB), nil, bearer(ownerB)); len(r.list()) != 2 || r.list()[1].(map[string]any)["status"] != "active" {
		t.Errorf("shop B staff changed: %s", r.raw)
	}
	if n := e.countAudit(audit.ActionStaffDisabled); n != 0 {
		t.Errorf("cross-shop disable audited %d times", n)
	}
}
