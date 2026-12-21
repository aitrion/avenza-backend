package report

import (
	"errors"
	"math"
	"reflect"
	"strings"
	"testing"
	"time"

	"go.mongodb.org/mongo-driver/v2/bson"

	"github.com/mr-keshavraj/avenza-backend/internal/billing"
	"github.com/mr-keshavraj/avenza-backend/internal/catalog"
	"github.com/mr-keshavraj/avenza-backend/internal/inventory"
	"github.com/mr-keshavraj/avenza-backend/internal/platform/validation"
)

// ist builds an instant from an Asia/Kolkata wall-clock time.
func ist(s string) time.Time {
	t, err := time.ParseInLocation("2006-01-02 15:04", s, time.FixedZone("IST", 19800))
	if err != nil {
		panic(err)
	}
	return t
}

func fieldOf(t *testing.T, err error) (string, string) {
	t.Helper()
	var verr *validation.Error
	if !errors.As(err, &verr) || len(verr.Fields) != 1 {
		t.Fatalf("want one field error, got %v", err)
	}
	return verr.Fields[0].Field, verr.Fields[0].Rule
}

func TestParseRange(t *testing.T) {
	now := ist("2026-12-21 10:00")
	tests := []struct {
		name, from, to   string
		now              time.Time
		wantFrom, wantTo string
		errField         string
		errRule          string
	}{
		{name: "default is this month", wantFrom: "2026-12-01", wantTo: "2026-12-31"},
		{name: "default uses IST, not UTC", now: time.Date(2026, 11, 30, 19, 0, 0, 0, time.UTC), wantFrom: "2026-12-01", wantTo: "2026-12-31"},
		{name: "explicit", from: "2026-11-05", to: "2026-12-02", wantFrom: "2026-11-05", wantTo: "2026-12-02"},
		{name: "single day", from: "2026-12-21", to: "2026-12-21", wantFrom: "2026-12-21", wantTo: "2026-12-21"},
		{name: "only from: to its month end", from: "2026-02-10", wantFrom: "2026-02-10", wantTo: "2026-02-28"},
		{name: "only to: from its month start", to: "2028-02-29", wantFrom: "2028-02-01", wantTo: "2028-02-29"},
		{name: "trimmed", from: " 2026-12-01 ", to: "2026-12-02\t", wantFrom: "2026-12-01", wantTo: "2026-12-02"},
		{name: "366 days allowed", from: "2027-03-01", to: "2028-02-29", wantFrom: "2027-03-01", wantTo: "2028-02-29"},
		{name: "367 days", from: "2027-03-01", to: "2028-03-01", errField: "to", errRule: "max_range"},
		{name: "from after to", from: "2026-12-02", to: "2026-12-01", errField: "to", errRule: "gtefield"},
		{name: "bad from", from: "2026-13-01", to: "2026-12-01", errField: "from", errRule: "date"},
		{name: "bad to", from: "2026-12-01", to: "2026-02-30", errField: "to", errRule: "date"},
		{name: "not padded", from: "2026-1-01", errField: "from", errRule: "date"},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			n := now
			if !tc.now.IsZero() {
				n = tc.now
			}
			r, err := ParseRange(tc.from, tc.to, n)
			if tc.errField != "" {
				if f, rule := fieldOf(t, err); f != tc.errField || rule != tc.errRule {
					t.Fatalf("error %s/%s, want %s/%s", f, rule, tc.errField, tc.errRule)
				}
				return
			}
			if err != nil || r.From != tc.wantFrom || r.To != tc.wantTo {
				t.Fatalf("got %+v, %v; want %s..%s", r, err, tc.wantFrom, tc.wantTo)
			}
		})
	}
}

func TestRangeISTBoundaries(t *testing.T) {
	r := Range{From: "2026-12-01", To: "2026-12-31"}
	if want := time.Date(2026, 11, 30, 18, 30, 0, 0, time.UTC); !r.Start().Equal(want) {
		t.Errorf("start = %v, want %v", r.Start(), want)
	}
	if want := time.Date(2026, 12, 31, 18, 30, 0, 0, time.UTC); !r.End().Equal(want) {
		t.Errorf("end = %v, want %v", r.End(), want)
	}
	// 23:59 IST on the 31st is inside; 00:00 IST on Jan 1 is not.
	in, out := ist("2026-12-31 23:59"), ist("2027-01-01 00:00")
	if in.Before(r.Start()) || !in.Before(r.End()) || out.Before(r.End()) {
		t.Errorf("boundaries: in %v out %v range [%v, %v)", in, out, r.Start(), r.End())
	}
	if r.NumDays() != 31 || len(r.Days()) != 31 || r.Days()[0] != "2026-12-01" || r.Days()[30] != "2026-12-31" {
		t.Errorf("days: %d %v", r.NumDays(), r.Days())
	}
}

func TestMonthsWeeksAndLastMonth(t *testing.T) {
	if got := (Range{From: "2026-11-15", To: "2027-02-01"}).Months(); !reflect.DeepEqual(got, []string{"2026-11", "2026-12", "2027-01", "2027-02"}) {
		t.Errorf("months = %v", got)
	}
	if got := (Range{From: "2026-12-05", To: "2026-12-06"}).Months(); !reflect.DeepEqual(got, []string{"2026-12"}) {
		t.Errorf("one month = %v", got)
	}
	for date, want := range map[string]string{
		"2026-12-21": "2026-12-21", // Monday
		"2026-12-27": "2026-12-21", // Sunday
		"2026-12-23": "2026-12-21",
		"2027-01-01": "2026-12-28", // across a year
	} {
		if got := weekStart(date); got != want {
			t.Errorf("weekStart(%s) = %s, want %s", date, got, want)
		}
	}
	for date, want := range map[string][2]string{
		"2026-12-21": {"2026-11-01", "2026-11-21"},
		"2027-03-31": {"2027-02-01", "2027-02-28"},
		"2028-03-31": {"2028-02-01", "2028-02-29"},
		"2027-01-15": {"2026-12-01", "2026-12-15"},
	} {
		if f, l := lastMonthToDate(date); f != want[0] || l != want[1] {
			t.Errorf("lastMonthToDate(%s) = %s..%s, want %v", date, f, l, want)
		}
	}
}

func TestZeroDayFilling(t *testing.T) {
	days := indexDays([]billing.DayTotal{
		{Date: "2026-12-19", BillCount: 2, SalesPaise: 500, CollectedAtBillPaise: 300},
		{Date: "2026-12-21", BillCount: 1, SalesPaise: 100, CollectedAtBillPaise: 100},
		{Date: "2026-11-30", BillCount: 9, SalesPaise: 9000},
	})
	s := days.series("2026-12-21", 4)
	want := []DayView{{"2026-12-18", 0, 0}, {"2026-12-19", 500, 2}, {"2026-12-20", 0, 0}, {"2026-12-21", 100, 1}}
	if !reflect.DeepEqual(s, want) {
		t.Errorf("series = %v", s)
	}
	if got := days.series("2026-12-21", 30); len(got) != 30 || got[0].Date != "2026-11-22" || got[8].SalesPaise != 9000 {
		t.Errorf("30-day series: len %d first %v", len(got), got[0])
	}
	if sp := days.span("2026-12-01", "2026-12-21"); sp.BillCount != 3 || sp.SalesPaise != 600 || sp.CollectedAtBillPaise != 400 {
		t.Errorf("span = %+v", sp)
	}

	rep := buildSales(Range{From: "2026-12-01", To: "2026-12-03"}, "day", Range{From: "2026-12-01", To: "2026-12-03"}.Days(),
		[]billing.PeriodSales{{Period: "2026-12-02", BillCount: 2, GrossPaise: 1000, DiscountPaise: 100, TaxPaise: 50, NetPaise: 900, PaidPaise: 600, DuePaise: 300}})
	if len(rep.Rows) != 3 || rep.Rows[0].Period != "2026-12-01" || rep.Rows[0].BillCount != 0 || rep.Rows[1].NetPaise != 900 {
		t.Errorf("sales rows = %+v", rep.Rows)
	}
	if rep.Totals != (SalesTotals{BillCount: 2, GrossPaise: 1000, DiscountPaise: 100, TaxPaise: 50, NetPaise: 900, PaidPaise: 600, DuePaise: 300}) {
		t.Errorf("sales totals = %+v", rep.Totals)
	}
}

func TestMoney(t *testing.T) {
	for paise, want := range map[int64]string{
		0: "0.00", 5: "0.05", 40900: "409.00", 12345: "123.45", -5: "-0.05", -150: "-1.50", 100000000: "1000000.00",
		math.MaxInt64: "92233720368547758.07", math.MinInt64: "-92233720368547758.08",
	} {
		if got := Money(paise); got != want {
			t.Errorf("Money(%d) = %q, want %q", paise, got, want)
		}
	}
	if MoneyPtr(nil) != "" || Percent(1800) != "18.00" || Percent(250) != "2.50" {
		t.Error("MoneyPtr / Percent")
	}
}

func TestTextGuard(t *testing.T) {
	for in, want := range map[string]string{
		"=SUM(A1)": "'=SUM(A1)", "+919876543210": "'+919876543210", "-2": "'-2", "@cmd": "'@cmd",
		"\tx": "'\tx", "\rx": "'\rx", "Asha": "Asha", "": "", "a=b": "a=b", "राम": "राम",
	} {
		if got := Text(in); got != want {
			t.Errorf("Text(%q) = %q, want %q", in, got, want)
		}
	}
}

func TestTableBytes(t *testing.T) {
	b, err := Table{
		Header: []string{"Name", "Amount (INR)"},
		Rows:   [][]string{{Text(`Sharma, "Kirana"`), Money(40900)}, {Text("=1+1"), Money(-50)}, {"line\nbreak", "1.00"}},
	}.Bytes()
	if err != nil {
		t.Fatal(err)
	}
	want := "\ufeffName,Amount (INR)\r\n\"Sharma, \"\"Kirana\"\"\",409.00\r\n'=1+1,-0.50\r\n\"line\r\nbreak\",1.00\r\n"
	if string(b) != want {
		t.Errorf("csv =\n%q\nwant\n%q", b, want)
	}
	if got := Filename("sales", Range{From: "2026-12-01", To: "2026-12-31"}); got != "avenza-sales-2026-12-01-to-2026-12-31.csv" {
		t.Errorf("filename = %s", got)
	}
}

func TestAvg(t *testing.T) {
	for _, tc := range []struct{ total, count, want int64 }{{0, 0, 0}, {100, 3, 33}, {101, 2, 51}, {5, 2, 3}, {4, 2, 2}, {-5, 2, -3}} {
		if got := avg(tc.total, tc.count); got != tc.want {
			t.Errorf("avg(%d, %d) = %d, want %d", tc.total, tc.count, got, tc.want)
		}
	}
}

func TestProductCostAndProfit(t *testing.T) {
	a, b, c := bson.NewObjectID(), bson.NewObjectID(), bson.NewObjectID()
	sales := []billing.ProductSales{
		// Fully snapshotted: 3 units costing 9000 in total.
		{ProductID: a, Latest: []string{"Old name", "SKU-A"}, Quantity: 2, FreeQuantity: 1, SalesPaise: 23600, TaxPaise: 3600, SnapCostPaise: 9000},
		// 2 units without a snapshot: the current price (4000) fills in.
		{ProductID: b, Latest: []string{"Tea", "SKU-B"}, Quantity: 2, SalesPaise: 10000, TaxPaise: 476, UnpricedUnits: 2},
		// No snapshot and no current price: unknown cost.
		{ProductID: c, Latest: []string{"Gone", "SKU-C"}, Quantity: 1, SalesPaise: 500, UnpricedUnits: 1},
	}
	price := int64(4000)
	info := map[bson.ObjectID]catalog.ProductInfo{
		a: {Name: "Biscuit", SKU: "SKU-A", CategoryName: "Snacks"},
		b: {Name: "Tea", SKU: "SKU-B", PurchasePricePaise: &price},
	}
	rep := buildProducts(Range{From: "2026-12-01", To: "2026-12-31"}, true, sales, info)
	r0, r1, r2 := rep.Rows[0], rep.Rows[1], rep.Rows[2]
	if r0.Name != "Biscuit" || deref(r0.CategoryName) != "Snacks" || *r0.CostPaise != 9000 || *r0.ProfitPaise != 23600-3600-9000 {
		t.Errorf("row 0: %+v", r0)
	}
	if *r1.CostPaise != 8000 || *r1.ProfitPaise != 10000-476-8000 || r1.CategoryName != nil {
		t.Errorf("row 1: %+v", r1)
	}
	if r2.Name != "Gone" || r2.CostPaise != nil || r2.ProfitPaise != nil {
		t.Errorf("row 2 (unknown product/cost): %+v", r2)
	}
	if rep.Totals.SalesPaise != 34100 || rep.Totals.Quantity != 5 || rep.Totals.FreeQuantity != 1 ||
		*rep.Totals.CostPaise != 17000 || *rep.Totals.ProfitPaise != (23600-3600-9000)+(10000-476-8000) {
		t.Errorf("totals: %+v cost %d profit %d", rep.Totals, *rep.Totals.CostPaise, *rep.Totals.ProfitPaise)
	}

	hidden := buildProducts(Range{}, false, sales, info)
	if hidden.Totals.CostPaise != nil || hidden.Totals.ProfitPaise != nil || hidden.Rows[0].CostPaise != nil || hidden.Rows[1].ProfitPaise != nil {
		t.Errorf("cost visible without catalog.cost.view: %+v", hidden)
	}
	if tbl := hidden.Table(); tbl.Rows[0][7] != "" || tbl.Rows[0][8] != "" || tbl.Rows[3][0] != "Total" {
		t.Errorf("csv without cost: %v", tbl.Rows)
	}
}

func TestPaymentsAlwaysListEveryMethod(t *testing.T) {
	rep := buildPayments(Range{}, []billing.MethodTotal{
		{Method: "upi", BillCount: 2, BilledPaise: 30000, CollectedAtBillPaise: 25000},
		{Method: "cash", BillCount: 1, BilledPaise: 10000, CollectedAtBillPaise: 0},
	}, map[string]int64{"cash": 7000, "card": -100, "": 0})
	var got []string
	for _, m := range rep.ByMethod {
		got = append(got, m.Method)
	}
	if strings.Join(got, ",") != "cash,upi,card,other" || len(rep.KhataCollections) != 4 {
		t.Errorf("methods: %v / %v", got, rep.KhataCollections)
	}
	if rep.ByMethod[1].CollectedAtBillPaise != 25000 || rep.ByMethod[3].BillCount != 0 {
		t.Errorf("by method: %+v", rep.ByMethod)
	}
	want := PaymentTotals{BilledPaise: 40000, CollectedAtBillPaise: 25000, KhataCollectedPaise: 6900, OutstandingCreatedPaise: 15000}
	if rep.Totals != want {
		t.Errorf("totals = %+v, want %+v", rep.Totals, want)
	}
}

func TestInventoryTotalsMatchSummaryRules(t *testing.T) {
	a, b, c := bson.NewObjectID(), bson.NewObjectID(), bson.NewObjectID()
	price := int64(1000)
	rows := []catalog.StockRow{
		{ProductID: a, Name: "A", Status: catalog.ProductActive, PurchasePricePaise: &price, Stock: inventory.Level{Available: 3, Reserved: 1, LowStockThreshold: 5}},
		{ProductID: b, Name: "B", Status: catalog.ProductActive, Stock: inventory.Level{Available: 0, LowStockThreshold: 5}},
		{ProductID: c, Name: "C", Status: catalog.ProductInactive, PurchasePricePaise: &price, Stock: inventory.Level{Available: 0, LowStockThreshold: 5}},
	}
	rep := buildInventory(Range{}, true, rows, map[bson.ObjectID]inventory.Flow{a: {In: 10, Out: 6}})
	if rep.Rows[0].State != "low" || rep.Rows[0].InQuantity != 10 || rep.Rows[0].OutQuantity != 6 || *rep.Rows[0].StockValuePaise != 4000 {
		t.Errorf("row A: %+v", rep.Rows[0])
	}
	if rep.Rows[1].State != "out" || rep.Rows[1].StockValuePaise != nil || rep.Rows[2].Status != "inactive" {
		t.Errorf("rows B/C: %+v %+v", rep.Rows[1], rep.Rows[2])
	}
	tt := rep.Totals
	if tt.Products != 3 || tt.TotalUnits != 4 || *tt.StockValuePaise != 4000 || tt.LowStockCount != 1 || tt.OutOfStockCount != 1 {
		t.Errorf("totals: %+v", tt)
	}
	if hidden := buildInventory(Range{}, false, rows, nil); hidden.Totals.StockValuePaise != nil || hidden.Rows[0].PurchasePricePaise != nil {
		t.Errorf("cost visible without catalog.cost.view")
	}
}
