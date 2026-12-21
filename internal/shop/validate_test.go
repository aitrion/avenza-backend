package shop

import (
	"encoding/base64"
	"errors"
	"strings"
	"testing"

	"go.mongodb.org/mongo-driver/v2/bson"

	"github.com/mr-keshavraj/avenza-backend/internal/platform/validation"
)

func TestValidGSTIN(t *testing.T) {
	tests := map[string]bool{
		"27AAPFU0939F1ZV": true,
		"29ABCDE1234F1Z5": true,
		"27aapfu0939f1zv": false, // callers upper-case first
		"27AAPFU0939F1Z":  false, // 14 characters
		"27AAPFU0939F0ZV": false, // entity number cannot be 0
		"27AAPFU0939F1XV": false, // 14th character must be Z
		"A7AAPFU0939F1ZV": false,
		"":                false,
	}
	for in, want := range tests {
		if got := ValidGSTIN(in); got != want {
			t.Errorf("ValidGSTIN(%q) = %v, want %v", in, got, want)
		}
	}
}

func TestValidPinCode(t *testing.T) {
	tests := map[string]bool{"110001": true, "560034": true, "011000": false, "11000": false, "1100011": false, "11000a": false, "": false}
	for in, want := range tests {
		if got := ValidPinCode(in); got != want {
			t.Errorf("ValidPinCode(%q) = %v, want %v", in, got, want)
		}
	}
}

func TestSlugify(t *testing.T) {
	tests := map[string]string{
		"Sharma Kirana":                 "sharma-kirana",
		"  Sharma   Kirana  Store ":     "sharma-kirana-store",
		"Café Déjà Vu":                  "cafe-deja-vu",
		"A&B Traders":                   "a-and-b-traders",
		"Shop #42 / Main Rd.":           "shop-42-main-rd",
		"राम जनरल स्टोर":                "shop",
		"---":                           "shop",
		strings.Repeat("abcdefghij", 8): strings.Repeat("abcdefghij", 6),
	}
	for in, want := range tests {
		if got := Slugify(in); got != want {
			t.Errorf("Slugify(%q) = %q, want %q", in, got, want)
		}
	}
}

func TestSmallValidators(t *testing.T) {
	cases := []struct {
		name string
		fn   func(string) bool
		in   string
		want bool
	}{
		{"prefix", ValidInvoicePrefix, "INV", true},
		{"prefix slash dash", ValidInvoicePrefix, "SK/26-A", true},
		{"prefix too long", ValidInvoicePrefix, "ABCDEFGHIJK", false},
		{"prefix lowercase", ValidInvoicePrefix, "inv", false},
		{"prefix space", ValidInvoicePrefix, "IN V", false},
		{"prefix empty", ValidInvoicePrefix, "", false},
		{"upi", ValidUPIID, "sharma.kirana@okaxis", true},
		{"upi no handle", ValidUPIID, "sharma", false},
		{"upi digits handle", ValidUPIID, "a1@123", false},
		{"ifsc", ValidIFSC, "SBIN0001234", true},
		{"ifsc fifth not zero", ValidIFSC, "SBIN1001234", false},
		{"account 9", ValidAccountNumber, "123456789", true},
		{"account 18", ValidAccountNumber, "123456789012345678", true},
		{"account 8", ValidAccountNumber, "12345678", false},
		{"account letters", ValidAccountNumber, "12345678A", false},
		{"date", ParseDate, "2026-02-28", true},
		{"date invalid day", ParseDate, "2026-02-30", false},
		{"date format", ParseDate, "28-02-2026", false},
	}
	for _, c := range cases {
		if got := c.fn(c.in); got != c.want {
			t.Errorf("%s(%q) = %v, want %v", c.name, c.in, got, c.want)
		}
	}
	for _, r := range []int{0, 500, 1200, 1800, 2800} {
		if !ValidTaxRate(r) {
			t.Errorf("rate %d rejected", r)
		}
	}
	for _, r := range []int{300, 1000, -500, 2801} {
		if ValidTaxRate(r) {
			t.Errorf("rate %d accepted", r)
		}
	}
}

func TestResolveValidity(t *testing.T) {
	today := "2026-12-21"
	tests := []struct {
		name, from, to   string
		wantFrom, wantTo string
		wantErrField     string
	}{
		{"defaults", "", "", "2026-12-21", "2027-12-21", ""},
		{"from only", "2027-01-01", "", "2027-01-01", "2028-01-01", ""},
		{"to only", "", "2027-06-30", "2026-12-21", "2027-06-30", ""},
		{"same day", "2027-01-01", "2027-01-01", "2027-01-01", "2027-01-01", ""},
		{"to before from", "2027-01-02", "2027-01-01", "", "", "validTo"},
		{"bad from", "2027/01/01", "", "", "", "validFrom"},
		{"bad to", "", "tomorrow", "", "", "validTo"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			verr := &validation.Error{}
			from, to := resolveValidity(verr, tt.from, tt.to, today, 365)
			if tt.wantErrField != "" {
				if len(verr.Fields) == 0 || verr.Fields[0].Field != tt.wantErrField {
					t.Fatalf("errors = %v, want %s", verr.Fields, tt.wantErrField)
				}
				return
			}
			if len(verr.Fields) > 0 || from != tt.wantFrom || to != tt.wantTo {
				t.Fatalf("got %s..%s %v, want %s..%s", from, to, verr.Fields, tt.wantFrom, tt.wantTo)
			}
		})
	}
}

func TestBuildListOptions(t *testing.T) {
	today := "2026-12-21"
	if _, err := BuildListOptions(ListQuery{Sort: "password"}, today); !isField(err, "sort") {
		t.Errorf("bad sort: %v", err)
	}
	if _, err := BuildListOptions(ListQuery{Status: "deleted"}, today); !isField(err, "status") {
		t.Errorf("bad status: %v", err)
	}
	if _, err := BuildListOptions(ListQuery{Q: strings.Repeat("x", 101)}, today); !isField(err, "q") {
		t.Errorf("long q: %v", err)
	}

	o, err := BuildListOptions(ListQuery{}, today)
	if err != nil || len(o.Filter) != 0 || o.Sort[0].Key != "createdAt" || o.Sort[0].Value != -1 || o.Collate {
		t.Errorf("defaults = %+v, %v", o, err)
	}
	o, _ = BuildListOptions(ListQuery{Sort: "name"}, today)
	if !o.Collate || o.Sort[0].Key != "name" {
		t.Errorf("name sort = %+v", o)
	}
	o, _ = BuildListOptions(ListQuery{Status: "expired"}, today)
	if want := (bson.D{{Key: "validTo", Value: bson.D{{Key: "$lt", Value: today}}}}); !equalD(o.Filter, want) {
		t.Errorf("expired filter = %v", o.Filter)
	}

	// Regex metacharacters are escaped; matching is case-insensitive.
	o, _ = BuildListOptions(ListQuery{Q: "  a.b*  "}, today)
	or := o.Filter[0].Value.(bson.A)
	if len(or) != len(searchFields) {
		t.Fatalf("or clauses = %d, want %d", len(or), len(searchFields))
	}
	re := or[0].(bson.D)[0].Value.(bson.Regex)
	if re.Pattern != `a\.b\*` || re.Options != "i" {
		t.Errorf("regex = %+v", re)
	}
	// A formatted phone search also matches its digits.
	o, _ = BuildListOptions(ListQuery{Q: "98765 43210"}, today)
	if n := len(o.Filter[0].Value.(bson.A)); n != 2*len(searchFields) {
		t.Errorf("phone search clauses = %d", n)
	}
}

func isField(err error, field string) bool {
	var verr *validation.Error
	return errors.As(err, &verr) && len(verr.Fields) > 0 && verr.Fields[0].Field == field
}

func equalD(a, b bson.D) bool {
	x, _ := bson.Marshal(a)
	y, _ := bson.Marshal(b)
	return string(x) == string(y)
}

var pngBytes = append([]byte("\x89PNG\r\n\x1a\n"), make([]byte, 32)...)

func TestDecodeQR(t *testing.T) {
	b64 := func(b []byte) string { return base64.StdEncoding.EncodeToString(b) }
	jpeg := append([]byte{0xFF, 0xD8, 0xFF, 0xE0}, make([]byte, 16)...)
	webp := append([]byte("RIFF\x00\x00\x00\x00WEBPVP8 "), make([]byte, 16)...)
	tests := []struct {
		name      string
		in        QRUpload
		wantField string
		wantRule  string
	}{
		{"png", QRUpload{ContentType: "image/png", DataBase64: b64(pngBytes)}, "", ""},
		{"jpeg", QRUpload{ContentType: "image/jpeg", DataBase64: b64(jpeg)}, "", ""},
		{"webp", QRUpload{ContentType: "image/webp", DataBase64: b64(webp)}, "", ""},
		{"type mismatch", QRUpload{ContentType: "image/jpeg", DataBase64: b64(pngBytes)}, "dataBase64", "content_type"},
		{"gif not allowed", QRUpload{ContentType: "image/gif", DataBase64: b64(pngBytes)}, "contentType", "oneof"},
		{"svg not allowed", QRUpload{ContentType: "image/svg+xml", DataBase64: b64([]byte("<svg/>"))}, "contentType", "oneof"},
		{"missing type", QRUpload{DataBase64: b64(pngBytes)}, "contentType", "required"},
		{"missing data", QRUpload{ContentType: "image/png"}, "dataBase64", "required"},
		{"not base64", QRUpload{ContentType: "image/png", DataBase64: "@@@@"}, "dataBase64", "base64"},
		{"too big", QRUpload{ContentType: "image/png", DataBase64: b64(append(pngBytes, make([]byte, MaxQRImageBytes)...))}, "dataBase64", "max_size"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			_, err := decodeQR(tt.in)
			if tt.wantField == "" {
				if err != nil {
					t.Fatal(err)
				}
				return
			}
			var verr *validation.Error
			if !errors.As(err, &verr) || verr.Fields[0].Field != tt.wantField || verr.Fields[0].Rule != tt.wantRule {
				t.Fatalf("err = %v, want %s/%s", err, tt.wantField, tt.wantRule)
			}
		})
	}
	// Exactly the limit is accepted.
	exact := append(append([]byte{}, pngBytes...), make([]byte, MaxQRImageBytes-len(pngBytes))...)
	if _, err := decodeQR(QRUpload{ContentType: "image/png", DataBase64: b64(exact)}); err != nil {
		t.Errorf("300 KB image rejected: %v", err)
	}
}

func TestCheckPaymentModes(t *testing.T) {
	bank := &BankAccount{AccountName: "A", AccountNumber: "123456789", IFSC: "SBIN0001234", BankName: "SBI"}
	tests := []struct {
		name string
		p    PaymentSettings
		want []string
	}{
		{"cash only", PaymentSettings{AcceptCash: true}, nil},
		{"upi with id", PaymentSettings{AcceptUPI: true, UPIID: "a@okaxis"}, nil},
		{"upi with qr", PaymentSettings{AcceptUPI: true, HasQRImage: true}, nil},
		{"upi without details", PaymentSettings{AcceptUPI: true}, []string{"acceptUpi"}},
		{"bank with details", PaymentSettings{AcceptBankTransfer: true, Bank: bank}, nil},
		{"bank without details", PaymentSettings{AcceptBankTransfer: true}, []string{"acceptBankTransfer"}},
	}
	for _, tt := range tests {
		verr := &validation.Error{}
		checkPaymentModes(verr, tt.p)
		var got []string
		for _, f := range verr.Fields {
			got = append(got, f.Field)
		}
		if strings.Join(got, ",") != strings.Join(tt.want, ",") {
			t.Errorf("%s: fields %v, want %v", tt.name, got, tt.want)
		}
	}
}

func TestBankAccountValidation(t *testing.T) {
	verr := &validation.Error{}
	b := bankAccount(verr, BankInput{AccountName: "Sharma Kirana", AccountNumber: "1234 5678 9012", IFSC: "sbin0001234", BankName: "SBI"})
	if len(verr.Fields) != 0 || b.AccountNumber != "123456789012" || b.IFSC != "SBIN0001234" {
		t.Errorf("normalised bank = %+v, errors %v", b, verr.Fields)
	}
	verr = &validation.Error{}
	bankAccount(verr, BankInput{AccountNumber: "12", IFSC: "X"})
	if len(verr.Fields) != 4 {
		t.Errorf("errors = %v, want accountName, bankName, accountNumber, ifsc", verr.Fields)
	}
}

func TestChangedFieldsNeverIncludesValues(t *testing.T) {
	a := Shop{Name: "A"}
	b := clone(a)
	b.Name = "B"
	b.Settings.Payment.Bank = &BankAccount{AccountNumber: "123456789012"}
	got := changedFields(a, b)
	if strings.Join(got, ",") != "name,payment.bank" {
		t.Errorf("changed = %v", got)
	}
	if last4("123456789012") != "9012" {
		t.Error("last4")
	}
}
