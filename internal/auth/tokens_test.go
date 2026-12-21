package auth

import (
	"errors"
	"strings"
	"testing"
	"time"

	"github.com/golang-jwt/jwt/v5"
	"go.mongodb.org/mongo-driver/v2/bson"
)

func TestTokenIssueAndParse(t *testing.T) {
	now := time.Date(2026, 12, 21, 10, 0, 0, 0, time.UTC)
	iss := NewTokenIssuer(testAccessSecret, "", 15*time.Minute)
	iss.now = func() time.Time { return now }

	uid, fam := bson.NewObjectID(), bson.NewObjectID()
	tok, err := iss.Issue(uid, fam, "super_admin")
	if err != nil {
		t.Fatal(err)
	}
	p, err := iss.Parse(tok)
	if err != nil {
		t.Fatalf("parse: %v", err)
	}
	if p.UserID != uid || p.SessionID != fam || p.PlatformRole != "super_admin" {
		t.Errorf("principal = %+v", p)
	}

	parsed, _, _ := jwt.NewParser().ParseUnverified(tok, &accessClaims{})
	if parsed.Header["kid"] == "" || parsed.Header["alg"] != "HS256" {
		t.Errorf("header = %v, want alg HS256 and a kid", parsed.Header)
	}
}

func TestTokenRejections(t *testing.T) {
	now := time.Date(2026, 12, 21, 10, 0, 0, 0, time.UTC)
	newIssuer := func(current, previous string) *TokenIssuer {
		i := NewTokenIssuer(current, previous, 15*time.Minute)
		i.now = func() time.Time { return now }
		return i
	}
	good := newIssuer(testAccessSecret, "")
	tok, _ := good.Issue(bson.NewObjectID(), bson.NewObjectID(), "")

	otherKey := newIssuer("another-secret-0123456789abcdefghijklmn", "")
	foreign, _ := otherKey.Issue(bson.NewObjectID(), bson.NewObjectID(), "")

	none := jwt.NewWithClaims(jwt.SigningMethodNone, accessClaims{RegisteredClaims: jwt.RegisteredClaims{
		Subject: bson.NewObjectID().Hex(), Issuer: tokenIssuer, Audience: jwt.ClaimStrings{tokenAudience},
		IssuedAt: jwt.NewNumericDate(now), ExpiresAt: jwt.NewNumericDate(now.Add(time.Minute)),
	}, SID: bson.NewObjectID().Hex()})
	noneTok, _ := none.SignedString(jwt.UnsafeAllowNoneSignatureType)

	parts := strings.Split(tok, ".")
	tampered := parts[0] + "." + parts[1] + "x." + parts[2]

	tests := []struct {
		name   string
		issuer *TokenIssuer
		token  string
		at     time.Time
	}{
		{"expired", good, tok, now.Add(16 * time.Minute)},
		{"signed with an unknown key", good, foreign, now},
		{"alg none", good, noneTok, now},
		{"tampered payload", good, tampered, now},
		{"garbage", good, "not.a.jwt", now},
		{"empty", good, "", now},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			at := tt.at
			tt.issuer.now = func() time.Time { return at }
			if _, err := tt.issuer.Parse(tt.token); !errors.Is(err, ErrUnauthorized) {
				t.Errorf("err = %v, want ErrUnauthorized", err)
			}
		})
	}
}

func TestTokenKeyRotation(t *testing.T) {
	const oldKey, newKey = "old-secret-0123456789abcdefghijklmnopqr", "new-secret-0123456789abcdefghijklmnopqr"
	tok, _ := NewTokenIssuer(oldKey, "", time.Minute).Issue(bson.NewObjectID(), bson.NewObjectID(), "")

	rotated := NewTokenIssuer(newKey, oldKey, time.Minute)
	if _, err := rotated.Parse(tok); err != nil {
		t.Errorf("token signed with the previous key rejected during rotation: %v", err)
	}
	if _, err := NewTokenIssuer(newKey, "", time.Minute).Parse(tok); err == nil {
		t.Error("token signed with a retired key accepted")
	}
	fresh, _ := rotated.Issue(bson.NewObjectID(), bson.NewObjectID(), "")
	if _, err := NewTokenIssuer(newKey, "", time.Minute).Parse(fresh); err != nil {
		t.Errorf("new tokens must be signed with the current key: %v", err)
	}
}

func TestRefreshTokenShapeAndHash(t *testing.T) {
	a, _ := newRefreshToken()
	b, _ := newRefreshToken()
	if a == b || len(a) != 43 {
		t.Errorf("refresh tokens %q, %q: want unique 43-character base64url", a, b)
	}
	if h := hashRefreshToken(a); len(h) != 64 || h == a || h != hashRefreshToken(a) {
		t.Errorf("hash %q is not a stable SHA-256 hex digest", h)
	}
}
