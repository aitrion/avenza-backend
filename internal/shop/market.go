package shop

import (
	"context"
	"regexp"

	"go.mongodb.org/mongo-driver/v2/bson"
)

// This file is the shop side of the public marketplace (M6): which shops
// customers can see and order from, and which payment modes a shop really
// offers.

// Payment modes a customer can choose at checkout (no payment gateway).
const (
	ModeCash         = "cash"
	ModeUPI          = "upi"
	ModeBankTransfer = "bank_transfer"
)

// ValidMode reports whether m is a checkout payment mode.
func ValidMode(m string) bool {
	return m == ModeCash || m == ModeUPI || m == ModeBankTransfer
}

// Modes are the payment modes a shop has switched on *and* filled in.
type Modes struct {
	Cash bool
	UPI  bool // UPI ID or QR image present
	Bank bool // bank account present
}

// AvailableModes returns the modes customers may use: enabled and with
// their details present (a mode switched on without details is ignored).
func (p PaymentSettings) AvailableModes() Modes {
	return Modes{
		Cash: p.AcceptCash,
		UPI:  p.AcceptUPI && (p.UPIID != "" || p.HasQRImage),
		Bank: p.AcceptBankTransfer && p.Bank != nil,
	}
}

// Accepts reports whether mode is available.
func (m Modes) Accepts(mode string) bool {
	switch mode {
	case ModeCash:
		return m.Cash
	case ModeUPI:
		return m.UPI
	case ModeBankTransfer:
		return m.Bank
	}
	return false
}

// OnMarketplace reports whether customers can see the shop: the platform
// marketplace is on, the shop is accessible (active and within its
// validity) and the owner made it visible.
func OnMarketplace(sh Shop, platformEnabled bool, today string) bool {
	return platformEnabled && sh.Marketplace.Visible && Evaluate(sh, today).Access == AccessOK
}

// marketFilter matches shops on the marketplace on the given day (the
// platform switch is checked by the caller). It mirrors OnMarketplace.
func marketFilter(today string) bson.D {
	return bson.D{
		{Key: "status", Value: bson.D{{Key: "$in", Value: activeStatuses}}},
		{Key: "marketplace.visible", Value: true},
		{Key: "validFrom", Value: bson.D{{Key: "$not", Value: bson.D{{Key: "$gt", Value: today}}}}},
		notExpired(today),
	}
}

// MarketQuery is a validated marketplace shop search.
type MarketQuery struct {
	PinCode string // required, 6 digits
	Text    string // cleaned; matched against the shop name and business type
	Skip    int64
	Limit   int64
}

// MarketShops lists the visible shops in a PIN code by name (nothing when
// the platform marketplace is off).
func (s *Service) MarketShops(ctx context.Context, q MarketQuery) ([]Shop, int64, error) {
	on, err := s.platform.MarketplaceEnabled(ctx)
	if err != nil || !on {
		return []Shop{}, 0, err
	}
	filter := append(marketFilter(Today(s.now())), bson.E{Key: "address.pinCode", Value: q.PinCode})
	if q.Text != "" {
		p := bson.Regex{Pattern: regexp.QuoteMeta(q.Text), Options: "i"}
		filter = append(filter, bson.E{Key: "$or", Value: bson.A{
			bson.D{{Key: "name", Value: p}}, bson.D{{Key: "businessType", Value: p}},
		}})
	}
	shops, total, err := s.repo.List(ctx, ListOptions{
		Filter: filter, Sort: bson.D{{Key: "name", Value: 1}, {Key: "_id", Value: 1}}, Collate: true, Skip: q.Skip, Limit: q.Limit,
	})
	if shops == nil {
		shops = []Shop{}
	}
	return shops, total, err
}

// MarketShopIDs returns the shops on the marketplace (in a PIN code, or
// everywhere when pinCode is empty), at most limit of them, by name.
func (s *Service) MarketShopIDs(ctx context.Context, pinCode string, limit int64) ([]Shop, error) {
	on, err := s.platform.MarketplaceEnabled(ctx)
	if err != nil || !on {
		return nil, err
	}
	filter := marketFilter(Today(s.now()))
	if pinCode != "" {
		filter = append(filter, bson.E{Key: "address.pinCode", Value: pinCode})
	}
	shops, _, err := s.repo.List(ctx, ListOptions{
		Filter: filter, Sort: bson.D{{Key: "name", Value: 1}, {Key: "_id", Value: 1}}, Collate: true, Limit: limit,
	})
	return shops, err
}

// MarketShop loads a shop that is on the marketplace by ID or slug.
// ErrNotFound when it does not exist or customers can't see it, so a
// hidden shop is indistinguishable from an unknown one.
func (s *Service) MarketShop(ctx context.Context, idOrSlug string) (Shop, error) {
	var sh Shop
	var err error
	if id, perr := bson.ObjectIDFromHex(idOrSlug); perr == nil {
		sh, err = s.repo.FindByID(ctx, id)
	} else {
		sh, err = s.repo.FindBySlug(ctx, idOrSlug)
	}
	if err != nil {
		return Shop{}, err
	}
	on, err := s.platform.MarketplaceEnabled(ctx)
	if err != nil {
		return Shop{}, err
	}
	if !OnMarketplace(sh, on, Today(s.now())) {
		return Shop{}, ErrNotFound
	}
	return sh, nil
}
