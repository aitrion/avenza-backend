package password

import (
	"context"
	"errors"
	"strings"
	"testing"
)

// fastParams keep tests quick; production uses DefaultParams.
var fastParams = Params{MemoryKiB: 64, Iterations: 1, Threads: 1, SaltLen: 16, KeyLen: 32}

func newTestHasher(t *testing.T, p Params) *Hasher {
	t.Helper()
	h, err := NewHasher(context.Background(), p)
	if err != nil {
		t.Fatal(err)
	}
	return h
}

func TestHashAndVerify(t *testing.T) {
	ctx := context.Background()
	h := newTestHasher(t, fastParams)

	enc, err := h.Hash(ctx, "correct horse battery")
	if err != nil {
		t.Fatal(err)
	}
	if !strings.HasPrefix(enc, "$argon2id$v=19$m=64,t=1,p=1$") {
		t.Errorf("unexpected encoding %q", enc)
	}
	if strings.Contains(enc, "correct horse") {
		t.Fatal("hash contains the password")
	}

	other, _ := h.Hash(ctx, "correct horse battery")
	if other == enc {
		t.Error("two hashes of the same password are equal; salt is not random")
	}

	tests := []struct {
		name   string
		pw     string
		wantOK bool
	}{
		{"correct", "correct horse battery", true},
		{"wrong", "correct horse batterY", false},
		{"empty", "", false},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			ok, rehash, err := h.Verify(ctx, tt.pw, enc)
			if err != nil {
				t.Fatal(err)
			}
			if ok != tt.wantOK {
				t.Errorf("ok = %v, want %v", ok, tt.wantOK)
			}
			if rehash {
				t.Error("needsRehash = true for current params")
			}
		})
	}
}

func TestNeedsRehashWhenParamsChange(t *testing.T) {
	ctx := context.Background()
	old := newTestHasher(t, fastParams)
	enc, _ := old.Hash(ctx, "a long password")

	stronger := fastParams
	stronger.Iterations = 2
	ok, rehash, err := newTestHasher(t, stronger).Verify(ctx, "a long password", enc)
	if err != nil || !ok {
		t.Fatalf("verify with new params: ok=%v err=%v", ok, err)
	}
	if !rehash {
		t.Error("needsRehash = false after a parameter change")
	}
}

func TestVerifyMalformed(t *testing.T) {
	h := newTestHasher(t, fastParams)
	for _, enc := range []string{"", "plain", "$argon2i$v=19$m=64,t=1,p=1$c2FsdA$a2V5", "$argon2id$v=18$m=64,t=1,p=1$c2FsdA$a2V5", "$argon2id$v=19$m=x$c2FsdA$a2V5", "$argon2id$v=19$m=64,t=1,p=1$!!$a2V5"} {
		if _, _, err := h.Verify(context.Background(), "pw", enc); !errors.Is(err, ErrMalformedHash) {
			t.Errorf("Verify(%q) err = %v, want ErrMalformedHash", enc, err)
		}
	}
}

func TestVerifyRespectsContext(t *testing.T) {
	h := newTestHasher(t, fastParams)
	enc, _ := h.Hash(context.Background(), "a long password")
	for range cap(h.sem) {
		h.sem <- struct{}{}
	}
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	if _, _, err := h.Verify(ctx, "a long password", enc); !errors.Is(err, context.Canceled) {
		t.Errorf("err = %v, want context.Canceled when all slots are busy", err)
	}
}

func TestValidate(t *testing.T) {
	tests := []struct {
		name     string
		pw       string
		wantRule string
	}{
		{"ok", "plum-tree-river", ""},
		{"exactly min", "x7#kq2Lm", ""},
		{"too short", "short1!", RuleMin},
		{"multibyte counts characters", "पासवर्डअच्छा", ""},
		{"too long", strings.Repeat("a", 129), RuleMax},
		{"max length", strings.Repeat("ab", 64), ""},
		{"common", "password123", RuleCommon},
		{"common is case-insensitive", "PassWord123", RuleCommon},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			err := Validate(tt.pw)
			var pe *PolicyError
			if tt.wantRule == "" {
				if err != nil {
					t.Fatalf("unexpected error %v", err)
				}
				return
			}
			if !errors.As(err, &pe) || pe.Rule != tt.wantRule {
				t.Fatalf("err = %v, want rule %q", err, tt.wantRule)
			}
			if pe.Message == "" {
				t.Error("empty message")
			}
		})
	}
}
