package catalog

import (
	"time"

	"go.mongodb.org/mongo-driver/v2/bson"

	"github.com/mr-keshavraj/avenza-backend/internal/inventory"
	"github.com/mr-keshavraj/avenza-backend/internal/membership"
	"github.com/mr-keshavraj/avenza-backend/internal/platform/authctx"
)

// Caller is who calls a catalogue operation, from the request's tenant.
type Caller struct {
	ShopID bson.ObjectID
	UserID bson.ObjectID
	Role   string
	// CanViewCost: catalog.cost.view (purchase prices, stock value).
	CanViewCost bool
	// CanUpdatePrice: catalog.price.update (price and tax edits).
	CanUpdatePrice bool
}

// CallerFrom builds a Caller from the request's tenant.
func CallerFrom(t authctx.Tenant) Caller {
	return Caller{
		ShopID: t.ShopID, UserID: t.UserID, Role: t.Role,
		CanViewCost:    t.Has(membership.PermCatalogCostView),
		CanUpdatePrice: t.Has(membership.PermCatalogPriceUpdate),
	}
}

func (c Caller) stockActor() inventory.Actor {
	return inventory.Actor{UserID: c.UserID, Role: c.Role}
}

// CategoryView is the API's Category schema.
type CategoryView struct {
	ID           string         `json:"id"`
	Name         string         `json:"name"`
	Slug         string         `json:"slug"`
	ParentID     *string        `json:"parentId"`
	SortOrder    int            `json:"sortOrder"`
	Status       CategoryStatus `json:"status"`
	ProductCount int64          `json:"productCount"`
	CreatedAt    time.Time      `json:"createdAt"`
	UpdatedAt    time.Time      `json:"updatedAt"`
}

// ToCategoryView renders a category.
func ToCategoryView(c Category, productCount int64) CategoryView {
	v := CategoryView{
		ID: c.ID.Hex(), Name: c.Name, Slug: c.Slug, SortOrder: c.SortOrder, Status: c.Status,
		ProductCount: productCount, CreatedAt: c.CreatedAt.UTC(), UpdatedAt: c.UpdatedAt.UTC(),
	}
	if c.ParentID != nil {
		id := c.ParentID.Hex()
		v.ParentID = &id
	}
	return v
}

// StockView is the API's Stock schema.
type StockView struct {
	Available         int64 `json:"available"`
	Reserved          int64 `json:"reserved"`
	LowStockThreshold int64 `json:"lowStockThreshold"`
	IsLow             bool  `json:"isLow"`
	IsOut             bool  `json:"isOut"`
}

// ToStockView renders a stock level.
func ToStockView(l inventory.Level) StockView {
	return StockView{
		Available: l.Available, Reserved: l.Reserved, LowStockThreshold: l.LowStockThreshold,
		IsLow: l.IsLow(), IsOut: l.IsOut(),
	}
}

// ProductView is the API's Product schema.
type ProductView struct {
	ID                 string        `json:"id"`
	Name               string        `json:"name"`
	Description        *string       `json:"description"`
	Brand              *string       `json:"brand"`
	CategoryID         *string       `json:"categoryId"`
	CategoryName       *string       `json:"categoryName"`
	SKU                string        `json:"sku"`
	Barcode            *string       `json:"barcode"`
	Unit               Unit          `json:"unit"`
	PackSize           *string       `json:"packSize"`
	SellingPricePaise  int64         `json:"sellingPricePaise"`
	MRPPaise           *int64        `json:"mrpPaise"`
	PurchasePricePaise *int64        `json:"purchasePricePaise"`
	TaxRateBps         int           `json:"taxRateBps"`
	HSNCode            *string       `json:"hsnCode"`
	BatchNo            *string       `json:"batchNo"`
	ExpiryDate         *string       `json:"expiryDate"`
	Status             ProductStatus `json:"status"`
	MarketplaceVisible bool          `json:"marketplaceVisible"`
	Stock              StockView     `json:"stock"`
	Version            int64         `json:"version"`
	CreatedAt          time.Time     `json:"createdAt"`
	UpdatedAt          time.Time     `json:"updatedAt"`
}

func optional(s string) *string {
	if s == "" {
		return nil
	}
	return &s
}

func copyInt64(p *int64) *int64 {
	if p == nil {
		return nil
	}
	v := *p
	return &v
}

// ToProductView renders a product for a caller. The purchase price is
// null unless the caller has catalog.cost.view. categoryName is empty
// when the product has no category (or it was not loaded).
func ToProductView(p Product, categoryName string, stock inventory.Level, c Caller) ProductView {
	v := ProductView{
		ID: p.ID.Hex(), Name: p.Name, Description: optional(p.Description), Brand: optional(p.Brand),
		SKU: p.SKU, Barcode: optional(p.Barcode), Unit: p.Unit, PackSize: optional(p.PackSize),
		SellingPricePaise: p.SellingPricePaise, MRPPaise: copyInt64(p.MRPPaise),
		TaxRateBps: p.TaxRateBps, HSNCode: optional(p.HSNCode), BatchNo: optional(p.BatchNo),
		ExpiryDate: optional(p.ExpiryDate), Status: p.Status, MarketplaceVisible: p.MarketplaceVisible,
		Stock: ToStockView(stock), Version: p.Version, CreatedAt: p.CreatedAt.UTC(), UpdatedAt: p.UpdatedAt.UTC(),
	}
	if c.CanViewCost {
		v.PurchasePricePaise = copyInt64(p.PurchasePricePaise)
	}
	if p.CategoryID != nil {
		id := p.CategoryID.Hex()
		v.CategoryID = &id
		v.CategoryName = optional(categoryName)
	}
	return v
}

// SummaryView is the API's InventorySummary schema.
type SummaryView struct {
	Products        int64  `json:"products"`
	ActiveProducts  int64  `json:"activeProducts"`
	TotalUnits      int64  `json:"totalUnits"`
	LowStockCount   int64  `json:"lowStockCount"`
	OutOfStockCount int64  `json:"outOfStockCount"`
	StockValuePaise *int64 `json:"stockValuePaise"`
}

// ToSummaryView renders the summary; the stock value is null unless the
// caller has catalog.cost.view.
func ToSummaryView(t StockTotals, c Caller) SummaryView {
	v := SummaryView{
		Products: t.Products, ActiveProducts: t.ActiveProducts, TotalUnits: t.TotalUnits,
		LowStockCount: t.LowStockCount, OutOfStockCount: t.OutOfStockCount,
	}
	if c.CanViewCost {
		val := t.StockValuePaise
		v.StockValuePaise = &val
	}
	return v
}
