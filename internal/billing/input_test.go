package billing

import (
	"errors"
	"slices"
	"strings"
	"testing"

	"github.com/mr-keshavraj/avenza-backend/internal/platform/validation"
)

func i64(v int64) *int64 { return &v }

func validInput() CreateInput {
	return CreateInput{
		Items:   []ItemInput{{ProductID: "6560f1e2a1b2c3d4e5f60718", Quantity: 1}},
		Payment: &PaymentInput{Method: MethodCash, PaidPaise: i64(0)},
	}
}

func fields(err error) []string {
	var verr *validation.Error
	if !errors.As(err, &verr) {
		return nil
	}
	out := make([]string, 0, len(verr.Fields))
	for _, f := range verr.Fields {
		out = append(out, f.Field)
	}
	return out
}

func TestParse(t *testing.T) {
	tests := []struct {
		name   string
		mutate func(*CreateInput)
		want   []string // field errors; nil = valid
	}{
		{"valid", func(*CreateInput) {}, nil},
		{"no items", func(in *CreateInput) { in.Items = nil }, []string{"items"}},
		{"bad product and quantity", func(in *CreateInput) {
			in.Items = []ItemInput{{ProductID: "x", Quantity: 0, FreeQuantity: -1, UnitPricePaise: i64(-5)}}
		}, []string{"items[0].productId", "items[0].quantity", "items[0].freeQuantity", "items[0].unitPricePaise"}},
		{"duplicate product", func(in *CreateInput) { in.Items = append(in.Items, in.Items[0]) }, []string{"items[1].productId"}},
		{"missing payment", func(in *CreateInput) { in.Payment = nil }, []string{"payment"}},
		{"bad payment", func(in *CreateInput) { in.Payment = &PaymentInput{Method: "cheque"} }, []string{"payment.method", "payment.paidPaise"}},
		{"negative paid", func(in *CreateInput) { in.Payment.PaidPaise = i64(-1) }, []string{"payment.paidPaise"}},
		{"bad discount", func(in *CreateInput) { in.Discount = &DiscountInput{Type: "percent", Value: 10001} }, []string{"discount.value"}},
		{"unknown discount type", func(in *CreateInput) { in.Discount = &DiscountInput{Type: "flat", Value: 1} }, []string{"discount.type"}},
		{"walk-in without name", func(in *CreateInput) { in.Customer = &CustomerInput{Phone: "9876543210"} }, []string{"customer.name"}},
		{"walk-in bad phone and gstin", func(in *CreateInput) {
			in.Customer = &CustomerInput{Name: "Asha", Phone: "123", GSTIN: "nope"}
		}, []string{"customer.phone", "customer.gstin"}},
		{"bad customer id", func(in *CreateInput) { in.Customer = &CustomerInput{ShopCustomerID: "zz"} }, []string{"customer.shopCustomerId"}},
		{"long notes", func(in *CreateInput) { in.Notes = strings.Repeat("n", 501) }, []string{"notes"}},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			in := validInput()
			tt.mutate(&in)
			_, err := parse(in)
			got := fields(err)
			if tt.want == nil {
				if err != nil {
					t.Fatalf("unexpected error %v", err)
				}
				return
			}
			if strings.Join(got, ",") != strings.Join(tt.want, ",") {
				t.Errorf("fields = %v, want %v", got, tt.want)
			}
		})
	}
}

func TestParseNormalisesWalkInPhoneAndZeroDiscount(t *testing.T) {
	in := validInput()
	in.Customer = &CustomerInput{Name: "  Asha   Rao ", Phone: "098765 43210", GSTIN: "27aapfu0939f1zv"}
	in.Discount = &DiscountInput{Type: DiscountAmount, Value: 0}
	p, err := parse(in)
	if err != nil {
		t.Fatal(err)
	}
	if p.customer.name != "Asha Rao" || p.customer.phone != "+919876543210" || p.customer.gstin != "27AAPFU0939F1ZV" {
		t.Errorf("customer = %+v", p.customer)
	}
	if p.discount != nil {
		t.Errorf("a zero discount should be no discount, got %+v", p.discount)
	}
}

func TestCheckKey(t *testing.T) {
	if _, err := CheckKey(""); err == nil {
		t.Error("empty key accepted")
	}
	if _, err := CheckKey(strings.Repeat("k", 129)); err == nil {
		t.Error("long key accepted")
	}
	if _, err := CheckKey("has space"); err == nil {
		t.Error("key with a space accepted")
	}
	if k, err := CheckKey(" 3f8a2c9e-6b1d-4f7a-9c2e-1d5b7a9e0c42 "); err != nil || k != "3f8a2c9e-6b1d-4f7a-9c2e-1d5b7a9e0c42" {
		t.Errorf("uuid key: %q %v", k, err)
	}
}

func TestRequestHash(t *testing.T) {
	a, b := validInput(), validInput()
	if RequestHash(a) != RequestHash(b) {
		t.Error("equal requests hash differently")
	}
	b.Items[0].Quantity = 2
	if RequestHash(a) == RequestHash(b) {
		t.Error("different requests hash the same")
	}
	c := validInput()
	c.Items[0].FreeQuantity = 0 // omitted and zero are the same request
	if RequestHash(a) != RequestHash(c) {
		t.Error("explicit zero free quantity changed the hash")
	}
}

func TestPaymentStatuses(t *testing.T) {
	cases := []struct {
		raw     string
		want    []string
		wantErr bool
	}{
		{raw: "", want: nil},
		{raw: "  ", want: nil},
		{raw: "paid", want: []string{"paid"}},
		{raw: "pending,partial", want: []string{"pending", "partial"}},
		{raw: " pending , partial ,pending", want: []string{"pending", "partial"}},
		{raw: "pending,open", wantErr: true},
		{raw: "pending,", wantErr: true},
		{raw: "PAID", wantErr: true},
	}
	for _, tc := range cases {
		t.Run(tc.raw, func(t *testing.T) {
			verr := &validation.Error{}
			got := paymentStatuses(verr, tc.raw)
			if (verr.OrNil() != nil) != tc.wantErr {
				t.Fatalf("error = %v, wantErr %v", verr.OrNil(), tc.wantErr)
			}
			if !tc.wantErr && !slices.Equal(got, tc.want) {
				t.Errorf("got %v, want %v", got, tc.want)
			}
		})
	}
}
