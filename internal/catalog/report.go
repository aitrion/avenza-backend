package catalog

import (
	"context"

	"go.mongodb.org/mongo-driver/v2/bson"

	"github.com/mr-keshavraj/avenza-backend/internal/inventory"
)

// Read models for dashboards and reports (internal/report). Purchase prices
// are returned as stored; the report service hides them without
// catalog.cost.view.

// ProductInfo is what reports show about a product.
type ProductInfo struct {
	Name               string
	SKU                string
	CategoryName       string
	PurchasePricePaise *int64
}

// StockRow is one product of the inventory report.
type StockRow struct {
	ProductID          bson.ObjectID
	Name               string
	SKU                string
	CategoryName       string
	Status             ProductStatus
	PurchasePricePaise *int64
	Stock              inventory.Level
}

func (s *Service) categoryNames(ctx context.Context, shopID bson.ObjectID, ids []bson.ObjectID) (map[bson.ObjectID]string, error) {
	cats, err := s.categories.FindByIDs(ctx, shopID, ids)
	if err != nil {
		return nil, err
	}
	out := make(map[bson.ObjectID]string, len(cats))
	for id, c := range cats {
		out[id] = c.Name
	}
	return out, nil
}

func categoryIDs(ps []Product) []bson.ObjectID {
	var ids []bson.ObjectID
	for _, p := range ps {
		if p.CategoryID != nil {
			ids = append(ids, *p.CategoryID)
		}
	}
	return ids
}

func nameOf(names map[bson.ObjectID]string, id *bson.ObjectID) string {
	if id == nil {
		return ""
	}
	return names[*id]
}

// ProductInfo loads products of the shop with their category names, keyed
// by ID. Products not in the shop are missing from the map.
func (s *Service) ProductInfo(ctx context.Context, shopID bson.ObjectID, ids []bson.ObjectID) (map[bson.ObjectID]ProductInfo, error) {
	found, err := s.products.FindByIDs(ctx, shopID, ids)
	if err != nil {
		return nil, err
	}
	ps := make([]Product, 0, len(found))
	for _, p := range found {
		ps = append(ps, p)
	}
	names, err := s.categoryNames(ctx, shopID, categoryIDs(ps))
	if err != nil {
		return nil, err
	}
	out := make(map[bson.ObjectID]ProductInfo, len(ps))
	for _, p := range ps {
		out[p.ID] = ProductInfo{Name: p.Name, SKU: p.SKU, CategoryName: nameOf(names, p.CategoryID), PurchasePricePaise: p.PurchasePricePaise}
	}
	return out, nil
}

// StockReport returns every product (active and inactive) with its stock
// and category name, by name.
func (s *Service) StockReport(ctx context.Context, shopID bson.ObjectID) ([]StockRow, error) {
	rows, err := s.products.StockRows(ctx, shopID)
	if err != nil {
		return nil, err
	}
	ps := make([]Product, 0, len(rows))
	for _, r := range rows {
		ps = append(ps, r.Product)
	}
	names, err := s.categoryNames(ctx, shopID, categoryIDs(ps))
	if err != nil {
		return nil, err
	}
	out := make([]StockRow, 0, len(rows))
	for _, r := range rows {
		out = append(out, StockRow{
			ProductID: r.ID, Name: r.Name, SKU: r.SKU, CategoryName: nameOf(names, r.CategoryID), Status: r.Status,
			PurchasePricePaise: r.PurchasePricePaise, Stock: r.Stock,
		})
	}
	return out, nil
}
