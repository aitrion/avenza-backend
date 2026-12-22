package customer

import (
	"context"
	"errors"
	"fmt"
	"net/mail"
	"regexp"
	"strings"
	"time"
	"unicode/utf8"

	"go.mongodb.org/mongo-driver/v2/bson"

	"github.com/mr-keshavraj/avenza-backend/internal/platform/patch"
	"github.com/mr-keshavraj/avenza-backend/internal/platform/validation"
	"github.com/mr-keshavraj/avenza-backend/internal/shop"
	"github.com/mr-keshavraj/avenza-backend/internal/user"
)

// Users finds a registered user by phone (D12 linking).
type Users interface {
	FindByPhone(ctx context.Context, raw string) (user.User, error)
}

// Service implements shop-customer rules. Billing and khata call its
// write methods inside their transactions (the context carries the session).
type Service struct {
	repo  *Repository
	users Users
	now   func() time.Time
}

// NewService creates the shop customers service.
func NewService(repo *Repository, users Users) *Service {
	return &Service{repo: repo, users: users, now: func() time.Time { return time.Now().UTC().Truncate(time.Millisecond) }}
}

// Field limits.
const (
	maxNameLen    = 100
	maxEmailLen   = 254
	maxAddressLen = 300
	maxNotesLen   = 500
	maxQueryLen   = 100
)

// Input is a new customer. Phone is raw client input (10-digit Indian or E.164).
type Input struct {
	Name    string `json:"name"`
	Phone   string `json:"phone"`
	Email   string `json:"email"`
	Address string `json:"address"`
	GSTIN   string `json:"gstin"`
	Notes   string `json:"notes"`
}

// Patch is a partial update; null or "" clears an optional field.
type Patch struct {
	Name    patch.Field[string] `json:"name"`
	Phone   patch.Field[string] `json:"phone"`
	Email   patch.Field[string] `json:"email"`
	Address patch.Field[string] `json:"address"`
	GSTIN   patch.Field[string] `json:"gstin"`
	Notes   patch.Field[string] `json:"notes"`
}

func clean(s string) string { return strings.Join(strings.Fields(s), " ") }

func checkName(verr *validation.Error, raw string) string {
	n := clean(raw)
	switch {
	case n == "":
		verr.Add("name", "required", "This field is required.")
	case utf8.RuneCountInString(n) > maxNameLen:
		verr.Add("name", "max", fmt.Sprintf("Must be at most %d characters.", maxNameLen))
	}
	return n
}

// NormalizePhone normalises an optional phone ("" stays "") or adds a
// validation error for field.
func NormalizePhone(verr *validation.Error, field, raw string) string {
	if strings.TrimSpace(raw) == "" {
		return ""
	}
	p, err := user.NormalizePhone(raw)
	if err != nil {
		verr.Add(field, "phone", "Enter a 10-digit mobile number or a number in +country format.")
		return ""
	}
	return p
}

func checkEmail(verr *validation.Error, raw string) string {
	e := user.NormalizeEmail(raw)
	if e == "" {
		return ""
	}
	if len(e) > maxEmailLen {
		verr.Add("email", "max", fmt.Sprintf("Must be at most %d characters.", maxEmailLen))
		return e
	}
	if a, err := mail.ParseAddress(e); err != nil || a.Address != e {
		verr.Add("email", "email", "Enter a valid email address.")
	}
	return e
}

// CheckGSTIN upper-cases and validates an optional GSTIN for field.
func CheckGSTIN(verr *validation.Error, field, raw string) string {
	g := strings.ToUpper(strings.TrimSpace(raw))
	if g != "" && !shop.ValidGSTIN(g) {
		verr.Add(field, "gstin", "Enter a valid 15-character GSTIN.")
	}
	return g
}

// CheckText trims an optional text field and enforces its length.
func CheckText(verr *validation.Error, field, raw string, maxLen int) string {
	t := strings.TrimSpace(raw)
	if utf8.RuneCountInString(t) > maxLen {
		verr.Add(field, "max", fmt.Sprintf("Must be at most %d characters.", maxLen))
	}
	return t
}

// CheckAddress validates an optional address for field.
func CheckAddress(verr *validation.Error, field, raw string) string {
	return CheckText(verr, field, raw, maxAddressLen)
}

// userFor returns the ID of the verified user with this phone, if any (D12).
func (s *Service) userFor(ctx context.Context, phone string) (*bson.ObjectID, error) {
	if phone == "" || s.users == nil {
		return nil, nil
	}
	u, err := s.users.FindByPhone(ctx, phone)
	if errors.Is(err, user.ErrNotFound) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	if user.LinkablePhone(u) != phone {
		return nil, nil
	}
	id := u.ID
	return &id, nil
}

// Create adds a customer to the shop (ErrPhoneTaken when the phone is
// already used there) and links it to a registered user with the same
// phone. Inside a transaction (ctx carries a session) the insert joins it.
func (s *Service) Create(ctx context.Context, shopID, createdBy bson.ObjectID, in Input) (Customer, error) {
	verr := &validation.Error{}
	c := Customer{
		ID: bson.NewObjectID(), ShopID: shopID,
		Name:    checkName(verr, in.Name),
		Phone:   NormalizePhone(verr, "phone", in.Phone),
		Email:   checkEmail(verr, in.Email),
		Address: CheckAddress(verr, "address", in.Address),
		GSTIN:   CheckGSTIN(verr, "gstin", in.GSTIN),
		Notes:   CheckText(verr, "notes", in.Notes, maxNotesLen),
	}
	if err := verr.OrNil(); err != nil {
		return Customer{}, err
	}
	uid, err := s.userFor(ctx, c.Phone)
	if err != nil {
		return Customer{}, err
	}
	c.UserID = uid
	if !createdBy.IsZero() {
		cb := createdBy
		c.CreatedBy = &cb
	}
	now := s.now()
	c.CreatedAt, c.UpdatedAt = now, now
	if err := s.repo.Insert(ctx, c); err != nil {
		return Customer{}, err
	}
	return c, nil
}

// Update applies a partial update. A phone change re-links the customer
// (D12); ErrPhoneTaken when another customer of the shop has the phone.
func (s *Service) Update(ctx context.Context, shopID, id bson.ObjectID, p Patch) (Customer, error) {
	verr := &validation.Error{}
	set := bson.D{{Key: "updatedAt", Value: s.now()}}
	var unset bson.D
	text := func(key string, f patch.Field[string], norm func(string) string) {
		if !f.Set {
			return
		}
		v := ""
		if !f.Null {
			v = norm(f.Value)
		}
		if v == "" {
			unset = append(unset, bson.E{Key: key, Value: ""})
		} else {
			set = append(set, bson.E{Key: key, Value: v})
		}
	}
	if p.Name.Set {
		if p.Name.Null {
			verr.Add("name", "required", "This field is required.")
		} else {
			set = append(set, bson.E{Key: "name", Value: checkName(verr, p.Name.Value)})
		}
	}
	var phone string
	text("phone", p.Phone, func(v string) string { phone = NormalizePhone(verr, "phone", v); return phone })
	text("email", p.Email, func(v string) string { return checkEmail(verr, v) })
	text("address", p.Address, func(v string) string { return CheckAddress(verr, "address", v) })
	text("gstin", p.GSTIN, func(v string) string { return CheckGSTIN(verr, "gstin", v) })
	text("notes", p.Notes, func(v string) string { return CheckText(verr, "notes", v, maxNotesLen) })
	if err := verr.OrNil(); err != nil {
		return Customer{}, err
	}
	if p.Phone.Set {
		uid, err := s.userFor(ctx, phone)
		if err != nil {
			return Customer{}, err
		}
		if uid != nil {
			set = append(set, bson.E{Key: "userId", Value: *uid})
		} else {
			unset = append(unset, bson.E{Key: "userId", Value: ""})
		}
	}
	return s.repo.Update(ctx, shopID, id, set, unset)
}

// Get loads a customer of the shop.
func (s *Service) Get(ctx context.Context, shopID, id bson.ObjectID) (Customer, error) {
	return s.repo.FindInShop(ctx, shopID, id)
}

// FindByPhone loads the shop's customer with this E.164 phone.
func (s *Service) FindByPhone(ctx context.Context, shopID bson.ObjectID, phone string) (Customer, error) {
	return s.repo.FindByPhone(ctx, shopID, phone)
}

// Lookup finds the shop's customer by a raw phone number.
func (s *Service) Lookup(ctx context.Context, shopID bson.ObjectID, raw string) (Customer, error) {
	verr := &validation.Error{}
	if strings.TrimSpace(raw) == "" {
		verr.Add("phone", "required", "This field is required.")
	}
	phone := NormalizePhone(verr, "phone", raw)
	if err := verr.OrNil(); err != nil {
		return Customer{}, err
	}
	return s.repo.FindByPhone(ctx, shopID, phone)
}

// ListQuery selects customers.
type ListQuery struct {
	Q          string
	HasBalance bool
	// WithKhata keeps only customers with khata entries (khata accounts list).
	WithKhata   bool
	Sort        string
	Skip, Limit int64
}

var customerSorts = map[string]bool{SortName: true, SortLastPurchase: true, SortKhataBalance: true}
var accountSorts = map[string]bool{SortBalance: true, SortName: true, SortLastEntry: true}

// List returns one page of the shop's customers (sort name, -lastPurchaseAt, -khataBalance).
func (s *Service) List(ctx context.Context, shopID bson.ObjectID, q ListQuery) ([]Customer, int64, error) {
	if q.Sort == "" {
		q.Sort = SortName
	}
	return s.list(ctx, shopID, q, customerSorts)
}

// Accounts returns one page of khata accounts: customers with entries
// (sort -balance (default), name, -lastEntryAt).
func (s *Service) Accounts(ctx context.Context, shopID bson.ObjectID, q ListQuery) ([]Customer, int64, error) {
	if q.Sort == "" {
		q.Sort = SortBalance
	}
	q.WithKhata = true
	return s.list(ctx, shopID, q, accountSorts)
}

func (s *Service) list(ctx context.Context, shopID bson.ObjectID, q ListQuery, sorts map[string]bool) ([]Customer, int64, error) {
	verr := &validation.Error{}
	text := clean(q.Q)
	if utf8.RuneCountInString(text) > maxQueryLen {
		verr.Add("q", "max", fmt.Sprintf("Must be at most %d characters.", maxQueryLen))
	}
	if !sorts[q.Sort] {
		verr.Add("sort", "oneof", "Unknown sort order.")
	}
	if err := verr.OrNil(); err != nil {
		return nil, 0, err
	}
	return s.repo.List(ctx, ListFilter{
		ShopID: shopID, Search: SearchClauses(text, "name", "phone"), HasBalance: q.HasBalance, WithKhata: q.WithKhata,
		Sort: q.Sort, Skip: q.Skip, Limit: q.Limit,
	})
}

// SearchClauses builds $or clauses matching text in nameField
// (case-insensitive substring) and, when text has at least 3 digits, the
// digits in phoneField (so "98765" and "+91 98765" both match +919876543210).
func SearchClauses(text, nameField, phoneField string) bson.A {
	if text == "" {
		return nil
	}
	or := bson.A{bson.D{{Key: nameField, Value: bson.Regex{Pattern: regexp.QuoteMeta(text), Options: "i"}}}}
	var digits strings.Builder
	for _, r := range text {
		if r >= '0' && r <= '9' {
			digits.WriteRune(r)
		}
	}
	if d := digits.String(); len(d) >= 3 {
		or = append(or, bson.D{{Key: phoneField, Value: bson.Regex{Pattern: regexp.QuoteMeta(d)}}})
	}
	return or
}

// PendingTotals returns the shop's total pending khata balance and the
// number of customers who owe it.
func (s *Service) PendingTotals(ctx context.Context, shopID bson.ObjectID) (int64, int64, error) {
	return s.repo.PendingTotals(ctx, shopID)
}

// AddBill updates a customer's purchase stats for a bill (count +1 and the
// grand total) or its cancellation (count -1, amount negative, at nil).
func (s *Service) AddBill(ctx context.Context, shopID, id bson.ObjectID, count, amount int64, at *time.Time) error {
	return s.repo.AddBill(ctx, shopID, id, count, amount, at, s.now())
}

// ApplyKhata changes a customer's khata account and returns the customer
// after the change (its balance is the entry's balanceAfter).
func (s *Service) ApplyKhata(ctx context.Context, shopID, id bson.ObjectID, ch KhataChange) (Customer, error) {
	if ch.At.IsZero() {
		ch.At = s.now()
	}
	return s.repo.ApplyKhata(ctx, shopID, id, ch)
}

// Counts returns how many customers the shop has, and how many were
// created at or after since.
func (s *Service) Counts(ctx context.Context, shopID bson.ObjectID, since time.Time) (int64, int64, error) {
	return s.repo.Counts(ctx, shopID, since)
}

// WithBalance returns every customer with a positive khata balance, largest first.
func (s *Service) WithBalance(ctx context.Context, shopID bson.ObjectID) ([]Customer, error) {
	return s.repo.WithBalance(ctx, shopID)
}
