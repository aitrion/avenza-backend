// Package shop owns the shops collection. M1 only reads it (membership
// lists and the tenant middleware); shop onboarding and editing arrive in
// M2, which extends this package.
package shop

import (
	"context"
	"errors"
	"fmt"
	"time"

	"go.mongodb.org/mongo-driver/v2/bson"
	"go.mongodb.org/mongo-driver/v2/mongo"
	"go.mongodb.org/mongo-driver/v2/mongo/options"
)

// CollectionName is the MongoDB collection owned by this module.
const CollectionName = "shops"

// Status is the shop lifecycle state.
type Status string

// Shop states.
const (
	StatusPendingSetup Status = "pending_setup"
	StatusActive       Status = "active"
	StatusSuspended    Status = "suspended"
)

// DateLayout is the format of date-only fields such as validFrom and validTo.
const DateLayout = "2006-01-02"

// Location is the shops' business timezone (India has no DST).
var Location = time.FixedZone("IST", 5*60*60+30*60)

// ErrNotFound is returned when a shop does not exist.
var ErrNotFound = errors.New("shop: not found")

// Shop holds the fields M1 reads. M2 adds the full document (see
// docs/DATABASE_DESIGN.md); unknown fields are ignored when decoding.
type Shop struct {
	ID        bson.ObjectID `bson:"_id"`
	Name      string        `bson:"name"`
	Status    Status        `bson:"status"`
	ValidFrom string        `bson:"validFrom,omitempty"` // YYYY-MM-DD, inclusive
	ValidTo   string        `bson:"validTo,omitempty"`   // YYYY-MM-DD, inclusive
}

// Access is whether a shop's staff may use it right now.
type Access string

// Access results.
const (
	AccessOK       Access = "ok"
	AccessInactive Access = "inactive" // suspended, unknown status, or before validFrom
	AccessExpired  Access = "expired"  // after validTo
)

// Summary is what other modules need to know about a shop.
type Summary struct {
	ID     bson.ObjectID
	Name   string
	Status Status
	// Valid reports whether today is within validFrom..validTo (missing bounds are open).
	Valid  bool
	Access Access
}

// Today returns today's date in the shops' timezone as YYYY-MM-DD.
func Today(now time.Time) string {
	return now.In(Location).Format(DateLayout)
}

// Evaluate computes a summary for s on the given day (YYYY-MM-DD).
// Date strings compare correctly as text.
func Evaluate(s Shop, today string) Summary {
	notStarted := s.ValidFrom != "" && today < s.ValidFrom
	expired := s.ValidTo != "" && today > s.ValidTo

	sum := Summary{ID: s.ID, Name: s.Name, Status: s.Status, Valid: !notStarted && !expired, Access: AccessOK}
	switch {
	case s.Status != StatusActive && s.Status != StatusPendingSetup:
		sum.Access = AccessInactive
	case notStarted:
		sum.Access = AccessInactive
	case expired:
		sum.Access = AccessExpired
	}
	return sum
}

// Repository reads the shops collection.
type Repository struct {
	coll *mongo.Collection
}

// NewRepository creates the shops repository.
func NewRepository(db *mongo.Database) *Repository {
	return &Repository{coll: db.Collection(CollectionName)}
}

// FindByIDs loads the shops with the given IDs. Missing IDs are skipped.
func (r *Repository) FindByIDs(ctx context.Context, ids []bson.ObjectID) ([]Shop, error) {
	if len(ids) == 0 {
		return nil, nil
	}
	cur, err := r.coll.Find(ctx, bson.D{{Key: "_id", Value: bson.D{{Key: "$in", Value: ids}}}},
		options.Find().SetProjection(bson.D{{Key: "name", Value: 1}, {Key: "status", Value: 1}, {Key: "validFrom", Value: 1}, {Key: "validTo", Value: 1}}))
	if err != nil {
		return nil, fmt.Errorf("shop: find: %w", err)
	}
	var shops []Shop
	if err := cur.All(ctx, &shops); err != nil {
		return nil, fmt.Errorf("shop: decode: %w", err)
	}
	return shops, nil
}

// Service exposes shop information to other modules.
type Service struct {
	repo *Repository
	now  func() time.Time
}

// NewService creates the shop service.
func NewService(repo *Repository) *Service {
	return &Service{repo: repo, now: time.Now}
}

// Summaries returns summaries keyed by shop ID. Missing shops are absent.
func (s *Service) Summaries(ctx context.Context, ids []bson.ObjectID) (map[bson.ObjectID]Summary, error) {
	shops, err := s.repo.FindByIDs(ctx, ids)
	if err != nil {
		return nil, err
	}
	today := Today(s.now())
	out := make(map[bson.ObjectID]Summary, len(shops))
	for _, sh := range shops {
		out[sh.ID] = Evaluate(sh, today)
	}
	return out, nil
}

// GetSummary returns one shop's summary, or ErrNotFound.
func (s *Service) GetSummary(ctx context.Context, id bson.ObjectID) (Summary, error) {
	m, err := s.Summaries(ctx, []bson.ObjectID{id})
	if err != nil {
		return Summary{}, err
	}
	sum, ok := m[id]
	if !ok {
		return Summary{}, ErrNotFound
	}
	return sum, nil
}
