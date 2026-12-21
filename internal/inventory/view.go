package inventory

import (
	"context"
	"strings"
	"time"

	"go.mongodb.org/mongo-driver/v2/bson"

	"github.com/mr-keshavraj/avenza-backend/internal/platform/validation"
	"github.com/mr-keshavraj/avenza-backend/internal/shop"
)

// SourceView is the API's movement source.
type SourceView struct {
	Type  SourceType `json:"type"`
	ID    *string    `json:"id"`
	Label *string    `json:"label"`
}

// MovementView is the API's StockMovement schema.
type MovementView struct {
	ID             string     `json:"id"`
	ProductID      string     `json:"productId"`
	ProductName    string     `json:"productName"`
	Type           Kind       `json:"type"`
	AvailableDelta int64      `json:"availableDelta"`
	ReservedDelta  int64      `json:"reservedDelta"`
	BalanceAfter   int64      `json:"balanceAfter"`
	ReservedAfter  int64      `json:"reservedAfter"`
	Source         SourceView `json:"source"`
	Reason         *string    `json:"reason"`
	Note           *string    `json:"note"`
	BatchNo        *string    `json:"batchNo"`
	ExpiryDate     *string    `json:"expiryDate"`
	ActorName      *string    `json:"actorName"`
	CreatedAt      time.Time  `json:"createdAt"`
}

func optional(s string) *string {
	if s == "" {
		return nil
	}
	return &s
}

// ToView renders a movement.
func ToView(m Movement) MovementView {
	v := MovementView{
		ID: m.ID.Hex(), ProductID: m.ProductID.Hex(), ProductName: m.ProductName, Type: m.Type,
		AvailableDelta: m.AvailableDelta, ReservedDelta: m.ReservedDelta,
		BalanceAfter: m.BalanceAfter, ReservedAfter: m.ReservedAfter,
		Source:     SourceView{Type: m.Source.Type, Label: optional(m.Source.Label)},
		Reason:     optional(m.Reason),
		Note:       optional(m.Note),
		BatchNo:    optional(m.BatchNo),
		ExpiryDate: optional(m.ExpiryDate),
		CreatedAt:  m.CreatedAt.UTC(),
	}
	if m.Source.ID != nil {
		v.Source.ID = optional(m.Source.ID.Hex())
	}
	if m.Actor != nil {
		v.ActorName = optional(m.Actor.Name)
	}
	return v
}

// MovementQuery is GET /shops/{shopId}/stock-movements.
type MovementQuery struct {
	ProductID string
	Type      string
	From, To  string // YYYY-MM-DD in the shop's timezone, inclusive
	Skip      int64
	Limit     int64
}

// Movements lists a shop's movements, newest first.
func (s *Service) Movements(ctx context.Context, shopID bson.ObjectID, q MovementQuery) ([]MovementView, int64, error) {
	f, err := buildMovementFilter(shopID, q)
	if err != nil {
		return nil, 0, err
	}
	ms, total, err := s.repo.ListMovements(ctx, f, q.Skip, q.Limit)
	if err != nil {
		return nil, 0, err
	}
	out := make([]MovementView, 0, len(ms))
	for _, m := range ms {
		out = append(out, ToView(m))
	}
	return out, total, nil
}

func buildMovementFilter(shopID bson.ObjectID, q MovementQuery) (MovementFilter, error) {
	verr := &validation.Error{}
	f := MovementFilter{ShopID: shopID}
	if id := strings.TrimSpace(q.ProductID); id != "" {
		oid, err := bson.ObjectIDFromHex(id)
		if err != nil {
			verr.Add("productId", "objectid", "Must be a product ID.")
		} else {
			f.ProductID = &oid
		}
	}
	if t := Kind(strings.TrimSpace(q.Type)); t != "" {
		if !t.Valid() {
			verr.Add("type", "oneof", "Unknown movement type.")
		}
		f.Type = t
	}
	from, to := strings.TrimSpace(q.From), strings.TrimSpace(q.To)
	if from != "" {
		if t, ok := dayStart(from); ok {
			f.From = &t
		} else {
			verr.Add("from", "date", "Must be a date in YYYY-MM-DD format.")
		}
	}
	if to != "" {
		if t, ok := dayStart(to); ok {
			end := t.AddDate(0, 0, 1)
			f.To = &end
		} else {
			verr.Add("to", "date", "Must be a date in YYYY-MM-DD format.")
		}
	}
	if f.From != nil && f.To != nil && !f.From.Before(*f.To) {
		verr.Add("to", "gtefield", "Must be on or after from.")
	}
	return f, verr.OrNil()
}

// dayStart is midnight of a YYYY-MM-DD date in the shops' timezone, in UTC.
func dayStart(date string) (time.Time, bool) {
	t, err := time.ParseInLocation(shop.DateLayout, date, shop.Location)
	if err != nil || t.Format(shop.DateLayout) != date {
		return time.Time{}, false
	}
	return t.UTC(), true
}
