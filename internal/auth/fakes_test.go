package auth

import (
	"context"
	"slices"
	"strings"
	"sync"
	"time"

	"go.mongodb.org/mongo-driver/v2/bson"
	"go.uber.org/zap"

	"github.com/mr-keshavraj/avenza-backend/internal/audit"
	"github.com/mr-keshavraj/avenza-backend/internal/invitation"
	"github.com/mr-keshavraj/avenza-backend/internal/platform/ratelimit"
	"github.com/mr-keshavraj/avenza-backend/internal/platform/reqctx"
	"github.com/mr-keshavraj/avenza-backend/internal/user"
)

type clock struct {
	mu sync.Mutex
	t  time.Time
}

func (c *clock) now() time.Time {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.t
}

func (c *clock) advance(d time.Duration) {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.t = c.t.Add(d)
}

// ---- sessions ----

type fakeSessions struct {
	recs map[bson.ObjectID]*SessionRecord
}

func (f *fakeSessions) Insert(_ context.Context, s SessionRecord) error {
	f.recs[s.ID] = &s
	return nil
}

func (f *fakeSessions) FindByTokenHash(_ context.Context, hash string) (SessionRecord, error) {
	for _, r := range f.recs {
		if r.TokenHash == hash {
			return *r, nil
		}
	}
	return SessionRecord{}, errNotFound
}

func (f *fakeSessions) MarkReplaced(_ context.Context, id, newID bson.ObjectID, now time.Time) (bool, error) {
	r, ok := f.recs[id]
	if !ok || r.ReplacedBy != nil || r.RevokedAt != nil {
		return false, nil
	}
	r.ReplacedBy, r.ReplacedAt = &newID, &now
	return true, nil
}

func (f *fakeSessions) revokeWhere(now time.Time, match func(*SessionRecord) bool) {
	for _, r := range f.recs {
		if r.RevokedAt == nil && match(r) {
			t := now
			r.RevokedAt = &t
		}
	}
}

func (f *fakeSessions) RevokeFamily(_ context.Context, fam bson.ObjectID, now time.Time) error {
	f.revokeWhere(now, func(r *SessionRecord) bool { return r.FamilyID == fam })
	return nil
}

func (f *fakeSessions) RevokeAllForUser(_ context.Context, uid bson.ObjectID, now time.Time) error {
	f.revokeWhere(now, func(r *SessionRecord) bool { return r.UserID == uid })
	return nil
}

func (f *fakeSessions) RevokeAllForUserExcept(_ context.Context, uid, keep bson.ObjectID, now time.Time) error {
	f.revokeWhere(now, func(r *SessionRecord) bool { return r.UserID == uid && r.FamilyID != keep })
	return nil
}

func (f *fakeSessions) live(fam bson.ObjectID) int {
	n := 0
	for _, r := range f.recs {
		if r.FamilyID == fam && r.RevokedAt == nil && r.ReplacedBy == nil {
			n++
		}
	}
	return n
}

// ---- OTPs ----

type fakeOTPs struct{ recs []*OTPRecord }

func (f *fakeOTPs) Insert(_ context.Context, o OTPRecord) error {
	f.recs = append(f.recs, &o)
	return nil
}

func (f *fakeOTPs) Latest(_ context.Context, dest, purpose string) (OTPRecord, error) {
	for i := len(f.recs) - 1; i >= 0; i-- {
		if r := f.recs[i]; r.Destination == dest && r.Purpose == purpose {
			return *r, nil
		}
	}
	return OTPRecord{}, errNotFound
}

func (f *fakeOTPs) CountSince(_ context.Context, dest string, since time.Time) (int64, error) {
	var n int64
	for _, r := range f.recs {
		if r.Destination == dest && !r.CreatedAt.Before(since) {
			n++
		}
	}
	return n, nil
}

func (f *fakeOTPs) find(id bson.ObjectID) *OTPRecord {
	for _, r := range f.recs {
		if r.ID == id {
			return r
		}
	}
	return nil
}

func (f *fakeOTPs) IncrementAttempts(_ context.Context, id bson.ObjectID) (OTPRecord, bool, error) {
	r := f.find(id)
	if r == nil || r.ConsumedAt != nil || r.Attempts >= r.MaxAttempts {
		return OTPRecord{}, false, nil
	}
	r.Attempts++
	return *r, true, nil
}

func (f *fakeOTPs) Consume(_ context.Context, id bson.ObjectID, now time.Time) (bool, error) {
	r := f.find(id)
	if r == nil || r.ConsumedAt != nil {
		return false, nil
	}
	r.ConsumedAt = &now
	return true, nil
}

// ---- users ----

type fakeUsers struct{ byID map[bson.ObjectID]*user.User }

func (f *fakeUsers) GetByID(_ context.Context, id bson.ObjectID) (user.User, error) {
	if u, ok := f.byID[id]; ok {
		return *u, nil
	}
	return user.User{}, user.ErrNotFound
}

func (f *fakeUsers) FindByEmail(_ context.Context, email string) (user.User, error) {
	email = user.NormalizeEmail(email)
	for _, u := range f.byID {
		if u.Email == email {
			return *u, nil
		}
	}
	return user.User{}, user.ErrNotFound
}

func (f *fakeUsers) FindByIdentifier(ctx context.Context, identifier string) (user.User, error) {
	kind, v, ok := user.NormalizeIdentifier(identifier)
	if !ok {
		return user.User{}, user.ErrNotFound
	}
	if kind == user.IdentifierEmail {
		return f.FindByEmail(ctx, v)
	}
	for _, u := range f.byID {
		if u.Phone == v {
			return *u, nil
		}
	}
	return user.User{}, user.ErrNotFound
}

func (f *fakeUsers) phoneTaken(phone string, except bson.ObjectID) bool {
	for _, u := range f.byID {
		if phone != "" && u.Phone == phone && u.ID != except {
			return true
		}
	}
	return false
}

func (f *fakeUsers) CreatePending(_ context.Context, a user.NewAccount) (user.User, error) {
	phone, _ := user.NormalizePhone(a.Phone)
	if f.phoneTaken(phone, bson.ObjectID{}) {
		return user.User{}, user.ErrPhoneTaken
	}
	u := &user.User{ID: bson.NewObjectID(), Email: user.NormalizeEmail(a.Email), Phone: phone, Name: a.Name, PasswordHash: a.PasswordHash, Status: user.StatusPendingVerification}
	f.byID[u.ID] = u
	return *u, nil
}

func (f *fakeUsers) ReplacePending(_ context.Context, id bson.ObjectID, a user.NewAccount) (user.User, error) {
	u, ok := f.byID[id]
	if !ok || u.Status != user.StatusPendingVerification {
		return user.User{}, user.ErrNotFound
	}
	phone, _ := user.NormalizePhone(a.Phone)
	if f.phoneTaken(phone, id) {
		return user.User{}, user.ErrPhoneTaken
	}
	u.Name, u.Phone, u.PasswordHash = a.Name, phone, a.PasswordHash
	return *u, nil
}

func (f *fakeUsers) MarkEmailVerified(_ context.Context, id bson.ObjectID) (user.User, error) {
	u := f.byID[id]
	now := time.Now()
	if u.EmailVerifiedAt == nil {
		u.EmailVerifiedAt = &now
	}
	if u.Status == user.StatusPendingVerification {
		u.Status = user.StatusActive
	}
	return *u, nil
}

func (f *fakeUsers) SetPassword(ctx context.Context, id bson.ObjectID, hash string, verify bool) (user.User, error) {
	f.byID[id].PasswordHash = hash
	if verify {
		return f.MarkEmailVerified(ctx, id)
	}
	return *f.byID[id], nil
}

func (f *fakeUsers) RecordLogin(context.Context, bson.ObjectID) error { return nil }

func (f *fakeUsers) add(email, phone string, status user.Status) user.User {
	u := &user.User{ID: bson.NewObjectID(), Email: email, Phone: phone, Name: "Test", PasswordHash: "h:" + goodPassword, Status: status}
	if status != user.StatusPendingVerification {
		now := time.Now()
		u.EmailVerifiedAt = &now
	}
	f.byID[u.ID] = u
	return *u
}

// ---- hasher, mailer, audit, invitations ----

type fakeHasher struct {
	hashes, dummies int
	rehash          bool
}

func (h *fakeHasher) Hash(_ context.Context, pw string) (string, error) {
	h.hashes++
	return "h:" + pw, nil
}

func (h *fakeHasher) Verify(_ context.Context, pw, enc string) (bool, bool, error) {
	ok := enc == "h:"+pw
	return ok, ok && h.rehash, nil
}

func (h *fakeHasher) VerifyDummy(context.Context, string) { h.dummies++ }

type sentMail struct{ kind, to, code string }

type fakeMailer struct{ sent []sentMail }

func (m *fakeMailer) SendVerifyOTP(_ context.Context, to, _, code string, _ time.Duration) error {
	m.sent = append(m.sent, sentMail{"verify", to, code})
	return nil
}

func (m *fakeMailer) SendResetOTP(_ context.Context, to, _, code string, _ time.Duration) error {
	m.sent = append(m.sent, sentMail{"reset", to, code})
	return nil
}

func (m *fakeMailer) SendAlreadyRegistered(_ context.Context, to, _ string) error {
	m.sent = append(m.sent, sentMail{"exists", to, ""})
	return nil
}

// last returns the newest mail of a kind (tests use one recipient, asha@example.com).
func (m *fakeMailer) last(kind string) (sentMail, bool) {
	for i := len(m.sent) - 1; i >= 0; i-- {
		if m.sent[i].kind == kind && strings.EqualFold(m.sent[i].to, "asha@example.com") {
			return m.sent[i], true
		}
	}
	return sentMail{}, false
}

func (m *fakeMailer) count(kind string) int {
	n := 0
	for _, s := range m.sent {
		if s.kind == kind {
			n++
		}
	}
	return n
}

type fakeAudit struct{ entries []audit.Entry }

func (a *fakeAudit) Record(_ context.Context, e audit.Entry) error {
	a.entries = append(a.entries, e)
	return nil
}

func (a *fakeAudit) has(action string) bool {
	return slices.ContainsFunc(a.entries, func(e audit.Entry) bool { return e.Action == action })
}

type fakeInvitations struct{}

func (fakeInvitations) Preview(context.Context, string) (invitation.Preview, error) {
	return invitation.Preview{}, invitation.ErrNotFound
}

func (fakeInvitations) Accept(context.Context, invitation.AcceptInput) (user.User, error) {
	return user.User{}, invitation.ErrNotFound
}

// ---- harness ----

const (
	testAccessSecret = "access-secret-0123456789abcdefghijklmnopq"
	testOTPSecret    = "otp-secret-0123456789abcdefghijklmnopqrstu"
)

type harness struct {
	svc      *Service
	clock    *clock
	sessions *fakeSessions
	otps     *fakeOTPs
	users    *fakeUsers
	hasher   *fakeHasher
	mailer   *fakeMailer
	audit    *fakeAudit
}

func newHarness() *harness {
	h := &harness{
		clock:    &clock{t: time.Date(2026, 12, 21, 10, 0, 0, 0, time.UTC)},
		sessions: &fakeSessions{recs: map[bson.ObjectID]*SessionRecord{}},
		otps:     &fakeOTPs{},
		users:    &fakeUsers{byID: map[bson.ObjectID]*user.User{}},
		hasher:   &fakeHasher{},
		mailer:   &fakeMailer{},
		audit:    &fakeAudit{},
	}
	h.svc = NewService(Deps{
		Config:   DefaultConfig(testAccessSecret, "", testOTPSecret),
		Limits:   DefaultLimits(ratelimit.WithClock(h.clock.now)),
		Sessions: h.sessions, OTPs: h.otps, Users: h.users, Invitations: fakeInvitations{},
		Hasher: h.hasher, Mailer: h.mailer, Audit: h.audit, Logger: zap.NewNop(),
		Now: h.clock.now,
	})
	return h
}

// ctx returns a request context from the given IP.
func ctxFrom(ip string) context.Context {
	return reqctx.With(context.Background(), reqctx.Meta{IP: ip, RequestID: "req", Client: reqctx.ClientWeb})
}
