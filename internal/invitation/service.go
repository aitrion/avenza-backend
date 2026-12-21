package invitation

import (
	"context"
	"errors"
	"fmt"
	"net/mail"
	"strings"
	"time"

	"go.mongodb.org/mongo-driver/v2/bson"
	"go.uber.org/zap"

	"github.com/mr-keshavraj/avenza-backend/internal/audit"
	"github.com/mr-keshavraj/avenza-backend/internal/membership"
	"github.com/mr-keshavraj/avenza-backend/internal/notification"
	"github.com/mr-keshavraj/avenza-backend/internal/platform/password"
	"github.com/mr-keshavraj/avenza-backend/internal/platform/validation"
	"github.com/mr-keshavraj/avenza-backend/internal/shop"
	"github.com/mr-keshavraj/avenza-backend/internal/user"
)

// Store is the persistence the service needs (implemented by Repository).
type Store interface {
	Insert(ctx context.Context, inv Invitation) error
	FindByTokenHash(ctx context.Context, hash string) (Invitation, error)
	RevokePending(ctx context.Context, shopID bson.ObjectID, email string, now time.Time) error
	Consume(ctx context.Context, id bson.ObjectID, now time.Time) (bool, error)
	Unconsume(ctx context.Context, id bson.ObjectID, at time.Time) error
	SetAcceptedBy(ctx context.Context, id, userID bson.ObjectID) error
	LatestByMemberships(ctx context.Context, ids []bson.ObjectID) (map[bson.ObjectID]Invitation, error)
	RevokeForMembership(ctx context.Context, shopID, membershipID bson.ObjectID, now time.Time) error
}

// Users is what acceptance needs from the user module.
type Users interface {
	FindByEmail(ctx context.Context, email string) (user.User, error)
	CreateActive(ctx context.Context, a user.NewAccount) (user.User, error)
	ActivatePending(ctx context.Context, id bson.ObjectID, a user.NewAccount) (user.User, error)
	SetPhoneIfEmpty(ctx context.Context, id bson.ObjectID, rawPhone string) (user.User, error)
	PhoneAvailable(ctx context.Context, rawPhone string, except bson.ObjectID) error
}

// Memberships adds or activates the invited membership.
type Memberships interface {
	AddMember(ctx context.Context, in membership.AddInput) (membership.Membership, error)
	ActivateInvited(ctx context.Context, shopID, id, userID bson.ObjectID) (membership.Membership, error)
}

// Shops provides shop names.
type Shops interface {
	Summaries(ctx context.Context, ids []bson.ObjectID) (map[bson.ObjectID]shop.Summary, error)
}

// Mailer sends the invitation email.
type Mailer interface {
	SendInvitation(ctx context.Context, inv notification.InvitationEmail) error
}

// Hasher hashes new passwords and verifies an existing account's password.
type Hasher interface {
	Hash(ctx context.Context, pw string) (string, error)
	Verify(ctx context.Context, pw, encoded string) (ok, needsRehash bool, err error)
}

// Auditor records audit entries.
type Auditor interface {
	Record(ctx context.Context, e audit.Entry) error
}

// Deps are the service's collaborators.
type Deps struct {
	Store       Store
	Users       Users
	Memberships Memberships
	Shops       Shops
	Mailer      Mailer
	Hasher      Hasher
	Audit       Auditor
	Logger      *zap.Logger
}

// Service creates, previews and accepts invitations.
type Service struct {
	Deps
	now func() time.Time
}

// NewService creates the invitation service.
func NewService(d Deps) *Service {
	return &Service{Deps: d, now: func() time.Time { return time.Now().UTC().Truncate(time.Millisecond) }}
}

// CreateInput describes an invitation. Email is required; Name and Phone are
// optional and prefill the new account (the phone becomes a second login
// identifier).
type CreateInput struct {
	ShopID    bson.ObjectID
	Email     string
	Name      string
	Phone     string
	Role      membership.Role
	Overrides membership.Overrides
	InvitedBy bson.ObjectID
	// MembershipID links the invitation to an invited membership, which
	// acceptance activates (keeping that membership's role and overrides).
	MembershipID *bson.ObjectID
}

// Created is the result of Create. EmailSent is false when delivery failed
// (the invitation still exists; create a new one to resend).
type Created struct {
	Invitation Invitation
	EmailSent  bool
}

// Create stores an invitation (revoking older open ones for the same shop
// and email) and emails the link. Errors: validation errors, ErrShopNotFound.
func (s *Service) Create(ctx context.Context, in CreateInput) (Created, error) {
	email := user.NormalizeEmail(in.Email)
	if addr, err := mail.ParseAddress(email); err != nil || addr.Address != email {
		return Created{}, validation.Field("email", "email", "Must be a valid email address.")
	}
	if !in.Role.Valid() {
		return Created{}, validation.Field("role", "oneof", "Must be one of: owner, employee.")
	}
	if err := in.Overrides.Validate(); err != nil {
		return Created{}, validation.Field("permissionOverrides", "permission", "Contains an unknown permission.")
	}
	phone := ""
	if strings.TrimSpace(in.Phone) != "" {
		p, err := user.NormalizePhone(in.Phone)
		if err != nil {
			return Created{}, validation.Field("phone", "phone", "Enter a 10-digit mobile number or a number in +country format.")
		}
		phone = p
	}
	shops, err := s.Shops.Summaries(ctx, []bson.ObjectID{in.ShopID})
	if err != nil {
		return Created{}, err
	}
	sh, ok := shops[in.ShopID]
	if !ok {
		return Created{}, ErrShopNotFound
	}

	token, err := newToken()
	if err != nil {
		return Created{}, fmt.Errorf("invitation: token: %w", err)
	}
	now := s.now()
	inv := Invitation{
		ID: bson.NewObjectID(), ShopID: in.ShopID, MembershipID: in.MembershipID, Email: email, Phone: phone, Name: strings.TrimSpace(in.Name),
		Role: in.Role, PermissionOverrides: normalizeOverrides(in.Overrides), TokenHash: hashToken(token),
		InvitedBy: in.InvitedBy, ExpiresAt: now.Add(TTL), CreatedAt: now,
	}
	if err := s.Store.RevokePending(ctx, in.ShopID, email, now); err != nil {
		return Created{}, err
	}
	if err := s.Store.Insert(ctx, inv); err != nil {
		return Created{}, err
	}

	err = s.Mailer.SendInvitation(context.WithoutCancel(ctx), notification.InvitationEmail{
		To: email, Name: inv.Name, ShopName: sh.Name, Role: string(inv.Role), Token: token, ExpiresAt: inv.ExpiresAt,
	})
	if err != nil {
		s.Logger.Error("invitation email failed", zap.String("invitationId", inv.ID.Hex()), zap.Error(err))
	}
	return Created{Invitation: inv, EmailSent: err == nil}, nil
}

func normalizeOverrides(o membership.Overrides) membership.Overrides {
	if o.Grant == nil {
		o.Grant = []string{}
	}
	if o.Revoke == nil {
		o.Revoke = []string{}
	}
	return o
}

// Preview is what the accept page shows before the user acts.
type Preview struct {
	Email    string
	ShopName string
	Role     membership.Role
	// UserExists is true only for a verified account: then the token alone
	// accepts. Otherwise the user must choose a name and password.
	UserExists bool
	Name       string
}

// open loads an invitation that can still be accepted.
func (s *Service) open(ctx context.Context, token string) (Invitation, string, error) {
	if token == "" || len(token) > maxTokenLen {
		return Invitation{}, "", ErrNotFound
	}
	inv, err := s.Store.FindByTokenHash(ctx, hashToken(token))
	if err != nil {
		return Invitation{}, "", err
	}
	if inv.AcceptedAt != nil || inv.RevokedAt != nil {
		return Invitation{}, "", ErrNotFound
	}
	if !s.now().Before(inv.ExpiresAt) {
		return Invitation{}, "", ErrExpired
	}
	shops, err := s.Shops.Summaries(ctx, []bson.ObjectID{inv.ShopID})
	if err != nil {
		return Invitation{}, "", err
	}
	sh, ok := shops[inv.ShopID]
	if !ok {
		return Invitation{}, "", ErrNotFound
	}
	return inv, sh.Name, nil
}

// Preview describes an open invitation. Errors: ErrNotFound (unknown, used
// or revoked), ErrExpired.
func (s *Service) Preview(ctx context.Context, token string) (Preview, error) {
	inv, shopName, err := s.open(ctx, token)
	if err != nil {
		return Preview{}, err
	}
	p := Preview{Email: inv.Email, ShopName: shopName, Role: inv.Role, Name: inv.Name}
	u, err := s.Users.FindByEmail(ctx, inv.Email)
	switch {
	case err == nil && u.EmailVerified():
		p.UserExists = true
		p.Name = u.Name
	case err != nil && !errors.Is(err, user.ErrNotFound):
		return Preview{}, err
	}
	return p, nil
}

// AcceptInput is the accept request.
//
// No verified account for the invited email: Name and Password are
// required and create the account.
//
// A verified account exists: the caller must prove they own it, either with
// ActorUserID (the user of a valid Bearer token, matching the account) or
// with that account's Password. The token alone is never enough.
type AcceptInput struct {
	Token       string
	Name        string
	Phone       string
	Password    string
	ActorUserID bson.ObjectID // zero when the request carried no valid Bearer token
}

// Accept consumes the invitation, creates or activates the account if
// needed, and adds the membership. It returns the user to sign in.
// Errors: ErrNotFound, ErrExpired, ErrAccountDisabled, user.ErrPhoneTaken,
// validation errors.
func (s *Service) Accept(ctx context.Context, in AcceptInput) (user.User, error) {
	inv, _, err := s.open(ctx, in.Token)
	if err != nil {
		return user.User{}, err
	}

	existing, err := s.Users.FindByEmail(ctx, inv.Email)
	if err != nil && !errors.Is(err, user.ErrNotFound) {
		return user.User{}, err
	}
	found := err == nil
	verified := found && existing.EmailVerified()
	if verified && (in.ActorUserID.IsZero() || in.ActorUserID != existing.ID) {
		if in.Password == "" {
			return user.User{}, validation.Field("password", "required", "Enter the password of your existing AVENZA account.")
		}
		ok, _, err := s.Hasher.Verify(ctx, in.Password, existing.PasswordHash)
		if err != nil {
			return user.User{}, err
		}
		if !ok {
			return user.User{}, ErrInvalidCredentials
		}
	}
	if found && existing.Status == user.StatusDisabled {
		return user.User{}, ErrAccountDisabled
	}

	// Phone: explicit input wins; the invitation's phone is a best-effort default.
	phone, explicitPhone := strings.TrimSpace(in.Phone), strings.TrimSpace(in.Phone) != ""
	if !explicitPhone {
		phone = inv.Phone
	}
	if verified && existing.Phone != "" {
		phone = "" // never replace an existing phone here
	}
	if phone != "" {
		if err := s.Users.PhoneAvailable(ctx, phone, existing.ID); err != nil {
			if !explicitPhone && errors.Is(err, user.ErrPhoneTaken) {
				phone = ""
			} else {
				return user.User{}, err
			}
		}
	}

	var account user.NewAccount
	if !verified {
		name := strings.TrimSpace(in.Name)
		if name == "" {
			name = inv.Name
		}
		verr := &validation.Error{}
		if name == "" {
			verr.Add("name", "required", "This field is required.")
		}
		if in.Password == "" {
			verr.Add("password", "required", "This field is required.")
		} else if err := password.Validate(in.Password); err != nil {
			var pe *password.PolicyError
			if errors.As(err, &pe) {
				verr.Add("password", pe.Rule, pe.Message)
			}
		}
		if len(verr.Fields) > 0 {
			return user.User{}, verr
		}
		hash, err := s.Hasher.Hash(ctx, in.Password)
		if err != nil {
			return user.User{}, err
		}
		account = user.NewAccount{Name: name, Email: inv.Email, Phone: phone, PasswordHash: hash}
	}

	// Single use: consume before changing any account, undo if a later step fails.
	consumedAt := s.now()
	ok, err := s.Store.Consume(ctx, inv.ID, consumedAt)
	if err != nil {
		return user.User{}, err
	}
	if !ok {
		if !consumedAt.Before(inv.ExpiresAt) {
			return user.User{}, ErrExpired
		}
		return user.User{}, ErrNotFound
	}
	u, err := s.applyAccount(ctx, existing, found, verified, account, phone)
	if err == nil {
		if inv.MembershipID != nil {
			_, err = s.Memberships.ActivateInvited(ctx, inv.ShopID, *inv.MembershipID, u.ID)
			if errors.Is(err, membership.ErrNotFound) {
				err = ErrNotFound // the invite was cancelled (membership disabled) meanwhile
			}
		} else {
			_, err = s.Memberships.AddMember(ctx, membership.AddInput{
				ShopID: inv.ShopID, UserID: u.ID, Role: inv.Role, Overrides: inv.PermissionOverrides, InvitedBy: &inv.InvitedBy,
			})
		}
	}
	if err != nil {
		if uerr := s.Store.Unconsume(context.WithoutCancel(ctx), inv.ID, consumedAt); uerr != nil {
			s.Logger.Error("invitation unconsume failed", zap.String("invitationId", inv.ID.Hex()), zap.Error(uerr))
		}
		return user.User{}, err
	}

	if err := s.Store.SetAcceptedBy(ctx, inv.ID, u.ID); err != nil {
		s.Logger.Error("invitation acceptedBy update failed", zap.String("invitationId", inv.ID.Hex()), zap.Error(err))
	}
	shopID := inv.ShopID
	_ = s.Audit.Record(ctx, audit.Entry{
		ShopID:  &shopID,
		Actor:   &audit.Actor{UserID: u.ID, MembershipRole: string(inv.Role)},
		Action:  audit.ActionInvitationAccepted,
		Entity:  &audit.Entity{Type: "invitation", ID: inv.ID},
		Summary: map[string]any{"role": string(inv.Role), "newAccount": !verified},
	})
	return u, nil
}

func (s *Service) applyAccount(ctx context.Context, existing user.User, found, verified bool, account user.NewAccount, phone string) (user.User, error) {
	switch {
	case verified && phone != "":
		return s.Users.SetPhoneIfEmpty(ctx, existing.ID, phone)
	case verified:
		return existing, nil
	case found: // unverified account: the link proves ownership; replace its data
		return s.Users.ActivatePending(ctx, existing.ID, account)
	default:
		return s.Users.CreateActive(ctx, account)
	}
}

// LatestByMemberships returns the newest invitation of each membership.
func (s *Service) LatestByMemberships(ctx context.Context, ids []bson.ObjectID) (map[bson.ObjectID]Invitation, error) {
	return s.Store.LatestByMemberships(ctx, ids)
}

// RevokeForMembership revokes the membership's open invitations (when an
// invited employee is disabled, the link stops working).
func (s *Service) RevokeForMembership(ctx context.Context, shopID, membershipID bson.ObjectID) error {
	return s.Store.RevokeForMembership(ctx, shopID, membershipID, s.now())
}

// Now is the service clock (for deriving invitation states consistently).
func (s *Service) Now() time.Time { return s.now() }
