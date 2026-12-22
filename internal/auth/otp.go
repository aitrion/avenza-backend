package auth

import (
	"crypto/hmac"
	"crypto/rand"
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"math/big"
)

// codeDigits is the OTP length.
const codeDigits = 6

// newCode returns a uniformly random 6-digit code.
func newCode() (string, error) {
	n, err := rand.Int(rand.Reader, big.NewInt(1_000_000))
	if err != nil {
		return "", fmt.Errorf("auth: otp code: %w", err)
	}
	return fmt.Sprintf("%06d", n.Int64()), nil
}

// validCodeFormat reports whether code is exactly 6 ASCII digits.
func validCodeFormat(code string) bool {
	if len(code) != codeDigits {
		return false
	}
	for i := range len(code) {
		if code[i] < '0' || code[i] > '9' {
			return false
		}
	}
	return true
}

// otpHasher computes HMAC-SHA256 over purpose, destination and code, so a
// stored hash is bound to one email and purpose.
type otpHasher struct {
	secret []byte
}

func (h otpHasher) hash(purpose, destination, code string) string {
	mac := hmac.New(sha256.New, h.secret)
	mac.Write([]byte(purpose))
	mac.Write([]byte{0})
	mac.Write([]byte(destination))
	mac.Write([]byte{0})
	mac.Write([]byte(code))
	return hex.EncodeToString(mac.Sum(nil))
}

// matches compares in constant time.
func (h otpHasher) matches(purpose, destination, code, stored string) bool {
	return hmac.Equal([]byte(h.hash(purpose, destination, code)), []byte(stored))
}
