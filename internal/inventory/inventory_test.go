package inventory

import (
	"errors"
	"testing"
	"time"

	"go.mongodb.org/mongo-driver/v2/bson"

	"github.com/mr-keshavraj/avenza-backend/internal/platform/validation"
)

func i64(v int64) *int64 { return &v }

func fieldsOf(err error) []string {
	var verr *validation.Error
	if !errors.As(err, &verr) {
		return nil
	}
	out := make([]string, 0, len(verr.Fields))
	for _, f := range verr.Fields {
		out = append(out, f.Field+":"+f.Rule)
	}
	return out
}

func TestValidateAdjust(t *testing.T) {
	tests := []struct {
		name     string
		in       AdjustInput
		wantKind Kind
		wantErr  []string
	}{
		{"damage removes stock", AdjustInput{Reason: "damage", Delta: i64(-2)}, KindAdjustDamage, nil},
		{"expiry removes stock", AdjustInput{Reason: "expiry", Delta: i64(-1)}, KindAdjustExpiry, nil},
		{"other may add", AdjustInput{Reason: "other", Delta: i64(5)}, KindAdjustOther, nil},
		{"other may remove", AdjustInput{Reason: "other", Delta: i64(-5)}, KindAdjustOther, nil},
		{"count uses countedQuantity", AdjustInput{Reason: "count", CountedQuantity: i64(0)}, KindAdjustCount, nil},
		{"missing reason", AdjustInput{Delta: i64(1)}, "", []string{"reason:required"}},
		{"unknown reason", AdjustInput{Reason: "theft", Delta: i64(-1)}, "", []string{"reason:oneof"}},
		{"both delta and count", AdjustInput{Reason: "other", Delta: i64(1), CountedQuantity: i64(3)}, "", []string{"countedQuantity:excluded_with"}},
		{"count without countedQuantity", AdjustInput{Reason: "count"}, "", []string{"countedQuantity:required"}},
		{"count with delta", AdjustInput{Reason: "count", Delta: i64(2)}, "", []string{"delta:excluded"}},
		{"damage with countedQuantity", AdjustInput{Reason: "damage", CountedQuantity: i64(2)}, "", []string{"countedQuantity:excluded"}},
		{"other without delta", AdjustInput{Reason: "other"}, "", []string{"delta:required"}},
		{"zero delta", AdjustInput{Reason: "other", Delta: i64(0)}, "", []string{"delta:ne"}},
		{"damage cannot add", AdjustInput{Reason: "damage", Delta: i64(3)}, "", []string{"delta:negative"}},
		{"negative count", AdjustInput{Reason: "count", CountedQuantity: i64(-1)}, "", []string{"countedQuantity:gte"}},
		{"huge delta", AdjustInput{Reason: "other", Delta: i64(MaxQuantity + 1)}, "", []string{"delta:range"}},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			kind, _, err := ValidateAdjust(tt.in)
			got := fieldsOf(err)
			if len(tt.wantErr) == 0 {
				if err != nil {
					t.Fatalf("unexpected error %v", err)
				}
				if kind != tt.wantKind {
					t.Errorf("kind = %q, want %q", kind, tt.wantKind)
				}
				return
			}
			if len(got) != len(tt.wantErr) {
				t.Fatalf("errors = %v, want %v", got, tt.wantErr)
			}
			for i := range got {
				if got[i] != tt.wantErr[i] {
					t.Errorf("errors = %v, want %v", got, tt.wantErr)
				}
			}
		})
	}
}

func TestCountDelta(t *testing.T) {
	tests := []struct{ counted, available, want int64 }{
		{10, 7, 3}, {0, 7, -7}, {7, 7, 0}, {5, 0, 5},
	}
	for _, tt := range tests {
		if got := CountDelta(tt.counted, tt.available); got != tt.want {
			t.Errorf("CountDelta(%d, %d) = %d, want %d", tt.counted, tt.available, got, tt.want)
		}
	}
}

func TestLevelStates(t *testing.T) {
	tests := []struct {
		name        string
		l           Level
		low, out    bool
		state       string
		description string
	}{
		{"out", Level{Available: 0, LowStockThreshold: 5}, false, true, StateOut, ""},
		{"out with reserved", Level{Available: 0, Reserved: 4, LowStockThreshold: 5}, false, true, StateOut, ""},
		{"low at threshold", Level{Available: 5, LowStockThreshold: 5}, true, false, StateLow, ""},
		{"low below threshold", Level{Available: 1, LowStockThreshold: 5}, true, false, StateLow, ""},
		{"ok above threshold", Level{Available: 6, LowStockThreshold: 5}, false, false, StateOK, ""},
		{"zero threshold never low", Level{Available: 1, LowStockThreshold: 0}, false, false, StateOK, ""},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			if tt.l.IsLow() != tt.low || tt.l.IsOut() != tt.out || tt.l.State() != tt.state {
				t.Errorf("%+v: low=%v out=%v state=%s", tt.l, tt.l.IsLow(), tt.l.IsOut(), tt.l.State())
			}
		})
	}
}

func TestKindDeltas(t *testing.T) {
	tests := []struct {
		kind   Kind
		da, dr int64
		ok     bool
	}{
		{KindSale, -3, 0, true},
		{KindSaleReversal, 3, 0, true},
		{KindReturn, 3, 0, true},
		{KindOrderReserve, -3, 3, true},
		{KindOrderRelease, 3, -3, true},
		{KindOrderFulfil, 0, -3, true},
		{KindOpening, 0, 0, false},
		{KindStockIn, 0, 0, false},
		{KindAdjustCount, 0, 0, false},
	}
	for _, tt := range tests {
		da, dr, ok := tt.kind.Deltas(3)
		if da != tt.da || dr != tt.dr || ok != tt.ok {
			t.Errorf("%s.Deltas(3) = %d, %d, %v", tt.kind, da, dr, ok)
		}
	}
	for _, k := range AllKinds {
		if !k.Valid() {
			t.Errorf("%s not valid", k)
		}
	}
	if Kind("sold").Valid() {
		t.Error("unknown kind is valid")
	}
}

func TestStockErrorUnwraps(t *testing.T) {
	var err error = &StockError{Err: ErrInsufficientStock, ProductID: bson.NewObjectID(), Available: 2, Requested: 3}
	if !errors.Is(err, ErrInsufficientStock) || errors.Is(err, ErrInsufficientReserved) {
		t.Fatal("StockError does not unwrap to its cause")
	}
	var se *StockError
	if !errors.As(err, &se) || se.Available != 2 {
		t.Fatal("errors.As failed")
	}
}

func TestValidateLines(t *testing.T) {
	pid := bson.NewObjectID()
	if err := validateLines([]Line{{ProductID: pid, Quantity: 1}}); err != nil {
		t.Fatalf("valid line: %v", err)
	}
	got := fieldsOf(validateLines([]Line{{ProductID: pid, Quantity: 0}, {Quantity: 1}}))
	want := []string{"items[0].quantity:range", "items[1].productId:required"}
	if len(got) != 2 || got[0] != want[0] || got[1] != want[1] {
		t.Errorf("errors = %v, want %v", got, want)
	}
	if got := fieldsOf(validateLines(nil)); len(got) != 1 || got[0] != "items:required" {
		t.Errorf("empty lines: %v", got)
	}
}

func TestBuildMovementFilter(t *testing.T) {
	shopID := bson.NewObjectID()
	f, err := buildMovementFilter(shopID, MovementQuery{From: "2026-04-01", To: "2026-04-30", Type: "sale"})
	if err != nil {
		t.Fatal(err)
	}
	// 2026-04-01 00:00 IST is 2026-03-31 18:30 UTC; "to" is exclusive at the next midnight.
	if !f.From.Equal(time.Date(2026, 3, 31, 18, 30, 0, 0, time.UTC)) || !f.To.Equal(time.Date(2026, 4, 30, 18, 30, 0, 0, time.UTC)) {
		t.Errorf("range = %v .. %v", f.From, f.To)
	}
	if f.ShopID != shopID || f.Type != KindSale {
		t.Error("shop or type not set")
	}
	_, err = buildMovementFilter(shopID, MovementQuery{ProductID: "nope", Type: "sold", From: "2026-13-01", To: "x"})
	if got := fieldsOf(err); len(got) != 4 {
		t.Errorf("errors = %v", got)
	}
	_, err = buildMovementFilter(shopID, MovementQuery{From: "2026-05-02", To: "2026-05-01"})
	if got := fieldsOf(err); len(got) != 1 || got[0] != "to:gtefield" {
		t.Errorf("reversed range: %v", got)
	}
}

func TestToViewNullables(t *testing.T) {
	id := bson.NewObjectID()
	v := ToView(Movement{ID: id, ProductID: id, Type: KindStockIn, Source: Source{Type: SourceStockIn}})
	if v.Source.ID != nil || v.Source.Label != nil || v.Reason != nil || v.Note != nil || v.ActorName != nil {
		t.Errorf("empty fields must be null: %+v", v)
	}
	v = ToView(Movement{Source: Source{Type: SourceBill, ID: &id, Label: "INV/1"}, Actor: &MovementActor{Name: "Asha"}})
	if v.Source.ID == nil || *v.Source.ID != id.Hex() || *v.Source.Label != "INV/1" || *v.ActorName != "Asha" {
		t.Errorf("view = %+v", v)
	}
}
