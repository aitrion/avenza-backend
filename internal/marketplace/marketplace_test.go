package marketplace

import (
	"testing"

	"go.mongodb.org/mongo-driver/v2/bson"

	"github.com/mr-keshavraj/avenza-backend/internal/shop"
)

func TestStockFlags(t *testing.T) {
	for avail, want := range map[int64][2]bool{-1: {false, false}, 0: {false, false}, 1: {true, true}, 5: {true, true}, 6: {true, false}} {
		in, low := stockFlags(avail)
		if in != want[0] || low != want[1] {
			t.Errorf("stockFlags(%d) = %v %v", avail, in, low)
		}
	}
}

func TestSortOffers(t *testing.T) {
	offers := []OfferView{
		{ShopName: "B", ProductID: "1", SellingPricePaise: 1200},
		{ShopName: "C", ProductID: "2", SellingPricePaise: 1000},
		{ShopName: "A", ProductID: "3", SellingPricePaise: 1200},
	}
	sortOffers(offers)
	if offers[0].ShopName != "C" || offers[1].ShopName != "A" || offers[2].ShopName != "B" {
		t.Errorf("order: %+v", offers)
	}
}

func TestToPaymentOptions(t *testing.T) {
	bank := &shop.BankAccount{AccountName: "S", AccountNumber: "123456789012", IFSC: "SBIN0001234", BankName: "SBI"}
	sh := shop.Shop{ID: bson.NewObjectID(), Settings: shop.Settings{Payment: shop.PaymentSettings{
		AcceptCash: true, AcceptUPI: true, AcceptBankTransfer: false, UPIID: "s@okaxis", HasQRImage: true, Bank: bank,
	}}}
	v := ToPaymentOptions(sh)
	if !v.AcceptCash || !v.AcceptUPI || v.AcceptBankTransfer || v.Bank != nil || *v.UPIID != "s@okaxis" || v.UPIName != nil ||
		!v.HasQRImage || *v.QRImageURL != shop.QRImagePath(sh.ID) {
		t.Errorf("upi only: %+v", v)
	}
	sh.Settings.Payment = shop.PaymentSettings{AcceptUPI: true, AcceptBankTransfer: true, Bank: bank}
	v = ToPaymentOptions(sh)
	// UPI is on but has neither an ID nor a QR image: not offered.
	if v.AcceptCash || v.AcceptUPI || v.UPIID != nil || !v.AcceptBankTransfer || v.Bank == nil || v.Bank.AccountNumber != "123456789012" {
		t.Errorf("bank only: %+v", v)
	}
}
