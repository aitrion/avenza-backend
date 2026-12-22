// Package staff manages a shop's people: employee invitations, the
// employee permission toggles, disabling and enabling, and the owner's
// invitation for shop onboarding. It owns no collection: memberships and
// invitations are changed through their modules' services.
package staff

import (
	"context"
	"errors"
	"net/mail"
	"slices"
	"strings"
	"time"
	"unicode/utf8"

	"go.mongodb.org/mongo-driver/v2/bson"

	"github.com/mr-keshavraj/avenza-backend/internal/audit"
	"github.com/mr-keshavraj/avenza-backend/internal/invitation"
	"github.com/mr-keshavraj/avenza-backend/internal/membership"
	"github.com/mr-keshavraj/avenza-backend/internal/platform/validation"
	"github.com/mr-keshavraj/avenza-backend/internal/shop"
	"github.com/mr-keshavraj/avenza-backend/internal/user"
)

// Errors returned by this module.
var (
	ErrNotFound          = errors.New("staff: not found")
	ErrEmailTaken        = errors.New("staff: email already a member of this shop")
	ErrOwnerProtected    = errors.New("staff: owners cannot be changed here")
	ErrSelf              = errors.New("staff: cannot change your own membership")
	ErrInvalidTransition = errors.New("staff: invalid state transition")
	ErrAlreadyAccepted   = errors.New("staff: invitation already accepted")
)

// Members is what this module needs from memberships.
type Members interface {
	CreateInvited(ctx context.Context, in membership.InviteInput) (membership.Membership, error)
	DiscardInvited(ctx context.Context, shopID, id bson.ObjectID) error
	FindInShop(ctx context.Context, shopID, id bson.ObjectID) (membership.Membership, error)
	FindByShopUser(ctx context.Context, shopID, userID bson.ObjectID) (membership.Membership, error)
	FindByShopEmail(ctx context.Context, shopID bson.ObjectID, email string) (membership.Membership, error)
	ListByShop(ctx context.Context, shopID bson.ObjectID, status membership.Status) ([]membership.Membership, error)
	OwnersOf(ctx context.Context, shopIDs []bson.ObjectID) (map[bson.ObjectID]membership.Membership, error)
	SetOverrides(ctx context.Context, shopID, id bson.ObjectID, o membership.Overrides) (membership.Membership, error)
	Transition(ctx context.Context, shopID, id bson.ObjectID, from, to membership.Status) (membership.Membership, error)
	TouchInvited(ctx context.Context, shopID, id bson.ObjectID) error
}

// Invitations is what this module needs from invitations.
type Invitations interface {
	Create(ctx context.Context, in invitation.CreateInput) (invitation.Created, error)
	LatestByMemberships(ctx context.Context, ids []bson.ObjectID) (map[bson.ObjectID]invitation.Invitation, error)
	RevokeForMembership(ctx context.Context, shopID, membershipID bson.ObjectID) error
}

// Users is what this module needs from users.
type Users interface {
	FindByEmail(ctx context.Context, email string) (user.User, error)
	FindByIDs(ctx context.Context, ids []bson.ObjectID) ([]user.User, error)
}

// Auditor records audit entries.
type Auditor interface {
	Record(ctx context.Context, e audit.Entry) error
}

// Deps are the service's collaborators.
type Deps struct {
	Members     Members
	Invitations Invitations
	Users       Users
	Audit       Auditor
}

// Service implements staff management.
type Service struct {
	Deps
	now func() time.Time
}

// NewService creates the staff service.
func NewService(d Deps) *Service {
	return &Service{Deps: d, now: func() time.Time { return time.Now().UTC().Truncate(time.Millisecond) }}
}

// Actor is who performs a staff change.
type Actor struct {
	UserID       bson.ObjectID
	MembershipID bson.ObjectID // zero for the platform admin
	Role         string        // membership role, if any
	PlatformRole string
}

func (a Actor) audit() *audit.Actor {
	return &audit.Actor{UserID: a.UserID, MembershipRole: a.Role, PlatformRole: a.PlatformRole}
}

// Employee is the API's Employee schema.
type Employee struct {
	MembershipID string               `json:"membershipId"`
	UserID       *string              `json:"userId"`
	Name         string               `json:"name"`
	Email        string               `json:"email"`
	Phone        *string              `json:"phone"`
	Role         membership.Role      `json:"role"`
	Status       membership.Status    `json:"status"`
	Permissions  []string             `json:"permissions"`
	Overrides    membership.Overrides `json:"overrides"`
	InvitedAt    time.Time            `json:"invitedAt"`
	JoinedAt     *time.Time           `json:"joinedAt"`
	// InvitationStatus is pending while a usable link is out, accepted once
	// joined, expired when a new invitation is needed.
	InvitationStatus shop.InvitationStatus `json:"invitationStatus"`
}

// PermissionOptions are the toggles an owner may flip for an employee.
func (s *Service) PermissionOptions() []membership.Toggle {
	return slices.Clone(membership.EmployeeToggles)
}

// List returns the shop's people (owners first). status filters by
// invited, active or disabled; empty lists all.
func (s *Service) List(ctx context.Context, shopID bson.ObjectID, status string) ([]Employee, error) {
	st := membership.Status(status)
	switch st {
	case "", membership.StatusInvited, membership.StatusActive, membership.StatusDisabled:
	default:
		return nil, validation.Field("status", "oneof", "Must be one of: invited, active, disabled.")
	}
	ms, err := s.Members.ListByShop(ctx, shopID, st)
	if err != nil {
		return nil, err
	}
	return s.render(ctx, ms)
}

// InviteInput is POST /shops/{shopId}/employees.
type InviteInput struct {
	Name      string                `json:"name"`
	Email     string                `json:"email"`
	Phone     string                `json:"phone"`
	Overrides *membership.Overrides `json:"overrides"`
}

// Person name limits.
const (
	minNameLen = 2
	maxNameLen = 100
)

// Invite creates an invited employee and emails the invitation.
// Errors: validation errors, ErrEmailTaken.
func (s *Service) Invite(ctx context.Context, actor Actor, shopID bson.ObjectID, in InviteInput) (Employee, error) {
	verr := &validation.Error{}
	name := strings.Join(strings.Fields(in.Name), " ")
	switch n := utf8.RuneCountInString(name); {
	case n == 0:
		verr.Add("name", "required", "This field is required.")
	case n < minNameLen || n > maxNameLen:
		verr.Add("name", "length", "Must be 2 to 100 characters.")
	}
	email := normalizeEmail(verr, "email", in.Email)
	phone := normalizePhone(verr, "phone", in.Phone)
	overrides := membership.Overrides{Grant: []string{}, Revoke: []string{}}
	if in.Overrides != nil {
		o, err := ValidateOverrides(*in.Overrides)
		var oerr *validation.Error
		if errors.As(err, &oerr) {
			verr.Fields = append(verr.Fields, oerr.Fields...)
		}
		overrides = o
	}
	if err := verr.OrNil(); err != nil {
		return Employee{}, err
	}

	if err := s.ensureNotMember(ctx, shopID, email); err != nil {
		return Employee{}, err
	}
	m, err := s.Members.CreateInvited(ctx, membership.InviteInput{
		ShopID: shopID, Email: email, Name: name, Phone: phone, Role: membership.RoleEmployee,
		Overrides: overrides, InvitedBy: actor.UserID,
	})
	if errors.Is(err, membership.ErrDuplicate) {
		return Employee{}, ErrEmailTaken
	}
	if err != nil {
		return Employee{}, err
	}
	if err := s.sendInvite(ctx, actor, m); err != nil {
		if derr := s.Members.DiscardInvited(ctx, shopID, m.ID); derr != nil {
			err = errors.Join(err, derr)
		}
		return Employee{}, err
	}
	s.record(ctx, actor, audit.ActionStaffInvited, m, map[string]any{"role": string(m.Role), "overrides": overrides})
	return s.one(ctx, m)
}

// ensureNotMember fails with ErrEmailTaken when the email already has a
// membership (invited, active or disabled) in the shop.
func (s *Service) ensureNotMember(ctx context.Context, shopID bson.ObjectID, email string) error {
	if _, err := s.Members.FindByShopEmail(ctx, shopID, email); err == nil {
		return ErrEmailTaken
	} else if !errors.Is(err, membership.ErrNotFound) {
		return err
	}
	u, err := s.Users.FindByEmail(ctx, email)
	if errors.Is(err, user.ErrNotFound) {
		return nil
	}
	if err != nil {
		return err
	}
	if _, err := s.Members.FindByShopUser(ctx, shopID, u.ID); err == nil {
		return ErrEmailTaken
	} else if !errors.Is(err, membership.ErrNotFound) {
		return err
	}
	return nil
}

func (s *Service) sendInvite(ctx context.Context, actor Actor, m membership.Membership) error {
	id := m.ID
	_, err := s.Invitations.Create(ctx, invitation.CreateInput{
		ShopID: m.ShopID, Email: m.Email, Name: m.Name, Phone: m.Phone, Role: m.Role,
		Overrides: m.PermissionOverrides, InvitedBy: actor.UserID, MembershipID: &id,
	})
	return err
}

// OverridesInput is PATCH /shops/{shopId}/employees/{membershipId}.
type OverridesInput struct {
	Overrides *membership.Overrides `json:"overrides"`
}

// ValidateOverrides accepts only permission-option keys, rejects a key in
// both lists, and drops no-ops (granting a default, revoking a non-default).
// The result is de-duplicated and sorted.
func ValidateOverrides(o membership.Overrides) (membership.Overrides, error) {
	verr := &validation.Error{}
	out := membership.Overrides{Grant: []string{}, Revoke: []string{}}
	check := func(field string, keys []string, keepIfDefault bool, dst *[]string) {
		for _, k := range keys {
			t, ok := membership.ToggleByKey(k)
			if !ok {
				verr.Add(field, "permission_option", "Only permissions from permission-options can be changed for an employee.")
				return
			}
			if t.DefaultOn == keepIfDefault && !slices.Contains(*dst, k) {
				*dst = append(*dst, k)
			}
		}
	}
	check("overrides.grant", o.Grant, false, &out.Grant)
	check("overrides.revoke", o.Revoke, true, &out.Revoke)
	for _, k := range o.Grant {
		if slices.Contains(o.Revoke, k) {
			verr.Add("overrides", "conflict", "A permission cannot be both granted and revoked.")
			break
		}
	}
	if err := verr.OrNil(); err != nil {
		return membership.Overrides{Grant: []string{}, Revoke: []string{}}, err
	}
	slices.Sort(out.Grant)
	slices.Sort(out.Revoke)
	return out, nil
}

// UpdateOverrides replaces an employee's permission toggles.
func (s *Service) UpdateOverrides(ctx context.Context, actor Actor, shopID, id bson.ObjectID, o membership.Overrides) (Employee, error) {
	m, err := s.editable(ctx, actor, shopID, id)
	if err != nil {
		return Employee{}, err
	}
	norm, err := ValidateOverrides(o)
	if err != nil {
		return Employee{}, err
	}
	updated, err := s.Members.SetOverrides(ctx, shopID, m.ID, norm)
	if errors.Is(err, membership.ErrNotFound) {
		return Employee{}, ErrNotFound
	}
	if err != nil {
		return Employee{}, err
	}
	s.record(ctx, actor, audit.ActionStaffPermissionsUpdated, updated, map[string]any{
		"before": m.PermissionOverrides, "after": norm,
	})
	return s.one(ctx, updated)
}

// Disable blocks an employee (their next request fails) or cancels an
// open invitation. ErrInvalidTransition if already disabled.
func (s *Service) Disable(ctx context.Context, actor Actor, shopID, id bson.ObjectID) (Employee, error) {
	m, err := s.editable(ctx, actor, shopID, id)
	if err != nil {
		return Employee{}, err
	}
	if m.Status == membership.StatusDisabled {
		return Employee{}, ErrInvalidTransition
	}
	updated, err := s.Members.Transition(ctx, shopID, m.ID, m.Status, membership.StatusDisabled)
	if errors.Is(err, membership.ErrStateChanged) {
		return Employee{}, ErrInvalidTransition
	}
	if err != nil {
		return Employee{}, err
	}
	if m.Status == membership.StatusInvited {
		if err := s.Invitations.RevokeForMembership(ctx, shopID, m.ID); err != nil {
			return Employee{}, err
		}
	}
	s.record(ctx, actor, audit.ActionStaffDisabled, updated, map[string]any{"from": string(m.Status)})
	return s.one(ctx, updated)
}

// Enable re-activates a disabled employee. One who never joined goes back
// to invited and gets a fresh invitation email.
func (s *Service) Enable(ctx context.Context, actor Actor, shopID, id bson.ObjectID) (Employee, error) {
	m, err := s.editable(ctx, actor, shopID, id)
	if err != nil {
		return Employee{}, err
	}
	if m.Status != membership.StatusDisabled {
		return Employee{}, ErrInvalidTransition
	}
	to := membership.StatusActive
	if !m.Joined() {
		to = membership.StatusInvited
	}
	updated, err := s.Members.Transition(ctx, shopID, m.ID, membership.StatusDisabled, to)
	if errors.Is(err, membership.ErrStateChanged) {
		return Employee{}, ErrInvalidTransition
	}
	if err != nil {
		return Employee{}, err
	}
	if to == membership.StatusInvited {
		if err := s.sendInvite(ctx, actor, updated); err != nil {
			_, _ = s.Members.Transition(context.WithoutCancel(ctx), shopID, m.ID, membership.StatusInvited, membership.StatusDisabled)
			return Employee{}, err
		}
		_ = s.Members.TouchInvited(ctx, shopID, m.ID)
		if updated, err = s.Members.FindInShop(ctx, shopID, m.ID); err != nil {
			return Employee{}, err
		}
	}
	s.record(ctx, actor, audit.ActionStaffEnabled, updated, map[string]any{"to": string(to)})
	return s.one(ctx, updated)
}

// ResendInvite emails a fresh invitation link (older links stop working).
// ErrAlreadyAccepted once the employee has joined; ErrInvalidTransition
// for a disabled membership.
func (s *Service) ResendInvite(ctx context.Context, actor Actor, shopID, id bson.ObjectID) (Employee, error) {
	m, err := s.editable(ctx, actor, shopID, id)
	if err != nil {
		return Employee{}, err
	}
	switch {
	case m.Joined():
		return Employee{}, ErrAlreadyAccepted
	case m.Status != membership.StatusInvited:
		return Employee{}, ErrInvalidTransition
	}
	if err := s.sendInvite(ctx, actor, m); err != nil {
		return Employee{}, err
	}
	_ = s.Members.TouchInvited(ctx, shopID, m.ID)
	s.record(ctx, actor, audit.ActionStaffInviteResent, m, nil)
	if fresh, err := s.Members.FindInShop(ctx, shopID, m.ID); err == nil {
		m = fresh
	}
	return s.one(ctx, m)
}

// editable loads a membership that employee endpoints may change: it
// exists in the shop, is not an owner's, and is not the caller's own.
func (s *Service) editable(ctx context.Context, actor Actor, shopID, id bson.ObjectID) (membership.Membership, error) {
	m, err := s.Members.FindInShop(ctx, shopID, id)
	if errors.Is(err, membership.ErrNotFound) {
		return membership.Membership{}, ErrNotFound
	}
	if err != nil {
		return membership.Membership{}, err
	}
	if m.Role != membership.RoleEmployee {
		return membership.Membership{}, ErrOwnerProtected
	}
	if (!actor.MembershipID.IsZero() && m.ID == actor.MembershipID) || (m.Joined() && m.UserID == actor.UserID) {
		return membership.Membership{}, ErrSelf
	}
	return m, nil
}

// ---- owner invitation (shop onboarding) ----

// OwnerContact is who receives a shop's owner invitation.
type OwnerContact struct {
	Name  string
	Email string // normalised
	Phone string // E.164 or empty
}

// InviteOwner creates the shop's invited owner membership and emails the
// invitation. Errors: ErrEmailTaken.
func (s *Service) InviteOwner(ctx context.Context, actor Actor, shopID bson.ObjectID, c OwnerContact) error {
	m, err := s.Members.CreateInvited(ctx, membership.InviteInput{
		ShopID: shopID, Email: c.Email, Name: c.Name, Phone: c.Phone, Role: membership.RoleOwner, InvitedBy: actor.UserID,
	})
	if errors.Is(err, membership.ErrDuplicate) {
		return ErrEmailTaken
	}
	if err != nil {
		return err
	}
	if err := s.sendInvite(ctx, actor, m); err != nil {
		if derr := s.Members.DiscardInvited(ctx, shopID, m.ID); derr != nil {
			err = errors.Join(err, derr)
		}
		return err
	}
	return nil
}

// ResendOwnerInvite emails the owner a fresh invitation, creating the
// owner membership first if the shop has none. ErrAlreadyAccepted once
// the owner has joined.
func (s *Service) ResendOwnerInvite(ctx context.Context, actor Actor, shopID bson.ObjectID, c OwnerContact) error {
	owners, err := s.Members.OwnersOf(ctx, []bson.ObjectID{shopID})
	if err != nil {
		return err
	}
	m, ok := owners[shopID]
	switch {
	case !ok:
		return s.InviteOwner(ctx, actor, shopID, c)
	case m.Joined():
		return ErrAlreadyAccepted
	case m.Status != membership.StatusInvited:
		return ErrInvalidTransition
	}
	if err := s.sendInvite(ctx, actor, m); err != nil {
		return err
	}
	return s.Members.TouchInvited(ctx, shopID, m.ID)
}

// OwnerStates derives each shop's owner account and invitation state.
func (s *Service) OwnerStates(ctx context.Context, shopIDs []bson.ObjectID) (map[bson.ObjectID]shop.OwnerState, error) {
	owners, err := s.Members.OwnersOf(ctx, shopIDs)
	if err != nil {
		return nil, err
	}
	ids := make([]bson.ObjectID, 0, len(owners))
	for _, m := range owners {
		ids = append(ids, m.ID)
	}
	latest, err := s.Invitations.LatestByMemberships(ctx, ids)
	if err != nil {
		return nil, err
	}
	now := s.now()
	out := make(map[bson.ObjectID]shop.OwnerState, len(owners))
	for shopID, m := range owners {
		st := shop.OwnerState{InvitationStatus: InvitationStatus(m, latestPtr(latest, m.ID), now)}
		if m.Joined() {
			uid := m.UserID
			st.UserID = &uid
		}
		out[shopID] = st
	}
	return out, nil
}

// InvitationStatus derives the invitation state of a membership: accepted
// once a user joined, pending while its newest invitation can still be
// used, expired otherwise (a new invitation is needed).
func InvitationStatus(m membership.Membership, latest *invitation.Invitation, now time.Time) shop.InvitationStatus {
	switch {
	case m.Joined():
		return shop.InvitationAccepted
	case m.Status == membership.StatusInvited && latest != nil && latest.StateAt(now) == invitation.StatePending:
		return shop.InvitationPending
	}
	return shop.InvitationExpired
}

func latestPtr(m map[bson.ObjectID]invitation.Invitation, id bson.ObjectID) *invitation.Invitation {
	if inv, ok := m[id]; ok {
		return &inv
	}
	return nil
}

// ---- rendering ----

func (s *Service) one(ctx context.Context, m membership.Membership) (Employee, error) {
	out, err := s.render(ctx, []membership.Membership{m})
	if err != nil {
		return Employee{}, err
	}
	return out[0], nil
}

func (s *Service) render(ctx context.Context, ms []membership.Membership) ([]Employee, error) {
	var userIDs, memberIDs []bson.ObjectID
	for _, m := range ms {
		memberIDs = append(memberIDs, m.ID)
		if m.Joined() {
			userIDs = append(userIDs, m.UserID)
		}
	}
	users, err := s.Users.FindByIDs(ctx, userIDs)
	if err != nil {
		return nil, err
	}
	byID := make(map[bson.ObjectID]user.User, len(users))
	for _, u := range users {
		byID[u.ID] = u
	}
	latest, err := s.Invitations.LatestByMemberships(ctx, memberIDs)
	if err != nil {
		return nil, err
	}
	now := s.now()
	out := make([]Employee, 0, len(ms))
	for _, m := range ms {
		e := Employee{
			MembershipID:     m.ID.Hex(),
			Name:             m.Name,
			Email:            m.Email,
			Role:             m.Role,
			Status:           m.Status,
			Permissions:      membership.Effective(m.Role, m.PermissionOverrides),
			Overrides:        overridesOrEmpty(m.PermissionOverrides),
			InvitedAt:        m.CreatedAt.UTC(),
			InvitationStatus: InvitationStatus(m, latestPtr(latest, m.ID), now),
		}
		if m.InvitedAt != nil {
			e.InvitedAt = m.InvitedAt.UTC()
		}
		phone := m.Phone
		if m.Joined() {
			uid := m.UserID.Hex()
			e.UserID = &uid
			if u, ok := byID[m.UserID]; ok {
				e.Name, e.Email, phone = u.Name, u.Email, u.Phone
			}
			if m.JoinedAt != nil {
				t := m.JoinedAt.UTC()
				e.JoinedAt = &t
			}
		}
		if phone != "" {
			e.Phone = &phone
		}
		out = append(out, e)
	}
	return out, nil
}

func overridesOrEmpty(o membership.Overrides) membership.Overrides {
	if o.Grant == nil {
		o.Grant = []string{}
	}
	if o.Revoke == nil {
		o.Revoke = []string{}
	}
	return o
}

func (s *Service) record(ctx context.Context, actor Actor, action string, m membership.Membership, summary map[string]any) {
	shopID := m.ShopID
	_ = s.Audit.Record(ctx, audit.Entry{
		ShopID: &shopID, Actor: actor.audit(), Action: action,
		Entity: &audit.Entity{Type: "membership", ID: m.ID}, Summary: summary,
	})
}

// ---- input helpers ----

func normalizeEmail(verr *validation.Error, field, v string) string {
	email := user.NormalizeEmail(v)
	if email == "" {
		verr.Add(field, "required", "This field is required.")
		return email
	}
	if addr, err := mail.ParseAddress(email); err != nil || addr.Address != email || len(email) > 254 {
		verr.Add(field, "email", "Must be a valid email address.")
	}
	return email
}

func normalizePhone(verr *validation.Error, field, v string) string {
	if strings.TrimSpace(v) == "" {
		return ""
	}
	p, err := user.NormalizePhone(v)
	if err != nil {
		verr.Add(field, "phone", "Enter a 10-digit mobile number or a number in +country format.")
		return ""
	}
	return p
}

// NormalizeOwnerContact validates the owner's invitation contact.
func NormalizeOwnerContact(name, email, phone string) (OwnerContact, error) {
	verr := &validation.Error{}
	c := OwnerContact{
		Name:  strings.Join(strings.Fields(name), " "),
		Email: normalizeEmail(verr, "owner.email", email),
		Phone: normalizePhone(verr, "owner.phone", phone),
	}
	return c, verr.OrNil()
}
