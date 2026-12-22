package order

import (
	"github.com/mr-keshavraj/avenza-backend/internal/billing"
)

// This file holds the pure rules: order pricing and the state machine.

// PriceLine is one line to price.
type PriceLine struct {
	Quantity       int64
	UnitPricePaise int64
	TaxRateBps     int
}

// PricedLine is one priced line.
type PricedLine struct {
	AmountPaise  int64 // unit price x quantity
	TaxablePaise int64
	TaxPaise     int64
	TotalPaise   int64 // taxable + tax
}

// Price prices an order with the bill tax rules (decision D10 and the M6
// clarifications): per-line tax at the line's rate when the shop is GST
// registered, backed out of the price when prices include tax, otherwise
// added on top; no discounts and no rupee round-off, so the grand total is
// the subtotal plus any tax added on top.
func Price(lines []PriceLine, gstRegistered, pricesIncludeTax bool) ([]PricedLine, Totals) {
	out := make([]PricedLine, len(lines))
	var t Totals
	for i, l := range lines {
		amount := l.UnitPricePaise * l.Quantity
		taxable, tax := billing.LineTax(amount, l.TaxRateBps, gstRegistered, pricesIncludeTax)
		out[i] = PricedLine{AmountPaise: amount, TaxablePaise: taxable, TaxPaise: tax, TotalPaise: taxable + tax}
		t.SubtotalPaise += amount
		t.TaxPaise += tax
		t.GrandTotalPaise += taxable + tax
	}
	return out, t
}

// transitions is the order state machine. Who may make each move is
// decided by the service (the customer cancels only a placed order; the
// shop cancels an accepted, preparing or ready one; expiry is the sweeper).
var transitions = map[Status][]Status{
	StatusPlaced:    {StatusAccepted, StatusRejected, StatusCancelled, StatusExpired},
	StatusAccepted:  {StatusPreparing, StatusCancelled},
	StatusPreparing: {StatusReady, StatusCancelled},
	StatusReady:     {StatusCompleted, StatusCancelled},
}

// CanTransition reports whether the state machine allows from -> to.
func CanTransition(from, to Status) bool {
	for _, s := range transitions[from] {
		if s == to {
			return true
		}
	}
	return false
}

// Terminal reports whether no transition leaves s.
func Terminal(s Status) bool { return len(transitions[s]) == 0 }

// releasesStock reports whether moving to s gives the reserved stock back.
func releasesStock(s Status) bool {
	return s == StatusRejected || s == StatusCancelled || s == StatusExpired
}

// Who makes a transition.
type actorKind int

const (
	byShop actorKind = iota
	byCustomer
	bySweeper
)

// sourcesFor returns the states the actor may move an order from to reach
// to (empty when it may not).
func sourcesFor(to Status, who actorKind) []Status {
	var out []Status
	for _, from := range []Status{StatusPlaced, StatusAccepted, StatusPreparing, StatusReady} {
		if !CanTransition(from, to) {
			continue
		}
		switch {
		case to == StatusExpired && who != bySweeper:
			continue
		case to != StatusExpired && who == bySweeper:
			continue
		case to == StatusCancelled && who == byCustomer && from != StatusPlaced:
			continue
		case to == StatusCancelled && who == byShop && from == StatusPlaced:
			continue // the shop rejects a placed order instead
		case to != StatusCancelled && who == byCustomer:
			continue
		}
		out = append(out, from)
	}
	return out
}

// DefaultConfirmMethod is the bill payment method recorded when the shop
// confirms a payment without naming one.
func DefaultConfirmMethod(mode string) string {
	switch mode {
	case "upi":
		return billing.MethodUPI
	case "bank_transfer":
		return billing.MethodOther
	}
	return billing.MethodCash
}
