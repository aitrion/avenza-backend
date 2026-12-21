package shop

import (
	"context"
	"errors"
	"fmt"
	"reflect"
	"strings"
	"time"

	"go.mongodb.org/mongo-driver/v2/bson"

	"github.com/mr-keshavraj/avenza-backend/internal/audit"
	"github.com/mr-keshavraj/avenza-backend/internal/platform/patch"
	"github.com/mr-keshavraj/avenza-backend/internal/platform/validation"
)

// OwnerSource derives each shop's owner account and invitation state
// (implemented by the staff module).
type OwnerSource interface {
	OwnerStates(ctx context.Context, shopIDs []bson.ObjectID) (map[bson.ObjectID]OwnerState, error)
}

// PlatformPolicy provides the platform settings this module needs
// (implemented by the platformsettings module).
type PlatformPolicy interface {
	DefaultValidityDays(ctx context.Context) (int, error)
	MarketplaceEnabled(ctx context.Context) (bool, error)
}

// Auditor records audit entries.
type Auditor interface {
	Record(ctx context.Context, e audit.Entry) error
}

// Deps are the service's collaborators.
type Deps struct {
	Directory *Directory
	Repo      *Repository
	Assets    *AssetRepository
	Owners    OwnerSource
	Platform  PlatformPolicy
	Audit     Auditor
}

// Service implements shop onboarding, editing and settings.
type Service struct {
	*Directory
	repo     *Repository
	assets   *AssetRepository
	owners   OwnerSource
	platform PlatformPolicy
	audit    Auditor
	now      func() time.Time
}

// NewService creates the shop service.
func NewService(d Deps) *Service {
	return &Service{
		Directory: d.Directory, repo: d.Repo, assets: d.Assets, owners: d.Owners, platform: d.Platform, audit: d.Audit,
		now: func() time.Time { return time.Now().UTC().Truncate(time.Millisecond) },
	}
}

// maxWriteAttempts bounds retries of a version-conflicted update.
const maxWriteAttempts = 4

// maxSlugAttempts bounds numeric slug suffixes before a random one is used.
const maxSlugAttempts = 20

// ---- reads ----

// Get loads a shop document.
func (s *Service) Get(ctx context.Context, id bson.ObjectID) (Shop, error) {
	return s.repo.FindByID(ctx, id)
}

// View loads a shop and renders the API's Shop schema.
func (s *Service) View(ctx context.Context, id bson.ObjectID) (View, error) {
	sh, err := s.repo.FindByID(ctx, id)
	if err != nil {
		return View{}, err
	}
	return s.render(ctx, sh)
}

func (s *Service) render(ctx context.Context, sh Shop) (View, error) {
	owners, err := s.ownerStates(ctx, []bson.ObjectID{sh.ID})
	if err != nil {
		return View{}, err
	}
	return ToView(sh, owners[sh.ID], Today(s.now())), nil
}

func (s *Service) ownerStates(ctx context.Context, ids []bson.ObjectID) (map[bson.ObjectID]OwnerState, error) {
	if s.owners == nil || len(ids) == 0 {
		return map[bson.ObjectID]OwnerState{}, nil
	}
	return s.owners.OwnerStates(ctx, ids)
}

// List searches shops for the platform admin.
func (s *Service) List(ctx context.Context, q ListQuery) ([]SummaryView, int64, error) {
	opts, err := BuildListOptions(q, Today(s.now()))
	if err != nil {
		return nil, 0, err
	}
	shops, total, err := s.repo.List(ctx, opts)
	if err != nil {
		return nil, 0, err
	}
	views, err := s.summaries(ctx, shops)
	return views, total, err
}

// Recent returns the n newest shops.
func (s *Service) Recent(ctx context.Context, n int64) ([]SummaryView, error) {
	shops, _, err := s.repo.List(ctx, ListOptions{Sort: sorts["-createdAt"], Limit: n})
	if err != nil {
		return nil, err
	}
	return s.summaries(ctx, shops)
}

func (s *Service) summaries(ctx context.Context, shops []Shop) ([]SummaryView, error) {
	ids := make([]bson.ObjectID, 0, len(shops))
	for _, sh := range shops {
		ids = append(ids, sh.ID)
	}
	owners, err := s.ownerStates(ctx, ids)
	if err != nil {
		return nil, err
	}
	today := Today(s.now())
	out := make([]SummaryView, 0, len(shops))
	for _, sh := range shops {
		out = append(out, ToSummaryView(sh, owners[sh.ID], today))
	}
	return out, nil
}

// Stats are the admin dashboard's shop counts.
type Stats struct {
	Total        int64 `json:"total"`
	Active       int64 `json:"active"`
	Suspended    int64 `json:"suspended"`
	Expired      int64 `json:"expired"`
	ExpiringSoon int64 `json:"expiringSoon"`
}

// ExpiringSoonDays is the dashboard's "expiring soon" window.
const ExpiringSoonDays = 30

// Stats counts shops: active (and not expired), suspended, expired
// (validTo before today, whatever the status) and expiring soon (validTo
// within the next 30 days, not yet expired).
func (s *Service) Stats(ctx context.Context) (Stats, error) {
	today := Today(s.now())
	lastDay, err := AddDays(today, ExpiringSoonDays)
	if err != nil {
		return Stats{}, err
	}
	var st Stats
	for _, c := range []struct {
		dst    *int64
		filter bson.D
	}{
		{&st.Total, bson.D{}},
		{&st.Active, activeFilter(today)},
		{&st.Suspended, suspendedFilter()},
		{&st.Expired, expiredFilter(today)},
		{&st.ExpiringSoon, expiringSoonFilter(today, lastDay)},
	} {
		n, err := s.repo.Count(ctx, c.filter)
		if err != nil {
			return Stats{}, err
		}
		*c.dst = n
	}
	return st, nil
}

// ---- onboarding (platform admin) ----

// Create validates and stores a new active shop. The caller sends the
// owner invitation. Errors: validation errors.
func (s *Service) Create(ctx context.Context, createdBy bson.ObjectID, in CreateInput) (Shop, error) {
	verr := &validation.Error{}
	now := s.now()
	today := Today(now)
	sh := Shop{
		ID:        bson.NewObjectID(),
		Name:      requiredText(verr, "name", in.Name, 2, maxNameLen),
		OwnerName: requiredText(verr, "ownerName", in.OwnerName, 2, maxPersonNameLen),
		Owner: Owner{
			Email: optionalEmail(verr, "owner.email", in.Owner.Email),
			Phone: optionalPhone(verr, "owner.phone", in.Owner.Phone),
		},
		GSTIN:        optionalGSTIN(verr, "gstin", in.GSTIN),
		BusinessType: optionalText(verr, "businessType", in.BusinessType, maxBusinessTypeLen),
		Status:       StatusActive,
		Marketplace:  Marketplace{},
		CreatedBy:    &createdBy,
		CreatedAt:    now,
		UpdatedAt:    now,
	}
	if sh.Owner.Email == "" && !hasField(verr, "owner.email") {
		verr.Add("owner.email", "required", "This field is required.")
	}
	if in.Contact != nil {
		sh.Contact = Contact{
			Phone: optionalPhone(verr, "contact.phone", in.Contact.Phone),
			Email: optionalEmail(verr, "contact.email", in.Contact.Email),
		}
	}
	if in.Address == nil {
		verr.Add("address.pinCode", "required", "This field is required.")
	} else {
		sh.Address = Address{
			Line1:    optionalText(verr, "address.line1", in.Address.Line1, maxAddressLineLen),
			Line2:    optionalText(verr, "address.line2", in.Address.Line2, maxAddressLineLen),
			City:     optionalText(verr, "address.city", in.Address.City, maxPlaceLen),
			District: optionalText(verr, "address.district", in.Address.District, maxPlaceLen),
			State:    optionalText(verr, "address.state", in.Address.State, maxPlaceLen),
			PinCode:  pinCode(verr, "address.pinCode", in.Address.PinCode),
			Country:  "IN",
		}
	}
	if in.Location != nil {
		sh.Location = location(verr, *in.Location)
	}
	sh.Settings = DefaultSettings(sh.GSTIN)

	days, err := s.platform.DefaultValidityDays(ctx)
	if err != nil {
		return Shop{}, err
	}
	sh.ValidFrom, sh.ValidTo = resolveValidity(verr, strings.TrimSpace(in.ValidFrom), strings.TrimSpace(in.ValidTo), today, days)
	if sh.ValidTo != "" && sh.ValidTo < today && !hasField(verr, "validTo") {
		verr.Add("validTo", "future", "The validity period has already ended. Choose an end date of today or later.")
	}
	if len(verr.Fields) > 0 {
		return Shop{}, verr
	}

	base := Slugify(sh.Name)
	for attempt := 1; ; attempt++ {
		switch {
		case attempt == 1:
			sh.Slug = base
		case attempt <= maxSlugAttempts:
			sh.Slug = fmt.Sprintf("%s-%d", base, attempt)
		default:
			sh.Slug = base + "-" + sh.ID.Hex()[18:]
		}
		err := s.repo.Insert(ctx, sh)
		if errors.Is(err, ErrSlugTaken) && attempt <= maxSlugAttempts {
			continue
		}
		if err != nil {
			return Shop{}, err
		}
		break
	}
	return sh, nil
}

// Discard removes a shop that was just created (compensation when the
// owner invitation cannot be stored).
func (s *Service) Discard(ctx context.Context, id bson.ObjectID) error {
	return s.repo.Delete(context.WithoutCancel(ctx), id)
}

// resolveValidity applies defaults (today → today + days) and validates
// the dates. Either bound may be given alone.
func resolveValidity(verr *validation.Error, from, to, today string, days int) (string, string) {
	if from != "" && !ParseDate(from) {
		verr.Add("validFrom", "date", "Must be a date in YYYY-MM-DD format.")
		return from, to
	}
	if to != "" && !ParseDate(to) {
		verr.Add("validTo", "date", "Must be a date in YYYY-MM-DD format.")
		return from, to
	}
	if from == "" {
		from = today
	}
	if to == "" {
		to, _ = AddDays(from, days)
	}
	if to < from {
		verr.Add("validTo", "gtefield", "Must be on or after validFrom.")
	}
	return from, to
}

func hasField(verr *validation.Error, field string) bool {
	for _, f := range verr.Fields {
		if f.Field == field {
			return true
		}
	}
	return false
}

// AdminUpdate applies a platform-admin edit. Audited.
func (s *Service) AdminUpdate(ctx context.Context, actor audit.Actor, id bson.ObjectID, p AdminPatch) (View, error) {
	before, after, err := s.mutate(ctx, id, func(next *Shop) error {
		verr := &validation.Error{}
		if p.Name.Set {
			next.Name = requiredText(verr, "name", p.Name.Value, 2, maxNameLen)
		}
		if p.OwnerName.Set {
			next.OwnerName = requiredText(verr, "ownerName", p.OwnerName.Value, 2, maxPersonNameLen)
		}
		if p.GSTIN.Set {
			next.GSTIN = optionalGSTIN(verr, "gstin", p.GSTIN.Value)
			if next.GSTIN == "" {
				next.Settings.Tax.GSTRegistered = false
			}
		}
		applyProfile(verr, next, ProfilePatch{Contact: p.Contact, Address: p.Address, Location: p.Location, BusinessType: p.BusinessType})
		if p.ValidFrom.Set || p.ValidTo.Set {
			from, to := next.ValidFrom, next.ValidTo
			if p.ValidFrom.Set {
				from = strings.TrimSpace(p.ValidFrom.Value)
				if from == "" {
					verr.Add("validFrom", "required", "This field is required.")
				}
			}
			if p.ValidTo.Set {
				to = strings.TrimSpace(p.ValidTo.Value)
				if to == "" {
					verr.Add("validTo", "required", "This field is required.")
				}
			}
			if from != "" && to != "" {
				next.ValidFrom, next.ValidTo = resolveValidity(verr, from, to, Today(s.now()), 0)
			}
		}
		return verr.OrNil()
	})
	if err != nil {
		return View{}, err
	}
	summary := bson.M{"changed": changedFields(before, after)}
	if before.ValidFrom != after.ValidFrom || before.ValidTo != after.ValidTo {
		summary["validFrom"], summary["validTo"] = after.ValidFrom, after.ValidTo
	}
	s.record(ctx, actor, audit.ActionShopUpdated, after.ID, summary)
	return s.render(ctx, after)
}

// Suspend blocks the shop's staff and hides it from the marketplace.
// ErrInvalidTransition if it is already suspended. Audited.
func (s *Service) Suspend(ctx context.Context, actor audit.Actor, id bson.ObjectID, reason string) (View, error) {
	verr := &validation.Error{}
	reason = requiredText(verr, "reason", reason, 3, maxReasonLen)
	if len(verr.Fields) > 0 {
		return View{}, verr
	}
	_, after, err := s.mutate(ctx, id, func(next *Shop) error {
		if next.Status == StatusSuspended {
			return ErrInvalidTransition
		}
		now := s.now()
		next.Status, next.SuspendedReason, next.SuspendedAt = StatusSuspended, reason, &now
		return nil
	})
	if err != nil {
		return View{}, err
	}
	s.record(ctx, actor, audit.ActionShopSuspended, after.ID, bson.M{"reason": reason})
	return s.render(ctx, after)
}

// Activate lifts a suspension. ErrInvalidTransition if the shop is not
// suspended. Audited.
func (s *Service) Activate(ctx context.Context, actor audit.Actor, id bson.ObjectID) (View, error) {
	_, after, err := s.mutate(ctx, id, func(next *Shop) error {
		if next.Status != StatusSuspended {
			return ErrInvalidTransition
		}
		next.Status, next.SuspendedReason, next.SuspendedAt = StatusActive, "", nil
		return nil
	})
	if err != nil {
		return View{}, err
	}
	s.record(ctx, actor, audit.ActionShopActivated, after.ID, nil)
	return s.render(ctx, after)
}

// ---- shop-scoped edits (the shop ID comes from the tenant) ----

// UpdateProfile applies the owner's profile edit.
func (s *Service) UpdateProfile(ctx context.Context, actor audit.Actor, shopID bson.ObjectID, p ProfilePatch) (View, error) {
	before, after, err := s.mutate(ctx, shopID, func(next *Shop) error {
		verr := &validation.Error{}
		if p.Name.Set {
			next.Name = requiredText(verr, "name", p.Name.Value, 2, maxNameLen)
		}
		applyProfile(verr, next, p)
		return verr.OrNil()
	})
	if err != nil {
		return View{}, err
	}
	s.record(ctx, actor, audit.ActionShopProfileUpdated, after.ID, bson.M{"changed": changedFields(before, after)})
	return s.render(ctx, after)
}

func applyProfile(verr *validation.Error, next *Shop, p ProfilePatch) {
	if p.BusinessType.Set {
		next.BusinessType = optionalText(verr, "businessType", p.BusinessType.Value, maxBusinessTypeLen)
	}
	if p.Contact.Set {
		c := p.Contact.Value
		if p.Contact.Null {
			next.Contact = Contact{}
		} else {
			if c.Phone.Set {
				next.Contact.Phone = optionalPhone(verr, "contact.phone", c.Phone.Value)
			}
			if c.Email.Set {
				next.Contact.Email = optionalEmail(verr, "contact.email", c.Email.Value)
			}
		}
	}
	if p.Address.Set {
		if p.Address.Null {
			verr.Add("address.pinCode", "required", "This field is required.")
		} else {
			a := p.Address.Value
			setText := func(f *string, in patch.Field[string], field string, maxLen int) {
				if in.Set {
					*f = optionalText(verr, field, in.Value, maxLen)
				}
			}
			setText(&next.Address.Line1, a.Line1, "address.line1", maxAddressLineLen)
			setText(&next.Address.Line2, a.Line2, "address.line2", maxAddressLineLen)
			setText(&next.Address.City, a.City, "address.city", maxPlaceLen)
			setText(&next.Address.District, a.District, "address.district", maxPlaceLen)
			setText(&next.Address.State, a.State, "address.state", maxPlaceLen)
			if a.PinCode.Set {
				next.Address.PinCode = pinCode(verr, "address.pinCode", a.PinCode.Value)
			}
			if next.Address.Country == "" {
				next.Address.Country = "IN"
			}
		}
	}
	if p.Location.Set {
		if p.Location.Null {
			next.Location = nil
		} else {
			next.Location = location(verr, p.Location.Value)
		}
	}
}

// UpdateTax changes the GSTIN and tax configuration. Audited.
func (s *Service) UpdateTax(ctx context.Context, actor audit.Actor, shopID bson.ObjectID, p TaxPatch) (View, error) {
	before, after, err := s.mutate(ctx, shopID, func(next *Shop) error {
		verr := &validation.Error{}
		if p.GSTIN.Set {
			next.GSTIN = optionalGSTIN(verr, "gstin", p.GSTIN.Value)
			if next.GSTIN == "" {
				next.Settings.Tax.GSTRegistered = false
			}
		}
		if p.GSTRegistered != nil {
			next.Settings.Tax.GSTRegistered = *p.GSTRegistered
			if *p.GSTRegistered && next.GSTIN == "" && !hasField(verr, "gstin") {
				verr.Add("gstRegistered", "gstin_required", "Add the shop's GSTIN before turning on GST registration.")
			}
		}
		if p.PricesIncludeTax != nil {
			next.Settings.Tax.PricesIncludeTax = *p.PricesIncludeTax
		}
		if p.DefaultTaxRateBps != nil {
			if !ValidTaxRate(*p.DefaultTaxRateBps) {
				verr.Add("defaultTaxRateBps", "oneof", "Must be one of: 0, 500, 1200, 1800, 2800.")
			}
			next.Settings.Tax.DefaultTaxRateBps = *p.DefaultTaxRateBps
		}
		return verr.OrNil()
	})
	if err != nil {
		return View{}, err
	}
	s.record(ctx, actor, audit.ActionShopTaxSettingsUpdated, after.ID, bson.M{
		"changed":           changedFields(before, after),
		"gstRegistered":     after.Settings.Tax.GSTRegistered,
		"pricesIncludeTax":  after.Settings.Tax.PricesIncludeTax,
		"defaultTaxRateBps": after.Settings.Tax.DefaultTaxRateBps,
	})
	return s.render(ctx, after)
}

// UpdateInvoice changes the invoice settings. Audited.
func (s *Service) UpdateInvoice(ctx context.Context, actor audit.Actor, shopID bson.ObjectID, p InvoicePatch) (View, error) {
	before, after, err := s.mutate(ctx, shopID, func(next *Shop) error {
		verr := &validation.Error{}
		inv := &next.Settings.Invoice
		if inv.Prefix == "" {
			inv.Prefix = DefaultSettings("").Invoice.Prefix
		}
		if p.Prefix != nil {
			prefix := strings.ToUpper(strings.TrimSpace(*p.Prefix))
			if !ValidInvoicePrefix(prefix) {
				verr.Add("prefix", "prefix", "Use 1 to 10 characters: A–Z, 0–9, hyphen or slash.")
			}
			inv.Prefix = prefix
		}
		if p.FooterNote.Set {
			inv.FooterNote = optionalLongText(verr, "footerNote", p.FooterNote.Value, maxFooterLen)
		}
		if p.TermsText.Set {
			inv.TermsText = optionalLongText(verr, "termsText", p.TermsText.Value, maxTermsLen)
		}
		if p.ShowGSTBreakup != nil {
			inv.ShowGSTBreakup = *p.ShowGSTBreakup
		}
		return verr.OrNil()
	})
	if err != nil {
		return View{}, err
	}
	s.record(ctx, actor, audit.ActionShopInvoiceSettingsUpdated, after.ID, bson.M{
		"changed": changedFields(before, after), "prefix": after.Settings.Invoice.Prefix,
	})
	return s.render(ctx, after)
}

// UpdateMarketplace changes how the shop appears on the marketplace.
func (s *Service) UpdateMarketplace(ctx context.Context, actor audit.Actor, shopID bson.ObjectID, p MarketplacePatch) (View, error) {
	_, after, err := s.mutate(ctx, shopID, func(next *Shop) error {
		m := &next.Marketplace
		for _, f := range []struct {
			dst *bool
			in  *bool
		}{{&m.Visible, p.Visible}, {&m.AcceptsOrders, p.AcceptsOrders}, {&m.AcceptsRequests, p.AcceptsRequests}, {&m.OffersDelivery, p.OffersDelivery}} {
			if f.in != nil {
				*f.dst = *f.in
			}
		}
		return nil
	})
	if err != nil {
		return View{}, err
	}
	s.record(ctx, actor, audit.ActionShopMarketplaceUpdated, after.ID, bson.M{
		"visible": after.Marketplace.Visible, "acceptsOrders": after.Marketplace.AcceptsOrders,
		"acceptsRequests": after.Marketplace.AcceptsRequests, "offersDelivery": after.Marketplace.OffersDelivery,
	})
	return s.render(ctx, after)
}

// ---- helpers ----

// mutate loads the shop, applies fn to a copy and writes it back if the
// stored version did not change meanwhile (retrying a few times). fn may
// return a validation error or a domain error, which is returned as is.
func (s *Service) mutate(ctx context.Context, id bson.ObjectID, fn func(next *Shop) error) (Shop, Shop, error) {
	for attempt := 0; attempt < maxWriteAttempts; attempt++ {
		cur, err := s.repo.FindByID(ctx, id)
		if err != nil {
			return Shop{}, Shop{}, err
		}
		next := clone(cur)
		if err := fn(&next); err != nil {
			return Shop{}, Shop{}, err
		}
		next.Version = cur.Version + 1
		next.UpdatedAt = s.now()
		err = s.repo.Replace(ctx, cur.Version, next)
		if errors.Is(err, ErrConflict) {
			continue
		}
		if err != nil {
			return Shop{}, Shop{}, err
		}
		return cur, next, nil
	}
	return Shop{}, Shop{}, ErrConflict
}

// clone copies s, including what its pointers reference, so fn can change
// the copy freely.
func clone(s Shop) Shop {
	c := s
	if s.Location != nil {
		loc := *s.Location
		loc.Coordinates = append([]float64(nil), s.Location.Coordinates...)
		c.Location = &loc
	}
	if s.Settings.Payment.Bank != nil {
		b := *s.Settings.Payment.Bank
		c.Settings.Payment.Bank = &b
	}
	if s.SuspendedAt != nil {
		t := *s.SuspendedAt
		c.SuspendedAt = &t
	}
	return c
}

// changedFields names the top-level sections that differ (for audit
// summaries: names only, never values such as account numbers).
func changedFields(a, b Shop) []string {
	pairs := []struct {
		name string
		x, y any
	}{
		{"name", a.Name, b.Name},
		{"ownerName", a.OwnerName, b.OwnerName},
		{"contact", a.Contact, b.Contact},
		{"gstin", a.GSTIN, b.GSTIN},
		{"businessType", a.BusinessType, b.BusinessType},
		{"address", a.Address, b.Address},
		{"location", a.Location, b.Location},
		{"validFrom", a.ValidFrom, b.ValidFrom},
		{"validTo", a.ValidTo, b.ValidTo},
		{"settings.tax", a.Settings.Tax, b.Settings.Tax},
		{"settings.invoice", a.Settings.Invoice, b.Settings.Invoice},
		{"marketplace", a.Marketplace, b.Marketplace},
		{"payment.acceptCash", a.Settings.Payment.AcceptCash, b.Settings.Payment.AcceptCash},
		{"payment.acceptUpi", a.Settings.Payment.AcceptUPI, b.Settings.Payment.AcceptUPI},
		{"payment.acceptBankTransfer", a.Settings.Payment.AcceptBankTransfer, b.Settings.Payment.AcceptBankTransfer},
		{"payment.upiId", a.Settings.Payment.UPIID, b.Settings.Payment.UPIID},
		{"payment.upiName", a.Settings.Payment.UPIName, b.Settings.Payment.UPIName},
		{"payment.qrImage", a.Settings.Payment.HasQRImage, b.Settings.Payment.HasQRImage},
		{"payment.bank", a.Settings.Payment.Bank, b.Settings.Payment.Bank},
	}
	out := []string{}
	for _, p := range pairs {
		if !reflect.DeepEqual(p.x, p.y) {
			out = append(out, p.name)
		}
	}
	return out
}

func (s *Service) record(ctx context.Context, actor audit.Actor, action string, shopID bson.ObjectID, summary bson.M) {
	id := shopID
	a := actor
	_ = s.audit.Record(ctx, audit.Entry{
		ShopID: &id, Actor: &a, Action: action, Entity: &audit.Entity{Type: "shop", ID: shopID}, Summary: summary,
	})
}
