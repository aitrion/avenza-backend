// Package admin is the Super Admin platform: the dashboard, shop
// onboarding and lifecycle (with the owner invitation), customer lookup
// and the audit log viewer. It owns no collection and orchestrates the
// shop, staff, user and audit modules through their services.
package admin

import (
	"context"
	"errors"
	"time"

	"go.mongodb.org/mongo-driver/v2/bson"

	"github.com/mr-keshavraj/avenza-backend/internal/audit"
	"github.com/mr-keshavraj/avenza-backend/internal/shop"
	"github.com/mr-keshavraj/avenza-backend/internal/staff"
	"github.com/mr-keshavraj/avenza-backend/internal/user"
)

// ErrCustomerNotFound is returned for unknown users and for users who are
// not customers (platform admins and shop staff).
var ErrCustomerNotFound = errors.New("admin: customer not found")

// Shops is what this module needs from the shop module.
type Shops interface {
	Create(ctx context.Context, createdBy bson.ObjectID, in shop.CreateInput) (shop.Shop, error)
	Discard(ctx context.Context, id bson.ObjectID) error
	Get(ctx context.Context, id bson.ObjectID) (shop.Shop, error)
	View(ctx context.Context, id bson.ObjectID) (shop.View, error)
	List(ctx context.Context, q shop.ListQuery) ([]shop.SummaryView, int64, error)
	Recent(ctx context.Context, n int64) ([]shop.SummaryView, error)
	Stats(ctx context.Context) (shop.Stats, error)
	AdminUpdate(ctx context.Context, actor audit.Actor, id bson.ObjectID, p shop.AdminPatch) (shop.View, error)
	Suspend(ctx context.Context, actor audit.Actor, id bson.ObjectID, reason string) (shop.View, error)
	Activate(ctx context.Context, actor audit.Actor, id bson.ObjectID) (shop.View, error)
	Summaries(ctx context.Context, ids []bson.ObjectID) (map[bson.ObjectID]shop.Summary, error)
}

// Staff sends and re-sends owner invitations.
type Staff interface {
	InviteOwner(ctx context.Context, actor staff.Actor, shopID bson.ObjectID, c staff.OwnerContact) error
	ResendOwnerInvite(ctx context.Context, actor staff.Actor, shopID bson.ObjectID, c staff.OwnerContact) error
}

// Users is what this module needs from users.
type Users interface {
	GetByID(ctx context.Context, id bson.ObjectID) (user.User, error)
	FindByIDs(ctx context.Context, ids []bson.ObjectID) ([]user.User, error)
	ListCustomers(ctx context.Context, q user.CustomerQuery) ([]user.User, int64, error)
	CountCustomers(ctx context.Context, staffIDs []bson.ObjectID, since *time.Time) (int64, error)
}

// Members tells staff from customers.
type Members interface {
	UserIDsWithMembership(ctx context.Context) ([]bson.ObjectID, error)
	HasAnyMembership(ctx context.Context, userID bson.ObjectID) (bool, error)
}

// AuditLog reads audit entries.
type AuditLog interface {
	List(ctx context.Context, f audit.ListFilter, skip, limit int64) ([]audit.Entry, int64, error)
}

// Auditor records audit entries.
type Auditor interface {
	Record(ctx context.Context, e audit.Entry) error
}

// Deps are the service's collaborators.
type Deps struct {
	Shops    Shops
	Staff    Staff
	Users    Users
	Members  Members
	AuditLog AuditLog
	Audit    Auditor
}

// Service implements the platform admin features.
type Service struct {
	Deps
	now func() time.Time
}

// NewService creates the admin service.
func NewService(d Deps) *Service {
	return &Service{Deps: d, now: time.Now}
}

// Actor is the signed-in Super Admin.
type Actor struct {
	UserID       bson.ObjectID
	PlatformRole string
}

func (a Actor) audit() audit.Actor {
	return audit.Actor{UserID: a.UserID, PlatformRole: a.PlatformRole}
}

func (a Actor) staff() staff.Actor {
	return staff.Actor{UserID: a.UserID, PlatformRole: a.PlatformRole}
}

// ---- shops ----

// CreateShop onboards a shop and invites its owner. If the invitation
// cannot be stored, the new shop is removed again. Audited.
func (s *Service) CreateShop(ctx context.Context, actor Actor, in shop.CreateInput) (shop.View, error) {
	sh, err := s.Shops.Create(ctx, actor.UserID, in)
	if err != nil {
		return shop.View{}, err
	}
	contact, err := staff.NormalizeOwnerContact(sh.OwnerName, sh.Owner.Email, sh.Owner.Phone)
	if err == nil {
		err = s.Staff.InviteOwner(ctx, actor.staff(), sh.ID, contact)
	}
	if err != nil {
		if derr := s.Shops.Discard(ctx, sh.ID); derr != nil {
			err = errors.Join(err, derr)
		}
		return shop.View{}, err
	}
	s.record(ctx, actor, audit.ActionShopCreated, sh.ID, bson.M{
		"name": sh.Name, "pinCode": sh.Address.PinCode, "validFrom": sh.ValidFrom, "validTo": sh.ValidTo,
	})
	return s.Shops.View(ctx, sh.ID)
}

// ListShops searches shops.
func (s *Service) ListShops(ctx context.Context, q shop.ListQuery) ([]shop.SummaryView, int64, error) {
	return s.Shops.List(ctx, q)
}

// GetShop returns one shop.
func (s *Service) GetShop(ctx context.Context, id bson.ObjectID) (shop.View, error) {
	return s.Shops.View(ctx, id)
}

// UpdateShop edits a shop (audited by the shop module).
func (s *Service) UpdateShop(ctx context.Context, actor Actor, id bson.ObjectID, p shop.AdminPatch) (shop.View, error) {
	return s.Shops.AdminUpdate(ctx, actor.audit(), id, p)
}

// SuspendShop suspends a shop (audited by the shop module).
func (s *Service) SuspendShop(ctx context.Context, actor Actor, id bson.ObjectID, reason string) (shop.View, error) {
	return s.Shops.Suspend(ctx, actor.audit(), id, reason)
}

// ActivateShop lifts a suspension (audited by the shop module).
func (s *Service) ActivateShop(ctx context.Context, actor Actor, id bson.ObjectID) (shop.View, error) {
	return s.Shops.Activate(ctx, actor.audit(), id)
}

// ResendOwnerInvite emails the owner a new invitation link.
// staff.ErrAlreadyAccepted once the owner has joined. Audited.
func (s *Service) ResendOwnerInvite(ctx context.Context, actor Actor, id bson.ObjectID) error {
	sh, err := s.Shops.Get(ctx, id)
	if err != nil {
		return err
	}
	contact, err := staff.NormalizeOwnerContact(sh.OwnerName, sh.Owner.Email, sh.Owner.Phone)
	if err != nil {
		return err
	}
	if err := s.Staff.ResendOwnerInvite(ctx, actor.staff(), id, contact); err != nil {
		return err
	}
	s.record(ctx, actor, audit.ActionShopOwnerInviteResent, id, nil)
	return nil
}

// ---- dashboard ----

// Dashboard is GET /admin/dashboard.
type Dashboard struct {
	Shops          shop.Stats         `json:"shops"`
	Customers      CustomerStats      `json:"customers"`
	RecentShops    []shop.SummaryView `json:"recentShops"`
	RecentActivity []AuditEntry       `json:"recentActivity"`
}

// CustomerStats are the dashboard's customer counts.
type CustomerStats struct {
	Total        int64 `json:"total"`
	NewThisMonth int64 `json:"newThisMonth"`
}

// Dashboard sizes.
const (
	recentShops    = 5
	recentActivity = 10
)

// Dashboard collects the platform overview.
func (s *Service) Dashboard(ctx context.Context) (Dashboard, error) {
	var d Dashboard
	var err error
	if d.Shops, err = s.Shops.Stats(ctx); err != nil {
		return Dashboard{}, err
	}
	staffIDs, err := s.Members.UserIDsWithMembership(ctx)
	if err != nil {
		return Dashboard{}, err
	}
	if d.Customers.Total, err = s.Users.CountCustomers(ctx, staffIDs, nil); err != nil {
		return Dashboard{}, err
	}
	since := MonthStart(s.now())
	if d.Customers.NewThisMonth, err = s.Users.CountCustomers(ctx, staffIDs, &since); err != nil {
		return Dashboard{}, err
	}
	if d.RecentShops, err = s.Shops.Recent(ctx, recentShops); err != nil {
		return Dashboard{}, err
	}
	if d.RecentActivity, _, err = s.AuditLogs(ctx, audit.ListFilter{}, 0, recentActivity); err != nil {
		return Dashboard{}, err
	}
	return d, nil
}

// MonthStart is the first instant of now's calendar month in India.
func MonthStart(now time.Time) time.Time {
	t := now.In(shop.Location)
	return time.Date(t.Year(), t.Month(), 1, 0, 0, 0, 0, shop.Location).UTC()
}

// ---- customers ----

// CustomerSummary is the API's CustomerSummary schema.
type CustomerSummary struct {
	ID            string      `json:"id"`
	Name          string      `json:"name"`
	Email         string      `json:"email"`
	Phone         *string     `json:"phone"`
	EmailVerified bool        `json:"emailVerified"`
	Status        user.Status `json:"status"`
	CreatedAt     time.Time   `json:"createdAt"`
	LastLoginAt   *time.Time  `json:"lastLoginAt"`
}

func toCustomer(u user.User) CustomerSummary {
	c := CustomerSummary{
		ID: u.ID.Hex(), Name: u.Name, Email: u.Email, EmailVerified: u.EmailVerified(),
		Status: u.Status, CreatedAt: u.CreatedAt.UTC(),
	}
	if u.Phone != "" {
		p := u.Phone
		c.Phone = &p
	}
	if u.LastLoginAt != nil {
		t := u.LastLoginAt.UTC()
		c.LastLoginAt = &t
	}
	return c
}

// ListCustomers lists users with no platform role and no shop membership.
func (s *Service) ListCustomers(ctx context.Context, q string, skip, limit int64) ([]CustomerSummary, int64, error) {
	staffIDs, err := s.Members.UserIDsWithMembership(ctx)
	if err != nil {
		return nil, 0, err
	}
	users, total, err := s.Users.ListCustomers(ctx, user.CustomerQuery{Q: q, StaffIDs: staffIDs, Skip: skip, Limit: limit})
	if err != nil {
		return nil, 0, err
	}
	out := make([]CustomerSummary, 0, len(users))
	for _, u := range users {
		out = append(out, toCustomer(u))
	}
	return out, total, nil
}

// GetCustomer returns one customer. ErrCustomerNotFound for unknown
// users, platform admins and shop staff.
func (s *Service) GetCustomer(ctx context.Context, id bson.ObjectID) (CustomerSummary, error) {
	u, err := s.Users.GetByID(ctx, id)
	if errors.Is(err, user.ErrNotFound) {
		return CustomerSummary{}, ErrCustomerNotFound
	}
	if err != nil {
		return CustomerSummary{}, err
	}
	if u.PlatformRole != "" {
		return CustomerSummary{}, ErrCustomerNotFound
	}
	member, err := s.Members.HasAnyMembership(ctx, id)
	if err != nil {
		return CustomerSummary{}, err
	}
	if member {
		return CustomerSummary{}, ErrCustomerNotFound
	}
	return toCustomer(u), nil
}

// ---- audit log ----

// AuditEntry is the API's AuditEntry schema.
type AuditEntry struct {
	ID        string    `json:"id"`
	Action    string    `json:"action"`
	Summary   string    `json:"summary"`
	ActorName *string   `json:"actorName"`
	ShopID    *string   `json:"shopId"`
	ShopName  *string   `json:"shopName"`
	CreatedAt time.Time `json:"createdAt"`
	// Details are the entry's recorded facts (never secrets).
	Details map[string]any `json:"details"`
}

// AuditLogs returns entries newest first with actor and shop names.
func (s *Service) AuditLogs(ctx context.Context, f audit.ListFilter, skip, limit int64) ([]AuditEntry, int64, error) {
	entries, total, err := s.AuditLog.List(ctx, f, skip, limit)
	if err != nil {
		return nil, 0, err
	}
	var userIDs, shopIDs []bson.ObjectID
	for _, e := range entries {
		if e.Actor != nil {
			userIDs = append(userIDs, e.Actor.UserID)
		}
		if e.ShopID != nil {
			shopIDs = append(shopIDs, *e.ShopID)
		}
	}
	users, err := s.Users.FindByIDs(ctx, userIDs)
	if err != nil {
		return nil, 0, err
	}
	names := make(map[bson.ObjectID]string, len(users))
	for _, u := range users {
		names[u.ID] = u.Name
	}
	shops, err := s.Shops.Summaries(ctx, shopIDs)
	if err != nil {
		return nil, 0, err
	}
	out := make([]AuditEntry, 0, len(entries))
	for _, e := range entries {
		v := AuditEntry{
			ID: e.ID.Hex(), Action: e.Action, Summary: Describe(e.Action, e.Summary),
			CreatedAt: e.CreatedAt.UTC(), Details: plainDetails(e.Summary),
		}
		if e.Actor != nil {
			if n, ok := names[e.Actor.UserID]; ok {
				v.ActorName = &n
			}
		}
		if e.ShopID != nil {
			id := e.ShopID.Hex()
			v.ShopID = &id
			if sh, ok := shops[*e.ShopID]; ok {
				n := sh.Name
				v.ShopName = &n
			}
		}
		out = append(out, v)
	}
	return out, total, nil
}

func (s *Service) record(ctx context.Context, actor Actor, action string, shopID bson.ObjectID, summary bson.M) {
	id := shopID
	a := actor.audit()
	_ = s.Audit.Record(ctx, audit.Entry{
		ShopID: &id, Actor: &a, Action: action, Entity: &audit.Entity{Type: "shop", ID: shopID}, Summary: summary,
	})
}
