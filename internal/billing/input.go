package billing

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"regexp"
	"strings"
	"unicode/utf8"

	"go.mongodb.org/mongo-driver/v2/bson"

	"github.com/mr-keshavraj/avenza-backend/internal/customer"
	"github.com/mr-keshavraj/avenza-backend/internal/platform/validation"
)

// CustomerInput is the bill's customer: an existing shop customer by ID,
// or a walk-in customer by name (and optional phone, address, GSTIN).
type CustomerInput struct {
	ShopCustomerID string `json:"shopCustomerId,omitempty"`
	Name           string `json:"name,omitempty"`
	Phone          string `json:"phone,omitempty"`
	Address        string `json:"address,omitempty"`
	GSTIN          string `json:"gstin,omitempty"`
}

// ItemInput is one product line. UnitPricePaise overrides the selling
// price (needs bill.discount unless equal to it).
type ItemInput struct {
	ProductID      string `json:"productId"`
	Quantity       int64  `json:"quantity"`
	FreeQuantity   int64  `json:"freeQuantity,omitempty"`
	UnitPricePaise *int64 `json:"unitPricePaise,omitempty"`
}

// DiscountInput is a bill-level discount (needs bill.discount).
type DiscountInput struct {
	Type  string `json:"type"`
	Value int64  `json:"value"`
}

// PaymentInput is what was paid at the counter.
type PaymentInput struct {
	Method    string `json:"method"`
	PaidPaise *int64 `json:"paidPaise"`
	Reference string `json:"reference,omitempty"`
}

// CreateInput is the body of POST /bills and /bills/preview.
type CreateInput struct {
	Customer *CustomerInput `json:"customer,omitempty"`
	Items    []ItemInput    `json:"items"`
	Discount *DiscountInput `json:"discount,omitempty"`
	Payment  *PaymentInput  `json:"payment"`
	BillDate string         `json:"billDate,omitempty"`
	Notes    string         `json:"notes,omitempty"`
}

// CancelInput is the body of POST /bills/{billId}/cancel.
type CancelInput struct {
	Reason string `json:"reason"`
}

// Field limits.
const (
	maxReferenceLen = 64
	maxNotesLen     = 500
	maxReasonLen    = 500
	maxQueryLen     = 100
	maxKeyLen       = 128
)

// RequestHash fingerprints a create request so a retry with the same
// Idempotency-Key can be told from a different request reusing it.
// Defaults are not applied first, so the hash does not change with the day.
func RequestHash(in CreateInput) string {
	b, _ := json.Marshal(in)
	sum := sha256.Sum256(b)
	return hex.EncodeToString(sum[:])
}

// CheckKey validates an Idempotency-Key header value: 1-128 visible ASCII
// characters (a UUID v4 is recommended).
func CheckKey(raw string) (string, error) {
	k := strings.TrimSpace(raw)
	if k == "" {
		return "", validation.Field("Idempotency-Key", "required", "The Idempotency-Key header is required.")
	}
	if len(k) > maxKeyLen {
		return "", validation.Field("Idempotency-Key", "max", fmt.Sprintf("Must be at most %d characters.", maxKeyLen))
	}
	for _, r := range k {
		if r < '!' || r > '~' {
			return "", validation.Field("Idempotency-Key", "printascii", "Must contain only visible ASCII characters.")
		}
	}
	return k, nil
}

// parsedItem is a validated line.
type parsedItem struct {
	productID bson.ObjectID
	quantity  int64
	free      int64
	price     *int64
}

// parsedCustomer is a validated customer input.
type parsedCustomer struct {
	id      *bson.ObjectID
	name    string
	phone   string // E.164
	address string
	gstin   string
}

// parsedInput is a structurally valid create request.
type parsedInput struct {
	customer *parsedCustomer
	items    []parsedItem
	discount *Discount
	method   string
	paid     int64
	ref      string
	billDate string // "" = today
	notes    string
}

// parse validates the request's shape (no database reads).
func parse(in CreateInput) (parsedInput, error) {
	verr := &validation.Error{}
	var p parsedInput

	switch {
	case len(in.Items) == 0:
		verr.Add("items", "required", "Add at least one item.")
	case len(in.Items) > MaxLines:
		verr.Add("items", "max", fmt.Sprintf("A bill can have at most %d items.", MaxLines))
	}
	seen := map[bson.ObjectID]bool{}
	for i, it := range in.Items {
		f := func(name string) string { return fmt.Sprintf("items[%d].%s", i, name) }
		id, err := bson.ObjectIDFromHex(it.ProductID)
		if err != nil {
			verr.Add(f("productId"), "objectid", "Must be a product ID.")
		} else if seen[id] {
			verr.Add(f("productId"), "unique", "This product is already on the bill; change its quantity instead.")
		}
		seen[id] = true
		if it.Quantity < 1 || it.Quantity > MaxLineQuantity {
			verr.Add(f("quantity"), "range", fmt.Sprintf("Must be a whole number from 1 to %d.", MaxLineQuantity))
		}
		if it.FreeQuantity < 0 || it.FreeQuantity > MaxLineQuantity {
			verr.Add(f("freeQuantity"), "range", fmt.Sprintf("Must be a whole number from 0 to %d.", MaxLineQuantity))
		}
		if it.UnitPricePaise != nil && (*it.UnitPricePaise < 0 || *it.UnitPricePaise > MaxUnitPricePaise) {
			verr.Add(f("unitPricePaise"), "range", "Must be from 0 to 1000000000 paise.")
		}
		p.items = append(p.items, parsedItem{productID: id, quantity: it.Quantity, free: it.FreeQuantity, price: it.UnitPricePaise})
	}

	if d := in.Discount; d != nil {
		switch d.Type {
		case DiscountAmount:
			if d.Value < 0 {
				verr.Add("discount.value", "gte", "Must be at least 0.")
			}
		case DiscountPercent:
			if d.Value < 0 || d.Value > bpsDenominator {
				verr.Add("discount.value", "range", "A percent discount is in basis points, from 0 to 10000.")
			}
		default:
			verr.Add("discount.type", "oneof", "Must be amount or percent.")
		}
		if d.Value > 0 {
			p.discount = &Discount{Type: d.Type, Value: d.Value}
		}
	}

	if in.Payment == nil {
		verr.Add("payment", "required", "This field is required.")
	} else {
		if !ValidMethod(in.Payment.Method) {
			verr.Add("payment.method", "oneof", "Must be one of: cash, upi, card, other.")
		}
		switch {
		case in.Payment.PaidPaise == nil:
			verr.Add("payment.paidPaise", "required", "This field is required.")
		case *in.Payment.PaidPaise < 0:
			verr.Add("payment.paidPaise", "gte", "Must be at least 0.")
		default:
			p.paid = *in.Payment.PaidPaise
		}
		p.method = in.Payment.Method
		p.ref = customer.CheckText(verr, "payment.reference", in.Payment.Reference, maxReferenceLen)
	}

	if c := in.Customer; c != nil {
		pc := &parsedCustomer{}
		if strings.TrimSpace(c.ShopCustomerID) != "" {
			id, err := bson.ObjectIDFromHex(strings.TrimSpace(c.ShopCustomerID))
			if err != nil {
				verr.Add("customer.shopCustomerId", "objectid", "Must be a customer ID.")
			}
			pc.id = &id
		} else {
			pc.name = strings.Join(strings.Fields(c.Name), " ")
			switch {
			case pc.name == "":
				verr.Add("customer.name", "required", "Enter the customer's name or choose a customer.")
			case utf8.RuneCountInString(pc.name) > 100:
				verr.Add("customer.name", "max", "Must be at most 100 characters.")
			}
			pc.phone = customer.NormalizePhone(verr, "customer.phone", c.Phone)
			pc.address = customer.CheckAddress(verr, "customer.address", c.Address)
			pc.gstin = customer.CheckGSTIN(verr, "customer.gstin", c.GSTIN)
		}
		p.customer = pc
	}

	p.billDate = strings.TrimSpace(in.BillDate)
	p.notes = customer.CheckText(verr, "notes", in.Notes, maxNotesLen)
	return p, verr.OrNil()
}

func quoteMeta(s string) string { return regexp.QuoteMeta(s) }
