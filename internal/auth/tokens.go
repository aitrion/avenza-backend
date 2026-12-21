package auth

import (
	"crypto/rand"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"errors"
	"fmt"
	"time"

	"github.com/golang-jwt/jwt/v5"
	"go.mongodb.org/mongo-driver/v2/bson"

	"github.com/mr-keshavraj/avenza-backend/internal/platform/authctx"
)

// Token claims constants.
const (
	tokenIssuer   = "avenza-api"
	tokenAudience = "avenza"
	tokenLeeway   = 30 * time.Second
)

type signingKey struct {
	kid    string
	secret []byte
}

func newSigningKey(secret string) signingKey {
	sum := sha256.Sum256([]byte(secret))
	return signingKey{kid: hex.EncodeToString(sum[:8]), secret: []byte(secret)}
}

// TokenIssuer signs and verifies HS256 access tokens. Tokens carry a kid
// header; the previous key (during a rotation) is accepted for verification only.
type TokenIssuer struct {
	keys []signingKey // keys[0] signs
	ttl  time.Duration
	now  func() time.Time
}

// NewTokenIssuer creates an issuer. previous may be empty.
func NewTokenIssuer(current, previous string, ttl time.Duration) *TokenIssuer {
	keys := []signingKey{newSigningKey(current)}
	if previous != "" {
		keys = append(keys, newSigningKey(previous))
	}
	return &TokenIssuer{keys: keys, ttl: ttl, now: time.Now}
}

type accessClaims struct {
	jwt.RegisteredClaims
	SID string `json:"sid"`
	PR  string `json:"pr,omitempty"`
}

// Issue signs an access token for the user and session family.
func (t *TokenIssuer) Issue(userID, familyID bson.ObjectID, platformRole string) (string, error) {
	now := t.now()
	c := accessClaims{
		RegisteredClaims: jwt.RegisteredClaims{
			Subject:   userID.Hex(),
			Issuer:    tokenIssuer,
			Audience:  jwt.ClaimStrings{tokenAudience},
			IssuedAt:  jwt.NewNumericDate(now),
			ExpiresAt: jwt.NewNumericDate(now.Add(t.ttl)),
		},
		SID: familyID.Hex(),
		PR:  platformRole,
	}
	tok := jwt.NewWithClaims(jwt.SigningMethodHS256, c)
	tok.Header["kid"] = t.keys[0].kid
	signed, err := tok.SignedString(t.keys[0].secret)
	if err != nil {
		return "", fmt.Errorf("auth: sign token: %w", err)
	}
	return signed, nil
}

// Parse verifies an access token and returns its principal.
func (t *TokenIssuer) Parse(raw string) (authctx.Principal, error) {
	var c accessClaims
	_, err := jwt.ParseWithClaims(raw, &c, func(tok *jwt.Token) (any, error) {
		kid, _ := tok.Header["kid"].(string)
		for _, k := range t.keys {
			if k.kid == kid {
				return k.secret, nil
			}
		}
		return nil, errors.New("unknown signing key")
	},
		jwt.WithValidMethods([]string{jwt.SigningMethodHS256.Alg()}),
		jwt.WithIssuer(tokenIssuer),
		jwt.WithAudience(tokenAudience),
		jwt.WithExpirationRequired(),
		jwt.WithIssuedAt(),
		jwt.WithLeeway(tokenLeeway),
		jwt.WithTimeFunc(t.now),
	)
	if err != nil {
		return authctx.Principal{}, fmt.Errorf("%w: %w", ErrUnauthorized, err)
	}
	uid, err := bson.ObjectIDFromHex(c.Subject)
	if err != nil {
		return authctx.Principal{}, ErrUnauthorized
	}
	sid, err := bson.ObjectIDFromHex(c.SID)
	if err != nil {
		return authctx.Principal{}, ErrUnauthorized
	}
	return authctx.Principal{UserID: uid, SessionID: sid, PlatformRole: c.PR}, nil
}

// newRefreshToken returns a 256-bit random opaque token.
func newRefreshToken() (string, error) {
	b := make([]byte, 32)
	if _, err := rand.Read(b); err != nil {
		return "", fmt.Errorf("auth: refresh token: %w", err)
	}
	return base64.RawURLEncoding.EncodeToString(b), nil
}

// hashRefreshToken is how refresh tokens are stored and looked up.
func hashRefreshToken(token string) string {
	sum := sha256.Sum256([]byte(token))
	return hex.EncodeToString(sum[:])
}
