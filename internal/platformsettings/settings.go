// Package platformsettings owns the platform_settings collection: one
// document of platform-wide options edited by the Super Admin (platform
// name, support contacts, default shop validity, marketplace switch).
package platformsettings

import (
	"context"
	"errors"
	"fmt"
	"net/mail"
	"strings"
	"time"
	"unicode/utf8"

	"go.mongodb.org/mongo-driver/v2/bson"
	"go.mongodb.org/mongo-driver/v2/mongo"
	"go.mongodb.org/mongo-driver/v2/mongo/options"

	"github.com/mr-keshavraj/avenza-backend/internal/audit"
	"github.com/mr-keshavraj/avenza-backend/internal/platform/patch"
	"github.com/mr-keshavraj/avenza-backend/internal/platform/validation"
	"github.com/mr-keshavraj/avenza-backend/internal/user"
)

// CollectionName is the MongoDB collection owned by this module.
const CollectionName = "platform_settings"

// docID is the _id of the single settings document.
const docID = "platform"

// Defaults used until the Super Admin saves settings.
const (
	DefaultPlatformName       = "AVENZA"
	DefaultValidityDaysValue  = 365
	DefaultMarketplaceEnabled = true
	maxValidityDays           = 3650
	maxPlatformNameLen        = 60
	minValidityDays           = 1
	maxSupportEmailLen        = 254
)

// Settings is the platform_settings document.
type Settings struct {
	ID                  string         `bson:"_id"`
	PlatformName        string         `bson:"platformName"`
	SupportEmail        string         `bson:"supportEmail,omitempty"`
	SupportPhone        string         `bson:"supportPhone,omitempty"` // E.164
	DefaultValidityDays int            `bson:"defaultValidityDays"`
	MarketplaceEnabled  bool           `bson:"marketplaceEnabled"`
	UpdatedBy           *bson.ObjectID `bson:"updatedBy,omitempty"`
	UpdatedAt           time.Time      `bson:"updatedAt"`
}

// Defaults returns the settings used before any are saved.
func Defaults() Settings {
	return Settings{
		ID: docID, PlatformName: DefaultPlatformName,
		DefaultValidityDays: DefaultValidityDaysValue, MarketplaceEnabled: DefaultMarketplaceEnabled,
	}
}

// View is the API's PlatformSettings schema.
type View struct {
	PlatformName        string    `json:"platformName"`
	SupportEmail        *string   `json:"supportEmail"`
	SupportPhone        *string   `json:"supportPhone"`
	DefaultValidityDays int       `json:"defaultValidityDays"`
	MarketplaceEnabled  bool      `json:"marketplaceEnabled"`
	UpdatedAt           time.Time `json:"updatedAt"`
}

// ToView renders the API's PlatformSettings schema.
func ToView(s Settings) View {
	v := View{
		PlatformName: s.PlatformName, DefaultValidityDays: s.DefaultValidityDays,
		MarketplaceEnabled: s.MarketplaceEnabled, UpdatedAt: s.UpdatedAt.UTC(),
	}
	if s.SupportEmail != "" {
		e := s.SupportEmail
		v.SupportEmail = &e
	}
	if s.SupportPhone != "" {
		p := s.SupportPhone
		v.SupportPhone = &p
	}
	return v
}

// Patch is PATCH /admin/settings (partial PlatformSettings).
type Patch struct {
	PlatformName        *string             `json:"platformName"`
	SupportEmail        patch.Field[string] `json:"supportEmail"`
	SupportPhone        patch.Field[string] `json:"supportPhone"`
	DefaultValidityDays *int                `json:"defaultValidityDays"`
	MarketplaceEnabled  *bool               `json:"marketplaceEnabled"`
}

// Repository is the only code that touches platform_settings.
type Repository struct {
	coll *mongo.Collection
}

// NewRepository creates the repository.
func NewRepository(db *mongo.Database) *Repository {
	return &Repository{coll: db.Collection(CollectionName)}
}

// errNotSaved means no settings document exists yet.
var errNotSaved = errors.New("platformsettings: not saved")

// Get loads the settings document.
func (r *Repository) Get(ctx context.Context) (Settings, error) {
	var s Settings
	err := r.coll.FindOne(ctx, bson.D{{Key: "_id", Value: docID}}).Decode(&s)
	if errors.Is(err, mongo.ErrNoDocuments) {
		return Settings{}, errNotSaved
	}
	if err != nil {
		return Settings{}, fmt.Errorf("platformsettings: get: %w", err)
	}
	return s, nil
}

// Save writes the whole settings document (upsert).
func (r *Repository) Save(ctx context.Context, s Settings) error {
	s.ID = docID
	_, err := r.coll.ReplaceOne(ctx, bson.D{{Key: "_id", Value: docID}}, s, options.Replace().SetUpsert(true))
	if err != nil {
		return fmt.Errorf("platformsettings: save: %w", err)
	}
	return nil
}

// Store is the persistence the service needs.
type Store interface {
	Get(ctx context.Context) (Settings, error)
	Save(ctx context.Context, s Settings) error
}

// Auditor records audit entries.
type Auditor interface {
	Record(ctx context.Context, e audit.Entry) error
}

// Service reads and changes the platform settings.
type Service struct {
	store Store
	audit Auditor
	now   func() time.Time
}

// NewService creates the service.
func NewService(store Store, auditor Auditor) *Service {
	return &Service{store: store, audit: auditor, now: func() time.Time { return time.Now().UTC().Truncate(time.Millisecond) }}
}

// Get returns the saved settings, or the defaults.
func (s *Service) Get(ctx context.Context) (Settings, error) {
	cur, err := s.store.Get(ctx)
	if errors.Is(err, errNotSaved) {
		return Defaults(), nil
	}
	return cur, err
}

// DefaultValidityDays is a new shop's default validity length.
func (s *Service) DefaultValidityDays(ctx context.Context) (int, error) {
	cur, err := s.Get(ctx)
	return cur.DefaultValidityDays, err
}

// MarketplaceEnabled reports whether the public marketplace is switched on.
func (s *Service) MarketplaceEnabled(ctx context.Context) (bool, error) {
	cur, err := s.Get(ctx)
	return cur.MarketplaceEnabled, err
}

// Update applies a partial change. Audited.
func (s *Service) Update(ctx context.Context, actor audit.Actor, p Patch) (Settings, error) {
	cur, err := s.Get(ctx)
	if err != nil {
		return Settings{}, err
	}
	next, changed, err := apply(cur, p)
	if err != nil {
		return Settings{}, err
	}
	by := actor.UserID
	next.UpdatedBy, next.UpdatedAt = &by, s.now()
	if err := s.store.Save(ctx, next); err != nil {
		return Settings{}, err
	}
	a := actor
	_ = s.audit.Record(ctx, audit.Entry{
		Actor: &a, Action: audit.ActionPlatformSettingsUpdated,
		Summary: bson.M{"changed": changed, "defaultValidityDays": next.DefaultValidityDays, "marketplaceEnabled": next.MarketplaceEnabled},
	})
	return next, nil
}

// apply validates p and returns the new settings and the changed field names.
func apply(cur Settings, p Patch) (Settings, []string, error) {
	verr := &validation.Error{}
	next := cur
	changed := []string{}
	if p.PlatformName != nil {
		name := strings.Join(strings.Fields(*p.PlatformName), " ")
		switch n := utf8.RuneCountInString(name); {
		case n == 0:
			verr.Add("platformName", "required", "This field is required.")
		case n > maxPlatformNameLen:
			verr.Add("platformName", "max", "Must be at most 60 characters.")
		}
		next.PlatformName = name
	}
	if p.SupportEmail.Set {
		email := user.NormalizeEmail(p.SupportEmail.Value)
		if email != "" {
			if addr, err := mail.ParseAddress(email); err != nil || addr.Address != email || len(email) > maxSupportEmailLen {
				verr.Add("supportEmail", "email", "Must be a valid email address.")
			}
		}
		next.SupportEmail = email
	}
	if p.SupportPhone.Set {
		phone := ""
		if strings.TrimSpace(p.SupportPhone.Value) != "" {
			n, err := user.NormalizePhone(p.SupportPhone.Value)
			if err != nil {
				verr.Add("supportPhone", "phone", "Enter a 10-digit mobile number or a number in +country format.")
			}
			phone = n
		}
		next.SupportPhone = phone
	}
	if p.DefaultValidityDays != nil {
		if d := *p.DefaultValidityDays; d < minValidityDays || d > maxValidityDays {
			verr.Add("defaultValidityDays", "range", "Must be between 1 and 3650.")
		}
		next.DefaultValidityDays = *p.DefaultValidityDays
	}
	if p.MarketplaceEnabled != nil {
		next.MarketplaceEnabled = *p.MarketplaceEnabled
	}
	if err := verr.OrNil(); err != nil {
		return Settings{}, nil, err
	}
	for _, f := range []struct {
		name string
		diff bool
	}{
		{"platformName", cur.PlatformName != next.PlatformName},
		{"supportEmail", cur.SupportEmail != next.SupportEmail},
		{"supportPhone", cur.SupportPhone != next.SupportPhone},
		{"defaultValidityDays", cur.DefaultValidityDays != next.DefaultValidityDays},
		{"marketplaceEnabled", cur.MarketplaceEnabled != next.MarketplaceEnabled},
	} {
		if f.diff {
			changed = append(changed, f.name)
		}
	}
	return next, changed, nil
}
