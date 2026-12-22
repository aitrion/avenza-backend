package order

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"strings"
	"unicode/utf8"

	"go.mongodb.org/mongo-driver/v2/bson"

	"github.com/mr-keshavraj/avenza-backend/internal/billing"
	"github.com/mr-keshavraj/avenza-backend/internal/platform/validation"
	"github.com/mr-keshavraj/avenza-backend/internal/shop"
)

// ItemInput is one cart line.
type ItemInput struct {
	ProductID string `json:"productId"`
	Quantity  int64  `json:"quantity"`
}

// PaymentInput is the chosen payment mode and an optional UPI / bank reference.
type PaymentInput struct {
	Mode      string `json:"mode"`
	Reference string `json:"reference,omitempty"`
}

// PlaceInput is the body of POST /orders and /orders/preview.
type PlaceInput struct {
	ShopID          string        `json:"shopId"`
	Fulfilment      string        `json:"fulfilment"`
	DeliveryAddress string        `json:"deliveryAddress,omitempty"`
	Note            string        `json:"note,omitempty"`
	Items           []ItemInput   `json:"items"`
	Payment         *PaymentInput `json:"payment"`
}

// ReasonInput is the body of reject and cancel.
type ReasonInput struct {
	Reason string `json:"reason"`
}

// ReferenceInput is the body of POST /orders/{orderId}/payment-reference.
type ReferenceInput struct {
	Reference string `json:"reference"`
}

// ConfirmInput is the body of confirm-payment.
type ConfirmInput struct {
	Method string `json:"method,omitempty"`
}

// NoteInput is the body of payment-not-received.
type NoteInput struct {
	Note string `json:"note"`
}

// CompleteInput is the body of complete. Both fields are required unless
// the payment is already paid.
type CompleteInput struct {
	PaymentMethod string `json:"paymentMethod,omitempty"`
	PaidPaise     *int64 `json:"paidPaise,omitempty"`
}

// RequestHash fingerprints a place request so a retry with the same
// Idempotency-Key can be told from a different request reusing it.
func RequestHash(in PlaceInput) string {
	b, _ := json.Marshal(in)
	sum := sha256.Sum256(b)
	return hex.EncodeToString(sum[:])
}

// CheckKey validates an Idempotency-Key header value: 1-128 visible ASCII characters.
func CheckKey(raw string) (string, error) {
	return billing.CheckKey(raw)
}

func text(verr *validation.Error, field, raw string, maxLen int) string {
	t := strings.TrimSpace(raw)
	if utf8.RuneCountInString(t) > maxLen {
		verr.Add(field, "max", fmt.Sprintf("Must be at most %d characters.", maxLen))
	}
	return t
}

// requiredText is text that must not be empty.
func requiredText(verr *validation.Error, field, raw string, maxLen int) string {
	t := text(verr, field, raw, maxLen)
	if t == "" {
		verr.Add(field, "required", "This field is required.")
	}
	return t
}

// CheckReference trims a UPI transaction ID / UTR / bank reference.
func CheckReference(verr *validation.Error, field, raw string) string {
	r := text(verr, field, raw, maxReferenceLen)
	for _, c := range r {
		if c < ' ' || c == 0x7f {
			verr.Add(field, "printable", "Must not contain control characters.")
			break
		}
	}
	return r
}

type parsedItem struct {
	productID bson.ObjectID
	quantity  int64
}

type parsedPlace struct {
	shopID     bson.ObjectID
	fulfilment string
	address    string
	note       string
	items      []parsedItem
	mode       string
	reference  string
}

// parsePlace validates the request's shape (no database reads).
func parsePlace(in PlaceInput) (parsedPlace, error) {
	verr := &validation.Error{}
	var p parsedPlace
	id, err := bson.ObjectIDFromHex(strings.TrimSpace(in.ShopID))
	if err != nil {
		verr.Add("shopId", "objectid", "Must be a shop ID.")
	}
	p.shopID = id

	switch in.Fulfilment {
	case FulfilmentPickup, FulfilmentDelivery:
		p.fulfilment = in.Fulfilment
	case "":
		verr.Add("fulfilment", "required", "This field is required.")
	default:
		verr.Add("fulfilment", "oneof", "Must be pickup or delivery.")
	}
	address := text(verr, "deliveryAddress", in.DeliveryAddress, maxAddressLen)
	if p.fulfilment == FulfilmentDelivery {
		if address == "" {
			verr.Add("deliveryAddress", "required", "A delivery address is required for delivery.")
		}
		p.address = address
	}
	p.note = text(verr, "note", in.Note, maxNoteLen)

	switch {
	case len(in.Items) == 0:
		verr.Add("items", "required", "Add at least one item.")
	case len(in.Items) > MaxLines:
		verr.Add("items", "max", fmt.Sprintf("An order can have at most %d items.", MaxLines))
	}
	seen := map[bson.ObjectID]bool{}
	for i, it := range in.Items {
		f := func(name string) string { return fmt.Sprintf("items[%d].%s", i, name) }
		pid, err := bson.ObjectIDFromHex(it.ProductID)
		if err != nil {
			verr.Add(f("productId"), "objectid", "Must be a product ID.")
		} else if seen[pid] {
			verr.Add(f("productId"), "unique", "This product is already in the order; change its quantity instead.")
		}
		seen[pid] = true
		if it.Quantity < 1 || it.Quantity > MaxLineQuantity {
			verr.Add(f("quantity"), "range", fmt.Sprintf("Must be a whole number from 1 to %d.", MaxLineQuantity))
		}
		p.items = append(p.items, parsedItem{productID: pid, quantity: it.Quantity})
	}

	if in.Payment == nil {
		verr.Add("payment", "required", "This field is required.")
	} else {
		switch {
		case in.Payment.Mode == "":
			verr.Add("payment.mode", "required", "This field is required.")
		case !shop.ValidMode(in.Payment.Mode):
			verr.Add("payment.mode", "oneof", "Must be one of: cash, upi, bank_transfer.")
		}
		p.mode = in.Payment.Mode
		p.reference = CheckReference(verr, "payment.reference", in.Payment.Reference)
		if p.reference != "" && p.mode == shop.ModeCash {
			verr.Add("payment.reference", "excluded", "A payment reference is only used for UPI or bank transfer.")
		}
	}
	return p, verr.OrNil()
}
