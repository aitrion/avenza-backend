package catalog

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"time"

	"go.mongodb.org/mongo-driver/v2/bson"

	"github.com/mr-keshavraj/avenza-backend/internal/audit"
	"github.com/mr-keshavraj/avenza-backend/internal/counter"
	"github.com/mr-keshavraj/avenza-backend/internal/inventory"
	"github.com/mr-keshavraj/avenza-backend/internal/platform/patch"
	"github.com/mr-keshavraj/avenza-backend/internal/platform/validation"
	"github.com/mr-keshavraj/avenza-backend/internal/shop"
)

// Stock is what the catalogue needs from the inventory module.
type Stock interface {
	Open(ctx context.Context, shopID bson.ObjectID, p inventory.ProductRef, opening, threshold int64, actor inventory.Actor) error
	StockIn(ctx context.Context, shopID bson.ObjectID, p inventory.ProductRef, in inventory.StockInInput, actor inventory.Actor) (inventory.Movement, error)
	Adjust(ctx context.Context, shopID bson.ObjectID, p inventory.ProductRef, in inventory.AdjustInput, actor inventory.Actor) (inventory.Movement, error)
	SetThreshold(ctx context.Context, shopID, productID bson.ObjectID, n int64) error
	Levels(ctx context.Context, shopID bson.ObjectID, productIDs []bson.ObjectID) (map[bson.ObjectID]inventory.Level, error)
}

// Sequences issues per-shop sequence numbers (generated SKUs).
type Sequences interface {
	Next(ctx context.Context, shopID bson.ObjectID, name string) (int64, error)
}

// Shops loads the shop (for its default tax rate).
type Shops interface {
	Get(ctx context.Context, id bson.ObjectID) (shop.Shop, error)
}

// Auditor records audit entries.
type Auditor interface {
	Record(ctx context.Context, e audit.Entry) error
}

// Deps are the service's collaborators.
type Deps struct {
	Categories *CategoryRepository
	Products   *ProductRepository
	Stock      Stock
	Sequences  Sequences
	Shops      Shops
	Audit      Auditor
}

// Service implements categories, products and the product-centric stock views.
type Service struct {
	categories *CategoryRepository
	products   *ProductRepository
	stock      Stock
	seq        Sequences
	shops      Shops
	audit      Auditor
	now        func() time.Time
}

// NewService creates the catalogue service.
func NewService(d Deps) *Service {
	return &Service{
		categories: d.Categories, products: d.Products, stock: d.Stock, seq: d.Sequences, shops: d.Shops, audit: d.Audit,
		now: func() time.Time { return time.Now().UTC().Truncate(time.Millisecond) },
	}
}

// Limits.
const (
	maxSlugAttempts = 20
	maxSKUAttempts  = 5
	// DefaultLowStockLimit and MaxLowStockLimit bound the low-stock list.
	DefaultLowStockLimit = 20
	MaxLowStockLimit     = 100
)

// ---- categories ----

// ListCategories returns the shop's categories with product counts.
// status filters by active or archived; empty lists all.
func (s *Service) ListCategories(ctx context.Context, c Caller, status string) ([]CategoryView, error) {
	st := CategoryStatus(status)
	if st != "" && st != CategoryActive && st != CategoryArchived {
		return nil, validation.Field("status", "oneof", "Must be one of: active, archived.")
	}
	cats, err := s.categories.List(ctx, c.ShopID, st)
	if err != nil {
		return nil, err
	}
	counts, err := s.products.CountByCategory(ctx, c.ShopID, nil)
	if err != nil {
		return nil, err
	}
	out := make([]CategoryView, 0, len(cats))
	for _, cat := range cats {
		out = append(out, ToCategoryView(cat, counts[cat.ID]))
	}
	return out, nil
}

func sortOrder(verr *validation.Error, v int) int {
	if v < -maxSortOrder || v > maxSortOrder {
		verr.Add("sortOrder", "range", "Must be between -1000000 and 1000000.")
	}
	return v
}

// CreateCategory adds a category. A parent must be an active top-level
// category of the shop (one level of nesting). Errors: validation errors,
// ErrCategoryNameTaken (a sibling has the same name).
func (s *Service) CreateCategory(ctx context.Context, c Caller, in CategoryInput) (CategoryView, error) {
	verr := &validation.Error{}
	now := s.now()
	cat := Category{
		ID: bson.NewObjectID(), ShopID: c.ShopID, Name: requiredText(verr, "name", in.Name, maxCategoryNameLen),
		Status: CategoryActive, CreatedAt: now, UpdatedAt: now,
	}
	if in.SortOrder != nil {
		cat.SortOrder = sortOrder(verr, *in.SortOrder)
	}
	if pid := parseID(verr, "parentId", in.ParentID); pid != nil {
		parent, err := s.categories.FindInShop(ctx, c.ShopID, *pid)
		switch {
		case errors.Is(err, ErrCategoryNotFound):
			verr.Add("parentId", "exists", "The parent category was not found.")
		case err != nil:
			return CategoryView{}, err
		case parent.Status != CategoryActive:
			verr.Add("parentId", "active", "The parent category is archived.")
		case parent.ParentID != nil:
			verr.Add("parentId", "depth", "Categories can be nested only one level deep.")
		default:
			cat.ParentID = pid
		}
	}
	if err := verr.OrNil(); err != nil {
		return CategoryView{}, err
	}
	if err := s.ensureUniqueName(ctx, cat); err != nil {
		return CategoryView{}, err
	}
	if err := withSlug(categorySlug(cat.Name), cat.ID, func(slug string) error {
		cat.Slug = slug
		return s.categories.Insert(ctx, cat)
	}); err != nil {
		return CategoryView{}, err
	}
	return ToCategoryView(cat, 0), nil
}

// UpdateCategory renames, reorders, archives or restores a category.
func (s *Service) UpdateCategory(ctx context.Context, c Caller, id bson.ObjectID, p CategoryPatch) (CategoryView, error) {
	cur, err := s.categories.FindInShop(ctx, c.ShopID, id)
	if err != nil {
		return CategoryView{}, err
	}
	verr := &validation.Error{}
	next := cur
	if p.Name != nil {
		next.Name = requiredText(verr, "name", *p.Name, maxCategoryNameLen)
	}
	if p.SortOrder != nil {
		next.SortOrder = sortOrder(verr, *p.SortOrder)
	}
	if p.Status != nil {
		switch st := CategoryStatus(*p.Status); st {
		case CategoryActive, CategoryArchived:
			next.Status = st
		default:
			verr.Add("status", "oneof", "Must be one of: active, archived.")
		}
	}
	if err := verr.OrNil(); err != nil {
		return CategoryView{}, err
	}
	if next.Name != cur.Name {
		if err := s.ensureUniqueName(ctx, next); err != nil {
			return CategoryView{}, err
		}
	}
	next.UpdatedAt = s.now()
	if base := categorySlug(next.Name); base != categorySlug(cur.Name) {
		err = withSlug(base, next.ID, func(slug string) error {
			next.Slug = slug
			return s.categories.Replace(ctx, next)
		})
	} else {
		err = s.categories.Replace(ctx, next)
	}
	if err != nil {
		return CategoryView{}, err
	}
	counts, err := s.products.CountByCategory(ctx, c.ShopID, []bson.ObjectID{next.ID})
	if err != nil {
		return CategoryView{}, err
	}
	return ToCategoryView(next, counts[next.ID]), nil
}

func (s *Service) ensureUniqueName(ctx context.Context, cat Category) error {
	taken, err := s.categories.SiblingNamed(ctx, cat.ShopID, cat.ParentID, cat.Name, cat.ID)
	if err != nil {
		return err
	}
	if taken {
		return ErrCategoryNameTaken
	}
	return nil
}

// withSlug calls write with base, then base-2 … base-20, then a suffix
// from id, until the slug is free in the shop.
func withSlug(base string, id bson.ObjectID, write func(slug string) error) error {
	for attempt := 1; ; attempt++ {
		slug := base
		switch {
		case attempt == 1:
		case attempt <= maxSlugAttempts:
			slug = fmt.Sprintf("%s-%d", base, attempt)
		default:
			slug = base + "-" + id.Hex()[18:]
		}
		err := write(slug)
		if errors.Is(err, errSlugTaken) && attempt <= maxSlugAttempts {
			continue
		}
		return err
	}
}

// ---- products: reads ----

// GetProduct loads one product of the shop.
func (s *Service) GetProduct(ctx context.Context, c Caller, id bson.ObjectID) (ProductView, error) {
	p, err := s.products.FindInShop(ctx, c.ShopID, id)
	if err != nil {
		return ProductView{}, err
	}
	return s.renderOne(ctx, c, p)
}

// ProductsByIDs loads several products of the shop (any status), keyed by
// ID, for bills and orders. Products not in the shop are missing.
func (s *Service) ProductsByIDs(ctx context.Context, shopID bson.ObjectID, ids []bson.ObjectID) (map[bson.ObjectID]Product, error) {
	return s.products.FindByIDs(ctx, shopID, ids)
}

// maxCodeLen bounds a lookup code.
const maxCodeLen = 64

// Lookup finds the shop's product by exact barcode, else by SKU.
func (s *Service) Lookup(ctx context.Context, c Caller, code string) (ProductView, error) {
	code = strings.TrimSpace(code)
	switch {
	case code == "":
		return ProductView{}, validation.Field("code", "required", "This field is required.")
	case runeLen(code) > maxCodeLen:
		return ProductView{}, validation.Field("code", "max", "Must be at most 64 characters.")
	}
	p, err := s.products.FindByCode(ctx, c.ShopID, code)
	if err != nil {
		return ProductView{}, err
	}
	return s.renderOne(ctx, c, p)
}

// ListProducts searches the shop's products.
func (s *Service) ListProducts(ctx context.Context, c Caller, q ProductQuery) ([]ProductView, int64, error) {
	opts, err := BuildProductList(c.ShopID, q)
	if err != nil {
		return nil, 0, err
	}
	rows, total, err := s.products.List(ctx, opts)
	if err != nil {
		return nil, 0, err
	}
	views, err := s.renderRows(ctx, c, rows)
	return views, total, err
}

// LowStock lists active products that are low or out of stock, out of
// stock first. limit defaults to 20 (max 100).
func (s *Service) LowStock(ctx context.Context, c Caller, limit int) ([]ProductView, error) {
	if limit == 0 {
		limit = DefaultLowStockLimit
	}
	if limit < 1 || limit > MaxLowStockLimit {
		return nil, validation.Field("limit", "max", "Must be a whole number from 1 to 100.")
	}
	rows, err := s.products.LowStock(ctx, c.ShopID, int64(limit))
	if err != nil {
		return nil, err
	}
	return s.renderRows(ctx, c, rows)
}

// Summary returns the shop's inventory summary.
func (s *Service) Summary(ctx context.Context, c Caller) (SummaryView, error) {
	t, err := s.products.Totals(ctx, c.ShopID)
	if err != nil {
		return SummaryView{}, err
	}
	return ToSummaryView(t, c), nil
}

func (s *Service) renderOne(ctx context.Context, c Caller, p Product) (ProductView, error) {
	levels, err := s.stock.Levels(ctx, c.ShopID, []bson.ObjectID{p.ID})
	if err != nil {
		return ProductView{}, err
	}
	views, err := s.renderRows(ctx, c, []productRow{{Product: p, Stock: levels[p.ID]}})
	if err != nil {
		return ProductView{}, err
	}
	return views[0], nil
}

func (s *Service) renderRows(ctx context.Context, c Caller, rows []productRow) ([]ProductView, error) {
	var catIDs []bson.ObjectID
	for _, r := range rows {
		if r.CategoryID != nil {
			catIDs = append(catIDs, *r.CategoryID)
		}
	}
	cats, err := s.categories.FindByIDs(ctx, c.ShopID, catIDs)
	if err != nil {
		return nil, err
	}
	out := make([]ProductView, 0, len(rows))
	for _, r := range rows {
		name := ""
		if r.CategoryID != nil {
			name = cats[*r.CategoryID].Name
		}
		out = append(out, ToProductView(r.Product, name, r.Stock, c))
	}
	return out, nil
}

// ---- products: writes ----

// CreateProduct adds a product with its opening stock (an opening movement
// when > 0). A blank SKU is generated (SKU-000123). taxRateBps defaults to
// the shop's default rate. Errors: validation errors, ErrSKUTaken,
// ErrBarcodeTaken.
func (s *Service) CreateProduct(ctx context.Context, c Caller, in ProductInput) (ProductView, error) {
	verr := &validation.Error{}
	now := s.now()
	createdBy := c.UserID
	p := Product{
		ID: bson.NewObjectID(), ShopID: c.ShopID,
		Name:               requiredText(verr, "name", in.Name, maxProductNameLen),
		Description:        optionalLongText(verr, "description", in.Description, maxDescriptionLen),
		Brand:              optionalText(verr, "brand", in.Brand, maxBrandLen),
		Barcode:            optionalBarcode(verr, "barcode", in.Barcode),
		Unit:               UnitPcs,
		PackSize:           optionalText(verr, "packSize", in.PackSize, maxPackSizeLen),
		MRPPaise:           optionalMoney(verr, "mrpPaise", in.MRPPaise),
		PurchasePricePaise: optionalMoney(verr, "purchasePricePaise", in.PurchasePricePaise),
		HSNCode:            optionalHSN(verr, "hsnCode", in.HSNCode),
		BatchNo:            optionalText(verr, "batchNo", in.BatchNo, maxBatchLen),
		ExpiryDate:         optionalExpiry(verr, "expiryDate", in.ExpiryDate),
		Status:             ProductActive,
		MarketplaceVisible: true,
		CreatedBy:          &createdBy,
		Version:            1,
		CreatedAt:          now,
		UpdatedAt:          now,
	}
	if strings.TrimSpace(in.Unit) != "" {
		p.Unit = unit(verr, "unit", in.Unit)
	}
	if in.SellingPricePaise == nil {
		verr.Add("sellingPricePaise", "required", "This field is required.")
	} else {
		p.SellingPricePaise = money(verr, "sellingPricePaise", *in.SellingPricePaise)
	}
	if in.TaxRateBps != nil {
		p.TaxRateBps = taxRate(verr, "taxRateBps", *in.TaxRateBps)
	} else {
		sh, err := s.shops.Get(ctx, c.ShopID)
		if err != nil {
			return ProductView{}, err
		}
		p.TaxRateBps = sh.Settings.Tax.DefaultTaxRateBps
	}
	switch ProductStatus(strings.TrimSpace(in.Status)) {
	case "", ProductActive:
	case ProductInactive:
		p.Status = ProductInactive
	default:
		verr.Add("status", "oneof", "Must be one of: active, inactive.")
	}
	if in.MarketplaceVisible != nil {
		p.MarketplaceVisible = *in.MarketplaceVisible
	}
	generateSKU := strings.TrimSpace(in.SKU) == ""
	if !generateSKU {
		p.SKU = sku(verr, "sku", in.SKU)
	}
	if err := s.resolveCategory(ctx, verr, c.ShopID, in.CategoryID, nil, &p); err != nil {
		return ProductView{}, err
	}
	var opening int64
	if in.OpeningStock != nil {
		opening = quantity(verr, "openingStock", *in.OpeningStock, inventory.MaxQuantity)
	}
	threshold := inventory.DefaultLowStockThreshold
	if in.LowStockThreshold != nil {
		threshold = quantity(verr, "lowStockThreshold", *in.LowStockThreshold, inventory.MaxQuantity)
	}
	checkPrices(verr, p)
	if err := verr.OrNil(); err != nil {
		return ProductView{}, err
	}

	if err := s.insertProduct(ctx, &p, generateSKU); err != nil {
		return ProductView{}, err
	}
	if err := s.stock.Open(ctx, c.ShopID, inventory.ProductRef{ID: p.ID, Name: p.Name}, opening, threshold, c.stockActor()); err != nil {
		if derr := s.products.Delete(context.WithoutCancel(ctx), c.ShopID, p.ID); derr != nil {
			err = errors.Join(err, derr)
		}
		return ProductView{}, err
	}
	views, err := s.renderRows(ctx, c, []productRow{{Product: p, Stock: inventory.Level{Available: opening, LowStockThreshold: threshold}}})
	if err != nil {
		return ProductView{}, err
	}
	return views[0], nil
}

// insertProduct stores p, generating its SKU from the shop's sequence when
// asked (skipping numbers already used by a hand-entered SKU).
func (s *Service) insertProduct(ctx context.Context, p *Product, generateSKU bool) error {
	if !generateSKU {
		return s.products.Insert(ctx, *p)
	}
	for attempt := 0; ; attempt++ {
		n, err := s.seq.Next(ctx, p.ShopID, counter.SequenceSKU)
		if err != nil {
			return err
		}
		p.SKU = FormatSKU(n)
		err = s.products.Insert(ctx, *p)
		if errors.Is(err, ErrSKUTaken) && attempt < maxSKUAttempts {
			continue
		}
		return err
	}
}

// resolveCategory validates a categoryId input and sets it on p. An
// unchanged category (same as current) is kept even if archived; a newly
// chosen one must exist in the shop and be active.
func (s *Service) resolveCategory(ctx context.Context, verr *validation.Error, shopID bson.ObjectID, raw string, current *bson.ObjectID, p *Product) error {
	id := parseID(verr, "categoryId", raw)
	if id == nil {
		if strings.TrimSpace(raw) == "" {
			p.CategoryID = nil
		}
		return nil
	}
	if current != nil && *current == *id {
		p.CategoryID = id
		return nil
	}
	cat, err := s.categories.FindInShop(ctx, shopID, *id)
	switch {
	case errors.Is(err, ErrCategoryNotFound):
		verr.Add("categoryId", "exists", "The category was not found.")
	case err != nil:
		return err
	case cat.Status != CategoryActive:
		verr.Add("categoryId", "active", "This category is archived.")
	default:
		p.CategoryID = id
	}
	return nil
}

func sameInt64Ptr(a, b *int64) bool {
	if a == nil || b == nil {
		return a == nil && b == nil
	}
	return *a == *b
}

func patchedPtr(f interface {
	HasValue() bool
}, v int64) *int64 {
	if !f.HasValue() {
		return nil
	}
	return &v
}

// ChangedPriceFields returns the price and tax fields that p would change
// on cur (a field sent with its current value is not a change).
func ChangedPriceFields(p ProductPatch, cur Product) []string {
	var out []string
	if f := p.SellingPricePaise; f.Set && (f.Null || f.Value != cur.SellingPricePaise) {
		out = append(out, "sellingPricePaise")
	}
	if f := p.MRPPaise; f.Set && !sameInt64Ptr(patchedPtr(f, f.Value), cur.MRPPaise) {
		out = append(out, "mrpPaise")
	}
	if f := p.PurchasePricePaise; f.Set && !sameInt64Ptr(patchedPtr(f, f.Value), cur.PurchasePricePaise) {
		out = append(out, "purchasePricePaise")
	}
	if f := p.TaxRateBps; f.Set && (f.Null || f.Value != cur.TaxRateBps) {
		out = append(out, "taxRateBps")
	}
	return out
}

// CheckPatchAllowed enforces the price permissions of a product edit:
// changing a price or the tax rate needs catalog.price.update, and a
// caller without catalog.cost.view may not send a purchase price at all
// (it would reveal the hidden value). ErrPriceForbidden otherwise.
func CheckPatchAllowed(c Caller, p ProductPatch, cur Product) error {
	if p.PurchasePricePaise.Set && !c.CanViewCost {
		return ErrPriceForbidden
	}
	if len(ChangedPriceFields(p, cur)) > 0 && !c.CanUpdatePrice {
		return ErrPriceForbidden
	}
	return nil
}

// UpdateProduct applies a partial edit if version is still the stored
// version. Errors: validation errors, ErrPriceForbidden, ErrConflict
// (stale version), ErrSKUTaken, ErrBarcodeTaken. Price changes are audited.
func (s *Service) UpdateProduct(ctx context.Context, c Caller, id bson.ObjectID, p ProductPatch) (ProductView, error) {
	if p.Version == nil {
		return ProductView{}, validation.Field("version", "required", "This field is required.")
	}
	cur, err := s.products.FindInShop(ctx, c.ShopID, id)
	if err != nil {
		return ProductView{}, err
	}
	if err := CheckPatchAllowed(c, p, cur); err != nil {
		return ProductView{}, err
	}
	if *p.Version != cur.Version {
		return ProductView{}, ErrConflict
	}
	next := cur
	next.MRPPaise, next.PurchasePricePaise = copyInt64(cur.MRPPaise), copyInt64(cur.PurchasePricePaise)
	verr := &validation.Error{}
	required := func(f patch.Field[string], field string, maxLen int, dst *string) {
		if f.Set {
			*dst = requiredText(verr, field, f.Value, maxLen)
		}
	}
	optionalStr := func(f patch.Field[string], field string, maxLen int, dst *string) {
		if f.Set {
			*dst = optionalText(verr, field, f.Value, maxLen)
		}
	}
	required(p.Name, "name", maxProductNameLen, &next.Name)
	if p.Description.Set {
		next.Description = optionalLongText(verr, "description", p.Description.Value, maxDescriptionLen)
	}
	optionalStr(p.Brand, "brand", maxBrandLen, &next.Brand)
	optionalStr(p.PackSize, "packSize", maxPackSizeLen, &next.PackSize)
	optionalStr(p.BatchNo, "batchNo", maxBatchLen, &next.BatchNo)
	if p.CategoryID.Set {
		if err := s.resolveCategory(ctx, verr, c.ShopID, p.CategoryID.Value, cur.CategoryID, &next); err != nil {
			return ProductView{}, err
		}
	}
	if p.SKU.Set {
		if strings.TrimSpace(p.SKU.Value) == "" {
			verr.Add("sku", "required", "This field is required.")
		} else {
			next.SKU = sku(verr, "sku", p.SKU.Value)
		}
	}
	if p.Barcode.Set {
		next.Barcode = optionalBarcode(verr, "barcode", p.Barcode.Value)
	}
	if p.Unit.Set {
		next.Unit = unit(verr, "unit", p.Unit.Value)
	}
	if f := p.SellingPricePaise; f.Set {
		if f.Null {
			verr.Add("sellingPricePaise", "required", "This field is required.")
		} else {
			next.SellingPricePaise = money(verr, "sellingPricePaise", f.Value)
		}
	}
	if f := p.MRPPaise; f.Set {
		next.MRPPaise = optionalMoney(verr, "mrpPaise", patchedPtr(f, f.Value))
	}
	if f := p.PurchasePricePaise; f.Set {
		next.PurchasePricePaise = optionalMoney(verr, "purchasePricePaise", patchedPtr(f, f.Value))
	}
	if f := p.TaxRateBps; f.Set {
		if f.Null {
			verr.Add("taxRateBps", "required", "This field is required.")
		} else {
			next.TaxRateBps = taxRate(verr, "taxRateBps", f.Value)
		}
	}
	if p.HSNCode.Set {
		next.HSNCode = optionalHSN(verr, "hsnCode", p.HSNCode.Value)
	}
	if p.ExpiryDate.Set {
		next.ExpiryDate = optionalExpiry(verr, "expiryDate", p.ExpiryDate.Value)
	}
	if p.MarketplaceVisible != nil {
		next.MarketplaceVisible = *p.MarketplaceVisible
	}
	if p.LowStockThreshold != nil {
		quantity(verr, "lowStockThreshold", *p.LowStockThreshold, inventory.MaxQuantity)
	}
	checkPrices(verr, next)
	if err := verr.OrNil(); err != nil {
		return ProductView{}, err
	}

	next.Version = cur.Version + 1
	next.UpdatedAt = s.now()
	if err := s.products.Replace(ctx, cur.Version, next); err != nil {
		return ProductView{}, err
	}
	if p.LowStockThreshold != nil {
		if err := s.stock.SetThreshold(ctx, c.ShopID, next.ID, *p.LowStockThreshold); err != nil {
			return ProductView{}, err
		}
	}
	if diff := priceDiff(cur, next); len(diff) > 0 {
		s.record(ctx, c, audit.ActionProductPriceChanged, next.ID, bson.M{"name": next.Name, "changes": diff})
	}
	return s.renderOne(ctx, c, next)
}

// priceDiff lists changed price and tax fields as {field: {from, to}}.
func priceDiff(before, after Product) bson.M {
	diff := bson.M{}
	if before.SellingPricePaise != after.SellingPricePaise {
		diff["sellingPricePaise"] = bson.M{"from": before.SellingPricePaise, "to": after.SellingPricePaise}
	}
	if !sameInt64Ptr(before.MRPPaise, after.MRPPaise) {
		diff["mrpPaise"] = bson.M{"from": before.MRPPaise, "to": after.MRPPaise}
	}
	if !sameInt64Ptr(before.PurchasePricePaise, after.PurchasePricePaise) {
		diff["purchasePricePaise"] = bson.M{"from": before.PurchasePricePaise, "to": after.PurchasePricePaise}
	}
	if before.TaxRateBps != after.TaxRateBps {
		diff["taxRateBps"] = bson.M{"from": before.TaxRateBps, "to": after.TaxRateBps}
	}
	return diff
}

// Deactivate hides a product from billing and the marketplace.
// ErrInvalidTransition if it is already inactive. Audited.
func (s *Service) Deactivate(ctx context.Context, c Caller, id bson.ObjectID) (ProductView, error) {
	return s.transition(ctx, c, id, ProductActive, ProductInactive, audit.ActionProductDeactivated)
}

// Activate re-enables an inactive product. Audited.
func (s *Service) Activate(ctx context.Context, c Caller, id bson.ObjectID) (ProductView, error) {
	return s.transition(ctx, c, id, ProductInactive, ProductActive, audit.ActionProductActivated)
}

func (s *Service) transition(ctx context.Context, c Caller, id bson.ObjectID, from, to ProductStatus, action string) (ProductView, error) {
	if _, err := s.products.FindInShop(ctx, c.ShopID, id); err != nil {
		return ProductView{}, err
	}
	p, err := s.products.Transition(ctx, c.ShopID, id, from, to, s.now())
	if err != nil {
		return ProductView{}, err
	}
	s.record(ctx, c, action, p.ID, bson.M{"name": p.Name, "sku": p.SKU})
	return s.renderOne(ctx, c, p)
}

// StockIn records received goods: stock goes up by quantity (a stock_in
// movement), and a given purchase price, batch or expiry becomes the
// product's current one. Audited by the inventory service.
func (s *Service) StockIn(ctx context.Context, c Caller, id bson.ObjectID, in StockInInput) (ProductView, error) {
	verr := &validation.Error{}
	var qty int64
	switch {
	case in.Quantity == nil:
		verr.Add("quantity", "required", "This field is required.")
	case *in.Quantity < 1 || *in.Quantity > inventory.MaxQuantity:
		verr.Add("quantity", "gt", "Must be a whole number greater than 0.")
	default:
		qty = *in.Quantity
	}
	price := optionalMoney(verr, "purchasePricePaise", in.PurchasePricePaise)
	batch := optionalText(verr, "batchNo", in.BatchNo, maxBatchLen)
	expiry := optionalExpiry(verr, "expiryDate", in.ExpiryDate)
	if err := verr.OrNil(); err != nil {
		return ProductView{}, err
	}
	p, err := s.products.FindInShop(ctx, c.ShopID, id)
	if err != nil {
		return ProductView{}, err
	}
	if _, err := s.stock.StockIn(ctx, c.ShopID, inventory.ProductRef{ID: p.ID, Name: p.Name}, inventory.StockInInput{
		Quantity: qty, PurchasePricePaise: price, BatchNo: batch, ExpiryDate: expiry, Note: in.Note,
	}, c.stockActor()); err != nil {
		return ProductView{}, err
	}
	set := bson.D{}
	if price != nil {
		set = append(set, bson.E{Key: "purchasePricePaise", Value: *price})
	}
	if batch != "" {
		set = append(set, bson.E{Key: "batchNo", Value: batch})
	}
	if expiry != "" {
		set = append(set, bson.E{Key: "expiryDate", Value: expiry})
	}
	if len(set) > 0 {
		if p, err = s.products.SetFields(ctx, c.ShopID, p.ID, set, s.now()); err != nil {
			return ProductView{}, err
		}
	}
	return s.renderOne(ctx, c, p)
}

// Adjust corrects a product's stock (damage, expiry, count or other).
// Stock never goes below zero (inventory.ErrInsufficientStock). A count
// equal to the current stock changes nothing. Audited by the inventory
// service.
func (s *Service) Adjust(ctx context.Context, c Caller, id bson.ObjectID, in AdjustInput) (ProductView, error) {
	adj := inventory.AdjustInput{Reason: strings.TrimSpace(in.Reason), Delta: in.Delta, CountedQuantity: in.CountedQuantity, Note: in.Note}
	if _, _, err := inventory.ValidateAdjust(adj); err != nil {
		return ProductView{}, err
	}
	p, err := s.products.FindInShop(ctx, c.ShopID, id)
	if err != nil {
		return ProductView{}, err
	}
	if _, err := s.stock.Adjust(ctx, c.ShopID, inventory.ProductRef{ID: p.ID, Name: p.Name}, adj, c.stockActor()); err != nil && !errors.Is(err, inventory.ErrNoChange) {
		return ProductView{}, err
	}
	return s.renderOne(ctx, c, p)
}

func (s *Service) record(ctx context.Context, c Caller, action string, productID bson.ObjectID, summary bson.M) {
	if s.audit == nil {
		return
	}
	sid := c.ShopID
	_ = s.audit.Record(ctx, audit.Entry{
		ShopID: &sid, Actor: &audit.Actor{UserID: c.UserID, MembershipRole: c.Role}, Action: action,
		Entity: &audit.Entity{Type: "product", ID: productID}, Summary: summary,
	})
}
