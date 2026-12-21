package membership

import (
	"context"
	"errors"
	"time"

	"go.mongodb.org/mongo-driver/v2/bson"

	"github.com/mr-keshavraj/avenza-backend/internal/platform/authctx"
	"github.com/mr-keshavraj/avenza-backend/internal/shop"
)

// Store is the persistence the service needs (implemented by Repository).
type Store interface {
	FindActive(ctx context.Context, userID, shopID bson.ObjectID) (Membership, error)
	ListActiveByUser(ctx context.Context, userID bson.ObjectID) ([]Membership, error)
	Upsert(ctx context.Context, in AddInput, now time.Time) (Membership, error)
}

// ShopSource provides shop name, status and validity (implemented by
// shop.Service). Missing shops are absent from the map.
type ShopSource interface {
	Summaries(ctx context.Context, ids []bson.ObjectID) (map[bson.ObjectID]shop.Summary, error)
}

// Service implements membership rules.
type Service struct {
	store Store
	shops ShopSource
	now   func() time.Time
}

// NewService creates the membership service.
func NewService(store Store, shops ShopSource) *Service {
	return &Service{store: store, shops: shops, now: func() time.Time { return time.Now().UTC().Truncate(time.Millisecond) }}
}

// ListForUser returns the user's active memberships with shop details and
// effective permissions. Memberships of deleted shops are skipped.
func (s *Service) ListForUser(ctx context.Context, userID bson.ObjectID) ([]View, error) {
	ms, err := s.store.ListActiveByUser(ctx, userID)
	if err != nil {
		return nil, err
	}
	ids := make([]bson.ObjectID, 0, len(ms))
	for _, m := range ms {
		ids = append(ids, m.ShopID)
	}
	shops, err := s.shops.Summaries(ctx, ids)
	if err != nil {
		return nil, err
	}
	out := make([]View, 0, len(ms))
	for _, m := range ms {
		sh, ok := shops[m.ShopID]
		if !ok {
			continue
		}
		out = append(out, View{
			ShopID:      m.ShopID.Hex(),
			ShopName:    sh.Name,
			Role:        m.Role,
			Permissions: Effective(m.Role, m.PermissionOverrides),
			ShopStatus:  sh.Status,
			ShopValid:   sh.Valid,
		})
	}
	return out, nil
}

// ResolveTenant checks that userID has an active membership in shopID and
// that the shop is usable. Errors: ErrNotFound (no membership or no shop),
// ErrShopInactive, ErrShopExpired.
func (s *Service) ResolveTenant(ctx context.Context, userID, shopID bson.ObjectID) (authctx.Tenant, error) {
	m, err := s.store.FindActive(ctx, userID, shopID)
	if err != nil {
		return authctx.Tenant{}, err
	}
	shops, err := s.shops.Summaries(ctx, []bson.ObjectID{shopID})
	if err != nil {
		return authctx.Tenant{}, err
	}
	sh, ok := shops[shopID]
	if !ok {
		return authctx.Tenant{}, ErrNotFound
	}
	switch sh.Access {
	case shop.AccessOK:
	case shop.AccessExpired:
		return authctx.Tenant{}, ErrShopExpired
	default:
		return authctx.Tenant{}, ErrShopInactive
	}
	return authctx.Tenant{
		ShopID:       shopID,
		MembershipID: m.ID,
		UserID:       userID,
		Role:         string(m.Role),
		Permissions:  Effective(m.Role, m.PermissionOverrides),
	}, nil
}

// AddInput creates or reactivates a membership.
type AddInput struct {
	ShopID    bson.ObjectID
	UserID    bson.ObjectID
	Role      Role
	Overrides Overrides
	InvitedBy *bson.ObjectID
}

// AddMember creates the membership, or reactivates an existing one with the
// given role and overrides. Callers (invitations, M2 staff management) are
// responsible for owner protection and escalation rules.
func (s *Service) AddMember(ctx context.Context, in AddInput) (Membership, error) {
	if !in.Role.Valid() {
		return Membership{}, ErrInvalidRole
	}
	if err := in.Overrides.Validate(); err != nil {
		return Membership{}, errors.Join(ErrInvalidRole, err)
	}
	if in.Overrides.Grant == nil {
		in.Overrides.Grant = []string{}
	}
	if in.Overrides.Revoke == nil {
		in.Overrides.Revoke = []string{}
	}
	return s.store.Upsert(ctx, in, s.now())
}
