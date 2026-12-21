// Package catalog owns a shop's categories and products (the categories
// and products collections). It never writes stock: opening stock,
// stock-in and adjustments go through the inventory service, and product
// reads attach stock from it. Price and tax edits need
// catalog.price.update; purchase prices are shown only with
// catalog.cost.view.
package catalog

import (
	"errors"
	"time"

	"go.mongodb.org/mongo-driver/v2/bson"
)

// Collection names owned by this module.
const (
	CollectionCategories = "categories"
	CollectionProducts   = "products"
)

// CategoryStatus is a category's lifecycle state.
type CategoryStatus string

// Category states. Categories are archived, never deleted.
const (
	CategoryActive   CategoryStatus = "active"
	CategoryArchived CategoryStatus = "archived"
)

// Category is the categories document.
type Category struct {
	ID        bson.ObjectID  `bson:"_id"`
	ShopID    bson.ObjectID  `bson:"shopId"`
	Name      string         `bson:"name"`
	Slug      string         `bson:"slug"`
	ParentID  *bson.ObjectID `bson:"parentId,omitempty"`
	SortOrder int            `bson:"sortOrder"`
	Status    CategoryStatus `bson:"status"`
	CreatedAt time.Time      `bson:"createdAt"`
	UpdatedAt time.Time      `bson:"updatedAt"`
}

// ProductStatus is a product's lifecycle state.
type ProductStatus string

// Product states. Products are deactivated, never deleted.
const (
	ProductActive   ProductStatus = "active"
	ProductInactive ProductStatus = "inactive"
)

// Unit is the unit a product's quantities are counted in.
type Unit string

// Units (quantities are whole numbers of the unit).
const (
	UnitPcs   Unit = "pcs"
	UnitBox   Unit = "box"
	UnitStrip Unit = "strip"
	UnitPack  Unit = "pack"
	UnitDozen Unit = "dozen"
	UnitKg    Unit = "kg"
	UnitG     Unit = "g"
	UnitL     Unit = "l"
	UnitML    Unit = "ml"
)

// Units lists every unit.
var Units = []Unit{UnitPcs, UnitBox, UnitStrip, UnitPack, UnitDozen, UnitKg, UnitG, UnitL, UnitML}

// Valid reports whether u is a known unit.
func (u Unit) Valid() bool {
	for _, x := range Units {
		if x == u {
			return true
		}
	}
	return false
}

// Product is the products document. Stock lives in the inventory module.
type Product struct {
	ID                 bson.ObjectID  `bson:"_id"`
	ShopID             bson.ObjectID  `bson:"shopId"`
	CategoryID         *bson.ObjectID `bson:"categoryId,omitempty"`
	Name               string         `bson:"name"`
	Description        string         `bson:"description,omitempty"`
	Brand              string         `bson:"brand,omitempty"`
	SKU                string         `bson:"sku"`
	Barcode            string         `bson:"barcode,omitempty"`
	Unit               Unit           `bson:"unit"`
	PackSize           string         `bson:"packSize,omitempty"`
	SellingPricePaise  int64          `bson:"sellingPricePaise"`
	MRPPaise           *int64         `bson:"mrpPaise,omitempty"`
	PurchasePricePaise *int64         `bson:"purchasePricePaise,omitempty"`
	TaxRateBps         int            `bson:"taxRateBps"`
	HSNCode            string         `bson:"hsnCode,omitempty"`
	BatchNo            string         `bson:"batchNo,omitempty"`
	ExpiryDate         string         `bson:"expiryDate,omitempty"` // YYYY-MM
	Status             ProductStatus  `bson:"status"`
	MarketplaceVisible bool           `bson:"marketplaceVisible"`
	CreatedBy          *bson.ObjectID `bson:"createdBy,omitempty"`
	// Version increases on every write; edits are conditional on it.
	Version   int64     `bson:"version"`
	CreatedAt time.Time `bson:"createdAt"`
	UpdatedAt time.Time `bson:"updatedAt"`
}

// Errors returned by this module.
var (
	ErrCategoryNotFound  = errors.New("catalog: category not found")
	ErrProductNotFound   = errors.New("catalog: product not found")
	ErrCategoryNameTaken = errors.New("catalog: category name taken")
	ErrSKUTaken          = errors.New("catalog: sku taken")
	ErrBarcodeTaken      = errors.New("catalog: barcode taken")
	ErrConflict          = errors.New("catalog: stale version")
	ErrInvalidTransition = errors.New("catalog: invalid state transition")
	// ErrPriceForbidden: the caller may not change prices or tax
	// (catalog.price.update), or sent a purchase price without
	// catalog.cost.view.
	ErrPriceForbidden = errors.New("catalog: price change not permitted")

	errSlugTaken = errors.New("catalog: slug taken")
)
