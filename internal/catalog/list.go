package catalog

import (
	"regexp"
	"strings"

	"go.mongodb.org/mongo-driver/v2/bson"

	"github.com/mr-keshavraj/avenza-backend/internal/inventory"
	"github.com/mr-keshavraj/avenza-backend/internal/platform/validation"
)

// ProductQuery is GET /shops/{shopId}/products.
type ProductQuery struct {
	Q          string // name, brand, SKU or barcode (case-insensitive substring)
	CategoryID string
	Status     string // active | inactive
	Stock      string // in | low | out
	Sort       string
	Skip       int64
	Limit      int64
}

type productSort struct {
	keys    bson.D
	byStock bool
	collate bool
}

// productSorts is the sort whitelist. "name" is the default.
var productSorts = map[string]productSort{
	"name":          {keys: bson.D{{Key: "name", Value: 1}, {Key: "_id", Value: 1}}, collate: true},
	"-name":         {keys: bson.D{{Key: "name", Value: -1}, {Key: "_id", Value: -1}}, collate: true},
	"updatedAt":     {keys: bson.D{{Key: "updatedAt", Value: 1}, {Key: "_id", Value: 1}}},
	"-updatedAt":    {keys: bson.D{{Key: "updatedAt", Value: -1}, {Key: "_id", Value: -1}}},
	"createdAt":     {keys: bson.D{{Key: "createdAt", Value: 1}, {Key: "_id", Value: 1}}},
	"-createdAt":    {keys: bson.D{{Key: "createdAt", Value: -1}, {Key: "_id", Value: -1}}},
	"stock":         {keys: bson.D{{Key: stockField + ".available", Value: 1}, {Key: "name", Value: 1}, {Key: "_id", Value: 1}}, byStock: true, collate: true},
	"-stock":        {keys: bson.D{{Key: stockField + ".available", Value: -1}, {Key: "name", Value: 1}, {Key: "_id", Value: 1}}, byStock: true, collate: true},
	"sellingPrice":  {keys: bson.D{{Key: "sellingPricePaise", Value: 1}, {Key: "_id", Value: 1}}},
	"-sellingPrice": {keys: bson.D{{Key: "sellingPricePaise", Value: -1}, {Key: "_id", Value: -1}}},
}

const sortList = "name, -name, updatedAt, -updatedAt, createdAt, -createdAt, stock, -stock, sellingPrice, -sellingPrice"

// stockFilters maps the ?stock values to inventory states.
var stockFilters = map[string]string{"in": inventory.StateOK, "low": inventory.StateLow, "out": inventory.StateOut}

// productSearchFields are matched by ?q.
var productSearchFields = []string{"name", "brand", "sku", "barcode"}

// BuildProductList validates q and turns it into repository options. The
// filter always starts with the caller's shopId.
func BuildProductList(shopID bson.ObjectID, q ProductQuery) (ListOptions, error) {
	verr := &validation.Error{}
	sortKey := strings.TrimSpace(q.Sort)
	if sortKey == "" {
		sortKey = "name"
	}
	sort, ok := productSorts[sortKey]
	if !ok {
		verr.Add("sort", "oneof", "Must be one of: "+sortList+".")
	}
	filter := bson.D{{Key: "shopId", Value: shopID}}
	switch st := ProductStatus(strings.TrimSpace(q.Status)); st {
	case "":
	case ProductActive, ProductInactive:
		filter = append(filter, bson.E{Key: "status", Value: st})
	default:
		verr.Add("status", "oneof", "Must be one of: active, inactive.")
	}
	if id := parseID(verr, "categoryId", q.CategoryID); id != nil {
		filter = append(filter, bson.E{Key: "categoryId", Value: *id})
	}
	state := ""
	if raw := strings.TrimSpace(q.Stock); raw != "" {
		if state, ok = stockFilters[raw]; !ok {
			verr.Add("stock", "oneof", "Must be one of: in, low, out.")
		}
	}
	text := cleanText(q.Q)
	if runeLen(text) > maxQueryLen {
		verr.Add("q", "max", "Must be at most 100 characters.")
	}
	if err := verr.OrNil(); err != nil {
		return ListOptions{}, err
	}
	if text != "" {
		or := bson.A{}
		pattern := bson.Regex{Pattern: regexp.QuoteMeta(text), Options: "i"}
		for _, f := range productSearchFields {
			or = append(or, bson.D{{Key: f, Value: pattern}})
		}
		filter = append(filter, bson.E{Key: "$or", Value: or})
	}
	return ListOptions{
		Filter: filter, StockState: state, Sort: sort.keys, SortByStock: sort.byStock, Collate: sort.collate,
		Skip: q.Skip, Limit: q.Limit,
	}, nil
}
