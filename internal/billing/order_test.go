package billing

import "testing"

func TestOrderPaid(t *testing.T) {
	p := func(v int64) *int64 { return &v }
	tests := []struct {
		name              string
		paid              *int64
		grand, orderTotal int64
		want              int64
		wantErr           bool
	}{
		{"nil means fully paid", nil, 28600, 28600, 28600, false},
		{"partial", p(20000), 28600, 28600, 20000, false},
		{"zero", p(0), 28600, 28600, 0, false},
		{"order total settles a rounded-up bill", p(28550), 28600, 28550, 28600, false},
		{"bill total settles when the order total is higher", p(28500), 28500, 28550, 28500, false},
		{"up to the larger total", p(28550), 28500, 28550, 28500, false},
		{"above both totals", p(28601), 28600, 28550, 0, true},
		{"negative", p(-1), 28600, 28600, 0, true},
	}
	for _, tt := range tests {
		got, err := orderPaid(tt.paid, tt.grand, tt.orderTotal)
		if (err != nil) != tt.wantErr || (!tt.wantErr && got != tt.want) {
			t.Errorf("%s: got %d, %v", tt.name, got, err)
		}
	}
}

func TestOrderIdempotencyKey(t *testing.T) {
	if k := OrderIdempotencyKey([12]byte{0xab}); k != "order:ab0000000000000000000000" {
		t.Errorf("key = %q", k)
	}
}
