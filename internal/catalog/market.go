package catalog

import (
	"context"
	"fmt"
	"regexp"
	"strings"

	"go.mongodb.org/mongo-driver/v2/bson"
	"go.mongodb.org/mongo-driver/v2/mongo"
	"go.mongodb.org/mongo-driver/v2/mongo/options"

	"github.com/mr-keshavraj/avenza-backend/internal/inventory"
)

// This file holds the catalogue's public marketplace read models (M6):
// active, marketplace-visible products of the shops the caller (the
// marketplace module) says are visible. They expose the stock level only
// so the caller can derive in-stock and low-stock flags; purchase prices
// are never loaded.

// MarketLowStockMax is the most units a product can have left and still
// be marked "low stock" on the marketplace.
const MarketLowStockMax int64 = 5

// MarketSort orders marketplace product lists.
const (
	MarketSortName      = "name"
	MarketSortPrice     = "price"
	MarketSortPriceDesc = "-price"
)

// MarketQuery selects marketplace products. ShopIDs must only contain
// shops that are on the marketplace.
type MarketQuery struct {
	ShopIDs      []bson.ObjectID
	Text         string // cleaned: name or brand substring, or exact barcode
	CategoryID   *bson.ObjectID
	CategoryName string // exact, case-insensitive
	InStockOnly  bool
	Sort         string
	Skip, Limit  int64
}

// MarketProduct is a product as the marketplace sees it. Available is the
// exact stock: callers turn it into flags and never show it.
type MarketProduct struct {
	ID                bson.ObjectID `bson:"_id"`
	ShopID            bson.ObjectID `bson:"shopId"`
	Name              string        `bson:"name"`
	Brand             string        `bson:"brand,omitempty"`
	Barcode           string        `bson:"barcode,omitempty"`
	Unit              Unit          `bson:"unit"`
	PackSize          string        `bson:"packSize,omitempty"`
	SellingPricePaise int64         `bson:"sellingPricePaise"`
	MRPPaise          *int64        `bson:"mrpPaise,omitempty"`
	CategoryName      string        `bson:"categoryName,omitempty"`
	Available         int64         `bson:"available"`
}

// MarketOffer is one shop's product in a price comparison.
type MarketOffer struct {
	ShopID            bson.ObjectID `bson:"shopId"`
	ProductID         bson.ObjectID `bson:"productId"`
	SellingPricePaise int64         `bson:"sellingPricePaise"`
	MRPPaise          *int64        `bson:"mrpPaise,omitempty"`
	Available         int64         `bson:"available"`
}

// MarketGroup is one compared product: the same barcode, or the same
// normalised name, unit and pack size, across shops.
type MarketGroup struct {
	Key           string        `bson:"_id"`
	Name          string        `bson:"name"`
	Brand         string        `bson:"brand,omitempty"`
	Unit          Unit          `bson:"unit"`
	PackSize      string        `bson:"packSize,omitempty"`
	MinPricePaise int64         `bson:"minPricePaise"`
	MaxPricePaise int64         `bson:"maxPricePaise"`
	Offers        []MarketOffer `bson:"offers"`
}

// MarketCategory is a category name across marketplace shops.
type MarketCategory struct {
	Name         string `bson:"name"`
	ProductCount int64  `bson:"productCount"`
	ShopCount    int64  `bson:"shopCount"`
}

// ShopCategory is one of a shop's active categories with its number of
// marketplace products.
type ShopCategory struct {
	ID           bson.ObjectID `bson:"_id"`
	Name         string        `bson:"name"`
	ProductCount int64         `bson:"productCount"`
}

// ---- comparison key ----

// tokenPattern matches a word: letters (with combining marks) and digits.
// The same pattern runs in MongoDB (PCRE) and Go (RE2).
const tokenPattern = `[\p{L}\p{M}\p{N}]+` //nolint:gosec // G101 false positive: a regular expression, not a credential

var tokenRe = regexp.MustCompile(tokenPattern)

// asciiLower lowercases A-Z only, like MongoDB's $toLower.
func asciiLower(s string) string {
	b := []byte(s)
	for i, c := range b {
		if c >= 'A' && c <= 'Z' {
			b[i] = c + ('a' - 'A')
		}
	}
	return string(b)
}

// NormalizeName lowercases a product name and keeps only its words,
// separated by single spaces: "Parle-G  Biscuit (Family)" -> "parle g biscuit family".
func NormalizeName(s string) string {
	return strings.Join(tokenRe.FindAllString(asciiLower(s), -1), " ")
}

// NormalizePackSize lowercases a pack size and drops everything but
// letters and digits: "100 g" and "100G" -> "100g".
func NormalizePackSize(s string) string {
	return strings.Join(tokenRe.FindAllString(asciiLower(s), -1), "")
}

// CompareKey groups the same product across shops: its barcode when it
// has one, otherwise "{normalised name}|{unit}|{normalised pack size}".
// The marketplace search computes the same key in MongoDB (compareKeyExpr).
func CompareKey(barcode, name string, unit Unit, packSize string) string {
	if b := strings.TrimSpace(barcode); b != "" {
		return b
	}
	return NormalizeName(name) + "|" + string(unit) + "|" + NormalizePackSize(packSize)
}

// joinTokensExpr is NormalizeName (sep " ") or NormalizePackSize (sep "")
// as an aggregation expression over the string field.
func joinTokensExpr(field, sep string) bson.D {
	tokens := bson.D{{Key: "$regexFindAll", Value: bson.D{
		{Key: "input", Value: bson.D{{Key: "$toLower", Value: bson.D{{Key: "$ifNull", Value: bson.A{field, ""}}}}}},
		{Key: "regex", Value: tokenPattern},
	}}}
	return bson.D{{Key: "$reduce", Value: bson.D{
		{Key: "input", Value: tokens},
		{Key: "initialValue", Value: ""},
		{Key: "in", Value: bson.D{{Key: "$cond", Value: bson.A{
			bson.D{{Key: "$eq", Value: bson.A{"$$value", ""}}},
			"$$this.match",
			bson.D{{Key: "$concat", Value: bson.A{"$$value", sep, "$$this.match"}}},
		}}}},
	}}}
}

// compareKeyExpr is CompareKey as an aggregation expression.
func compareKeyExpr() bson.D {
	barcode := bson.D{{Key: "$trim", Value: bson.D{{Key: "input", Value: bson.D{{Key: "$ifNull", Value: bson.A{"$barcode", ""}}}}}}}
	return bson.D{{Key: "$cond", Value: bson.A{
		bson.D{{Key: "$gt", Value: bson.A{bson.D{{Key: "$strLenCP", Value: barcode}}, 0}}},
		barcode,
		bson.D{{Key: "$concat", Value: bson.A{joinTokensExpr("$name", " "), "|", "$unit", "|", joinTokensExpr("$packSize", "")}}},
	}}}
}

// ---- service ----

// MarketProducts returns one page of marketplace products and the total.
func (s *Service) MarketProducts(ctx context.Context, q MarketQuery) ([]MarketProduct, int64, error) {
	return s.products.MarketProducts(ctx, q)
}

// MarketCompare returns one page of compared products and the total.
func (s *Service) MarketCompare(ctx context.Context, q MarketQuery) ([]MarketGroup, int64, error) {
	return s.products.MarketCompare(ctx, q)
}

// MarketCategories counts marketplace products and shops per category name.
func (s *Service) MarketCategories(ctx context.Context, shopIDs []bson.ObjectID) ([]MarketCategory, error) {
	return s.products.MarketCategories(ctx, shopIDs)
}

// MarketShopCategories lists a shop's active categories that have
// marketplace products.
func (s *Service) MarketShopCategories(ctx context.Context, shopID bson.ObjectID) ([]ShopCategory, error) {
	return s.products.MarketShopCategories(ctx, shopID)
}

// MarketProductCounts counts each shop's marketplace products.
func (s *Service) MarketProductCounts(ctx context.Context, shopIDs []bson.ObjectID) (map[bson.ObjectID]int64, error) {
	return s.products.MarketProductCounts(ctx, shopIDs)
}

// ---- repository ----

func marketMatch(shopIDs []bson.ObjectID) bson.D {
	return bson.D{
		{Key: "shopId", Value: bson.D{{Key: "$in", Value: shopIDs}}},
		{Key: "status", Value: ProductActive},
		{Key: "marketplaceVisible", Value: true},
	}
}

func (q MarketQuery) match() bson.D {
	f := marketMatch(q.ShopIDs)
	if q.CategoryID != nil {
		f = append(f, bson.E{Key: "categoryId", Value: *q.CategoryID})
	}
	if q.Text != "" {
		p := bson.Regex{Pattern: regexp.QuoteMeta(q.Text), Options: "i"}
		f = append(f, bson.E{Key: "$or", Value: bson.A{
			bson.D{{Key: "name", Value: p}}, bson.D{{Key: "brand", Value: p}}, bson.D{{Key: "barcode", Value: q.Text}},
		}})
	}
	return f
}

// categoryNameStages attach the product's category name as categoryName
// (absent when it has none).
func categoryNameStages() []bson.D {
	return []bson.D{
		{{Key: "$lookup", Value: bson.D{
			{Key: "from", Value: CollectionCategories},
			{Key: "let", Value: bson.D{{Key: "cid", Value: "$categoryId"}, {Key: "sid", Value: "$shopId"}}},
			{Key: "pipeline", Value: bson.A{
				bson.D{{Key: "$match", Value: bson.D{{Key: "$expr", Value: bson.D{{Key: "$and", Value: bson.A{
					bson.D{{Key: "$eq", Value: bson.A{"$_id", "$$cid"}}},
					bson.D{{Key: "$eq", Value: bson.A{"$shopId", "$$sid"}}},
				}}}}}}},
				bson.D{{Key: "$project", Value: bson.D{{Key: "_id", Value: 0}, {Key: "name", Value: 1}}}},
			}},
			{Key: "as", Value: "cat"},
		}}},
		{{Key: "$set", Value: bson.D{{Key: "categoryName", Value: bson.D{{Key: "$first", Value: "$cat.name"}}}}}},
		{{Key: "$unset", Value: "cat"}},
	}
}

func categoryNameMatch(name string) bson.D {
	return bson.D{{Key: "$match", Value: bson.D{{Key: "categoryName", Value: bson.Regex{Pattern: "^" + regexp.QuoteMeta(name) + "$", Options: "i"}}}}}
}

var inStockMatch = bson.D{{Key: "$match", Value: bson.D{{Key: stockField + ".available", Value: bson.D{{Key: "$gt", Value: 0}}}}}}

// marketProject keeps only the public product fields plus the stock level.
var marketProject = bson.D{{Key: "$project", Value: bson.D{
	{Key: "shopId", Value: 1}, {Key: "name", Value: 1}, {Key: "brand", Value: 1}, {Key: "barcode", Value: 1}, {Key: "unit", Value: 1},
	{Key: "packSize", Value: 1}, {Key: "sellingPricePaise", Value: 1}, {Key: "mrpPaise", Value: 1}, {Key: "categoryName", Value: 1},
	{Key: "available", Value: "$" + stockField + ".available"},
}}}

// MarketProducts returns one page of products of the given shops (active
// and marketplace-visible) and the total.
func (r *ProductRepository) MarketProducts(ctx context.Context, q MarketQuery) ([]MarketProduct, int64, error) {
	if len(q.ShopIDs) == 0 {
		return []MarketProduct{}, 0, nil
	}
	sort := bson.D{{Key: "name", Value: 1}, {Key: "_id", Value: 1}}
	switch q.Sort {
	case MarketSortPrice:
		sort = bson.D{{Key: "sellingPricePaise", Value: 1}, {Key: "name", Value: 1}, {Key: "_id", Value: 1}}
	case MarketSortPriceDesc:
		sort = bson.D{{Key: "sellingPricePaise", Value: -1}, {Key: "name", Value: 1}, {Key: "_id", Value: 1}}
	}
	pipeline := mongo.Pipeline{{{Key: "$match", Value: q.match()}}}
	if q.CategoryName != "" {
		pipeline = append(pipeline, categoryNameStages()...)
		pipeline = append(pipeline, categoryNameMatch(q.CategoryName))
	}
	pipeline = append(pipeline, inventory.JoinStages(stockField)...)
	if q.InStockOnly {
		pipeline = append(pipeline, inStockMatch)
	}
	items := bson.A{bson.D{{Key: "$sort", Value: sort}}, bson.D{{Key: "$skip", Value: q.Skip}}, bson.D{{Key: "$limit", Value: q.Limit}}}
	if q.CategoryName == "" {
		for _, st := range categoryNameStages() {
			items = append(items, st)
		}
	}
	items = append(items, marketProject)
	pipeline = append(pipeline, bson.D{{Key: "$facet", Value: bson.D{
		{Key: "items", Value: items},
		{Key: "total", Value: bson.A{bson.D{{Key: "$count", Value: "n"}}}},
	}}})
	var res []struct {
		Items []MarketProduct `bson:"items"`
		Total []struct {
			N int64 `bson:"n"`
		} `bson:"total"`
	}
	if err := r.aggregate(ctx, pipeline, &res, "market products"); err != nil {
		return nil, 0, err
	}
	if len(res) == 0 {
		return []MarketProduct{}, 0, nil
	}
	var total int64
	if len(res[0].Total) > 0 {
		total = res[0].Total[0].N
	}
	if res[0].Items == nil {
		res[0].Items = []MarketProduct{}
	}
	return res[0].Items, total, nil
}

// MarketCompare groups the matching products of the given shops by
// comparison key (see CompareKey), ordered by normalised name; each
// group's offers are cheapest first.
func (r *ProductRepository) MarketCompare(ctx context.Context, q MarketQuery) ([]MarketGroup, int64, error) {
	if len(q.ShopIDs) == 0 {
		return []MarketGroup{}, 0, nil
	}
	pipeline := mongo.Pipeline{{{Key: "$match", Value: q.match()}}}
	if q.CategoryName != "" {
		pipeline = append(pipeline, categoryNameStages()...)
		pipeline = append(pipeline, categoryNameMatch(q.CategoryName))
	}
	pipeline = append(pipeline, inventory.JoinStages(stockField)...)
	pipeline = append(pipeline,
		bson.D{{Key: "$set", Value: bson.D{{Key: "compareKey", Value: compareKeyExpr()}, {Key: "sortName", Value: joinTokensExpr("$name", " ")}}}},
		bson.D{{Key: "$sort", Value: bson.D{{Key: "sellingPricePaise", Value: 1}, {Key: "_id", Value: 1}}}},
		bson.D{{Key: "$group", Value: bson.D{
			{Key: "_id", Value: "$compareKey"},
			{Key: "name", Value: bson.D{{Key: "$first", Value: "$name"}}},
			{Key: "brand", Value: bson.D{{Key: "$max", Value: "$brand"}}},
			{Key: "unit", Value: bson.D{{Key: "$first", Value: "$unit"}}},
			{Key: "packSize", Value: bson.D{{Key: "$first", Value: "$packSize"}}},
			{Key: "sortName", Value: bson.D{{Key: "$first", Value: "$sortName"}}},
			{Key: "minPricePaise", Value: bson.D{{Key: "$min", Value: "$sellingPricePaise"}}},
			{Key: "maxPricePaise", Value: bson.D{{Key: "$max", Value: "$sellingPricePaise"}}},
			{Key: "offers", Value: bson.D{{Key: "$push", Value: bson.D{
				{Key: "shopId", Value: "$shopId"}, {Key: "productId", Value: "$_id"},
				{Key: "sellingPricePaise", Value: "$sellingPricePaise"}, {Key: "mrpPaise", Value: "$mrpPaise"},
				{Key: "available", Value: "$" + stockField + ".available"},
			}}}},
		}}},
		bson.D{{Key: "$facet", Value: bson.D{
			{Key: "items", Value: bson.A{
				bson.D{{Key: "$sort", Value: bson.D{{Key: "sortName", Value: 1}, {Key: "_id", Value: 1}}}},
				bson.D{{Key: "$skip", Value: q.Skip}},
				bson.D{{Key: "$limit", Value: q.Limit}},
			}},
			{Key: "total", Value: bson.A{bson.D{{Key: "$count", Value: "n"}}}},
		}}},
	)
	var res []struct {
		Items []MarketGroup `bson:"items"`
		Total []struct {
			N int64 `bson:"n"`
		} `bson:"total"`
	}
	if err := r.aggregate(ctx, pipeline, &res, "market compare"); err != nil {
		return nil, 0, err
	}
	if len(res) == 0 {
		return []MarketGroup{}, 0, nil
	}
	var total int64
	if len(res[0].Total) > 0 {
		total = res[0].Total[0].N
	}
	if res[0].Items == nil {
		res[0].Items = []MarketGroup{}
	}
	return res[0].Items, total, nil
}

// MarketCategories counts, per category name (case-insensitive), the
// marketplace products and shops among shopIDs. Archived categories and
// products without a category are left out.
func (r *ProductRepository) MarketCategories(ctx context.Context, shopIDs []bson.ObjectID) ([]MarketCategory, error) {
	if len(shopIDs) == 0 {
		return []MarketCategory{}, nil
	}
	match := append(marketMatch(shopIDs), bson.E{Key: "categoryId", Value: bson.D{{Key: "$type", Value: "objectId"}}})
	pipeline := mongo.Pipeline{
		{{Key: "$match", Value: match}},
		{{Key: "$lookup", Value: bson.D{
			{Key: "from", Value: CollectionCategories},
			{Key: "let", Value: bson.D{{Key: "cid", Value: "$categoryId"}, {Key: "sid", Value: "$shopId"}}},
			{Key: "pipeline", Value: bson.A{
				bson.D{{Key: "$match", Value: bson.D{{Key: "$expr", Value: bson.D{{Key: "$and", Value: bson.A{
					bson.D{{Key: "$eq", Value: bson.A{"$_id", "$$cid"}}},
					bson.D{{Key: "$eq", Value: bson.A{"$shopId", "$$sid"}}},
					bson.D{{Key: "$eq", Value: bson.A{"$status", CategoryActive}}},
				}}}}}}},
				bson.D{{Key: "$project", Value: bson.D{{Key: "_id", Value: 0}, {Key: "name", Value: 1}}}},
			}},
			{Key: "as", Value: "cat"},
		}}},
		{{Key: "$unwind", Value: "$cat"}},
		{{Key: "$group", Value: bson.D{
			{Key: "_id", Value: bson.D{{Key: "$toLower", Value: bson.D{{Key: "$trim", Value: bson.D{{Key: "input", Value: "$cat.name"}}}}}}},
			{Key: "name", Value: bson.D{{Key: "$first", Value: "$cat.name"}}},
			{Key: "productCount", Value: bson.D{{Key: "$sum", Value: int64(1)}}},
			{Key: "shops", Value: bson.D{{Key: "$addToSet", Value: "$shopId"}}},
		}}},
		{{Key: "$project", Value: bson.D{
			{Key: "_id", Value: 1}, {Key: "name", Value: 1}, {Key: "productCount", Value: 1},
			{Key: "shopCount", Value: bson.D{{Key: "$toLong", Value: bson.D{{Key: "$size", Value: "$shops"}}}}},
		}}},
		{{Key: "$sort", Value: bson.D{{Key: "_id", Value: 1}}}},
	}
	out := []MarketCategory{}
	if err := r.aggregate(ctx, pipeline, &out, "market categories"); err != nil {
		return nil, err
	}
	return out, nil
}

// MarketShopCategories lists a shop's active categories that have
// marketplace products, by sort order and name.
func (r *ProductRepository) MarketShopCategories(ctx context.Context, shopID bson.ObjectID) ([]ShopCategory, error) {
	match := append(marketMatch([]bson.ObjectID{shopID}), bson.E{Key: "categoryId", Value: bson.D{{Key: "$type", Value: "objectId"}}})
	pipeline := mongo.Pipeline{
		{{Key: "$match", Value: match}},
		{{Key: "$group", Value: bson.D{{Key: "_id", Value: "$categoryId"}, {Key: "productCount", Value: bson.D{{Key: "$sum", Value: int64(1)}}}}}},
		{{Key: "$lookup", Value: bson.D{
			{Key: "from", Value: CollectionCategories},
			{Key: "let", Value: bson.D{{Key: "cid", Value: "$_id"}}},
			{Key: "pipeline", Value: bson.A{
				bson.D{{Key: "$match", Value: bson.D{{Key: "$expr", Value: bson.D{{Key: "$and", Value: bson.A{
					bson.D{{Key: "$eq", Value: bson.A{"$_id", "$$cid"}}},
					bson.D{{Key: "$eq", Value: bson.A{"$shopId", shopID}}},
					bson.D{{Key: "$eq", Value: bson.A{"$status", CategoryActive}}},
				}}}}}}},
				bson.D{{Key: "$project", Value: bson.D{{Key: "_id", Value: 0}, {Key: "name", Value: 1}, {Key: "sortOrder", Value: 1}}}},
			}},
			{Key: "as", Value: "cat"},
		}}},
		{{Key: "$unwind", Value: "$cat"}},
		{{Key: "$project", Value: bson.D{
			{Key: "name", Value: "$cat.name"}, {Key: "sortOrder", Value: "$cat.sortOrder"}, {Key: "productCount", Value: 1},
		}}},
		{{Key: "$sort", Value: bson.D{{Key: "sortOrder", Value: 1}, {Key: "name", Value: 1}, {Key: "_id", Value: 1}}}},
	}
	out := []ShopCategory{}
	if err := r.aggregate(ctx, pipeline, &out, "market shop categories"); err != nil {
		return nil, err
	}
	return out, nil
}

// MarketProductCounts counts each shop's marketplace products.
func (r *ProductRepository) MarketProductCounts(ctx context.Context, shopIDs []bson.ObjectID) (map[bson.ObjectID]int64, error) {
	out := map[bson.ObjectID]int64{}
	if len(shopIDs) == 0 {
		return out, nil
	}
	var rows []struct {
		ID bson.ObjectID `bson:"_id"`
		N  int64         `bson:"n"`
	}
	if err := r.aggregate(ctx, mongo.Pipeline{
		{{Key: "$match", Value: marketMatch(shopIDs)}},
		{{Key: "$group", Value: bson.D{{Key: "_id", Value: "$shopId"}, {Key: "n", Value: bson.D{{Key: "$sum", Value: int64(1)}}}}}},
	}, &rows, "market product counts"); err != nil {
		return nil, err
	}
	for _, row := range rows {
		out[row.ID] = row.N
	}
	return out, nil
}

// aggregate runs a marketplace pipeline. The marketplace index is built
// with nameCollation; queries must use it to match status (a string)
// through the index.
func (r *ProductRepository) aggregate(ctx context.Context, pipeline mongo.Pipeline, out any, what string) error {
	cur, err := r.coll.Aggregate(ctx, pipeline, options.Aggregate().SetCollation(nameCollation))
	if err != nil {
		return fmt.Errorf("catalog: %s: %w", what, err)
	}
	if err := cur.All(ctx, out); err != nil {
		return fmt.Errorf("catalog: decode %s: %w", what, err)
	}
	return nil
}
