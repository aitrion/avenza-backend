package marketplace

import (
	"go.mongodb.org/mongo-driver/v2/bson"

	"github.com/mr-keshavraj/avenza-backend/internal/catalog"
	"github.com/mr-keshavraj/avenza-backend/internal/shop"
)

// ShopAddressView is MarketShop.address.
type ShopAddressView struct {
	Line1    string `json:"line1"`
	City     string `json:"city"`
	District string `json:"district"`
	State    string `json:"state"`
	PinCode  string `json:"pinCode"`
}

// ShopView is the API's MarketShop schema.
type ShopView struct {
	ID              string             `json:"id"`
	Slug            string             `json:"slug"`
	Name            string             `json:"name"`
	BusinessType    *string            `json:"businessType"`
	Address         ShopAddressView    `json:"address"`
	Location        *shop.LocationView `json:"location"`
	Phone           *string            `json:"phone"`
	AcceptsOrders   bool               `json:"acceptsOrders"`
	AcceptsRequests bool               `json:"acceptsRequests"`
	OffersDelivery  bool               `json:"offersDelivery"`
	ProductCount    int64              `json:"productCount"`
}

// ShopCategoryView is one entry of MarketShopDetail.categories.
type ShopCategoryView struct {
	ID           string `json:"id"`
	Name         string `json:"name"`
	ProductCount int64  `json:"productCount"`
}

// ShopDetailView is GET /marketplace/shops/{shopIdOrSlug}: MarketShop plus categories.
type ShopDetailView struct {
	ShopView
	Categories []ShopCategoryView `json:"categories"`
}

// ProductView is the API's MarketProduct schema. It never carries the
// stock count, only flags.
type ProductView struct {
	ID                string  `json:"id"`
	ShopID            string  `json:"shopId"`
	Name              string  `json:"name"`
	Brand             *string `json:"brand"`
	CategoryName      *string `json:"categoryName"`
	Unit              string  `json:"unit"`
	PackSize          *string `json:"packSize"`
	SellingPricePaise int64   `json:"sellingPricePaise"`
	MRPPaise          *int64  `json:"mrpPaise"`
	InStock           bool    `json:"inStock"`
	LowStock          bool    `json:"lowStock"`
}

// OfferView is one shop's price in a ComparedProduct.
type OfferView struct {
	ShopID            string `json:"shopId"`
	ShopName          string `json:"shopName"`
	City              string `json:"city"`
	ProductID         string `json:"productId"`
	SellingPricePaise int64  `json:"sellingPricePaise"`
	MRPPaise          *int64 `json:"mrpPaise"`
	InStock           bool   `json:"inStock"`
}

// ComparedView is the API's ComparedProduct schema.
type ComparedView struct {
	Key           string      `json:"key"`
	Name          string      `json:"name"`
	Brand         *string     `json:"brand"`
	Unit          string      `json:"unit"`
	PackSize      *string     `json:"packSize"`
	MinPricePaise int64       `json:"minPricePaise"`
	MaxPricePaise int64       `json:"maxPricePaise"`
	Offers        []OfferView `json:"offers"`
}

// CategoryCountView is one entry of GET /marketplace/categories.
type CategoryCountView struct {
	Name         string `json:"name"`
	ProductCount int64  `json:"productCount"`
	ShopCount    int64  `json:"shopCount"`
}

// PaymentOptionsView is GET /marketplace/shops/{shopId}/payment-options.
type PaymentOptionsView struct {
	AcceptCash         bool           `json:"acceptCash"`
	AcceptUPI          bool           `json:"acceptUpi"`
	AcceptBankTransfer bool           `json:"acceptBankTransfer"`
	UPIID              *string        `json:"upiId"`
	UPIName            *string        `json:"upiName"`
	HasQRImage         bool           `json:"hasQrImage"`
	QRImageURL         *string        `json:"qrImageUrl"`
	Bank               *shop.BankView `json:"bank"`
}

func strPtr(s string) *string {
	if s == "" {
		return nil
	}
	return &s
}

func toShopView(sh shop.Shop, productCount int64) ShopView {
	v := ShopView{
		ID: sh.ID.Hex(), Slug: sh.Slug, Name: sh.Name, BusinessType: strPtr(sh.BusinessType),
		Address: ShopAddressView{
			Line1: sh.Address.Line1, City: sh.Address.City, District: sh.Address.District, State: sh.Address.State, PinCode: sh.Address.PinCode,
		},
		Phone: strPtr(sh.Contact.Phone),
		// acceptsRequests is not used in V1: it mirrors acceptsOrders.
		AcceptsOrders: sh.Marketplace.AcceptsOrders, AcceptsRequests: sh.Marketplace.AcceptsOrders,
		OffersDelivery: sh.Marketplace.OffersDelivery, ProductCount: productCount,
	}
	if sh.Location != nil {
		if lat, lng, ok := sh.Location.LatLng(); ok {
			v.Location = &shop.LocationView{Lat: lat, Lng: lng}
		}
	}
	return v
}

// stockFlags turns an exact stock level into the public flags.
func stockFlags(available int64) (inStock, lowStock bool) {
	inStock = available > 0
	return inStock, inStock && available <= catalog.MarketLowStockMax
}

func toProductView(p catalog.MarketProduct) ProductView {
	in, low := stockFlags(p.Available)
	return ProductView{
		ID: p.ID.Hex(), ShopID: p.ShopID.Hex(), Name: p.Name, Brand: strPtr(p.Brand), CategoryName: strPtr(p.CategoryName),
		Unit: string(p.Unit), PackSize: strPtr(p.PackSize), SellingPricePaise: p.SellingPricePaise, MRPPaise: p.MRPPaise,
		InStock: in, LowStock: low,
	}
}

func toComparedView(g catalog.MarketGroup, shops map[bson.ObjectID]shop.Shop) ComparedView {
	v := ComparedView{
		Key: g.Key, Name: g.Name, Brand: strPtr(g.Brand), Unit: string(g.Unit), PackSize: strPtr(g.PackSize),
		MinPricePaise: g.MinPricePaise, MaxPricePaise: g.MaxPricePaise, Offers: make([]OfferView, 0, len(g.Offers)),
	}
	for _, o := range g.Offers {
		sh := shops[o.ShopID]
		in, _ := stockFlags(o.Available)
		v.Offers = append(v.Offers, OfferView{
			ShopID: o.ShopID.Hex(), ShopName: sh.Name, City: sh.Address.City, ProductID: o.ProductID.Hex(),
			SellingPricePaise: o.SellingPricePaise, MRPPaise: o.MRPPaise, InStock: in,
		})
	}
	sortOffers(v.Offers)
	return v
}
