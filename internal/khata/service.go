package khata

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"time"
	"unicode/utf8"

	"go.mongodb.org/mongo-driver/v2/bson"

	"github.com/mr-keshavraj/avenza-backend/internal/audit"
	"github.com/mr-keshavraj/avenza-backend/internal/customer"
	"github.com/mr-keshavraj/avenza-backend/internal/platform/validation"
	"github.com/mr-keshavraj/avenza-backend/internal/shop"
	"github.com/mr-keshavraj/avenza-backend/internal/user"
)

// Bills reads and changes bill dues for payment allocation (implemented
// by the billing service). Every method runs in the caller's transaction.
type Bills interface {
	// OpenDues lists the customer's completed bills with something due,
	// oldest first.
	OpenDues(ctx context.Context, shopID, customerID bson.ObjectID) ([]Due, error)
	// BillDue returns one of the customer's bills; ErrBillNotFound if it
	// is not theirs, ErrBillNotOpen if it is cancelled.
	BillDue(ctx context.Context, shopID, customerID, billID bson.ObjectID) (Due, error)
	// ApplyPayment adds amount (> 0 pays, < 0 re-opens) to a completed
	// bill's paidPaise, subtracts it from duePaise and updates its payment
	// status. ErrBillNotOpen if the bill is cancelled or the amount does
	// not fit.
	ApplyPayment(ctx context.Context, shopID, billID bson.ObjectID, amount int64) error
}

// Accounts reads khata accounts (implemented by the customer service).
type Accounts interface {
	Customers
	Accounts(ctx context.Context, shopID bson.ObjectID, q customer.ListQuery) ([]customer.Customer, int64, error)
	PendingTotals(ctx context.Context, shopID bson.ObjectID) (int64, int64, error)
}

// Transactor runs a function in a MongoDB transaction.
type Transactor interface {
	InTransaction(ctx context.Context, fn func(ctx context.Context) error) error
}

// Users resolves actor names.
type Users interface {
	FindByIDs(ctx context.Context, ids []bson.ObjectID) ([]user.User, error)
}

// Auditor records audit entries.
type Auditor interface {
	Record(ctx context.Context, e audit.Entry) error
}

// Deps are the service's collaborators.
type Deps struct {
	Repo     *Repository
	Ledger   *Ledger
	Accounts Accounts
	Bills    Bills
	Tx       Transactor
	Users    Users
	Audit    Auditor
}

// Service implements the khata routes.
type Service struct {
	repo     *Repository
	ledger   *Ledger
	accounts Accounts
	bills    Bills
	tx       Transactor
	users    Users
	audit    Auditor
	now      func() time.Time
}

// NewService creates the khata service.
func NewService(d Deps) *Service {
	return &Service{
		repo: d.Repo, ledger: d.Ledger, accounts: d.Accounts, bills: d.Bills, tx: d.Tx, users: d.Users, audit: d.Audit,
		now: time.Now,
	}
}

// Caller is the shop member making a request.
type Caller struct {
	ShopID bson.ObjectID
	UserID bson.ObjectID
	Role   string
}

const (
	maxNoteLen  = 500
	maxQueryLen = 100
)

// ---- reads ----

// AccountsResult is one page of khata accounts plus the shop totals.
type AccountsResult struct {
	Accounts          []customer.AccountView
	Total             int64
	TotalPendingPaise int64
	CustomersWithDue  int64
}

// ListAccounts lists customers with khata entries.
func (s *Service) ListAccounts(ctx context.Context, shopID bson.ObjectID, q customer.ListQuery) (AccountsResult, error) {
	cs, total, err := s.accounts.Accounts(ctx, shopID, q)
	if err != nil {
		return AccountsResult{}, err
	}
	pending, count, err := s.accounts.PendingTotals(ctx, shopID)
	if err != nil {
		return AccountsResult{}, err
	}
	out := make([]customer.AccountView, 0, len(cs))
	for _, c := range cs {
		out = append(out, customer.ToAccountView(c))
	}
	return AccountsResult{Accounts: out, Total: total, TotalPendingPaise: pending, CustomersWithDue: count}, nil
}

// SummaryView is the khata summary.
type SummaryView struct {
	TotalPendingPaise       int64 `json:"totalPendingPaise"`
	CustomersWithDue        int64 `json:"customersWithDue"`
	CollectedThisMonthPaise int64 `json:"collectedThisMonthPaise"`
}

// MonthRange returns the first and last day (YYYY-MM-DD) of the IST month containing now.
func MonthRange(now time.Time) (string, string) {
	t := now.In(shop.Location)
	first := time.Date(t.Year(), t.Month(), 1, 0, 0, 0, 0, shop.Location)
	last := first.AddDate(0, 1, -1)
	return first.Format(shop.DateLayout), last.Format(shop.DateLayout)
}

// Summary returns the shop's pending total, customers with a due and
// payments collected this month (IST, by entry date, net of reversals).
func (s *Service) Summary(ctx context.Context, shopID bson.ObjectID) (SummaryView, error) {
	pending, count, err := s.accounts.PendingTotals(ctx, shopID)
	if err != nil {
		return SummaryView{}, err
	}
	from, to := MonthRange(s.now())
	collected, err := s.repo.Collected(ctx, shopID, from, to)
	if err != nil {
		return SummaryView{}, err
	}
	return SummaryView{TotalPendingPaise: pending, CustomersWithDue: count, CollectedThisMonthPaise: collected}, nil
}

// LedgerView is a customer's account and one page of entries.
type LedgerView struct {
	Account customer.AccountView `json:"account"`
	Entries []EntryView          `json:"entries"`
}

// CustomerLedger returns a customer's account and entries, newest first.
func (s *Service) CustomerLedger(ctx context.Context, shopID, customerID bson.ObjectID, skip, limit int64) (LedgerView, int64, error) {
	c, err := s.accounts.Get(ctx, shopID, customerID)
	if err != nil {
		return LedgerView{}, 0, err
	}
	entries, total, err := s.repo.ListForCustomer(ctx, shopID, customerID, skip, limit)
	if err != nil {
		return LedgerView{}, 0, err
	}
	views, err := s.render(ctx, shopID, entries)
	if err != nil {
		return LedgerView{}, 0, err
	}
	return LedgerView{Account: customer.ToAccountView(c), Entries: views}, total, nil
}

func (s *Service) render(ctx context.Context, shopID bson.ObjectID, entries []Entry) ([]EntryView, error) {
	ids := make([]bson.ObjectID, 0, len(entries))
	for _, e := range entries {
		if e.Type != TypeReversal {
			ids = append(ids, e.ID)
		}
	}
	reversals, err := s.repo.ReversalsOf(ctx, shopID, ids)
	if err != nil {
		return nil, err
	}
	out := make([]EntryView, 0, len(entries))
	for _, e := range entries {
		var rb *bson.ObjectID
		if id, ok := reversals[e.ID]; ok {
			rb = &id
		}
		out = append(out, ToEntryView(e, rb))
	}
	return out, nil
}

// ---- writes ----

// DebitInput is a manual credit sale.
type DebitInput struct {
	AmountPaise int64  `json:"amountPaise"`
	Note        string `json:"note"`
	EntryDate   string `json:"entryDate"`
}

// PaymentInput is a payment received from a customer.
type PaymentInput struct {
	AmountPaise int64  `json:"amountPaise"`
	Method      string `json:"method"`
	Note        string `json:"note"`
	EntryDate   string `json:"entryDate"`
	BillID      string `json:"billId"`
}

// ReverseInput is the reason for a reversal.
type ReverseInput struct {
	Reason string `json:"reason"`
}

func checkAmount(verr *validation.Error, a int64) {
	switch {
	case a <= 0:
		verr.Add("amountPaise", "gt", "Must be greater than 0.")
	case a > MaxAmountPaise:
		verr.Add("amountPaise", "max", "Is too large.")
	}
}

func checkNote(verr *validation.Error, field, raw string, required bool) string {
	n := strings.TrimSpace(raw)
	switch {
	case n == "" && required:
		verr.Add(field, "required", "This field is required.")
	case utf8.RuneCountInString(n) > maxNoteLen:
		verr.Add(field, "max", fmt.Sprintf("Must be at most %d characters.", maxNoteLen))
	}
	return n
}

// CheckEntryDate defaults an empty date to today (IST) and rejects
// malformed or future dates.
func CheckEntryDate(verr *validation.Error, field, raw string, now time.Time) string {
	today := shop.Today(now)
	d := strings.TrimSpace(raw)
	switch {
	case d == "":
		return today
	case !shop.ParseDate(d):
		verr.Add(field, "date", "Must be a date in YYYY-MM-DD format.")
	case d > today:
		verr.Add(field, "not_future", "Must not be in the future.")
	}
	return d
}

func (s *Service) actor(ctx context.Context, c Caller) Actor {
	a := Actor{UserID: c.UserID}
	if s.users != nil {
		if us, err := s.users.FindByIDs(ctx, []bson.ObjectID{c.UserID}); err == nil && len(us) == 1 {
			a.Name = us[0].Name
		}
	}
	return a
}

// Debit records a manual credit sale. Audited.
func (s *Service) Debit(ctx context.Context, c Caller, customerID bson.ObjectID, in DebitInput) (EntryView, error) {
	verr := &validation.Error{}
	checkAmount(verr, in.AmountPaise)
	note := checkNote(verr, "note", in.Note, true)
	date := CheckEntryDate(verr, "entryDate", in.EntryDate, s.now())
	if err := verr.OrNil(); err != nil {
		return EntryView{}, err
	}
	e := Entry{
		ShopID: c.ShopID, ShopCustomerID: customerID, Type: TypeDebit, AmountPaise: in.AmountPaise,
		Note: note, EntryDate: date, CreatedBy: s.actor(ctx, c),
	}
	var out Entry
	err := s.tx.InTransaction(ctx, func(ctx context.Context) error {
		var err error
		out, err = s.ledger.Post(ctx, e, nil)
		return err
	})
	if err != nil {
		return EntryView{}, err
	}
	s.record(ctx, c, audit.ActionKhataDebitRecorded, out, bson.M{"amountPaise": out.AmountPaise, "balanceAfterPaise": out.BalanceAfterPaise})
	return ToEntryView(out, nil), nil
}

// Allocate splits amount over dues, oldest first. The remainder (owed
// through manual debits) stays unallocated.
func Allocate(amount int64, dues []Due) []Allocation {
	var out []Allocation
	for _, d := range dues {
		if amount <= 0 {
			break
		}
		if d.DuePaise <= 0 {
			continue
		}
		a := min(amount, d.DuePaise)
		out = append(out, Allocation{BillID: d.BillID, InvoiceNumber: d.InvoiceNumber, AmountPaise: a})
		amount -= a
	}
	return out
}

// Payment records a payment: allocated to billId, or to the customer's
// oldest unpaid bills first. It can't exceed the customer's balance (or
// the bill's due): ErrExceedsBalance. Audited.
func (s *Service) Payment(ctx context.Context, c Caller, customerID bson.ObjectID, in PaymentInput) (EntryView, error) {
	verr := &validation.Error{}
	checkAmount(verr, in.AmountPaise)
	if !ValidMethod(in.Method) {
		verr.Add("method", "oneof", "Must be one of: cash, upi, card, other.")
	}
	note := checkNote(verr, "note", in.Note, false)
	date := CheckEntryDate(verr, "entryDate", in.EntryDate, s.now())
	var billID *bson.ObjectID
	if in.BillID != "" {
		id, err := bson.ObjectIDFromHex(in.BillID)
		if err != nil {
			verr.Add("billId", "objectid", "Must be a bill ID.")
		} else {
			billID = &id
		}
	}
	if err := verr.OrNil(); err != nil {
		return EntryView{}, err
	}
	actor := s.actor(ctx, c)
	var out Entry
	err := s.tx.InTransaction(ctx, func(ctx context.Context) error {
		var dues []Due
		if billID != nil {
			d, err := s.bills.BillDue(ctx, c.ShopID, customerID, *billID)
			if err != nil {
				return err
			}
			if in.AmountPaise > d.DuePaise {
				return ErrExceedsBalance
			}
			dues = []Due{d}
		} else {
			var err error
			if dues, err = s.bills.OpenDues(ctx, c.ShopID, customerID); err != nil {
				return err
			}
		}
		allocs := Allocate(in.AmountPaise, dues)
		e := Entry{
			ShopID: c.ShopID, ShopCustomerID: customerID, Type: TypePayment, AmountPaise: in.AmountPaise,
			Method: in.Method, Allocations: allocs, Note: note, EntryDate: date, CreatedBy: actor,
		}
		if len(allocs) == 1 {
			id := allocs[0].BillID
			e.BillID, e.InvoiceNumber = &id, allocs[0].InvoiceNumber
		}
		amount := in.AmountPaise
		posted, err := s.ledger.Post(ctx, e, &amount)
		if errors.Is(err, customer.ErrInsufficientBalance) {
			return ErrExceedsBalance
		}
		if err != nil {
			return err
		}
		for _, a := range allocs {
			if err := s.bills.ApplyPayment(ctx, c.ShopID, a.BillID, a.AmountPaise); err != nil {
				return err
			}
		}
		out = posted
		return nil
	})
	if err != nil {
		return EntryView{}, err
	}
	summary := bson.M{"amountPaise": out.AmountPaise, "method": out.Method, "balanceAfterPaise": out.BalanceAfterPaise}
	if len(out.Allocations) > 0 {
		bills := make([]bson.ObjectID, 0, len(out.Allocations))
		for _, a := range out.Allocations {
			bills = append(bills, a.BillID)
		}
		summary["billIds"] = bills
	}
	s.record(ctx, c, audit.ActionKhataPaymentRecorded, out, summary)
	return ToEntryView(out, nil), nil
}

// Reverse undoes a manual debit or a payment with a reversal entry (the
// original is never changed). A reversed payment re-opens the bill dues it
// paid. Bill debits are reversed only by cancelling the bill. Audited.
func (s *Service) Reverse(ctx context.Context, c Caller, entryID bson.ObjectID, in ReverseInput) (EntryView, error) {
	verr := &validation.Error{}
	reason := checkNote(verr, "reason", in.Reason, true)
	if err := verr.OrNil(); err != nil {
		return EntryView{}, err
	}
	actor := s.actor(ctx, c)
	var out, orig Entry
	err := s.tx.InTransaction(ctx, func(ctx context.Context) error {
		var err error
		orig, err = s.repo.FindInShop(ctx, c.ShopID, entryID)
		if err != nil {
			return err
		}
		if orig.Type == TypeReversal || orig.IsBillDebit() {
			return ErrNotReversible
		}
		id := orig.ID
		e := Entry{
			ShopID: c.ShopID, ShopCustomerID: orig.ShopCustomerID, Type: TypeReversal, AmountPaise: orig.AmountPaise,
			Method: orig.Method, BillID: orig.BillID, InvoiceNumber: orig.InvoiceNumber, Allocations: orig.Allocations,
			Note: reason, EntryDate: shop.Today(s.now()), CreatedBy: actor, ReversedEntryID: &id, ReversedType: orig.Type,
		}
		posted, err := s.ledger.Post(ctx, e, nil)
		if err != nil {
			return err
		}
		for _, a := range orig.Allocations {
			if err := s.bills.ApplyPayment(ctx, c.ShopID, a.BillID, -a.AmountPaise); err != nil {
				if errors.Is(err, ErrBillNotOpen) {
					return ErrNotReversible
				}
				return err
			}
		}
		out = posted
		return nil
	})
	if err != nil {
		return EntryView{}, err
	}
	s.record(ctx, c, audit.ActionKhataEntryReversed, out, bson.M{
		"reversedEntryId": orig.ID, "reversedType": string(orig.Type), "amountPaise": out.AmountPaise,
		"balanceAfterPaise": out.BalanceAfterPaise, "reason": reason,
	})
	return ToEntryView(out, nil), nil
}

func (s *Service) record(ctx context.Context, c Caller, action string, e Entry, summary bson.M) {
	if s.audit == nil {
		return
	}
	sid := c.ShopID
	summary["shopCustomerId"] = e.ShopCustomerID
	_ = s.audit.Record(ctx, audit.Entry{
		ShopID: &sid, Actor: &audit.Actor{UserID: c.UserID, MembershipRole: c.Role}, Action: action,
		Entity: &audit.Entity{Type: "khata_entry", ID: e.ID}, Summary: summary,
	})
}

// ---- read models for dashboards and reports ----

// Collected sums payments dated from..to (inclusive, IST entry dates)
// minus reversals of payments dated in the range.
func (s *Service) Collected(ctx context.Context, shopID bson.ObjectID, from, to string) (int64, error) {
	return s.repo.Collected(ctx, shopID, from, to)
}

// CollectedByMethod is Collected per payment method.
func (s *Service) CollectedByMethod(ctx context.Context, shopID bson.ObjectID, from, to string) (map[string]int64, error) {
	return s.repo.CollectedByMethod(ctx, shopID, from, to)
}

// LastPayments returns when each customer's newest unreversed payment was recorded.
func (s *Service) LastPayments(ctx context.Context, shopID bson.ObjectID, customerIDs []bson.ObjectID) (map[bson.ObjectID]time.Time, error) {
	return s.repo.LastPayments(ctx, shopID, customerIDs)
}
