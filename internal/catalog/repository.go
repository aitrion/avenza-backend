package catalog

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"time"

	"go.mongodb.org/mongo-driver/v2/bson"
	"go.mongodb.org/mongo-driver/v2/mongo"
	"go.mongodb.org/mongo-driver/v2/mongo/options"

	"github.com/mr-keshavraj/avenza-backend/internal/inventory"
)

// Index names. Duplicate-key errors are mapped by name, so keep them stable.
const (
	indexCategorySlug   = "shop_slug_unique"
	indexProductSKU     = "shop_sku_unique"
	indexProductBarcode = "shop_barcode_unique"
)

// nameCollation sorts and matches names case-insensitively.
var nameCollation = &options.Collation{Locale: "en", Strength: 2}

// stockField is where product read models attach the joined stock.
const stockField = "stock"

func inShop(shopID, id bson.ObjectID) bson.D {
	return bson.D{{Key: "_id", Value: id}, {Key: "shopId", Value: shopID}}
}

func isDup(err error, index string) bool {
	return mongo.IsDuplicateKeyError(err) && strings.Contains(err.Error(), index)
}

// ---- categories ----

// CategoryRepository is the only code that touches the categories collection.
type CategoryRepository struct {
	coll *mongo.Collection
}

// NewCategoryRepository creates the categories repository.
func NewCategoryRepository(db *mongo.Database) *CategoryRepository {
	return &CategoryRepository{coll: db.Collection(CollectionCategories)}
}

// EnsureIndexes creates the collection's indexes (idempotent).
func (r *CategoryRepository) EnsureIndexes(ctx context.Context) error {
	_, err := r.coll.Indexes().CreateMany(ctx, []mongo.IndexModel{
		{
			Keys:    bson.D{{Key: "shopId", Value: 1}, {Key: "slug", Value: 1}},
			Options: options.Index().SetName(indexCategorySlug).SetUnique(true),
		},
		{
			Keys:    bson.D{{Key: "shopId", Value: 1}, {Key: "status", Value: 1}, {Key: "sortOrder", Value: 1}},
			Options: options.Index().SetName("shop_status_sort"),
		},
		{
			Keys:    bson.D{{Key: "shopId", Value: 1}, {Key: "parentId", Value: 1}, {Key: "name", Value: 1}},
			Options: options.Index().SetName("shop_parent_name_ci").SetCollation(nameCollation),
		},
	})
	if err != nil {
		return fmt.Errorf("catalog: create category indexes: %w", err)
	}
	return nil
}

// Insert stores a category. errSlugTaken if the slug is in use in the shop.
func (r *CategoryRepository) Insert(ctx context.Context, c Category) error {
	if _, err := r.coll.InsertOne(ctx, c); err != nil {
		if isDup(err, indexCategorySlug) {
			return errSlugTaken
		}
		return fmt.Errorf("catalog: insert category: %w", err)
	}
	return nil
}

// Replace writes c over the stored category of its shop. errSlugTaken if
// the new slug is in use.
func (r *CategoryRepository) Replace(ctx context.Context, c Category) error {
	res, err := r.coll.ReplaceOne(ctx, inShop(c.ShopID, c.ID), c)
	if err != nil {
		if isDup(err, indexCategorySlug) {
			return errSlugTaken
		}
		return fmt.Errorf("catalog: replace category: %w", err)
	}
	if res.MatchedCount == 0 {
		return ErrCategoryNotFound
	}
	return nil
}

// FindInShop loads a category of the shop.
func (r *CategoryRepository) FindInShop(ctx context.Context, shopID, id bson.ObjectID) (Category, error) {
	var c Category
	err := r.coll.FindOne(ctx, inShop(shopID, id)).Decode(&c)
	if errors.Is(err, mongo.ErrNoDocuments) {
		return Category{}, ErrCategoryNotFound
	}
	if err != nil {
		return Category{}, fmt.Errorf("catalog: find category: %w", err)
	}
	return c, nil
}

// List returns the shop's categories (optionally of one status), ordered
// by sortOrder then name.
func (r *CategoryRepository) List(ctx context.Context, shopID bson.ObjectID, status CategoryStatus) ([]Category, error) {
	filter := bson.D{{Key: "shopId", Value: shopID}}
	if status != "" {
		filter = append(filter, bson.E{Key: "status", Value: status})
	}
	cur, err := r.coll.Find(ctx, filter, options.Find().
		SetSort(bson.D{{Key: "sortOrder", Value: 1}, {Key: "name", Value: 1}, {Key: "_id", Value: 1}}).
		SetCollation(nameCollation))
	if err != nil {
		return nil, fmt.Errorf("catalog: list categories: %w", err)
	}
	out := []Category{}
	if err := cur.All(ctx, &out); err != nil {
		return nil, fmt.Errorf("catalog: decode categories: %w", err)
	}
	return out, nil
}

// FindByIDs loads categories of the shop by ID.
func (r *CategoryRepository) FindByIDs(ctx context.Context, shopID bson.ObjectID, ids []bson.ObjectID) (map[bson.ObjectID]Category, error) {
	out := map[bson.ObjectID]Category{}
	if len(ids) == 0 {
		return out, nil
	}
	cur, err := r.coll.Find(ctx, bson.D{{Key: "shopId", Value: shopID}, {Key: "_id", Value: bson.D{{Key: "$in", Value: ids}}}})
	if err != nil {
		return nil, fmt.Errorf("catalog: find categories: %w", err)
	}
	var cs []Category
	if err := cur.All(ctx, &cs); err != nil {
		return nil, fmt.Errorf("catalog: decode categories: %w", err)
	}
	for _, c := range cs {
		out[c.ID] = c
	}
	return out, nil
}

// SiblingNamed reports whether another category with the same parent has
// this name (case-insensitive).
func (r *CategoryRepository) SiblingNamed(ctx context.Context, shopID bson.ObjectID, parentID *bson.ObjectID, name string, except bson.ObjectID) (bool, error) {
	filter := bson.D{{Key: "shopId", Value: shopID}, {Key: "name", Value: name}, {Key: "_id", Value: bson.D{{Key: "$ne", Value: except}}}}
	if parentID == nil {
		filter = append(filter, bson.E{Key: "parentId", Value: nil})
	} else {
		filter = append(filter, bson.E{Key: "parentId", Value: *parentID})
	}
	n, err := r.coll.CountDocuments(ctx, filter, options.Count().SetCollation(nameCollation).SetLimit(1))
	if err != nil {
		return false, fmt.Errorf("catalog: find sibling: %w", err)
	}
	return n > 0, nil
}

// ---- products ----

// ProductRepository is the only code that touches the products collection.
type ProductRepository struct {
	coll *mongo.Collection
}

// NewProductRepository creates the products repository.
func NewProductRepository(db *mongo.Database) *ProductRepository {
	return &ProductRepository{coll: db.Collection(CollectionProducts)}
}

// EnsureIndexes creates the collection's indexes (idempotent).
func (r *ProductRepository) EnsureIndexes(ctx context.Context) error {
	_, err := r.coll.Indexes().CreateMany(ctx, []mongo.IndexModel{
		{
			Keys:    bson.D{{Key: "shopId", Value: 1}, {Key: "sku", Value: 1}},
			Options: options.Index().SetName(indexProductSKU).SetUnique(true),
		},
		{
			Keys: bson.D{{Key: "shopId", Value: 1}, {Key: "barcode", Value: 1}},
			Options: options.Index().SetName(indexProductBarcode).SetUnique(true).
				SetPartialFilterExpression(bson.D{{Key: "barcode", Value: bson.D{{Key: "$type", Value: "string"}}}}),
		},
		{
			Keys:    bson.D{{Key: "shopId", Value: 1}, {Key: "status", Value: 1}, {Key: "categoryId", Value: 1}, {Key: "name", Value: 1}},
			Options: options.Index().SetName("shop_status_category_name"),
		},
		{
			Keys:    bson.D{{Key: "shopId", Value: 1}, {Key: "name", Value: 1}},
			Options: options.Index().SetName("shop_name_ci").SetCollation(nameCollation),
		},
		{Keys: bson.D{{Key: "shopId", Value: 1}, {Key: "updatedAt", Value: -1}}, Options: options.Index().SetName("shop_updated")},
		{Keys: bson.D{{Key: "shopId", Value: 1}, {Key: "categoryId", Value: 1}}, Options: options.Index().SetName("shop_category")},
		{Keys: bson.D{{Key: "shopId", Value: 1}, {Key: "sellingPricePaise", Value: 1}}, Options: options.Index().SetName("shop_price")},
		// Marketplace (M6): a shop's visible products by name, and product
		// search across the visible shops of a PIN code (shopId $in).
		{
			Keys: bson.D{
				{Key: "shopId", Value: 1}, {Key: "status", Value: 1}, {Key: "marketplaceVisible", Value: 1}, {Key: "name", Value: 1},
			},
			Options: options.Index().SetName("market_shop_visible_name").SetCollation(nameCollation),
		},
	})
	if err != nil {
		return fmt.Errorf("catalog: create product indexes: %w", err)
	}
	return nil
}

func mapProductWriteErr(err error, op string) error {
	switch {
	case isDup(err, indexProductSKU):
		return ErrSKUTaken
	case isDup(err, indexProductBarcode):
		return ErrBarcodeTaken
	}
	return fmt.Errorf("catalog: %s product: %w", op, err)
}

// Insert stores a product. ErrSKUTaken or ErrBarcodeTaken on duplicates.
func (r *ProductRepository) Insert(ctx context.Context, p Product) error {
	if _, err := r.coll.InsertOne(ctx, p); err != nil {
		return mapProductWriteErr(err, "insert")
	}
	return nil
}

// Delete removes a product. Only used to undo a creation whose stock
// record could not be written.
func (r *ProductRepository) Delete(ctx context.Context, shopID, id bson.ObjectID) error {
	if _, err := r.coll.DeleteOne(ctx, inShop(shopID, id)); err != nil {
		return fmt.Errorf("catalog: delete product: %w", err)
	}
	return nil
}

// FindInShop loads a product of the shop.
func (r *ProductRepository) FindInShop(ctx context.Context, shopID, id bson.ObjectID) (Product, error) {
	return r.findOne(ctx, inShop(shopID, id))
}

// FindByIDs loads several products of the shop, keyed by ID. Products not
// in the shop are missing from the map.
func (r *ProductRepository) FindByIDs(ctx context.Context, shopID bson.ObjectID, ids []bson.ObjectID) (map[bson.ObjectID]Product, error) {
	out := map[bson.ObjectID]Product{}
	if len(ids) == 0 {
		return out, nil
	}
	cur, err := r.coll.Find(ctx, bson.D{{Key: "shopId", Value: shopID}, {Key: "_id", Value: bson.D{{Key: "$in", Value: ids}}}})
	if err != nil {
		return nil, fmt.Errorf("catalog: find products: %w", err)
	}
	var docs []Product
	if err := cur.All(ctx, &docs); err != nil {
		return nil, fmt.Errorf("catalog: decode products: %w", err)
	}
	for _, p := range docs {
		out[p.ID] = p
	}
	return out, nil
}

// FindByCode loads the shop's product with this exact barcode, else this SKU.
func (r *ProductRepository) FindByCode(ctx context.Context, shopID bson.ObjectID, code string) (Product, error) {
	p, err := r.findOne(ctx, bson.D{{Key: "shopId", Value: shopID}, {Key: "barcode", Value: code}})
	if !errors.Is(err, ErrProductNotFound) {
		return p, err
	}
	return r.findOne(ctx, bson.D{{Key: "shopId", Value: shopID}, {Key: "sku", Value: NormalizeSKU(code)}})
}

func (r *ProductRepository) findOne(ctx context.Context, filter bson.D) (Product, error) {
	var p Product
	err := r.coll.FindOne(ctx, filter).Decode(&p)
	if errors.Is(err, mongo.ErrNoDocuments) {
		return Product{}, ErrProductNotFound
	}
	if err != nil {
		return Product{}, fmt.Errorf("catalog: find product: %w", err)
	}
	return p, nil
}

// Replace writes next over the stored product only if its version is still
// expectVersion. ErrConflict if it changed (or the product is gone).
func (r *ProductRepository) Replace(ctx context.Context, expectVersion int64, next Product) error {
	filter := append(inShop(next.ShopID, next.ID), bson.E{Key: "version", Value: expectVersion})
	res, err := r.coll.ReplaceOne(ctx, filter, next)
	if err != nil {
		return mapProductWriteErr(err, "replace")
	}
	if res.MatchedCount == 0 {
		return ErrConflict
	}
	return nil
}

// Transition moves a product from one status to another (bumping its
// version). ErrInvalidTransition if it is not in `from`.
func (r *ProductRepository) Transition(ctx context.Context, shopID, id bson.ObjectID, from, to ProductStatus, now time.Time) (Product, error) {
	var p Product
	err := r.coll.FindOneAndUpdate(ctx,
		append(inShop(shopID, id), bson.E{Key: "status", Value: from}),
		bson.D{
			{Key: "$set", Value: bson.D{{Key: "status", Value: to}, {Key: "updatedAt", Value: now}}},
			{Key: "$inc", Value: bson.D{{Key: "version", Value: int64(1)}}},
		},
		options.FindOneAndUpdate().SetReturnDocument(options.After)).Decode(&p)
	if errors.Is(err, mongo.ErrNoDocuments) {
		return Product{}, ErrInvalidTransition
	}
	if err != nil {
		return Product{}, fmt.Errorf("catalog: transition product: %w", err)
	}
	return p, nil
}

// SetFields sets some fields of a product (bumping its version) and
// returns it. Used by stock-in to record the latest purchase price, batch
// and expiry.
func (r *ProductRepository) SetFields(ctx context.Context, shopID, id bson.ObjectID, set bson.D, now time.Time) (Product, error) {
	var p Product
	err := r.coll.FindOneAndUpdate(ctx, inShop(shopID, id),
		bson.D{
			{Key: "$set", Value: append(set, bson.E{Key: "updatedAt", Value: now})},
			{Key: "$inc", Value: bson.D{{Key: "version", Value: int64(1)}}},
		},
		options.FindOneAndUpdate().SetReturnDocument(options.After)).Decode(&p)
	if errors.Is(err, mongo.ErrNoDocuments) {
		return Product{}, ErrProductNotFound
	}
	if err != nil {
		return Product{}, fmt.Errorf("catalog: update product: %w", err)
	}
	return p, nil
}

// Refs resolves products of a shop for the inventory module (it
// implements inventory.Products).
func (r *ProductRepository) Refs(ctx context.Context, shopID bson.ObjectID, ids []bson.ObjectID) (map[bson.ObjectID]inventory.ProductRef, error) {
	out := map[bson.ObjectID]inventory.ProductRef{}
	if len(ids) == 0 {
		return out, nil
	}
	cur, err := r.coll.Find(ctx,
		bson.D{{Key: "shopId", Value: shopID}, {Key: "_id", Value: bson.D{{Key: "$in", Value: ids}}}},
		options.Find().SetProjection(bson.D{{Key: "name", Value: 1}}))
	if err != nil {
		return nil, fmt.Errorf("catalog: find product refs: %w", err)
	}
	var docs []struct {
		ID   bson.ObjectID `bson:"_id"`
		Name string        `bson:"name"`
	}
	if err := cur.All(ctx, &docs); err != nil {
		return nil, fmt.Errorf("catalog: decode product refs: %w", err)
	}
	for _, d := range docs {
		out[d.ID] = inventory.ProductRef{ID: d.ID, Name: d.Name}
	}
	return out, nil
}

// CountByCategory counts the shop's products per category (any status).
func (r *ProductRepository) CountByCategory(ctx context.Context, shopID bson.ObjectID, categoryIDs []bson.ObjectID) (map[bson.ObjectID]int64, error) {
	match := bson.D{{Key: "shopId", Value: shopID}, {Key: "categoryId", Value: bson.D{{Key: "$type", Value: "objectId"}}}}
	if categoryIDs != nil {
		match = bson.D{{Key: "shopId", Value: shopID}, {Key: "categoryId", Value: bson.D{{Key: "$in", Value: categoryIDs}}}}
	}
	cur, err := r.coll.Aggregate(ctx, mongo.Pipeline{
		{{Key: "$match", Value: match}},
		{{Key: "$group", Value: bson.D{{Key: "_id", Value: "$categoryId"}, {Key: "n", Value: bson.D{{Key: "$sum", Value: int64(1)}}}}}},
	})
	if err != nil {
		return nil, fmt.Errorf("catalog: count by category: %w", err)
	}
	var rows []struct {
		ID bson.ObjectID `bson:"_id"`
		N  int64         `bson:"n"`
	}
	if err := cur.All(ctx, &rows); err != nil {
		return nil, fmt.Errorf("catalog: decode counts: %w", err)
	}
	out := make(map[bson.ObjectID]int64, len(rows))
	for _, row := range rows {
		out[row.ID] = row.N
	}
	return out, nil
}

// productRow is a product with its joined stock.
type productRow struct {
	Product `bson:",inline"`
	Stock   inventory.Level `bson:"stock"`
}

// ListOptions are a validated product list query.
type ListOptions struct {
	Filter bson.D // products fields; must include shopId
	// StockState filters by joined stock: inventory.StateOK, StateLow, StateOut or "".
	StockState string
	Sort       bson.D
	// SortByStock means Sort uses the joined stock field.
	SortByStock bool
	Collate     bool
	Skip, Limit int64
}

// List returns one page of products with their stock, and the total.
func (r *ProductRepository) List(ctx context.Context, o ListOptions) ([]productRow, int64, error) {
	pipeline := mongo.Pipeline{{{Key: "$match", Value: o.Filter}}}
	joinEarly := o.StockState != "" || o.SortByStock
	if joinEarly {
		pipeline = append(pipeline, inventory.JoinStages(stockField)...)
		if o.StockState != "" {
			pipeline = append(pipeline, inventory.StateMatch(stockField, o.StockState))
		}
	}
	items := bson.A{
		bson.D{{Key: "$sort", Value: o.Sort}},
		bson.D{{Key: "$skip", Value: o.Skip}},
		bson.D{{Key: "$limit", Value: o.Limit}},
	}
	if !joinEarly {
		for _, st := range inventory.JoinStages(stockField) {
			items = append(items, st)
		}
	}
	pipeline = append(pipeline, bson.D{{Key: "$facet", Value: bson.D{
		{Key: "items", Value: items},
		{Key: "total", Value: bson.A{bson.D{{Key: "$count", Value: "n"}}}},
	}}})
	ao := options.Aggregate()
	if o.Collate {
		ao.SetCollation(nameCollation)
	}
	cur, err := r.coll.Aggregate(ctx, pipeline, ao)
	if err != nil {
		return nil, 0, fmt.Errorf("catalog: list products: %w", err)
	}
	var res []struct {
		Items []productRow `bson:"items"`
		Total []struct {
			N int64 `bson:"n"`
		} `bson:"total"`
	}
	if err := cur.All(ctx, &res); err != nil {
		return nil, 0, fmt.Errorf("catalog: decode products: %w", err)
	}
	if len(res) == 0 {
		return []productRow{}, 0, nil
	}
	var total int64
	if len(res[0].Total) > 0 {
		total = res[0].Total[0].N
	}
	return res[0].Items, total, nil
}

// LowStock returns the shop's active products that are low or out of
// stock, out of stock first (then fewest available, then name).
func (r *ProductRepository) LowStock(ctx context.Context, shopID bson.ObjectID, limit int64) ([]productRow, error) {
	pipeline := mongo.Pipeline{{{Key: "$match", Value: bson.D{{Key: "shopId", Value: shopID}, {Key: "status", Value: ProductActive}}}}}
	pipeline = append(pipeline, inventory.JoinStages(stockField)...)
	pipeline = append(pipeline,
		inventory.LowOrOutMatch(stockField),
		bson.D{{Key: "$sort", Value: bson.D{{Key: stockField + ".available", Value: 1}, {Key: "name", Value: 1}, {Key: "_id", Value: 1}}}},
		bson.D{{Key: "$limit", Value: limit}},
	)
	cur, err := r.coll.Aggregate(ctx, pipeline, options.Aggregate().SetCollation(nameCollation))
	if err != nil {
		return nil, fmt.Errorf("catalog: low stock: %w", err)
	}
	out := []productRow{}
	if err := cur.All(ctx, &out); err != nil {
		return nil, fmt.Errorf("catalog: decode low stock: %w", err)
	}
	return out, nil
}

// StockTotals are the inventory summary numbers.
type StockTotals struct {
	Products        int64 `bson:"products"`
	ActiveProducts  int64 `bson:"activeProducts"`
	TotalUnits      int64 `bson:"totalUnits"`
	LowStockCount   int64 `bson:"lowStockCount"`
	OutOfStockCount int64 `bson:"outOfStockCount"`
	StockValuePaise int64 `bson:"stockValuePaise"`
}

// Totals computes the shop's inventory summary: product counts, units on
// hand (available + reserved) and their value at purchase price across all
// products; low and out-of-stock counts across active products.
func (r *ProductRepository) Totals(ctx context.Context, shopID bson.ObjectID) (StockTotals, error) {
	active := bson.D{{Key: "$eq", Value: bson.A{"$status", ProductActive}}}
	one := func(cond any) bson.D {
		return bson.D{{Key: "$sum", Value: bson.D{{Key: "$cond", Value: bson.A{cond, int64(1), int64(0)}}}}}
	}
	onHand := inventory.OnHandExpr(stockField)
	pipeline := mongo.Pipeline{{{Key: "$match", Value: bson.D{{Key: "shopId", Value: shopID}}}}}
	pipeline = append(pipeline, inventory.JoinStages(stockField)...)
	pipeline = append(pipeline, bson.D{{Key: "$group", Value: bson.D{
		{Key: "_id", Value: nil},
		{Key: "products", Value: bson.D{{Key: "$sum", Value: int64(1)}}},
		{Key: "activeProducts", Value: one(active)},
		{Key: "totalUnits", Value: bson.D{{Key: "$sum", Value: onHand}}},
		{Key: "lowStockCount", Value: one(bson.D{{Key: "$and", Value: bson.A{active, inventory.IsLowExpr(stockField)}}})},
		{Key: "outOfStockCount", Value: one(bson.D{{Key: "$and", Value: bson.A{active, inventory.IsOutExpr(stockField)}}})},
		{Key: "stockValuePaise", Value: bson.D{{Key: "$sum", Value: bson.D{{Key: "$multiply", Value: bson.A{
			onHand, bson.D{{Key: "$ifNull", Value: bson.A{"$purchasePricePaise", int64(0)}}},
		}}}}}},
	}}})
	cur, err := r.coll.Aggregate(ctx, pipeline)
	if err != nil {
		return StockTotals{}, fmt.Errorf("catalog: stock totals: %w", err)
	}
	var rows []StockTotals
	if err := cur.All(ctx, &rows); err != nil {
		return StockTotals{}, fmt.Errorf("catalog: decode totals: %w", err)
	}
	if len(rows) == 0 {
		return StockTotals{}, nil
	}
	return rows[0], nil
}

// StockRows returns every product of the shop (active and inactive) with
// its joined stock, by name.
func (r *ProductRepository) StockRows(ctx context.Context, shopID bson.ObjectID) ([]productRow, error) {
	pipeline := mongo.Pipeline{{{Key: "$match", Value: bson.D{{Key: "shopId", Value: shopID}}}}}
	pipeline = append(pipeline, inventory.JoinStages(stockField)...)
	pipeline = append(pipeline, bson.D{{Key: "$sort", Value: bson.D{{Key: "name", Value: 1}, {Key: "_id", Value: 1}}}})
	cur, err := r.coll.Aggregate(ctx, pipeline, options.Aggregate().SetCollation(nameCollation))
	if err != nil {
		return nil, fmt.Errorf("catalog: stock rows: %w", err)
	}
	out := []productRow{}
	if err := cur.All(ctx, &out); err != nil {
		return nil, fmt.Errorf("catalog: decode stock rows: %w", err)
	}
	return out, nil
}
