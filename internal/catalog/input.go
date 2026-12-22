package catalog

import "github.com/mr-keshavraj/avenza-backend/internal/platform/patch"

// The input types below are bound directly from JSON request bodies. All
// business validation happens in the service, which reports field errors
// with these JSON paths.

// CategoryInput is POST /shops/{shopId}/categories.
type CategoryInput struct {
	Name      string `json:"name"`
	ParentID  string `json:"parentId"`
	SortOrder *int   `json:"sortOrder"`
}

// CategoryPatch is PATCH /shops/{shopId}/categories/{categoryId}.
type CategoryPatch struct {
	Name      *string `json:"name"`
	SortOrder *int    `json:"sortOrder"`
	Status    *string `json:"status"`
}

// ProductInput is POST /shops/{shopId}/products.
type ProductInput struct {
	Name               string `json:"name"`
	Description        string `json:"description"`
	Brand              string `json:"brand"`
	CategoryID         string `json:"categoryId"`
	SKU                string `json:"sku"`
	Barcode            string `json:"barcode"`
	Unit               string `json:"unit"`
	PackSize           string `json:"packSize"`
	SellingPricePaise  *int64 `json:"sellingPricePaise"`
	MRPPaise           *int64 `json:"mrpPaise"`
	PurchasePricePaise *int64 `json:"purchasePricePaise"`
	TaxRateBps         *int   `json:"taxRateBps"`
	HSNCode            string `json:"hsnCode"`
	BatchNo            string `json:"batchNo"`
	ExpiryDate         string `json:"expiryDate"`
	Status             string `json:"status"`
	MarketplaceVisible *bool  `json:"marketplaceVisible"`
	OpeningStock       *int64 `json:"openingStock"`
	LowStockThreshold  *int64 `json:"lowStockThreshold"`
}

// ProductPatch is PATCH /shops/{shopId}/products/{productId}. Absent
// fields are unchanged; null (or "") clears an optional field. Version is
// required: the version the client last read.
type ProductPatch struct {
	Version            *int64              `json:"version"`
	Name               patch.Field[string] `json:"name"`
	Description        patch.Field[string] `json:"description"`
	Brand              patch.Field[string] `json:"brand"`
	CategoryID         patch.Field[string] `json:"categoryId"`
	SKU                patch.Field[string] `json:"sku"`
	Barcode            patch.Field[string] `json:"barcode"`
	Unit               patch.Field[string] `json:"unit"`
	PackSize           patch.Field[string] `json:"packSize"`
	SellingPricePaise  patch.Field[int64]  `json:"sellingPricePaise"`
	MRPPaise           patch.Field[int64]  `json:"mrpPaise"`
	PurchasePricePaise patch.Field[int64]  `json:"purchasePricePaise"`
	TaxRateBps         patch.Field[int]    `json:"taxRateBps"`
	HSNCode            patch.Field[string] `json:"hsnCode"`
	BatchNo            patch.Field[string] `json:"batchNo"`
	ExpiryDate         patch.Field[string] `json:"expiryDate"`
	MarketplaceVisible *bool               `json:"marketplaceVisible"`
	LowStockThreshold  *int64              `json:"lowStockThreshold"`
}

// StockInInput is POST /shops/{shopId}/products/{productId}/stock-in.
type StockInInput struct {
	Quantity           *int64 `json:"quantity"`
	PurchasePricePaise *int64 `json:"purchasePricePaise"`
	BatchNo            string `json:"batchNo"`
	ExpiryDate         string `json:"expiryDate"`
	Note               string `json:"note"`
}

// AdjustInput is POST /shops/{shopId}/products/{productId}/adjust.
type AdjustInput struct {
	Reason          string `json:"reason"`
	Delta           *int64 `json:"delta"`
	CountedQuantity *int64 `json:"countedQuantity"`
	Note            string `json:"note"`
}
