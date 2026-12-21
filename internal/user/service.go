package user

import (
	"context"
	"errors"
	"regexp"
	"strings"
	"time"

	"go.mongodb.org/mongo-driver/v2/bson"

	"github.com/mr-keshavraj/avenza-backend/internal/audit"
	"github.com/mr-keshavraj/avenza-backend/internal/platform/validation"
)

// Auditor records audit entries.
type Auditor interface {
	Record(ctx context.Context, e audit.Entry) error
}

// Service implements user rules. Other modules call it through interfaces
// they define; they never touch the users collection.
type Service struct {
	repo  *Repository
	audit Auditor
	now   func() time.Time
}

// NewService creates the user service.
func NewService(repo *Repository, auditor Auditor) *Service {
	return &Service{repo: repo, audit: auditor, now: func() time.Time { return time.Now().UTC().Truncate(time.Millisecond) }}
}

// NewAccount is the data for a new or re-registered account. Phone is raw
// client input (optional); it is normalised here.
type NewAccount struct {
	Name         string
	Email        string
	Phone        string
	PasswordHash string
}

// invalidPhone is the validation error for an unparseable phone number.
func invalidPhone() error {
	return validation.Field("phone", "phone", "Enter a 10-digit mobile number or a number in +country format.")
}

// normalizeOptionalPhone returns "" for an empty input.
func normalizeOptionalPhone(raw string) (string, error) {
	if strings.TrimSpace(raw) == "" {
		return "", nil
	}
	p, err := NormalizePhone(raw)
	if err != nil {
		return "", invalidPhone()
	}
	return p, nil
}

// GetByID loads a user.
func (s *Service) GetByID(ctx context.Context, id bson.ObjectID) (User, error) {
	return s.repo.FindByID(ctx, id)
}

// FindByEmail loads a user by email (any case).
func (s *Service) FindByEmail(ctx context.Context, email string) (User, error) {
	return s.repo.FindByEmail(ctx, NormalizeEmail(email))
}

// FindByIdentifier loads a user by email or phone. An identifier that is
// neither gives ErrNotFound.
func (s *Service) FindByIdentifier(ctx context.Context, identifier string) (User, error) {
	kind, value, ok := NormalizeIdentifier(identifier)
	switch {
	case !ok:
		return User{}, ErrNotFound
	case kind == IdentifierEmail:
		return s.repo.FindByEmail(ctx, value)
	default:
		return s.repo.FindByPhone(ctx, value)
	}
}

func (s *Service) newUser(a NewAccount, status Status) (User, error) {
	phone, err := normalizeOptionalPhone(a.Phone)
	if err != nil {
		return User{}, err
	}
	now := s.now()
	u := User{
		ID: bson.NewObjectID(), Email: NormalizeEmail(a.Email), Phone: phone, Name: strings.TrimSpace(a.Name),
		PasswordHash: a.PasswordHash, Status: status, CreatedAt: now, UpdatedAt: now,
	}
	if status == StatusActive {
		u.EmailVerifiedAt = &now
	}
	return u, nil
}

// CreatePending creates an account awaiting email verification.
func (s *Service) CreatePending(ctx context.Context, a NewAccount) (User, error) {
	u, err := s.newUser(a, StatusPendingVerification)
	if err != nil {
		return User{}, err
	}
	if err := s.repo.Insert(ctx, u); err != nil {
		return User{}, err
	}
	return u, nil
}

// CreateActive creates a verified, active account (an invitation link proved
// email ownership).
func (s *Service) CreateActive(ctx context.Context, a NewAccount) (User, error) {
	u, err := s.newUser(a, StatusActive)
	if err != nil {
		return User{}, err
	}
	if err := s.repo.Insert(ctx, u); err != nil {
		return User{}, err
	}
	return u, nil
}

// ReplacePending overwrites a pending account's name, phone and password.
func (s *Service) ReplacePending(ctx context.Context, id bson.ObjectID, a NewAccount) (User, error) {
	phone, err := normalizeOptionalPhone(a.Phone)
	if err != nil {
		return User{}, err
	}
	return s.repo.ReplacePending(ctx, id, strings.TrimSpace(a.Name), phone, a.PasswordHash, s.now())
}

// ActivatePending verifies and activates a pending account with new data.
func (s *Service) ActivatePending(ctx context.Context, id bson.ObjectID, a NewAccount) (User, error) {
	phone, err := normalizeOptionalPhone(a.Phone)
	if err != nil {
		return User{}, err
	}
	return s.repo.ActivatePending(ctx, id, strings.TrimSpace(a.Name), phone, a.PasswordHash, s.now())
}

// MarkEmailVerified verifies the email and activates a pending account.
func (s *Service) MarkEmailVerified(ctx context.Context, id bson.ObjectID) (User, error) {
	return s.repo.MarkEmailVerified(ctx, id, s.now())
}

// SetPassword stores a new password hash; verifyEmail also verifies the
// email (a reset code proves ownership).
func (s *Service) SetPassword(ctx context.Context, id bson.ObjectID, hash string, verifyEmail bool) (User, error) {
	return s.repo.SetPassword(ctx, id, hash, verifyEmail, s.now())
}

// RecordLogin stores the login time.
func (s *Service) RecordLogin(ctx context.Context, id bson.ObjectID) error {
	return s.repo.SetLastLogin(ctx, id, s.now())
}

// PhoneAvailable reports ErrPhoneTaken when the (raw) phone belongs to an
// account other than except, or a validation error when it is invalid.
func (s *Service) PhoneAvailable(ctx context.Context, raw string, except bson.ObjectID) error {
	phone, err := normalizeOptionalPhone(raw)
	if err != nil || phone == "" {
		return err
	}
	u, err := s.repo.FindByPhone(ctx, phone)
	switch {
	case errors.Is(err, ErrNotFound):
		return nil
	case err != nil:
		return err
	case u.ID == except:
		return nil
	default:
		return ErrPhoneTaken
	}
}

// SetPhoneIfEmpty sets the (raw) phone when the user has none.
func (s *Service) SetPhoneIfEmpty(ctx context.Context, id bson.ObjectID, raw string) (User, error) {
	phone, err := normalizeOptionalPhone(raw)
	if err != nil {
		return User{}, err
	}
	if phone == "" {
		return s.repo.FindByID(ctx, id)
	}
	return s.repo.SetPhoneIfEmpty(ctx, id, phone, s.now())
}

// ProfileUpdate is a partial profile change. Nil fields are unchanged; an
// empty Phone removes the phone.
type ProfileUpdate struct {
	Name  *string
	Phone *string
}

// UpdateProfile applies a partial profile change.
func (s *Service) UpdateProfile(ctx context.Context, id bson.ObjectID, in ProfileUpdate) (User, error) {
	var name, phone *string
	if in.Name != nil {
		n := strings.TrimSpace(*in.Name)
		if n == "" {
			return User{}, validation.Field("name", "required", "This field is required.")
		}
		name = &n
	}
	if in.Phone != nil {
		p, err := normalizeOptionalPhone(*in.Phone)
		if err != nil {
			return User{}, err
		}
		phone = &p
	}
	return s.repo.UpdateProfile(ctx, id, name, phone, s.now())
}

// EnsureSuperAdmin creates a Super Admin account. If a Super Admin with this
// email already exists it is returned unchanged (created=false). An existing
// account without the role gives ErrRoleConflict.
func (s *Service) EnsureSuperAdmin(ctx context.Context, email, name, hash string) (User, bool, error) {
	email = NormalizeEmail(email)
	existing, err := s.repo.FindByEmail(ctx, email)
	switch {
	case err == nil && existing.PlatformRole == PlatformRoleSuperAdmin:
		return existing, false, nil
	case err == nil:
		return User{}, false, ErrRoleConflict
	case !errors.Is(err, ErrNotFound):
		return User{}, false, err
	}

	u, err := s.newUser(NewAccount{Name: name, Email: email, PasswordHash: hash}, StatusActive)
	if err != nil {
		return User{}, false, err
	}
	u.PlatformRole = PlatformRoleSuperAdmin
	if err := s.repo.Insert(ctx, u); err != nil {
		if errors.Is(err, ErrEmailTaken) { // created concurrently
			return s.EnsureSuperAdmin(ctx, email, name, hash)
		}
		return User{}, false, err
	}
	_ = s.audit.Record(ctx, audit.Entry{
		Action:  audit.ActionSuperAdminCreated,
		Entity:  &audit.Entity{Type: "user", ID: u.ID},
		Summary: bson.M{"via": "cli"},
	})
	return u, true, nil
}

// FindByIDs loads several users (password hashes are not loaded).
func (s *Service) FindByIDs(ctx context.Context, ids []bson.ObjectID) ([]User, error) {
	return s.repo.FindByIDs(ctx, ids)
}

// CustomerQuery lists customer accounts for the platform admin.
type CustomerQuery struct {
	// Q matches name, email or phone (case-insensitive substring).
	Q string
	// StaffIDs are users with a shop membership; they are not customers.
	StaffIDs    []bson.ObjectID
	Skip, Limit int64
}

// maxCustomerQueryLen bounds the search text.
const maxCustomerQueryLen = 100

// ListCustomers lists users with no platform role and no shop membership.
func (s *Service) ListCustomers(ctx context.Context, q CustomerQuery) ([]User, int64, error) {
	text := strings.Join(strings.Fields(q.Q), " ")
	if len([]rune(text)) > maxCustomerQueryLen {
		return nil, 0, validation.Field("q", "max", "Must be at most 100 characters.")
	}
	return s.repo.ListCustomers(ctx, CustomerFilter{ExcludeIDs: q.StaffIDs, Search: customerSearch(text)}, q.Skip, q.Limit)
}

// CountCustomers counts customers, optionally only those created since a time.
func (s *Service) CountCustomers(ctx context.Context, staffIDs []bson.ObjectID, since *time.Time) (int64, error) {
	return s.repo.CountCustomers(ctx, CustomerFilter{ExcludeIDs: staffIDs, CreatedSince: since})
}

// customerSearch builds the $or clauses for a customer search. The text is
// matched literally; a phone-like search also matches without separators.
func customerSearch(text string) bson.A {
	if text == "" {
		return nil
	}
	patterns := []string{regexp.QuoteMeta(text)}
	var digits strings.Builder
	for _, r := range text {
		if r >= '0' && r <= '9' {
			digits.WriteRune(r)
		}
	}
	if d := digits.String(); len(d) >= 4 && len(d) != len(text) {
		patterns = append(patterns, regexp.QuoteMeta(d))
	}
	or := bson.A{}
	for _, f := range []string{"name", "email", "phone"} {
		for _, p := range patterns {
			or = append(or, bson.D{{Key: f, Value: bson.Regex{Pattern: p, Options: "i"}}})
		}
	}
	return or
}
