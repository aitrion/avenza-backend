package khata

import (
	"reflect"
	"testing"
	"time"

	"go.mongodb.org/mongo-driver/v2/bson"

	"github.com/mr-keshavraj/avenza-backend/internal/customer"
	"github.com/mr-keshavraj/avenza-backend/internal/platform/validation"
)

func TestAllocate(t *testing.T) {
	b1, b2, b3 := bson.NewObjectID(), bson.NewObjectID(), bson.NewObjectID()
	dues := []Due{{BillID: b1, InvoiceNumber: "INV/1", DuePaise: 3000}, {BillID: b2, InvoiceNumber: "INV/2", DuePaise: 0}, {BillID: b3, InvoiceNumber: "INV/3", DuePaise: 5000}}
	tests := []struct {
		name   string
		amount int64
		want   []Allocation
	}{
		{"within the oldest bill", 1000, []Allocation{{BillID: b1, InvoiceNumber: "INV/1", AmountPaise: 1000}}},
		{"exactly the oldest bill", 3000, []Allocation{{BillID: b1, InvoiceNumber: "INV/1", AmountPaise: 3000}}},
		{"spans two bills, skipping a paid one", 4500, []Allocation{
			{BillID: b1, InvoiceNumber: "INV/1", AmountPaise: 3000}, {BillID: b3, InvoiceNumber: "INV/3", AmountPaise: 1500},
		}},
		{"more than all dues leaves the rest unallocated", 9000, []Allocation{
			{BillID: b1, InvoiceNumber: "INV/1", AmountPaise: 3000}, {BillID: b3, InvoiceNumber: "INV/3", AmountPaise: 5000},
		}},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			if got := Allocate(tt.amount, dues); !reflect.DeepEqual(got, tt.want) {
				t.Errorf("got %+v, want %+v", got, tt.want)
			}
		})
	}
	if got := Allocate(500, nil); got != nil {
		t.Errorf("no dues: %+v", got)
	}
}

func TestChange(t *testing.T) {
	tests := []struct {
		e    Entry
		want customer.KhataChange
		bad  bool
	}{
		{e: Entry{Type: TypeDebit, AmountPaise: 500}, want: customer.KhataChange{BalanceDelta: 500, DebitDelta: 500}},
		{e: Entry{Type: TypePayment, AmountPaise: 300}, want: customer.KhataChange{BalanceDelta: -300, PaidDelta: 300}},
		{e: Entry{Type: TypeReversal, ReversedType: TypeDebit, AmountPaise: 200}, want: customer.KhataChange{BalanceDelta: -200, DebitDelta: -200}},
		{e: Entry{Type: TypeReversal, ReversedType: TypePayment, AmountPaise: 100}, want: customer.KhataChange{BalanceDelta: 100, PaidDelta: -100}},
		{e: Entry{Type: TypeReversal, ReversedType: TypeReversal, AmountPaise: 100}, bad: true},
	}
	for _, tt := range tests {
		got, err := Change(tt.e)
		if tt.bad {
			if err == nil {
				t.Errorf("%+v accepted", tt.e)
			}
			continue
		}
		if err != nil || got != tt.want {
			t.Errorf("Change(%+v) = %+v, %v; want %+v", tt.e, got, err, tt.want)
		}
		// Balance always equals debits minus payments.
		if got.BalanceDelta != got.DebitDelta-got.PaidDelta {
			t.Errorf("%+v breaks balance = debit - paid", got)
		}
	}
}

func TestMonthRangeIST(t *testing.T) {
	// 19:00 UTC on 31 Jan is 00:30 IST on 1 Feb.
	from, to := MonthRange(time.Date(2027, 1, 31, 19, 0, 0, 0, time.UTC))
	if from != "2027-02-01" || to != "2027-02-28" {
		t.Errorf("got %s..%s", from, to)
	}
	from, to = MonthRange(time.Date(2028, 2, 10, 0, 0, 0, 0, time.UTC))
	if from != "2028-02-01" || to != "2028-02-29" {
		t.Errorf("leap year: %s..%s", from, to)
	}
}

func TestCheckEntryDate(t *testing.T) {
	now := time.Date(2026, 12, 21, 6, 0, 0, 0, time.UTC)
	tests := []struct {
		in, want string
		ok       bool
	}{
		{"", "2026-12-21", true},
		{"2026-12-20", "2026-12-20", true},
		{"2026-12-22", "", false},
		{"21/12/2026", "", false},
	}
	for _, tt := range tests {
		verr := &validation.Error{}
		got := CheckEntryDate(verr, "entryDate", tt.in, now)
		if (verr.OrNil() == nil) != tt.ok || (tt.ok && got != tt.want) {
			t.Errorf("CheckEntryDate(%q) = %q, %v", tt.in, got, verr.OrNil())
		}
	}
}
