// Package account serves a signed-in customer's own records across shops
// (milestone M6): bills whose shop customer is linked to the caller (D12)
// and their khata balances and entries (D13). Everything is read-only and
// scoped to the caller's linked shop customer records; another person's
// bill or khata is indistinguishable from a missing one. It owns no
// collection.
package account

import (
	"context"
	"errors"
	"net/http"
	"slices"
	"strings"
	"time"

	"go.mongodb.org/mongo-driver/v2/bson"

	"github.com/mr-keshavraj/avenza-backend/internal/billing"
	"github.com/mr-keshavraj/avenza-backend/internal/customer"
	"github.com/mr-keshavraj/avenza-backend/internal/khata"
	"github.com/mr-keshavraj/avenza-backend/internal/platform/httpx"
	"github.com/mr-keshavraj/avenza-backend/internal/shop"
	"github.com/mr-keshavraj/avenza-backend/internal/user"
)

// Users loads the caller (implemented by the user service).
type Users interface {
	GetByID(ctx context.Context, id bson.ObjectID) (user.User, error)
}

// Customers finds the caller's shop customer records (implemented by the customer service).
type Customers interface {
	ListByUser(ctx context.Context, userID bson.ObjectID) ([]customer.Customer, error)
	FindForUser(ctx context.Context, shopID, userID bson.ObjectID) (customer.Customer, error)
}

// Bills reads the caller's bills (implemented by the billing service).
type Bills interface {
	ListForAccount(ctx context.Context, refs []billing.CustomerRef, shopID *bson.ObjectID, skip, limit int64) ([]billing.Bill, int64, error)
	GetForAccount(ctx context.Context, refs []billing.CustomerRef, billID bson.ObjectID) (billing.Bill, error)
}

// Khata reads a customer's ledger (implemented by the khata service).
type Khata interface {
	CustomerLedger(ctx context.Context, shopID, customerID bson.ObjectID, skip, limit int64) (khata.LedgerView, int64, error)
}

// Shops resolves shop names (implemented by the shop directory).
type Shops interface {
	Summaries(ctx context.Context, ids []bson.ObjectID) (map[bson.ObjectID]shop.Summary, error)
}

// Deps are the service's collaborators.
type Deps struct {
	Users     Users
	Customers Customers
	Bills     Bills
	Khata     Khata
	Shops     Shops
}

// Service implements /me/bills and /me/khata.
type Service struct {
	users     Users
	customers Customers
	bills     Bills
	khata     Khata
	shops     Shops
}

// NewService creates the account service.
func NewService(d Deps) *Service {
	return &Service{users: d.Users, customers: d.Customers, bills: d.Bills, khata: d.Khata, shops: d.Shops}
}

// CodeEmailNotVerified is the error code for a signed-in user whose email
// is not verified yet.
const CodeEmailNotVerified = "email_not_verified"

// ErrEmailNotVerified means the caller's email is not verified.
var ErrEmailNotVerified = errors.New("account: email not verified")

// ErrNotFound means the bill or khata account is not the caller's.
var ErrNotFound = errors.New("account: not found")

// RequireVerified loads the caller and fails with ErrEmailNotVerified
// unless their email is verified (and the account is not disabled).
func RequireVerified(ctx context.Context, users Users, id bson.ObjectID) (user.User, error) {
	u, err := users.GetByID(ctx, id)
	if errors.Is(err, user.ErrNotFound) {
		return user.User{}, ErrEmailNotVerified
	}
	if err != nil {
		return user.User{}, err
	}
	if !u.EmailVerified() || u.Status == user.StatusDisabled {
		return user.User{}, ErrEmailNotVerified
	}
	return u, nil
}

func (s *Service) refs(ctx context.Context, userID bson.ObjectID) ([]customer.Customer, []billing.CustomerRef, error) {
	if _, err := RequireVerified(ctx, s.users, userID); err != nil {
		return nil, nil, err
	}
	cs, err := s.customers.ListByUser(ctx, userID)
	if err != nil {
		return nil, nil, err
	}
	refs := make([]billing.CustomerRef, 0, len(cs))
	for _, c := range cs {
		refs = append(refs, billing.CustomerRef{ShopID: c.ShopID, CustomerID: c.ID})
	}
	return cs, refs, nil
}

func (s *Service) shopNames(ctx context.Context, ids []bson.ObjectID) (map[bson.ObjectID]string, error) {
	sums, err := s.shops.Summaries(ctx, ids)
	if err != nil {
		return nil, err
	}
	out := make(map[bson.ObjectID]string, len(sums))
	for id, sm := range sums {
		out[id] = sm.Name
	}
	return out, nil
}

// MyBillSummary is the API's MyBillSummary schema: BillSummary + shopId and shopName.
type MyBillSummary struct {
	billing.SummaryView
	ShopID   string `json:"shopId"`
	ShopName string `json:"shopName"`
}

// MyBill is GET /me/bills/{billId}: the Bill schema plus shopName.
type MyBill struct {
	billing.View
	ShopID   string `json:"shopId"`
	ShopName string `json:"shopName"`
}

// Bills lists the caller's bills across shops (or in one shop), newest first.
func (s *Service) Bills(ctx context.Context, userID bson.ObjectID, shopID *bson.ObjectID, skip, limit int64) ([]MyBillSummary, int64, error) {
	_, refs, err := s.refs(ctx, userID)
	if err != nil {
		return nil, 0, err
	}
	bills, total, err := s.bills.ListForAccount(ctx, refs, shopID, skip, limit)
	if err != nil {
		return nil, 0, err
	}
	ids := make([]bson.ObjectID, 0, len(bills))
	for _, b := range bills {
		ids = append(ids, b.ShopID)
	}
	names, err := s.shopNames(ctx, ids)
	if err != nil {
		return nil, 0, err
	}
	out := make([]MyBillSummary, 0, len(bills))
	for _, b := range bills {
		name := names[b.ShopID]
		if name == "" {
			name = b.Seller.Name
		}
		out = append(out, MyBillSummary{SummaryView: billing.ToSummaryView(b), ShopID: b.ShopID.Hex(), ShopName: name})
	}
	return out, total, nil
}

// Bill returns one of the caller's bills; ErrNotFound for anyone else's.
func (s *Service) Bill(ctx context.Context, userID, billID bson.ObjectID) (MyBill, error) {
	_, refs, err := s.refs(ctx, userID)
	if err != nil {
		return MyBill{}, err
	}
	b, err := s.bills.GetForAccount(ctx, refs, billID)
	if errors.Is(err, billing.ErrNotFound) {
		return MyBill{}, ErrNotFound
	}
	if err != nil {
		return MyBill{}, err
	}
	names, err := s.shopNames(ctx, []bson.ObjectID{b.ShopID})
	if err != nil {
		return MyBill{}, err
	}
	name := names[b.ShopID]
	if name == "" {
		name = b.Seller.Name
	}
	return MyBill{View: billing.ToView(b), ShopID: b.ShopID.Hex(), ShopName: name}, nil
}

// KhataShop is one shop in GET /me/khata.
type KhataShop struct {
	ShopID       string     `json:"shopId"`
	ShopName     string     `json:"shopName"`
	BalancePaise int64      `json:"balancePaise"`
	LastEntryAt  *time.Time `json:"lastEntryAt"`
}

// KhataOverview is GET /me/khata.
type KhataOverview struct {
	TotalPendingPaise int64       `json:"totalPendingPaise"`
	Shops             []KhataShop `json:"shops"`
}

// KhataOverview lists the caller's khata balance at every shop where they
// have a linked customer record (zero balances included), most recent
// entry first; the total counts amounts owed.
func (s *Service) KhataOverview(ctx context.Context, userID bson.ObjectID) (KhataOverview, error) {
	cs, _, err := s.refs(ctx, userID)
	if err != nil {
		return KhataOverview{}, err
	}
	// One row per linked shop (zero balances included: clients build the
	// shop filter of /me/bills from it). A user with several records in a
	// shop gets their balances summed and the latest entry date.
	byShop := map[bson.ObjectID]*KhataShop{}
	ids := make([]bson.ObjectID, 0, len(cs))
	var order []bson.ObjectID
	for _, c := range cs {
		row, ok := byShop[c.ShopID]
		if !ok {
			row = &KhataShop{ShopID: c.ShopID.Hex()}
			byShop[c.ShopID] = row
			ids = append(ids, c.ShopID)
			order = append(order, c.ShopID)
		}
		row.BalancePaise += c.Khata.BalancePaise
		if at := c.Khata.LastEntryAt; at != nil && (row.LastEntryAt == nil || at.After(*row.LastEntryAt)) {
			t := at.UTC()
			row.LastEntryAt = &t
		}
	}
	names, err := s.shopNames(ctx, ids)
	if err != nil {
		return KhataOverview{}, err
	}
	out := KhataOverview{Shops: make([]KhataShop, 0, len(order))}
	for _, id := range order {
		row := byShop[id]
		row.ShopName = names[id]
		if row.BalancePaise > 0 {
			out.TotalPendingPaise += row.BalancePaise
		}
		out.Shops = append(out.Shops, *row)
	}
	// Most recent khata entry first; shops without entries last, by name.
	slices.SortStableFunc(out.Shops, func(a, b KhataShop) int {
		switch {
		case a.LastEntryAt != nil && b.LastEntryAt != nil:
			return b.LastEntryAt.Compare(*a.LastEntryAt)
		case a.LastEntryAt != nil:
			return -1
		case b.LastEntryAt != nil:
			return 1
		}
		return strings.Compare(a.ShopName, b.ShopName)
	})
	return out, nil
}

// KhataLedger returns the caller's khata account and entries at one shop
// (newest first). ErrNotFound when they have no customer record there.
func (s *Service) KhataLedger(ctx context.Context, userID, shopID bson.ObjectID, skip, limit int64) (khata.LedgerView, int64, error) {
	if _, err := RequireVerified(ctx, s.users, userID); err != nil {
		return khata.LedgerView{}, 0, err
	}
	c, err := s.customers.FindForUser(ctx, shopID, userID)
	if errors.Is(err, customer.ErrNotFound) {
		return khata.LedgerView{}, 0, ErrNotFound
	}
	if err != nil {
		return khata.LedgerView{}, 0, err
	}
	v, total, err := s.khata.CustomerLedger(ctx, shopID, c.ID, skip, limit)
	if errors.Is(err, customer.ErrNotFound) {
		return khata.LedgerView{}, 0, ErrNotFound
	}
	return v, total, err
}

// MapError maps account errors to API errors.
func MapError(err error) error {
	switch {
	case errors.Is(err, ErrEmailNotVerified):
		return httpx.NewError(http.StatusForbidden, CodeEmailNotVerified, "Verify your email address to use this feature.")
	case errors.Is(err, ErrNotFound):
		return httpx.NotFound("The record was not found.")
	}
	return err
}
