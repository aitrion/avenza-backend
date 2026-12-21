package khata

import (
	"time"

	"go.mongodb.org/mongo-driver/v2/bson"
)

// ActorView is the API's KhataEntry.createdBy.
type ActorView struct {
	Name string `json:"name"`
}

// AllocationView is one bill a payment was applied to.
type AllocationView struct {
	BillID        string `json:"billId"`
	InvoiceNumber string `json:"invoiceNumber"`
	AmountPaise   int64  `json:"amountPaise"`
}

// EntryView is the API's KhataEntry schema.
type EntryView struct {
	ID                string           `json:"id"`
	ShopCustomerID    string           `json:"shopCustomerId"`
	Type              EntryType        `json:"type"`
	AmountPaise       int64            `json:"amountPaise"`
	Method            *string          `json:"method"`
	BillID            *string          `json:"billId"`
	InvoiceNumber     *string          `json:"invoiceNumber"`
	Note              *string          `json:"note"`
	EntryDate         string           `json:"entryDate"`
	CreatedBy         ActorView        `json:"createdBy"`
	BalanceAfterPaise int64            `json:"balanceAfterPaise"`
	ReversedEntryID   *string          `json:"reversedEntryId"`
	CreatedAt         time.Time        `json:"createdAt"`
	Allocations       []AllocationView `json:"allocations"`
	// ReversedByEntryID is the reversal of this entry, if it was reversed.
	ReversedByEntryID *string `json:"reversedByEntryId"`
}

func strPtr(s string) *string {
	if s == "" {
		return nil
	}
	return &s
}

func idPtr(id *bson.ObjectID) *string {
	if id == nil {
		return nil
	}
	h := id.Hex()
	return &h
}

// ToEntryView renders an entry; reversedBy is its reversal, if any.
func ToEntryView(e Entry, reversedBy *bson.ObjectID) EntryView {
	allocs := make([]AllocationView, 0, len(e.Allocations))
	for _, a := range e.Allocations {
		allocs = append(allocs, AllocationView{BillID: a.BillID.Hex(), InvoiceNumber: a.InvoiceNumber, AmountPaise: a.AmountPaise})
	}
	return EntryView{
		ID: e.ID.Hex(), ShopCustomerID: e.ShopCustomerID.Hex(), Type: e.Type, AmountPaise: e.AmountPaise,
		Method: strPtr(e.Method), BillID: idPtr(e.BillID), InvoiceNumber: strPtr(e.InvoiceNumber), Note: strPtr(e.Note),
		EntryDate: e.EntryDate, CreatedBy: ActorView{Name: e.CreatedBy.Name}, BalanceAfterPaise: e.BalanceAfterPaise,
		ReversedEntryID: idPtr(e.ReversedEntryID), CreatedAt: e.CreatedAt.UTC(), Allocations: allocs,
		ReversedByEntryID: idPtr(reversedBy),
	}
}
