package invitation

import (
	"context"
	"errors"
	"strings"
	"testing"
	"time"

	"go.mongodb.org/mongo-driver/v2/bson"
	"go.uber.org/zap"

	"github.com/mr-keshavraj/avenza-backend/internal/audit"
	"github.com/mr-keshavraj/avenza-backend/internal/membership"
	"github.com/mr-keshavraj/avenza-backend/internal/notification"
	"github.com/mr-keshavraj/avenza-backend/internal/platform/validation"
	"github.com/mr-keshavraj/avenza-backend/internal/shop"
	"github.com/mr-keshavraj/avenza-backend/internal/user"
)

// ---- fakes ----

type fakeStore struct{ invs []*Invitation }

func (f *fakeStore) Insert(_ context.Context, inv Invitation) error {
	f.invs = append(f.invs, &inv)
	return nil
}

func (f *fakeStore) FindByTokenHash(_ context.Context, h string) (Invitation, error) {
	for _, i := range f.invs {
		if i.TokenHash == h {
			return *i, nil
		}
	}
	return Invitation{}, ErrNotFound
}

func (f *fakeStore) RevokePending(_ context.Context, shopID bson.ObjectID, email string, now time.Time) error {
	for _, i := range f.invs {
		if i.ShopID == shopID && i.Email == email && i.AcceptedAt == nil && i.RevokedAt == nil {
			t := now
			i.RevokedAt = &t
		}
	}
	return nil
}

func (f *fakeStore) find(id bson.ObjectID) *Invitation {
	for _, i := range f.invs {
		if i.ID == id {
			return i
		}
	}
	return nil
}

func (f *fakeStore) Consume(_ context.Context, id bson.ObjectID, now time.Time) (bool, error) {
	i := f.find(id)
	if i == nil || i.AcceptedAt != nil || i.RevokedAt != nil || !now.Before(i.ExpiresAt) {
		return false, nil
	}
	i.AcceptedAt = &now
	return true, nil
}

func (f *fakeStore) Unconsume(_ context.Context, id bson.ObjectID, _ time.Time) error {
	f.find(id).AcceptedAt = nil
	return nil
}

func (f *fakeStore) SetAcceptedBy(_ context.Context, id, uid bson.ObjectID) error {
	f.find(id).AcceptedBy = &uid
	return nil
}

func (f *fakeStore) LatestByMemberships(_ context.Context, ids []bson.ObjectID) (map[bson.ObjectID]Invitation, error) {
	out := map[bson.ObjectID]Invitation{}
	for _, i := range f.invs {
		if i.MembershipID == nil {
			continue
		}
		for _, id := range ids {
			if *i.MembershipID == id {
				if cur, ok := out[id]; !ok || !i.CreatedAt.Before(cur.CreatedAt) {
					out[id] = *i
				}
			}
		}
	}
	return out, nil
}

func (f *fakeStore) RevokeForMembership(_ context.Context, _, membershipID bson.ObjectID, now time.Time) error {
	for _, i := range f.invs {
		if i.MembershipID != nil && *i.MembershipID == membershipID && i.AcceptedAt == nil && i.RevokedAt == nil {
			t := now
			i.RevokedAt = &t
		}
	}
	return nil
}

type fakeUsers struct {
	byEmail   map[string]*user.User
	createErr error
}

func (f *fakeUsers) FindByEmail(_ context.Context, email string) (user.User, error) {
	if u, ok := f.byEmail[email]; ok {
		return *u, nil
	}
	return user.User{}, user.ErrNotFound
}

func (f *fakeUsers) CreateActive(_ context.Context, a user.NewAccount) (user.User, error) {
	if f.createErr != nil {
		return user.User{}, f.createErr
	}
	now := time.Now()
	phone, _ := user.NormalizePhone(a.Phone)
	u := &user.User{ID: bson.NewObjectID(), Email: a.Email, Name: a.Name, Phone: phone, PasswordHash: a.PasswordHash, Status: user.StatusActive, EmailVerifiedAt: &now}
	f.byEmail[a.Email] = u
	return *u, nil
}

func (f *fakeUsers) ActivatePending(_ context.Context, id bson.ObjectID, a user.NewAccount) (user.User, error) {
	for _, u := range f.byEmail {
		if u.ID == id {
			now := time.Now()
			u.Name, u.PasswordHash, u.Status, u.EmailVerifiedAt = a.Name, a.PasswordHash, user.StatusActive, &now
			return *u, nil
		}
	}
	return user.User{}, user.ErrNotFound
}

func (f *fakeUsers) SetPhoneIfEmpty(_ context.Context, id bson.ObjectID, raw string) (user.User, error) {
	for _, u := range f.byEmail {
		if u.ID == id {
			if u.Phone == "" {
				u.Phone, _ = user.NormalizePhone(raw)
			}
			return *u, nil
		}
	}
	return user.User{}, user.ErrNotFound
}

func (f *fakeUsers) PhoneAvailable(_ context.Context, raw string, except bson.ObjectID) error {
	p, err := user.NormalizePhone(raw)
	if err != nil {
		return validation.Field("phone", "phone", "bad")
	}
	for _, u := range f.byEmail {
		if u.Phone == p && u.ID != except {
			return user.ErrPhoneTaken
		}
	}
	return nil
}

type fakeMembers struct {
	added       []membership.AddInput
	activated   []bson.ObjectID
	err         error
	activateErr error
}

func (f *fakeMembers) ActivateInvited(_ context.Context, _, id, _ bson.ObjectID) (membership.Membership, error) {
	if f.activateErr != nil {
		return membership.Membership{}, f.activateErr
	}
	f.activated = append(f.activated, id)
	return membership.Membership{}, nil
}

func (f *fakeMembers) AddMember(_ context.Context, in membership.AddInput) (membership.Membership, error) {
	if f.err != nil {
		return membership.Membership{}, f.err
	}
	f.added = append(f.added, in)
	return membership.Membership{}, nil
}

type fakeShops map[bson.ObjectID]shop.Summary

func (f fakeShops) Summaries(_ context.Context, ids []bson.ObjectID) (map[bson.ObjectID]shop.Summary, error) {
	out := map[bson.ObjectID]shop.Summary{}
	for _, id := range ids {
		if s, ok := f[id]; ok {
			out[id] = s
		}
	}
	return out, nil
}

type fakeMailer struct{ last notification.InvitationEmail }

func (m *fakeMailer) SendInvitation(_ context.Context, inv notification.InvitationEmail) error {
	m.last = inv
	return nil
}

type fakeHasher struct{}

func (fakeHasher) Hash(_ context.Context, pw string) (string, error) { return "h:" + pw, nil }
func (fakeHasher) Verify(_ context.Context, pw, enc string) (bool, bool, error) {
	return enc == "h:"+pw, false, nil
}

type fakeAudit struct{ actions []string }

func (a *fakeAudit) Record(_ context.Context, e audit.Entry) error {
	a.actions = append(a.actions, e.Action)
	return nil
}

// ---- harness ----

type harness struct {
	svc     *Service
	store   *fakeStore
	users   *fakeUsers
	members *fakeMembers
	mailer  *fakeMailer
	audit   *fakeAudit
	shopID  bson.ObjectID
	now     time.Time
}

func newHarness() *harness {
	h := &harness{
		store: &fakeStore{}, users: &fakeUsers{byEmail: map[string]*user.User{}}, members: &fakeMembers{},
		mailer: &fakeMailer{}, audit: &fakeAudit{}, shopID: bson.NewObjectID(),
		now: time.Date(2026, 12, 21, 10, 0, 0, 0, time.UTC),
	}
	h.svc = NewService(Deps{
		Store: h.store, Users: h.users, Memberships: h.members,
		Shops:  fakeShops{h.shopID: {ID: h.shopID, Name: "Sharma Kirana", Status: shop.StatusActive, Valid: true, Access: shop.AccessOK}},
		Mailer: h.mailer, Hasher: fakeHasher{}, Audit: h.audit, Logger: zap.NewNop(),
	})
	h.svc.now = func() time.Time { return h.now }
	return h
}

// invite creates an invitation and returns the plain token from the email.
func (h *harness) invite(t *testing.T, email, phone string, role membership.Role) string {
	t.Helper()
	res, err := h.svc.Create(context.Background(), CreateInput{ShopID: h.shopID, Email: email, Phone: phone, Role: role, InvitedBy: bson.NewObjectID()})
	if err != nil {
		t.Fatalf("create: %v", err)
	}
	if !res.EmailSent || h.mailer.last.Token == "" || res.Invitation.TokenHash == h.mailer.last.Token {
		t.Fatalf("invitation email/token wrong: %+v", res)
	}
	return h.mailer.last.Token
}

func (h *harness) addUser(email string, verified bool, status user.Status) *user.User {
	u := &user.User{ID: bson.NewObjectID(), Email: email, Name: "Existing", PasswordHash: "h:existing-pass", Status: status}
	if verified {
		now := time.Now()
		u.EmailVerifiedAt = &now
	}
	h.users.byEmail[email] = u
	return u
}

// ---- tests ----

func TestCreateValidation(t *testing.T) {
	h := newHarness()
	tests := []struct {
		name string
		in   CreateInput
		want error
	}{
		{"bad email", CreateInput{ShopID: h.shopID, Email: "nope", Role: membership.RoleOwner}, &validation.Error{}},
		{"bad role", CreateInput{ShopID: h.shopID, Email: "a@example.com", Role: "manager"}, &validation.Error{}},
		{"bad phone", CreateInput{ShopID: h.shopID, Email: "a@example.com", Phone: "123", Role: membership.RoleOwner}, &validation.Error{}},
		{"unknown permission", CreateInput{ShopID: h.shopID, Email: "a@example.com", Role: membership.RoleEmployee, Overrides: membership.Overrides{Grant: []string{"x"}}}, &validation.Error{}},
		{"unknown shop", CreateInput{ShopID: bson.NewObjectID(), Email: "a@example.com", Role: membership.RoleOwner}, ErrShopNotFound},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			_, err := h.svc.Create(context.Background(), tt.in)
			var verr *validation.Error
			if wantValidation(tt.want) {
				if !errors.As(err, &verr) {
					t.Fatalf("err = %v, want a validation error", err)
				}
				return
			}
			if !errors.Is(err, tt.want) {
				t.Fatalf("err = %v, want %v", err, tt.want)
			}
		})
	}
}

func TestCreateRevokesOlderInvites(t *testing.T) {
	h := newHarness()
	first := h.invite(t, "Ravi@Example.com", "", membership.RoleOwner)
	second := h.invite(t, "ravi@example.com", "", membership.RoleOwner)
	if _, err := h.svc.Preview(context.Background(), first); !errors.Is(err, ErrNotFound) {
		t.Errorf("older invite still open: %v", err)
	}
	if p, err := h.svc.Preview(context.Background(), second); err != nil || p.Email != "ravi@example.com" || p.ShopName != "Sharma Kirana" || p.UserExists {
		t.Errorf("preview = %+v, %v", p, err)
	}
	if !strings.Contains(h.mailer.last.ShopName, "Sharma") {
		t.Error("email lacks the shop name")
	}
}

func TestAcceptNewUser(t *testing.T) {
	h := newHarness()
	tok := h.invite(t, "ravi@example.com", "9876543210", membership.RoleEmployee)

	var verr *validation.Error
	if _, err := h.svc.Accept(context.Background(), AcceptInput{Token: tok}); !errors.As(err, &verr) || len(verr.Fields) != 2 {
		t.Fatalf("missing name and password: err = %v", err)
	}
	if _, err := h.svc.Accept(context.Background(), AcceptInput{Token: tok, Name: "Ravi", Password: "password123"}); !errors.As(err, &verr) || verr.Fields[0].Rule != "common" {
		t.Fatalf("common password: err = %v", err)
	}
	u, err := h.svc.Accept(context.Background(), AcceptInput{Token: tok, Name: "Ravi", Password: "a-good-password"})
	if err != nil {
		t.Fatal(err)
	}
	if u.Status != user.StatusActive || !u.EmailVerified() || u.Phone != "+919876543210" {
		t.Errorf("user = %+v (invitation phone should be applied)", u)
	}
	if len(h.members.added) != 1 || h.members.added[0].Role != membership.RoleEmployee || h.members.added[0].ShopID != h.shopID {
		t.Errorf("memberships = %+v", h.members.added)
	}
	if len(h.audit.actions) != 1 || h.audit.actions[0] != audit.ActionInvitationAccepted {
		t.Errorf("audit = %v", h.audit.actions)
	}
	if _, err := h.svc.Accept(context.Background(), AcceptInput{Token: tok, Name: "Ravi", Password: "a-good-password"}); !errors.Is(err, ErrNotFound) {
		t.Errorf("second accept: err = %v, want ErrNotFound (single use)", err)
	}
}

func TestAcceptExistingUserRequiresProof(t *testing.T) {
	tests := []struct {
		name    string
		in      func(u *user.User) AcceptInput
		wantErr error
	}{
		{"token alone is refused", func(*user.User) AcceptInput { return AcceptInput{} }, &validation.Error{}},
		{"wrong password", func(*user.User) AcceptInput { return AcceptInput{Password: "not-the-password"} }, ErrInvalidCredentials},
		{"someone else's bearer token, no password", func(*user.User) AcceptInput { return AcceptInput{ActorUserID: bson.NewObjectID()} }, &validation.Error{}},
		{"correct password", func(*user.User) AcceptInput { return AcceptInput{Password: "existing-pass"} }, nil},
		{"bearer token of the same account", func(u *user.User) AcceptInput { return AcceptInput{ActorUserID: u.ID} }, nil},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			h := newHarness()
			u := h.addUser("ravi@example.com", true, user.StatusActive)
			tok := h.invite(t, "ravi@example.com", "", membership.RoleOwner)
			if p, _ := h.svc.Preview(context.Background(), tok); !p.UserExists {
				t.Fatal("preview should report an existing user")
			}
			in := tt.in(u)
			in.Token = tok
			got, err := h.svc.Accept(context.Background(), in)
			if wantValidation(tt.wantErr) {
				var verr *validation.Error
				if !errors.As(err, &verr) || verr.Fields[0].Field != "password" {
					t.Fatalf("err = %v, want password required", err)
				}
			} else if !errors.Is(err, tt.wantErr) {
				t.Fatalf("err = %v, want %v", err, tt.wantErr)
			}
			if tt.wantErr != nil {
				if len(h.members.added) != 0 {
					t.Error("membership added without proof of ownership")
				}
				if _, err := h.svc.Preview(context.Background(), tok); err != nil {
					t.Errorf("a refused accept consumed the invitation: %v", err)
				}
				return
			}
			if got.ID != u.ID || got.PasswordHash != "h:existing-pass" || len(h.members.added) != 1 {
				t.Errorf("accept changed the account or skipped the membership: %+v", got)
			}
		})
	}
}

func TestAcceptPendingAccountIsTakenOver(t *testing.T) {
	h := newHarness()
	pending := h.addUser("ravi@example.com", false, user.StatusPendingVerification)
	tok := h.invite(t, "ravi@example.com", "", membership.RoleOwner)
	if p, _ := h.svc.Preview(context.Background(), tok); p.UserExists {
		t.Fatal("an unverified account must not count as existing")
	}
	u, err := h.svc.Accept(context.Background(), AcceptInput{Token: tok, Name: "Ravi", Password: "a-good-password"})
	if err != nil {
		t.Fatal(err)
	}
	if u.ID != pending.ID || u.PasswordHash != "h:a-good-password" || u.Status != user.StatusActive {
		t.Errorf("pending account not activated with the new password: %+v", u)
	}
}

func TestAcceptFailures(t *testing.T) {
	t.Run("expired", func(t *testing.T) {
		h := newHarness()
		tok := h.invite(t, "ravi@example.com", "", membership.RoleOwner)
		h.now = h.now.Add(TTL)
		if _, err := h.svc.Preview(context.Background(), tok); !errors.Is(err, ErrExpired) {
			t.Errorf("preview: %v", err)
		}
		if _, err := h.svc.Accept(context.Background(), AcceptInput{Token: tok, Name: "R", Password: "a-good-password"}); !errors.Is(err, ErrExpired) {
			t.Errorf("accept: %v", err)
		}
	})
	t.Run("unknown and oversized tokens", func(t *testing.T) {
		h := newHarness()
		for _, tok := range []string{"", "nope", strings.Repeat("a", 200)} {
			if _, err := h.svc.Preview(context.Background(), tok); !errors.Is(err, ErrNotFound) {
				t.Errorf("Preview(%q): %v", tok, err)
			}
		}
	})
	t.Run("disabled account", func(t *testing.T) {
		h := newHarness()
		h.addUser("ravi@example.com", true, user.StatusDisabled)
		tok := h.invite(t, "ravi@example.com", "", membership.RoleOwner)
		if _, err := h.svc.Accept(context.Background(), AcceptInput{Token: tok, Password: "existing-pass"}); !errors.Is(err, ErrAccountDisabled) {
			t.Errorf("err = %v", err)
		}
	})
	t.Run("explicit phone of another account", func(t *testing.T) {
		h := newHarness()
		other := h.addUser("other@example.com", true, user.StatusActive)
		other.Phone = "+919876543210"
		tok := h.invite(t, "ravi@example.com", "", membership.RoleOwner)
		if _, err := h.svc.Accept(context.Background(), AcceptInput{Token: tok, Name: "R", Password: "a-good-password", Phone: "9876543210"}); !errors.Is(err, user.ErrPhoneTaken) {
			t.Errorf("err = %v", err)
		}
	})
	t.Run("invitation phone taken by another account is dropped", func(t *testing.T) {
		h := newHarness()
		other := h.addUser("other@example.com", true, user.StatusActive)
		other.Phone = "+919876543210"
		tok := h.invite(t, "ravi@example.com", "9876543210", membership.RoleOwner)
		u, err := h.svc.Accept(context.Background(), AcceptInput{Token: tok, Name: "R", Password: "a-good-password"})
		if err != nil || u.Phone != "" {
			t.Errorf("user = %+v, err = %v", u, err)
		}
	})
	t.Run("a failure after consuming restores the invitation", func(t *testing.T) {
		h := newHarness()
		tok := h.invite(t, "ravi@example.com", "", membership.RoleOwner)
		h.members.err = errors.New("db down")
		if _, err := h.svc.Accept(context.Background(), AcceptInput{Token: tok, Name: "R", Password: "a-good-password"}); err == nil {
			t.Fatal("expected an error")
		}
		if _, err := h.svc.Preview(context.Background(), tok); err != nil {
			t.Errorf("invitation not restored after a failed accept: %v", err)
		}
	})
}

// wantValidation reports whether a table case expects a *validation.Error.
func wantValidation(want error) bool {
	var probe *validation.Error
	return errors.As(want, &probe)
}

func TestAcceptActivatesInvitedMembership(t *testing.T) {
	h := newHarness()
	ctx := context.Background()
	mid := bson.NewObjectID()
	if _, err := h.svc.Create(ctx, CreateInput{ShopID: h.shopID, Email: "asha@example.com", Role: membership.RoleEmployee, InvitedBy: bson.NewObjectID(), MembershipID: &mid}); err != nil {
		t.Fatal(err)
	}
	tok := h.mailer.last.Token
	if _, err := h.svc.Accept(ctx, AcceptInput{Token: tok, Name: "Asha", Password: "a-good-password"}); err != nil {
		t.Fatal(err)
	}
	if len(h.members.activated) != 1 || h.members.activated[0] != mid || len(h.members.added) != 0 {
		t.Fatalf("activated %v, added %v; want only the invited membership activated", h.members.activated, h.members.added)
	}
	latest, _ := h.svc.LatestByMemberships(ctx, []bson.ObjectID{mid})
	if latest[mid].StateAt(h.now) != StateAccepted {
		t.Errorf("state = %s, want accepted", latest[mid].StateAt(h.now))
	}
}

func TestAcceptCancelledMembershipUnconsumes(t *testing.T) {
	h := newHarness()
	ctx := context.Background()
	mid := bson.NewObjectID()
	if _, err := h.svc.Create(ctx, CreateInput{ShopID: h.shopID, Email: "asha@example.com", Role: membership.RoleEmployee, InvitedBy: bson.NewObjectID(), MembershipID: &mid}); err != nil {
		t.Fatal(err)
	}
	h.members.activateErr = membership.ErrNotFound
	if _, err := h.svc.Accept(ctx, AcceptInput{Token: h.mailer.last.Token, Name: "Asha", Password: "a-good-password"}); !errors.Is(err, ErrNotFound) {
		t.Fatalf("err = %v, want ErrNotFound", err)
	}
	if h.store.invs[0].AcceptedAt != nil {
		t.Error("invitation stayed consumed after a failed activation")
	}
}

func TestInvitationStateAt(t *testing.T) {
	now := time.Date(2026, 12, 21, 10, 0, 0, 0, time.UTC)
	past, future := now.Add(-time.Hour), now.Add(time.Hour)
	tests := []struct {
		inv  Invitation
		want State
	}{
		{Invitation{ExpiresAt: future}, StatePending},
		{Invitation{ExpiresAt: now}, StateExpired},
		{Invitation{ExpiresAt: future, RevokedAt: &past}, StateExpired},
		{Invitation{ExpiresAt: past, AcceptedAt: &past}, StateAccepted},
	}
	for i, tt := range tests {
		if got := tt.inv.StateAt(now); got != tt.want {
			t.Errorf("%d: got %s, want %s", i, got, tt.want)
		}
	}
}
