package shop

import (
	"context"
	"time"

	"go.mongodb.org/mongo-driver/v2/bson"
)

// Directory answers "what is this shop's name, status and validity?" for
// other modules (memberships, invitations, the tenant middleware). It is
// separate from Service so those modules can be built before the staff
// module that Service depends on.
type Directory struct {
	repo *Repository
	now  func() time.Time
}

// NewDirectory creates the shop directory.
func NewDirectory(repo *Repository) *Directory {
	return &Directory{repo: repo, now: time.Now}
}

// Summaries returns summaries keyed by shop ID. Missing shops are absent.
func (d *Directory) Summaries(ctx context.Context, ids []bson.ObjectID) (map[bson.ObjectID]Summary, error) {
	shops, err := d.repo.FindByIDs(ctx, ids)
	if err != nil {
		return nil, err
	}
	today := Today(d.now())
	out := make(map[bson.ObjectID]Summary, len(shops))
	for _, sh := range shops {
		out[sh.ID] = Evaluate(sh, today)
	}
	return out, nil
}

// GetSummary returns one shop's summary, or ErrNotFound.
func (d *Directory) GetSummary(ctx context.Context, id bson.ObjectID) (Summary, error) {
	m, err := d.Summaries(ctx, []bson.ObjectID{id})
	if err != nil {
		return Summary{}, err
	}
	sum, ok := m[id]
	if !ok {
		return Summary{}, ErrNotFound
	}
	return sum, nil
}
