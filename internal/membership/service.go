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

	InsertInvited(ctx context.Context, m Membership) error
	DeleteInvited(ctx context.Context, shopID, id bson.ObjectID) error
	ActivateInvited(ctx context.Context, shopID, id, userID bson.ObjectID, now time.Time) (Membership, error)
	FindInShop(ctx context.Context, shopID, id bson.ObjectID) (Membership, error)
	FindByShopUser(ctx context.Context, shopID, userID bson.ObjectID) (Membership, error)
	FindByShopEmail(ctx context.Context, shopID bson.ObjectID, email string) (Membership, error)
	ListByShop(ctx context.Context, shopID bson.ObjectID, status Status) ([]Membership, error)
	ListOwners(ctx context.Context, shopIDs []bson.ObjectID) ([]Membership, error)
	UpdateOverrides(ctx context.Context, shopID, id bson.ObjectID, o Overrides, now time.Time) (Membership, error)
	Transition(ctx context.Context, shopID, id bson.ObjectID, from, to Status, now time.Time) (Membership, error)
	TouchInvited(ctx context.Context, shopID, id bson.ObjectID, now time.Time) error
	UserIDsWithMembership(ctx context.Context) ([]bson.ObjectID, error)
	HasAny(ctx context.Context, userID bson.ObjectID) (bool, error)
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

// InviteInput creates an invited membership (staff management, shop onboarding).
type InviteInput struct {
	ShopID    bson.ObjectID
	Email     string // normalised
	Name      string
	Phone     string // E.164 or empty
	Role      Role
	Overrides Overrides
	InvitedBy bson.ObjectID
}

// CreateInvited stores an invited membership with no user yet.
// ErrDuplicate if the email already has a membership in the shop.
func (s *Service) CreateInvited(ctx context.Context, in InviteInput) (Membership, error) {
	if !in.Role.Valid() {
		return Membership{}, ErrInvalidRole
	}
	if err := in.Overrides.Validate(); err != nil {
		return Membership{}, errors.Join(ErrInvalidRole, err)
	}
	now := s.now()
	by := in.InvitedBy
	m := Membership{
		ID: bson.NewObjectID(), ShopID: in.ShopID, Role: in.Role, PermissionOverrides: normalize(in.Overrides),
		Status: StatusInvited, Email: in.Email, Name: in.Name, Phone: in.Phone,
		InvitedBy: &by, InvitedAt: &now, CreatedAt: now, UpdatedAt: now,
	}
	if err := s.store.InsertInvited(ctx, m); err != nil {
		return Membership{}, err
	}
	return m, nil
}

// DiscardInvited deletes an invited membership that never became active.
func (s *Service) DiscardInvited(ctx context.Context, shopID, id bson.ObjectID) error {
	return s.store.DeleteInvited(context.WithoutCancel(ctx), shopID, id)
}

// ActivateInvited is called when an invitation is accepted: it attaches
// the user and activates the membership with its stored role and
// overrides. ErrNotFound if it is no longer invited (disabled meanwhile);
// ErrDuplicate if the user already belongs to the shop.
func (s *Service) ActivateInvited(ctx context.Context, shopID, id, userID bson.ObjectID) (Membership, error) {
	m, err := s.store.ActivateInvited(ctx, shopID, id, userID, s.now())
	if errors.Is(err, ErrStateChanged) {
		return Membership{}, ErrNotFound
	}
	return m, err
}

// FindInShop loads a membership by ID within a shop (any status).
func (s *Service) FindInShop(ctx context.Context, shopID, id bson.ObjectID) (Membership, error) {
	return s.store.FindInShop(ctx, shopID, id)
}

// FindByShopUser loads the user's membership in the shop (any status).
func (s *Service) FindByShopUser(ctx context.Context, shopID, userID bson.ObjectID) (Membership, error) {
	return s.store.FindByShopUser(ctx, shopID, userID)
}

// FindByShopEmail loads the membership invited with this email (any status).
func (s *Service) FindByShopEmail(ctx context.Context, shopID bson.ObjectID, email string) (Membership, error) {
	return s.store.FindByShopEmail(ctx, shopID, email)
}

// ListByShop lists the shop's memberships, owners first. An empty status lists all.
func (s *Service) ListByShop(ctx context.Context, shopID bson.ObjectID, status Status) ([]Membership, error) {
	return s.store.ListByShop(ctx, shopID, status)
}

// OwnersOf returns each shop's primary owner membership (the oldest; an
// active one is preferred over an invited or disabled one).
func (s *Service) OwnersOf(ctx context.Context, shopIDs []bson.ObjectID) (map[bson.ObjectID]Membership, error) {
	ms, err := s.store.ListOwners(ctx, shopIDs)
	if err != nil {
		return nil, err
	}
	out := make(map[bson.ObjectID]Membership, len(shopIDs))
	for _, m := range ms {
		cur, ok := out[m.ShopID]
		if !ok || (cur.Status != StatusActive && m.Status == StatusActive) {
			out[m.ShopID] = m
		}
	}
	return out, nil
}

// SetOverrides replaces an employee membership's overrides. The caller
// validates which permissions may be granted. ErrNotFound if there is no
// employee membership with this ID in the shop.
func (s *Service) SetOverrides(ctx context.Context, shopID, id bson.ObjectID, o Overrides) (Membership, error) {
	if err := o.Validate(); err != nil {
		return Membership{}, errors.Join(ErrInvalidRole, err)
	}
	return s.store.UpdateOverrides(ctx, shopID, id, normalize(o), s.now())
}

// Transition moves an employee membership between statuses with a
// conditional update. ErrStateChanged if it is not in status from.
func (s *Service) Transition(ctx context.Context, shopID, id bson.ObjectID, from, to Status) (Membership, error) {
	return s.store.Transition(ctx, shopID, id, from, to, s.now())
}

// TouchInvited records that the invitation was sent again.
func (s *Service) TouchInvited(ctx context.Context, shopID, id bson.ObjectID) error {
	return s.store.TouchInvited(ctx, shopID, id, s.now())
}

// UserIDsWithMembership lists every user that belongs to a shop.
func (s *Service) UserIDsWithMembership(ctx context.Context) ([]bson.ObjectID, error) {
	return s.store.UserIDsWithMembership(ctx)
}

// HasAnyMembership reports whether the user belongs to any shop.
func (s *Service) HasAnyMembership(ctx context.Context, userID bson.ObjectID) (bool, error) {
	return s.store.HasAny(ctx, userID)
}

func normalize(o Overrides) Overrides {
	if o.Grant == nil {
		o.Grant = []string{}
	}
	if o.Revoke == nil {
		o.Revoke = []string{}
	}
	return o
}
