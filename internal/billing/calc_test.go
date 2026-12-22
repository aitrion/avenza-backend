package billing

import (
	"errors"
	"reflect"
	"testing"
	"time"
)

func line(price, qty int64, rate int) CalcLine {
	return CalcLine{Quantity: qty, UnitPricePaise: price, TaxRateBps: rate}
}

func TestCalculate(t *testing.T) {
	tests := []struct {
		name       string
		in         CalcInput
		wantLines  []LineResult
		wantTotals Totals
		wantRows   []TaxRow
	}{
		{
			name: "exclusive tax added to the price",
			in:   CalcInput{Lines: []CalcLine{line(10000, 2, 1800)}, GSTRegistered: true},
			wantLines: []LineResult{
				{AmountPaise: 20000, TaxablePaise: 20000, TaxPaise: 3600, CGSTPaise: 1800, SGSTPaise: 1800, TotalPaise: 23600},
			},
			wantTotals: Totals{SubtotalPaise: 20000, TaxablePaise: 20000, TaxPaise: 3600, CGSTPaise: 1800, SGSTPaise: 1800, GrandTotalPaise: 23600},
			wantRows:   []TaxRow{{RateBps: 1800, TaxablePaise: 20000, CGSTPaise: 1800, SGSTPaise: 1800, TaxPaise: 3600}},
		},
		{
			name: "inclusive tax backed out exactly",
			in:   CalcInput{Lines: []CalcLine{line(11800, 1, 1800)}, GSTRegistered: true, PricesIncludeTax: true},
			wantLines: []LineResult{
				{AmountPaise: 11800, TaxablePaise: 10000, TaxPaise: 1800, CGSTPaise: 900, SGSTPaise: 900, TotalPaise: 11800},
			},
			wantTotals: Totals{SubtotalPaise: 11800, TaxablePaise: 10000, TaxPaise: 1800, CGSTPaise: 900, SGSTPaise: 900, GrandTotalPaise: 11800},
			wantRows:   []TaxRow{{RateBps: 1800, TaxablePaise: 10000, CGSTPaise: 900, SGSTPaise: 900, TaxPaise: 1800}},
		},
		{
			name: "inclusive tax with rounding and odd paise to CGST",
			// taxable = round(10000 x 10000 / 11200) = round(8928.57) = 8929; tax 1071 = 536 + 535.
			in: CalcInput{Lines: []CalcLine{line(10000, 1, 1200)}, GSTRegistered: true, PricesIncludeTax: true},
			wantLines: []LineResult{
				{AmountPaise: 10000, TaxablePaise: 8929, TaxPaise: 1071, CGSTPaise: 536, SGSTPaise: 535, TotalPaise: 10000},
			},
			wantTotals: Totals{SubtotalPaise: 10000, TaxablePaise: 8929, TaxPaise: 1071, CGSTPaise: 536, SGSTPaise: 535, GrandTotalPaise: 10000},
			wantRows:   []TaxRow{{RateBps: 1200, TaxablePaise: 8929, CGSTPaise: 536, SGSTPaise: 535, TaxPaise: 1071}},
		},
		{
			name: "mixed rates exclusive, round-off up at exactly 50 paise",
			in: CalcInput{
				Lines:         []CalcLine{line(10000, 1, 500), line(5000, 3, 1800), line(2550, 1, 0)},
				GSTRegistered: true,
			},
			wantLines: []LineResult{
				{AmountPaise: 10000, TaxablePaise: 10000, TaxPaise: 500, CGSTPaise: 250, SGSTPaise: 250, TotalPaise: 10500},
				{AmountPaise: 15000, TaxablePaise: 15000, TaxPaise: 2700, CGSTPaise: 1350, SGSTPaise: 1350, TotalPaise: 17700},
				{AmountPaise: 2550, TaxablePaise: 2550, TotalPaise: 2550},
			},
			wantTotals: Totals{
				SubtotalPaise: 27550, TaxablePaise: 27550, TaxPaise: 3200, CGSTPaise: 1600, SGSTPaise: 1600,
				RoundOffPaise: 50, GrandTotalPaise: 30800,
			},
			wantRows: []TaxRow{
				{RateBps: 0, TaxablePaise: 2550},
				{RateBps: 500, TaxablePaise: 10000, CGSTPaise: 250, SGSTPaise: 250, TaxPaise: 500},
				{RateBps: 1800, TaxablePaise: 15000, CGSTPaise: 1350, SGSTPaise: 1350, TaxPaise: 2700},
			},
		},
		{
			name: "proportional amount discount, remainder on the largest line",
			// 100 x 1000/6000 = 16.67 -> 16; x 2000/6000 = 33.3 -> 33; x 3000/6000 = 50; remainder 1 -> largest.
			in: CalcInput{
				Lines:    []CalcLine{line(1000, 1, 0), line(2000, 1, 0), line(3000, 1, 0)},
				Discount: &Discount{Type: DiscountAmount, Value: 100},
			},
			wantLines: []LineResult{
				{AmountPaise: 1000, DiscountPaise: 16, TaxablePaise: 984, TotalPaise: 984},
				{AmountPaise: 2000, DiscountPaise: 33, TaxablePaise: 1967, TotalPaise: 1967},
				{AmountPaise: 3000, DiscountPaise: 51, TaxablePaise: 2949, TotalPaise: 2949},
			},
			wantTotals: Totals{SubtotalPaise: 6000, DiscountPaise: 100, TaxablePaise: 5900, GrandTotalPaise: 5900},
			wantRows:   []TaxRow{},
		},
		{
			name: "percent discount in basis points, round-off up",
			// 33333 x 12.5% = 4166.625 -> 4167; 29166 -> 29200 (+34).
			in: CalcInput{Lines: []CalcLine{line(33333, 1, 0)}, Discount: &Discount{Type: DiscountPercent, Value: 1250}},
			wantLines: []LineResult{
				{AmountPaise: 33333, DiscountPaise: 4167, TaxablePaise: 29166, TotalPaise: 29166},
			},
			wantTotals: Totals{SubtotalPaise: 33333, DiscountPaise: 4167, TaxablePaise: 29166, RoundOffPaise: 34, GrandTotalPaise: 29200},
			wantRows:   []TaxRow{},
		},
		{
			name: "discount before inclusive tax, round-off down",
			// 10% of 11800 = 1180; 10620 incl. 18% -> taxable 9000, tax 1620; 10620 -> 10600 (-20).
			in: CalcInput{
				Lines: []CalcLine{line(11800, 1, 1800)}, Discount: &Discount{Type: DiscountPercent, Value: 1000},
				GSTRegistered: true, PricesIncludeTax: true,
			},
			wantLines: []LineResult{
				{AmountPaise: 11800, DiscountPaise: 1180, TaxablePaise: 9000, TaxPaise: 1620, CGSTPaise: 810, SGSTPaise: 810, TotalPaise: 10620},
			},
			wantTotals: Totals{
				SubtotalPaise: 11800, DiscountPaise: 1180, TaxablePaise: 9000, TaxPaise: 1620, CGSTPaise: 810, SGSTPaise: 810,
				RoundOffPaise: -20, GrandTotalPaise: 10600,
			},
			wantRows: []TaxRow{{RateBps: 1800, TaxablePaise: 9000, CGSTPaise: 810, SGSTPaise: 810, TaxPaise: 1620}},
		},
		{
			name: "free quantity is not charged",
			in:   CalcInput{Lines: []CalcLine{{Quantity: 2, FreeQuantity: 1, UnitPricePaise: 5000}}},
			wantLines: []LineResult{
				{AmountPaise: 10000, TaxablePaise: 10000, TotalPaise: 10000},
			},
			wantTotals: Totals{SubtotalPaise: 10000, TaxablePaise: 10000, GrandTotalPaise: 10000},
			wantRows:   []TaxRow{},
		},
		{
			name:       "round-off down by 49 paise",
			in:         CalcInput{Lines: []CalcLine{line(12349, 1, 0)}},
			wantLines:  []LineResult{{AmountPaise: 12349, TaxablePaise: 12349, TotalPaise: 12349}},
			wantTotals: Totals{SubtotalPaise: 12349, TaxablePaise: 12349, RoundOffPaise: -49, GrandTotalPaise: 12300},
			wantRows:   []TaxRow{},
		},
		{
			name:       "round-off up by 50 paise",
			in:         CalcInput{Lines: []CalcLine{line(12350, 1, 0)}},
			wantLines:  []LineResult{{AmountPaise: 12350, TaxablePaise: 12350, TotalPaise: 12350}},
			wantTotals: Totals{SubtotalPaise: 12350, TaxablePaise: 12350, RoundOffPaise: 50, GrandTotalPaise: 12400},
			wantRows:   []TaxRow{},
		},
		{
			name:       "not GST-registered: no tax and no breakdown",
			in:         CalcInput{Lines: []CalcLine{line(10000, 1, 1800)}, PricesIncludeTax: true},
			wantLines:  []LineResult{{AmountPaise: 10000, TaxablePaise: 10000, TotalPaise: 10000}},
			wantTotals: Totals{SubtotalPaise: 10000, TaxablePaise: 10000, GrandTotalPaise: 10000},
			wantRows:   []TaxRow{},
		},
		{
			name: "exclusive odd tax paisa goes to CGST",
			// 105 x 5% = 5.25 -> 5 = 3 + 2; total 110 -> rounds to 100 (-10).
			in:         CalcInput{Lines: []CalcLine{line(105, 1, 500)}, GSTRegistered: true},
			wantLines:  []LineResult{{AmountPaise: 105, TaxablePaise: 105, TaxPaise: 5, CGSTPaise: 3, SGSTPaise: 2, TotalPaise: 110}},
			wantTotals: Totals{SubtotalPaise: 105, TaxablePaise: 105, TaxPaise: 5, CGSTPaise: 3, SGSTPaise: 2, RoundOffPaise: -10, GrandTotalPaise: 100},
			wantRows:   []TaxRow{{RateBps: 500, TaxablePaise: 105, CGSTPaise: 3, SGSTPaise: 2, TaxPaise: 5}},
		},
		{
			name: "full discount leaves a zero bill",
			in:   CalcInput{Lines: []CalcLine{line(500, 2, 1800)}, Discount: &Discount{Type: DiscountPercent, Value: 10000}, GSTRegistered: true},
			wantLines: []LineResult{
				{AmountPaise: 1000, DiscountPaise: 1000},
			},
			wantTotals: Totals{SubtotalPaise: 1000, DiscountPaise: 1000},
			wantRows:   []TaxRow{{RateBps: 1800}},
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			got, err := Calculate(tt.in)
			if err != nil {
				t.Fatalf("Calculate: %v", err)
			}
			if !reflect.DeepEqual(got.Lines, tt.wantLines) {
				t.Errorf("lines\n got %+v\nwant %+v", got.Lines, tt.wantLines)
			}
			if got.Totals != tt.wantTotals {
				t.Errorf("totals\n got %+v\nwant %+v", got.Totals, tt.wantTotals)
			}
			if !reflect.DeepEqual(got.TaxBreakdown, tt.wantRows) {
				t.Errorf("breakdown\n got %+v\nwant %+v", got.TaxBreakdown, tt.wantRows)
			}
			// Invariants that must hold for every bill.
			var sumDisc, sumTotal int64
			for _, l := range got.Lines {
				sumDisc += l.DiscountPaise
				sumTotal += l.TotalPaise
				if l.CGSTPaise+l.SGSTPaise != l.TaxPaise || l.CGSTPaise < l.SGSTPaise || l.CGSTPaise-l.SGSTPaise > 1 {
					t.Errorf("bad GST split %+v", l)
				}
				if l.TaxablePaise+l.TaxPaise != l.TotalPaise || l.DiscountPaise > l.AmountPaise {
					t.Errorf("bad line %+v", l)
				}
			}
			if sumDisc != got.Totals.DiscountPaise {
				t.Errorf("discount shares sum to %d, want %d", sumDisc, got.Totals.DiscountPaise)
			}
			if sumTotal+got.Totals.RoundOffPaise != got.Totals.GrandTotalPaise || got.Totals.GrandTotalPaise%100 != 0 {
				t.Errorf("grand total %d is not the rounded sum of lines %d", got.Totals.GrandTotalPaise, sumTotal)
			}
			if r := got.Totals.RoundOffPaise; r < -49 || r > 50 {
				t.Errorf("round-off %d out of range", r)
			}
		})
	}
}

func TestCalculateErrors(t *testing.T) {
	tests := []struct {
		name string
		in   CalcInput
		want error
	}{
		{"amount discount larger than subtotal", CalcInput{Lines: []CalcLine{line(10000, 1, 0)}, Discount: &Discount{Type: DiscountAmount, Value: 10001}}, ErrDiscountTooLarge},
		{"percent over 100", CalcInput{Lines: []CalcLine{line(10000, 1, 0)}, Discount: &Discount{Type: DiscountPercent, Value: 10001}}, ErrInvalidDiscount},
		{"negative discount", CalcInput{Lines: []CalcLine{line(10000, 1, 0)}, Discount: &Discount{Type: DiscountAmount, Value: -1}}, ErrInvalidDiscount},
		{"unknown discount type", CalcInput{Lines: []CalcLine{line(10000, 1, 0)}, Discount: &Discount{Type: "flat", Value: 1}}, ErrInvalidDiscount},
		{"zero quantity", CalcInput{Lines: []CalcLine{line(10000, 0, 0)}}, ErrInvalidLine},
		{"negative price", CalcInput{Lines: []CalcLine{line(-1, 1, 0)}}, ErrInvalidLine},
		{"price over the limit", CalcInput{Lines: []CalcLine{line(MaxUnitPricePaise+1, 1, 0)}}, ErrInvalidLine},
		{"no lines", CalcInput{}, ErrInvalidLine},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			if _, err := Calculate(tt.in); !errors.Is(err, tt.want) {
				t.Errorf("err = %v, want %v", err, tt.want)
			}
		})
	}
}

func TestAllocateDiscount(t *testing.T) {
	tests := []struct {
		name     string
		amounts  []int64
		discount int64
		want     []int64
	}{
		{"exact split", []int64{1000, 3000}, 400, []int64{100, 300}},
		{"remainder to the largest", []int64{1000, 2000, 3000}, 100, []int64{16, 33, 51}},
		{"tie goes to the first largest", []int64{3000, 3000}, 1, []int64{1, 0}},
		{"largest is not first", []int64{100, 700, 200}, 10, []int64{1, 7, 2}},
		{"remainder spills past a full line", []int64{1, 1, 1}, 2, []int64{1, 1, 0}},
		{"zero-amount line gets nothing", []int64{0, 5000}, 500, []int64{0, 500}},
		{"whole subtotal", []int64{333, 667}, 1000, []int64{333, 667}},
		{"no discount", []int64{100, 200}, 0, []int64{0, 0}},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			if got := AllocateDiscount(tt.amounts, tt.discount); !reflect.DeepEqual(got, tt.want) {
				t.Errorf("got %v, want %v", got, tt.want)
			}
		})
	}
}

func TestLineTaxLargeValuesDoNotOverflow(t *testing.T) {
	// 200 lines at the limits: 1e6 x 1e9 paise each.
	value := int64(MaxLineQuantity) * MaxUnitPricePaise
	taxable, tax := LineTax(value, 2800, true, true)
	if taxable+tax != value || taxable <= 0 || tax <= 0 {
		t.Fatalf("taxable %d tax %d for %d", taxable, tax, value)
	}
	if got := mulDivRound(value, 10_000, 12_800); got != taxable {
		t.Errorf("mulDivRound = %d, want %d", got, taxable)
	}
}

func TestPaymentStatus(t *testing.T) {
	tests := []struct {
		paid, total int64
		want        string
	}{
		{0, 10000, PaymentPending},
		{1, 10000, PaymentPartial},
		{9999, 10000, PaymentPartial},
		{10000, 10000, PaymentPaid},
		{0, 0, PaymentPaid},
	}
	for _, tt := range tests {
		if got := PaymentStatus(tt.paid, tt.total); got != tt.want {
			t.Errorf("PaymentStatus(%d, %d) = %s, want %s", tt.paid, tt.total, got, tt.want)
		}
	}
}

func TestFinancialYear(t *testing.T) {
	tests := []struct{ date, want string }{
		{"2027-03-31", "2026-27"},
		{"2027-04-01", "2027-28"},
		{"2026-12-21", "2026-27"},
		{"2026-01-15", "2025-26"},
		{"2099-04-01", "2099-00"},
		{"2009-05-01", "2009-10"},
	}
	for _, tt := range tests {
		got, err := FinancialYear(tt.date)
		if err != nil || got != tt.want {
			t.Errorf("FinancialYear(%s) = %q, %v; want %q", tt.date, got, err, tt.want)
		}
	}
	if _, err := FinancialYear("31-03-2027"); err == nil {
		t.Error("malformed date accepted")
	}
}

func TestFinancialYearAtUsesIST(t *testing.T) {
	// 18:29:59 UTC on 31 March is 23:59:59 IST; one second later is 1 April IST.
	lastSecond := time.Date(2027, 3, 31, 18, 29, 59, 0, time.UTC)
	if got := FinancialYearAt(lastSecond); got != "2026-27" {
		t.Errorf("31 Mar 23:59:59 IST -> %s", got)
	}
	if got := FinancialYearAt(lastSecond.Add(time.Second)); got != "2027-28" {
		t.Errorf("1 Apr 00:00 IST -> %s", got)
	}
}

func TestInvoiceNumber(t *testing.T) {
	tests := []struct {
		prefix, fy string
		seq        int64
		want       string
	}{
		{"INV", "2026-27", 42, "INV/2026-27/00042"},
		{"INV", "2026-27", 1, "INV/2026-27/00001"},
		{"SHK", "2027-28", 99999, "SHK/2027-28/99999"},
		{"INV", "2026-27", 123456, "INV/2026-27/123456"},
	}
	for _, tt := range tests {
		if got := InvoiceNumber(tt.prefix, tt.fy, tt.seq); got != tt.want {
			t.Errorf("InvoiceNumber = %q, want %q", got, tt.want)
		}
	}
}

func TestRoundToRupee(t *testing.T) {
	tests := []struct{ in, rounded, off int64 }{
		{0, 0, 0}, {49, 0, -49}, {50, 100, 50}, {100, 100, 0}, {149, 100, -49}, {150, 200, 50}, {199, 200, 1},
	}
	for _, tt := range tests {
		r, o := RoundToRupee(tt.in)
		if r != tt.rounded || o != tt.off {
			t.Errorf("RoundToRupee(%d) = %d, %d; want %d, %d", tt.in, r, o, tt.rounded, tt.off)
		}
	}
}

func TestPaidAtBill(t *testing.T) {
	for _, tc := range []struct {
		paid, net, total, want int64
		clamped                bool
	}{
		{paid: 1800, net: 0, total: 11800, want: 1800},
		{paid: 11800, net: 10000, total: 11800, want: 1800}, // later paid in full through khata
		{paid: 5000, net: 5000, total: 23600, want: 0},      // nothing at the counter
		{paid: 600, net: 0, total: 23600, want: 600},        // a reversed allocation nets to 0
		{paid: 100, net: 200, total: 1000, want: 0, clamped: true},
		{paid: 1200, net: 0, total: 1000, want: 1000, clamped: true},
	} {
		got, clamped := PaidAtBill(tc.paid, tc.net, tc.total)
		if got != tc.want || clamped != tc.clamped {
			t.Errorf("PaidAtBill(%d, %d, %d) = %d, %v; want %d, %v", tc.paid, tc.net, tc.total, got, clamped, tc.want, tc.clamped)
		}
	}
}
