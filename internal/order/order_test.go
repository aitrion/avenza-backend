package order

import (
	"errors"
	"slices"
	"testing"
	"time"

	"go.mongodb.org/mongo-driver/v2/bson"

	"github.com/mr-keshavraj/avenza-backend/internal/platform/validation"
)

func TestPrice(t *testing.T) {
	lines := []PriceLine{{Quantity: 2, UnitPricePaise: 11800, TaxRateBps: 1800}, {Quantity: 1, UnitPricePaise: 5000, TaxRateBps: 500}}
	tests := []struct {
		name                 string
		gst, inclusive       bool
		subtotal, tax, grand int64
		firstTotal           int64
	}{
		{"GST, prices include tax", true, true, 28600, 3600 + 238, 28600, 23600},
		{"GST, tax added on top", true, false, 28600, 4248 + 250, 28600 + 4248 + 250, 27848},
		{"not GST registered", false, true, 28600, 0, 28600, 23600},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			priced, tot := Price(lines, tt.gst, tt.inclusive)
			if tot.SubtotalPaise != tt.subtotal || tot.TaxPaise != tt.tax || tot.GrandTotalPaise != tt.grand {
				t.Errorf("totals = %+v", tot)
			}
			if priced[0].TotalPaise != tt.firstTotal || priced[0].TaxablePaise+priced[0].TaxPaise != priced[0].TotalPaise {
				t.Errorf("line 0 = %+v", priced[0])
			}
			var sum int64
			for _, p := range priced {
				sum += p.TotalPaise
			}
			if sum != tot.GrandTotalPaise {
				t.Errorf("lines sum %d != grand %d (no round-off on orders)", sum, tot.GrandTotalPaise)
			}
		})
	}
}

func TestStateMachine(t *testing.T) {
	allowed := map[[2]Status]bool{
		{StatusPlaced, StatusAccepted}: true, {StatusPlaced, StatusRejected}: true, {StatusPlaced, StatusCancelled}: true, {StatusPlaced, StatusExpired}: true,
		{StatusAccepted, StatusPreparing}: true, {StatusAccepted, StatusCancelled}: true,
		{StatusPreparing, StatusReady}: true, {StatusPreparing, StatusCancelled}: true,
		{StatusReady, StatusCompleted}: true, {StatusReady, StatusCancelled}: true,
	}
	for _, from := range AllStatuses {
		for _, to := range AllStatuses {
			if got := CanTransition(from, to); got != allowed[[2]Status{from, to}] {
				t.Errorf("CanTransition(%s, %s) = %v", from, to, got)
			}
		}
	}
	for _, s := range []Status{StatusCompleted, StatusRejected, StatusCancelled, StatusExpired} {
		if !Terminal(s) {
			t.Errorf("%s should be terminal", s)
		}
	}
	for _, s := range OpenStatuses {
		if Terminal(s) {
			t.Errorf("%s should be open", s)
		}
	}
	if !releasesStock(StatusRejected) || !releasesStock(StatusCancelled) || !releasesStock(StatusExpired) || releasesStock(StatusCompleted) {
		t.Error("releasesStock")
	}
}

func TestSourcesFor(t *testing.T) {
	tests := []struct {
		to   Status
		who  actorKind
		want []Status
	}{
		{StatusAccepted, byShop, []Status{StatusPlaced}},
		{StatusAccepted, byCustomer, nil},
		{StatusPreparing, byShop, []Status{StatusAccepted}},
		{StatusReady, byShop, []Status{StatusPreparing}},
		{StatusCompleted, byShop, []Status{StatusReady}},
		{StatusRejected, byShop, []Status{StatusPlaced}},
		{StatusRejected, byCustomer, nil},
		{StatusCancelled, byCustomer, []Status{StatusPlaced}},
		{StatusCancelled, byShop, []Status{StatusAccepted, StatusPreparing, StatusReady}},
		{StatusExpired, bySweeper, []Status{StatusPlaced}},
		{StatusExpired, byShop, nil},
		{StatusExpired, byCustomer, nil},
		{StatusCancelled, bySweeper, nil},
	}
	for _, tt := range tests {
		if got := sourcesFor(tt.to, tt.who); !slices.Equal(got, tt.want) {
			t.Errorf("sourcesFor(%s, %d) = %v, want %v", tt.to, tt.who, got, tt.want)
		}
	}
}

func TestDefaultConfirmMethod(t *testing.T) {
	for mode, want := range map[string]string{"upi": "upi", "bank_transfer": "other", "cash": "cash"} {
		if got := DefaultConfirmMethod(mode); got != want {
			t.Errorf("%s -> %s", mode, got)
		}
	}
}

func fields(err error) []string {
	var verr *validation.Error
	if !errors.As(err, &verr) {
		return nil
	}
	var out []string
	for _, f := range verr.Fields {
		out = append(out, f.Field)
	}
	return out
}

func TestCompletionPayment(t *testing.T) {
	p := func(v int64) *int64 { return &v }
	paidUPI := Order{Payment: Payment{Mode: "upi", Status: PaymentPaid, Method: "upi"}}
	if m, amt, err := completionPayment(paidUPI, CompleteInput{PaymentMethod: "cash", PaidPaise: p(1)}); err != nil || m != "upi" || amt != nil {
		t.Errorf("paid order: %q %v %v", m, amt, err)
	}
	paidBank := Order{Payment: Payment{Mode: "bank_transfer", Status: PaymentPaid}}
	if m, _, err := completionPayment(paidBank, CompleteInput{}); err != nil || m != "other" {
		t.Errorf("paid bank order without method: %q %v", m, err)
	}
	pending := Order{Payment: Payment{Mode: "cash", Status: PaymentPending}}
	if _, _, err := completionPayment(pending, CompleteInput{}); !slices.Equal(fields(err), []string{"paymentMethod", "paidPaise"}) {
		t.Errorf("pending without payment: %v", err)
	}
	if _, _, err := completionPayment(pending, CompleteInput{PaymentMethod: "cheque", PaidPaise: p(-1)}); !slices.Equal(fields(err), []string{"paymentMethod", "paidPaise"}) {
		t.Errorf("bad payment: %v", err)
	}
	if m, amt, err := completionPayment(pending, CompleteInput{PaymentMethod: "card", PaidPaise: p(500)}); err != nil || m != "card" || *amt != 500 {
		t.Errorf("pending with payment: %q %v %v", m, amt, err)
	}
}

func TestParsePlace(t *testing.T) {
	shopID, pid := bson.NewObjectID().Hex(), bson.NewObjectID().Hex()
	valid := func() PlaceInput {
		return PlaceInput{ShopID: shopID, Fulfilment: "pickup", Items: []ItemInput{{ProductID: pid, Quantity: 2}}, Payment: &PaymentInput{Mode: "upi", Reference: " UTR1 "}}
	}
	p, err := parsePlace(valid())
	if err != nil || p.reference != "UTR1" || p.mode != "upi" || len(p.items) != 1 || p.items[0].quantity != 2 {
		t.Fatalf("valid: %+v %v", p, err)
	}
	tests := []struct {
		name   string
		mutate func(*PlaceInput)
		want   []string
	}{
		{"missing all", func(in *PlaceInput) { *in = PlaceInput{} }, []string{"shopId", "fulfilment", "items", "payment"}},
		{"bad mode", func(in *PlaceInput) { in.Payment = &PaymentInput{Mode: "card"} }, []string{"payment.mode"}},
		{"reference with cash", func(in *PlaceInput) { in.Payment.Mode = "cash" }, []string{"payment.reference"}},
		{"long reference", func(in *PlaceInput) { in.Payment.Reference = string(make([]byte, 65)) }, []string{"payment.reference"}},
		{"delivery without address", func(in *PlaceInput) { in.Fulfilment = "delivery" }, []string{"deliveryAddress"}},
		{"duplicate product", func(in *PlaceInput) { in.Items = append(in.Items, ItemInput{ProductID: pid, Quantity: 1}) }, []string{"items[1].productId"}},
		{"quantity bounds", func(in *PlaceInput) {
			in.Items = []ItemInput{{ProductID: pid, Quantity: 0}, {ProductID: bson.NewObjectID().Hex(), Quantity: MaxLineQuantity + 1}}
		}, []string{"items[0].quantity", "items[1].quantity"}},
		{"bad product id", func(in *PlaceInput) { in.Items = []ItemInput{{ProductID: "x", Quantity: 1}} }, []string{"items[0].productId"}},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			in := valid()
			tt.mutate(&in)
			_, err := parsePlace(in)
			got := fields(err)
			for _, w := range tt.want {
				if !slices.Contains(got, w) {
					t.Errorf("fields %v missing %s", got, w)
				}
			}
		})
	}
	in := valid()
	in.DeliveryAddress = "ignored for pickup"
	if p, err := parsePlace(in); err != nil || p.address != "" {
		t.Errorf("pickup address kept: %+v %v", p, err)
	}
}

func TestRequestHashAndNumber(t *testing.T) {
	a := PlaceInput{ShopID: "a", Items: []ItemInput{{ProductID: "p", Quantity: 1}}}
	b := PlaceInput{ShopID: "a", Items: []ItemInput{{ProductID: "p", Quantity: 2}}}
	a2 := PlaceInput{ShopID: "a", Items: []ItemInput{{ProductID: "p", Quantity: 1}}}
	if RequestHash(a) == RequestHash(b) || RequestHash(a) != RequestHash(a2) {
		t.Error("RequestHash")
	}
	if Number(1) != "ORD-000001" || Number(123456) != "ORD-123456" {
		t.Errorf("Number: %s %s", Number(1), Number(123456))
	}
}

func TestViews(t *testing.T) {
	preview := ToView(Order{ShopID: bson.NewObjectID(), Payment: Payment{Mode: "cash", Status: PaymentPending}, CreatedAt: time.Now()})
	if preview.ID != nil || preview.OrderNumber != nil || preview.Status != nil || preview.ReservationExpiresAt != nil || preview.BillID != nil ||
		preview.Items == nil || preview.StatusHistory == nil || preview.Payment.Reference != nil {
		t.Errorf("preview view: %+v", preview)
	}
	billID := bson.NewObjectID()
	v := ToView(Order{
		ID: bson.NewObjectID(), OrderNumber: "ORD-000007", Status: StatusCompleted, BillID: &billID,
		Payment:       Payment{Mode: "upi", Status: PaymentPaid, ConfirmedBy: &Actor{Name: "Owner"}},
		StatusHistory: []HistoryEntry{{Status: StatusPlaced}},
	})
	if *v.OrderNumber != "ORD-000007" || *v.Status != "completed" || *v.BillID != billID.Hex() || *v.Payment.ConfirmedByName != "Owner" ||
		v.StatusHistory[0].ByName != nil {
		t.Errorf("view: %+v", v)
	}
	c := ToCounts(map[Status]int64{StatusPlaced: 2, StatusExpired: 1})
	if c.Placed != 2 || c.Expired != 1 || c.Accepted != 0 {
		t.Errorf("counts: %+v", c)
	}
}
