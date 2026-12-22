// Package marketplace serves the public marketplace (milestone M6):
// shops in a PIN code, a shop's products, price comparison across shops
// and categories, plus a shop's payment options for signed-in customers.
// It owns no collection: shops come from the shop module, products from
// the catalogue's marketplace read models. Public responses never carry
// exact stock, purchase prices or bank details.
package marketplace

import (
	"context"
	"slices"
	"strings"
	"unicode/utf8"

	"go.mongodb.org/mongo-driver/v2/bson"

	"github.com/mr-keshavraj/avenza-backend/internal/catalog"
	"github.com/mr-keshavraj/avenza-backend/internal/platform/validation"
	"github.com/mr-keshavraj/avenza-backend/internal/shop"
)

// Shops reads marketplace shops (implemented by the shop service).
type Shops interface {
	MarketShops(ctx context.Context, q shop.MarketQuery) ([]shop.Shop, int64, error)
	MarketShop(ctx context.Context, idOrSlug string) (shop.Shop, error)
	MarketShopIDs(ctx context.Context, pinCode string, limit int64) ([]shop.Shop, error)
}

// Catalog reads marketplace products (implemented by the catalogue service).
type Catalog interface {
	MarketProducts(ctx context.Context, q catalog.MarketQuery) ([]catalog.MarketProduct, int64, error)
	MarketCompare(ctx context.Context, q catalog.MarketQuery) ([]catalog.MarketGroup, int64, error)
	MarketCategories(ctx context.Context, shopIDs []bson.ObjectID) ([]catalog.MarketCategory, error)
	MarketShopCategories(ctx context.Context, shopID bson.ObjectID) ([]catalog.ShopCategory, error)
	MarketProductCounts(ctx context.Context, shopIDs []bson.ObjectID) (map[bson.ObjectID]int64, error)
}

// Service implements the marketplace reads.
type Service struct {
	shops   Shops
	catalog Catalog
}

// NewService creates the marketplace service.
func NewService(shops Shops, cat Catalog) *Service {
	return &Service{shops: shops, catalog: cat}
}

// Limits.
const (
	maxQueryLen = 100
	// maxShopsPerSearch bounds the shops a PIN-code search or category
	// count looks at (a PIN code has far fewer shops).
	maxShopsPerSearch = 500
	// maxShopsEverywhere bounds the shops counted by GET /marketplace/categories without a PIN code.
	maxShopsEverywhere = 2000
)

func cleanText(verr *validation.Error, field, raw string) string {
	t := strings.Join(strings.Fields(raw), " ")
	if utf8.RuneCountInString(t) > maxQueryLen {
		verr.Add(field, "max", "Must be at most 100 characters.")
	}
	return t
}

func checkPin(verr *validation.Error, raw string, required bool) string {
	p := strings.TrimSpace(raw)
	switch {
	case p == "" && required:
		verr.Add("pinCode", "required", "This field is required.")
	case p != "" && !shop.ValidPinCode(p):
		verr.Add("pinCode", "pincode", "Must be a 6-digit PIN code.")
	}
	return p
}

// Page is a requested page (validated by the handler).
type Page struct{ Skip, Limit int64 }

// ShopsQuery is GET /marketplace/shops.
type ShopsQuery struct {
	PinCode, Q string
	Page
}

// ListShops lists the shops on the marketplace in a PIN code, by name.
func (s *Service) ListShops(ctx context.Context, q ShopsQuery) ([]ShopView, int64, error) {
	verr := &validation.Error{}
	pin := checkPin(verr, q.PinCode, true)
	text := cleanText(verr, "q", q.Q)
	if err := verr.OrNil(); err != nil {
		return nil, 0, err
	}
	shops, total, err := s.shops.MarketShops(ctx, shop.MarketQuery{PinCode: pin, Text: text, Skip: q.Skip, Limit: q.Limit})
	if err != nil {
		return nil, 0, err
	}
	ids := make([]bson.ObjectID, 0, len(shops))
	for _, sh := range shops {
		ids = append(ids, sh.ID)
	}
	counts, err := s.catalog.MarketProductCounts(ctx, ids)
	if err != nil {
		return nil, 0, err
	}
	out := make([]ShopView, 0, len(shops))
	for _, sh := range shops {
		out = append(out, toShopView(sh, counts[sh.ID]))
	}
	return out, total, nil
}

// GetShop returns a marketplace shop by ID or slug with its categories.
func (s *Service) GetShop(ctx context.Context, idOrSlug string) (ShopDetailView, error) {
	sh, err := s.shops.MarketShop(ctx, idOrSlug)
	if err != nil {
		return ShopDetailView{}, err
	}
	counts, err := s.catalog.MarketProductCounts(ctx, []bson.ObjectID{sh.ID})
	if err != nil {
		return ShopDetailView{}, err
	}
	cats, err := s.catalog.MarketShopCategories(ctx, sh.ID)
	if err != nil {
		return ShopDetailView{}, err
	}
	v := ShopDetailView{ShopView: toShopView(sh, counts[sh.ID]), Categories: make([]ShopCategoryView, 0, len(cats))}
	for _, c := range cats {
		v.Categories = append(v.Categories, ShopCategoryView{ID: c.ID.Hex(), Name: c.Name, ProductCount: c.ProductCount})
	}
	return v, nil
}

// ProductsQuery is GET /marketplace/shops/{shopId}/products.
type ProductsQuery struct {
	Q, CategoryID, InStock, Sort string
	Page
}

// ShopProducts lists a marketplace shop's visible products.
func (s *Service) ShopProducts(ctx context.Context, shopID string, q ProductsQuery) ([]ProductView, int64, error) {
	verr := &validation.Error{}
	text := cleanText(verr, "q", q.Q)
	var catID *bson.ObjectID
	if raw := strings.TrimSpace(q.CategoryID); raw != "" {
		id, err := bson.ObjectIDFromHex(raw)
		if err != nil {
			verr.Add("categoryId", "objectid", "Must be a category ID.")
		}
		catID = &id
	}
	inStock := false
	switch strings.TrimSpace(q.InStock) {
	case "", "false":
	case "true":
		inStock = true
	default:
		verr.Add("inStock", "boolean", "Must be true or false.")
	}
	sort := strings.TrimSpace(q.Sort)
	switch sort {
	case "":
		sort = catalog.MarketSortName
	case catalog.MarketSortName, catalog.MarketSortPrice, catalog.MarketSortPriceDesc:
	default:
		verr.Add("sort", "oneof", "Must be one of: name, price, -price.")
	}
	if err := verr.OrNil(); err != nil {
		return nil, 0, err
	}
	if _, err := bson.ObjectIDFromHex(shopID); err != nil {
		return nil, 0, shop.ErrNotFound
	}
	sh, err := s.shops.MarketShop(ctx, shopID)
	if err != nil {
		return nil, 0, err
	}
	rows, total, err := s.catalog.MarketProducts(ctx, catalog.MarketQuery{
		ShopIDs: []bson.ObjectID{sh.ID}, Text: text, CategoryID: catID, InStockOnly: inStock, Sort: sort, Skip: q.Skip, Limit: q.Limit,
	})
	if err != nil {
		return nil, 0, err
	}
	out := make([]ProductView, 0, len(rows))
	for _, p := range rows {
		out = append(out, toProductView(p))
	}
	return out, total, nil
}

// SearchQuery is GET /marketplace/products/search.
type SearchQuery struct {
	PinCode, Q, CategoryName string
	Page
}

// Search compares prices of matching products across the visible shops
// of a PIN code, grouped by barcode (else normalised name, unit and pack
// size); offers are cheapest first.
func (s *Service) Search(ctx context.Context, q SearchQuery) ([]ComparedView, int64, error) {
	verr := &validation.Error{}
	pin := checkPin(verr, q.PinCode, true)
	text := cleanText(verr, "q", q.Q)
	catName := cleanText(verr, "categoryName", q.CategoryName)
	if err := verr.OrNil(); err != nil {
		return nil, 0, err
	}
	shops, err := s.shops.MarketShopIDs(ctx, pin, maxShopsPerSearch)
	if err != nil {
		return nil, 0, err
	}
	byID := make(map[bson.ObjectID]shop.Shop, len(shops))
	ids := make([]bson.ObjectID, 0, len(shops))
	for _, sh := range shops {
		byID[sh.ID] = sh
		ids = append(ids, sh.ID)
	}
	groups, total, err := s.catalog.MarketCompare(ctx, catalog.MarketQuery{
		ShopIDs: ids, Text: text, CategoryName: catName, Skip: q.Skip, Limit: q.Limit,
	})
	if err != nil {
		return nil, 0, err
	}
	out := make([]ComparedView, 0, len(groups))
	for _, g := range groups {
		out = append(out, toComparedView(g, byID))
	}
	return out, total, nil
}

// Categories counts marketplace products and shops per category name,
// in one PIN code or everywhere.
func (s *Service) Categories(ctx context.Context, pinCode string) ([]CategoryCountView, error) {
	verr := &validation.Error{}
	pin := checkPin(verr, pinCode, false)
	if err := verr.OrNil(); err != nil {
		return nil, err
	}
	limit := int64(maxShopsPerSearch)
	if pin == "" {
		limit = maxShopsEverywhere
	}
	shops, err := s.shops.MarketShopIDs(ctx, pin, limit)
	if err != nil {
		return nil, err
	}
	ids := make([]bson.ObjectID, 0, len(shops))
	for _, sh := range shops {
		ids = append(ids, sh.ID)
	}
	cats, err := s.catalog.MarketCategories(ctx, ids)
	if err != nil {
		return nil, err
	}
	out := make([]CategoryCountView, 0, len(cats))
	for _, c := range cats {
		out = append(out, CategoryCountView{Name: c.Name, ProductCount: c.ProductCount, ShopCount: c.ShopCount})
	}
	return out, nil
}

// PaymentOptions returns how a signed-in customer can pay a marketplace
// shop: only modes that are switched on and filled in. Bank details are
// returned only here (never on public endpoints).
func (s *Service) PaymentOptions(ctx context.Context, shopID string) (PaymentOptionsView, error) {
	if _, err := bson.ObjectIDFromHex(shopID); err != nil {
		return PaymentOptionsView{}, shop.ErrNotFound
	}
	sh, err := s.shops.MarketShop(ctx, shopID)
	if err != nil {
		return PaymentOptionsView{}, err
	}
	return ToPaymentOptions(sh), nil
}

// ToPaymentOptions renders the shop's available payment modes.
func ToPaymentOptions(sh shop.Shop) PaymentOptionsView {
	pay := sh.Settings.Payment
	m := pay.AvailableModes()
	v := PaymentOptionsView{AcceptCash: m.Cash, AcceptUPI: m.UPI, AcceptBankTransfer: m.Bank}
	if m.UPI {
		v.UPIID, v.UPIName, v.HasQRImage = strPtr(pay.UPIID), strPtr(pay.UPIName), pay.HasQRImage
		if pay.HasQRImage {
			u := shop.QRImagePath(sh.ID)
			v.QRImageURL = &u
		}
	}
	if m.Bank {
		b := pay.Bank
		v.Bank = &shop.BankView{AccountName: b.AccountName, AccountNumber: b.AccountNumber, IFSC: b.IFSC, BankName: b.BankName, Branch: strPtr(b.Branch)}
	}
	return v
}

// sortOffers orders offers cheapest first, then by shop name.
func sortOffers(offers []OfferView) {
	slices.SortStableFunc(offers, func(a, b OfferView) int {
		switch {
		case a.SellingPricePaise != b.SellingPricePaise:
			if a.SellingPricePaise < b.SellingPricePaise {
				return -1
			}
			return 1
		case a.ShopName != b.ShopName:
			return strings.Compare(a.ShopName, b.ShopName)
		}
		return strings.Compare(a.ProductID, b.ProductID)
	})
}
