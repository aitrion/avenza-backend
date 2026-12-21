package inventory

import "go.mongodb.org/mongo-driver/v2/bson"

// The helpers below let a product read model (the catalogue's product
// list, low-stock list and stock summary) attach and filter stock in one
// aggregation without knowing this module's document layout. They only
// read; stock is written by this package alone.

// JoinStages returns aggregation stages that attach each product's stock
// as the field `as` with the shape of Level ({available, reserved,
// lowStockThreshold}). Products are expected to have `_id` and `shopId`;
// a product without a stock record gets zeros and the default threshold.
func JoinStages(as string) []bson.D {
	return []bson.D{
		{{Key: "$lookup", Value: bson.D{
			{Key: "from", Value: CollectionStock},
			{Key: "let", Value: bson.D{{Key: "pid", Value: "$_id"}, {Key: "sid", Value: "$shopId"}}},
			{Key: "pipeline", Value: bson.A{
				bson.D{{Key: "$match", Value: bson.D{{Key: "$expr", Value: bson.D{{Key: "$and", Value: bson.A{
					bson.D{{Key: "$eq", Value: bson.A{"$shopId", "$$sid"}}},
					bson.D{{Key: "$eq", Value: bson.A{"$productId", "$$pid"}}},
				}}}}}}},
				bson.D{{Key: "$project", Value: bson.D{
					{Key: "_id", Value: 0}, {Key: "available", Value: 1}, {Key: "reserved", Value: 1}, {Key: "lowStockThreshold", Value: 1},
				}}},
			}},
			{Key: "as", Value: as},
		}}},
		{{Key: "$set", Value: bson.D{{Key: as, Value: bson.D{{Key: "$ifNull", Value: bson.A{
			bson.D{{Key: "$first", Value: "$" + as}},
			bson.D{{Key: "available", Value: int64(0)}, {Key: "reserved", Value: int64(0)}, {Key: "lowStockThreshold", Value: DefaultLowStockThreshold}},
		}}}}}}},
	}
}

// StateMatch returns a $match stage keeping products whose joined stock
// (field `as`, from JoinStages) is in state: StateOK, StateLow or StateOut.
// StateLow excludes out-of-stock products, like Level.IsLow.
func StateMatch(as, state string) bson.D {
	avail, thr := "$"+as+".available", "$"+as+".lowStockThreshold"
	var expr bson.D
	switch state {
	case StateOut:
		expr = bson.D{{Key: "$lte", Value: bson.A{avail, 0}}}
	case StateLow:
		expr = bson.D{{Key: "$and", Value: bson.A{
			bson.D{{Key: "$gt", Value: bson.A{avail, 0}}},
			bson.D{{Key: "$lte", Value: bson.A{avail, thr}}},
		}}}
	default: // StateOK
		expr = bson.D{{Key: "$and", Value: bson.A{
			bson.D{{Key: "$gt", Value: bson.A{avail, 0}}},
			bson.D{{Key: "$gt", Value: bson.A{avail, thr}}},
		}}}
	}
	return bson.D{{Key: "$match", Value: bson.D{{Key: "$expr", Value: expr}}}}
}

// LowOrOutMatch returns a $match stage keeping products that are low or
// out of stock (available <= threshold, or nothing available).
func LowOrOutMatch(as string) bson.D {
	avail, thr := "$"+as+".available", "$"+as+".lowStockThreshold"
	return bson.D{{Key: "$match", Value: bson.D{{Key: "$expr", Value: bson.D{{Key: "$or", Value: bson.A{
		bson.D{{Key: "$lte", Value: bson.A{avail, 0}}},
		bson.D{{Key: "$lte", Value: bson.A{avail, thr}}},
	}}}}}}}
}

// OnHandExpr is an aggregation expression for available + reserved of the
// joined stock field `as`.
func OnHandExpr(as string) bson.D {
	return bson.D{{Key: "$add", Value: bson.A{"$" + as + ".available", "$" + as + ".reserved"}}}
}

// IsOutExpr is an aggregation expression matching Level.IsOut for the
// joined stock field `as`.
func IsOutExpr(as string) bson.D {
	return bson.D{{Key: "$lte", Value: bson.A{"$" + as + ".available", 0}}}
}

// IsLowExpr is an aggregation expression matching Level.IsLow for the
// joined stock field `as`.
func IsLowExpr(as string) bson.D {
	avail, thr := "$"+as+".available", "$"+as+".lowStockThreshold"
	return bson.D{{Key: "$and", Value: bson.A{
		bson.D{{Key: "$gt", Value: bson.A{avail, 0}}},
		bson.D{{Key: "$lte", Value: bson.A{avail, thr}}},
	}}}
}
