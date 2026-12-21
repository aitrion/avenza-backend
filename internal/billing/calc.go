package billing

import (
	"errors"
	"fmt"
	"math/big"
	"slices"
	"time"

	"github.com/mr-keshavraj/avenza-backend/internal/shop"
)

// This file is the bill calculation engine: pure functions over integer
// paise, no I/O. Rounding is always "half up" on non-negative values.

// Discount types.
const (
	DiscountAmount  = "amount"  // value in paise
	DiscountPercent = "percent" // value in basis points (1000 = 10%)
)

// Payment statuses.
const (
	PaymentPaid    = "paid"
	PaymentPartial = "partial"
	PaymentPending = "pending"
)

// bpsDenominator is 100% in basis points.
const bpsDenominator = 10_000

// Limits that keep every product of paise and quantities far inside int64.
const (
	MaxLines          = 200
	MaxLineQuantity   = 1_000_000     // per line, charged or free
	MaxUnitPricePaise = 1_000_000_000 // ₹1 crore
)

// CalcLine is one line to price.
type CalcLine struct {
	Quantity       int64 // charged quantity, >= 1
	FreeQuantity   int64 // not charged (taken from stock), >= 0
	UnitPricePaise int64 // >= 0
	TaxRateBps     int   // >= 0
}

// Discount is a bill-level discount.
type Discount struct {
	Type  string `bson:"type"`
	Value int64  `bson:"value"`
}

// CalcInput is everything the calculation needs.
type CalcInput struct {
	Lines    []CalcLine
	Discount *Discount
	// GSTRegistered: when false every line's tax is 0.
	GSTRegistered bool
	// PricesIncludeTax: tax is backed out of the price instead of added.
	PricesIncludeTax bool
}

// LineResult is one priced line.
type LineResult struct {
	AmountPaise   int64 // unit price x quantity, before discount
	DiscountPaise int64 // this line's share of the bill discount
	TaxablePaise  int64
	TaxPaise      int64
	CGSTPaise     int64
	SGSTPaise     int64
	TotalPaise    int64 // taxable + tax
}

// TaxRow is one GST rate's totals.
type TaxRow struct {
	RateBps      int   `bson:"rateBps"`
	TaxablePaise int64 `bson:"taxablePaise"`
	CGSTPaise    int64 `bson:"cgstPaise"`
	SGSTPaise    int64 `bson:"sgstPaise"`
	TaxPaise     int64 `bson:"taxPaise"`
}

// Totals are a bill's totals.
type Totals struct {
	SubtotalPaise   int64 `bson:"subtotalPaise"`
	DiscountPaise   int64 `bson:"discountPaise"`
	TaxablePaise    int64 `bson:"taxablePaise"`
	TaxPaise        int64 `bson:"taxPaise"`
	CGSTPaise       int64 `bson:"cgstPaise"`
	SGSTPaise       int64 `bson:"sgstPaise"`
	RoundOffPaise   int64 `bson:"roundOffPaise"`
	GrandTotalPaise int64 `bson:"grandTotalPaise"`
}

// CalcResult is a priced bill.
type CalcResult struct {
	Lines        []LineResult
	Totals       Totals
	TaxBreakdown []TaxRow
}

// Calculation errors (input that the service validates first; these are
// the engine's own guard rails).
var (
	ErrDiscountTooLarge = errors.New("billing: discount exceeds the subtotal")
	ErrInvalidDiscount  = errors.New("billing: invalid discount")
	ErrInvalidLine      = errors.New("billing: invalid line")
)

// mulDivRound returns round(a*b/c) (half up) for a, b >= 0 and c > 0,
// without overflowing int64 in the intermediate product.
func mulDivRound(a, b, c int64) int64 {
	n := new(big.Int).Mul(big.NewInt(a), big.NewInt(b))
	n.Mul(n, big.NewInt(2)).Add(n, big.NewInt(c))
	n.Quo(n, new(big.Int).Mul(big.NewInt(c), big.NewInt(2)))
	return n.Int64()
}

// mulDivFloor returns floor(a*b/c) for a, b >= 0 and c > 0.
func mulDivFloor(a, b, c int64) int64 {
	n := new(big.Int).Mul(big.NewInt(a), big.NewInt(b))
	return n.Quo(n, big.NewInt(c)).Int64()
}

// DiscountPaise returns the discount amount for a subtotal: an amount
// discount as given, a percent discount as round(subtotal x bps / 10000).
func DiscountPaise(d *Discount, subtotal int64) (int64, error) {
	if d == nil {
		return 0, nil
	}
	switch d.Type {
	case DiscountAmount:
		if d.Value < 0 {
			return 0, ErrInvalidDiscount
		}
		if d.Value > subtotal {
			return 0, ErrDiscountTooLarge
		}
		return d.Value, nil
	case DiscountPercent:
		if d.Value < 0 || d.Value > bpsDenominator {
			return 0, ErrInvalidDiscount
		}
		return mulDivRound(subtotal, d.Value, bpsDenominator), nil
	}
	return 0, ErrInvalidDiscount
}

// AllocateDiscount spreads discount over amounts in proportion to each
// amount (floor), then gives the remaining paise to the largest line (the
// first one on a tie). A line never gets more discount than its amount: in
// the rare case the largest line cannot absorb the whole remainder, the
// rest goes to the next largest lines, one paisa at a time.
// Requires 0 <= discount <= sum(amounts).
func AllocateDiscount(amounts []int64, discount int64) []int64 {
	out := make([]int64, len(amounts))
	var sum int64
	for _, a := range amounts {
		sum += a
	}
	if discount <= 0 || sum == 0 {
		return out
	}
	var given int64
	for i, a := range amounts {
		out[i] = mulDivFloor(discount, a, sum)
		given += out[i]
	}
	rem := discount - given
	if rem == 0 {
		return out
	}
	order := make([]int, len(amounts))
	for i := range order {
		order[i] = i
	}
	slices.SortStableFunc(order, func(x, y int) int {
		switch {
		case amounts[x] > amounts[y]:
			return -1
		case amounts[x] < amounts[y]:
			return 1
		}
		return 0
	})
	for _, i := range order {
		if rem == 0 {
			break
		}
		add := min(rem, amounts[i]-out[i])
		out[i] += add
		rem -= add
	}
	return out
}

// LineTax splits a line's value (after discount) into taxable value and
// tax. Inclusive: taxable = round(value x 10000 / (10000 + rate)), tax =
// value - taxable. Exclusive: taxable = value, tax = round(value x rate /
// 10000). Not registered or rate 0: no tax.
func LineTax(value int64, rateBps int, registered, inclusive bool) (taxable, tax int64) {
	if !registered || rateBps <= 0 {
		return value, 0
	}
	rate := int64(rateBps)
	if inclusive {
		taxable = mulDivRound(value, bpsDenominator, bpsDenominator+rate)
		return taxable, value - taxable
	}
	return value, mulDivRound(value, rate, bpsDenominator)
}

// SplitGST splits tax into CGST and SGST halves; an odd paisa goes to CGST.
func SplitGST(tax int64) (cgst, sgst int64) {
	sgst = tax / 2
	return tax - sgst, sgst
}

// RoundToRupee rounds paise to the nearest rupee (50 paise rounds up) and
// returns the rounded amount and the round-off (rounded - amount).
func RoundToRupee(paise int64) (rounded, roundOff int64) {
	rounded = (paise + 50) / 100 * 100
	return rounded, rounded - paise
}

// Calculate prices a bill.
func Calculate(in CalcInput) (CalcResult, error) {
	if len(in.Lines) == 0 || len(in.Lines) > MaxLines {
		return CalcResult{}, fmt.Errorf("%w: %d lines", ErrInvalidLine, len(in.Lines))
	}
	amounts := make([]int64, len(in.Lines))
	var subtotal int64
	for i, l := range in.Lines {
		if l.Quantity < 1 || l.Quantity > MaxLineQuantity || l.FreeQuantity < 0 || l.FreeQuantity > MaxLineQuantity ||
			l.UnitPricePaise < 0 || l.UnitPricePaise > MaxUnitPricePaise || l.TaxRateBps < 0 || l.TaxRateBps > bpsDenominator {
			return CalcResult{}, fmt.Errorf("%w: line %d", ErrInvalidLine, i)
		}
		amounts[i] = l.UnitPricePaise * l.Quantity
		subtotal += amounts[i]
	}
	discount, err := DiscountPaise(in.Discount, subtotal)
	if err != nil {
		return CalcResult{}, err
	}
	shares := AllocateDiscount(amounts, discount)

	res := CalcResult{Lines: make([]LineResult, len(in.Lines))}
	t := Totals{SubtotalPaise: subtotal, DiscountPaise: discount}
	rows := map[int]*TaxRow{}
	var preRound int64
	for i, l := range in.Lines {
		value := amounts[i] - shares[i]
		taxable, tax := LineTax(value, l.TaxRateBps, in.GSTRegistered, in.PricesIncludeTax)
		cgst, sgst := SplitGST(tax)
		lr := LineResult{
			AmountPaise: amounts[i], DiscountPaise: shares[i], TaxablePaise: taxable, TaxPaise: tax,
			CGSTPaise: cgst, SGSTPaise: sgst, TotalPaise: taxable + tax,
		}
		res.Lines[i] = lr
		t.TaxablePaise += taxable
		t.TaxPaise += tax
		t.CGSTPaise += cgst
		t.SGSTPaise += sgst
		preRound += lr.TotalPaise
		if in.GSTRegistered {
			row, ok := rows[l.TaxRateBps]
			if !ok {
				row = &TaxRow{RateBps: l.TaxRateBps}
				rows[l.TaxRateBps] = row
			}
			row.TaxablePaise += taxable
			row.TaxPaise += tax
			row.CGSTPaise += cgst
			row.SGSTPaise += sgst
		}
	}
	t.GrandTotalPaise, t.RoundOffPaise = RoundToRupee(preRound)
	res.Totals = t
	res.TaxBreakdown = make([]TaxRow, 0, len(rows))
	for _, r := range rows {
		res.TaxBreakdown = append(res.TaxBreakdown, *r)
	}
	slices.SortFunc(res.TaxBreakdown, func(a, b TaxRow) int { return a.RateBps - b.RateBps })
	return res, nil
}

// PaymentStatus is paid when nothing is due, pending when nothing was
// paid, otherwise partial. A zero bill is paid.
func PaymentStatus(paid, grandTotal int64) string {
	switch {
	case paid >= grandTotal:
		return PaymentPaid
	case paid <= 0:
		return PaymentPending
	}
	return PaymentPartial
}

// FinancialYear returns the Indian financial year (April-March) of a
// YYYY-MM-DD date, as "2026-27".
func FinancialYear(date string) (string, error) {
	t, err := time.ParseInLocation(shop.DateLayout, date, shop.Location)
	if err != nil {
		return "", fmt.Errorf("billing: financial year of %q: %w", date, err)
	}
	start := t.Year()
	if t.Month() < time.April {
		start--
	}
	return fmt.Sprintf("%d-%02d", start, (start+1)%100), nil
}

// FinancialYearAt returns the financial year of an instant in Asia/Kolkata.
func FinancialYearAt(t time.Time) string {
	fy, _ := FinancialYear(shop.Today(t))
	return fy
}

// InvoiceNumber formats "{prefix}/{FY}/{seq, at least 5 digits}".
func InvoiceNumber(prefix, fy string, seq int64) string {
	return fmt.Sprintf("%s/%s/%05d", prefix, fy, seq)
}
