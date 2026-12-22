package shop

import (
	"bytes"
	"regexp"
	"slices"
	"strings"
	"time"
	"unicode"
	"unicode/utf8"

	"golang.org/x/text/unicode/norm"
)

var (
	gstinRe   = regexp.MustCompile(`^[0-9]{2}[A-Z]{5}[0-9]{4}[A-Z][1-9A-Z]Z[0-9A-Z]$`)
	pinCodeRe = regexp.MustCompile(`^[1-9][0-9]{5}$`)
	prefixRe  = regexp.MustCompile(`^[A-Z0-9/-]{1,10}$`)
	upiIDRe   = regexp.MustCompile(`^[a-zA-Z0-9.\-_]{2,256}@[a-zA-Z]{2,64}$`)
	ifscRe    = regexp.MustCompile(`^[A-Z]{4}0[A-Z0-9]{6}$`)
	accountRe = regexp.MustCompile(`^[0-9]{9,18}$`)
)

// AllowedTaxRatesBps are the GST rates a shop may use as its default.
var AllowedTaxRatesBps = []int{0, 500, 1200, 1800, 2800}

// ValidGSTIN reports whether s (already upper-cased) has the GSTIN format:
// 2-digit state code, 10-character PAN, entity number, "Z", check character.
func ValidGSTIN(s string) bool { return gstinRe.MatchString(s) }

// ValidPinCode reports whether s is a 6-digit Indian PIN code.
func ValidPinCode(s string) bool { return pinCodeRe.MatchString(s) }

// ValidInvoicePrefix reports whether s is 1–10 characters of A–Z, 0–9, "-" or "/".
func ValidInvoicePrefix(s string) bool { return prefixRe.MatchString(s) }

// ValidTaxRate reports whether bps is an allowed GST rate.
func ValidTaxRate(bps int) bool { return slices.Contains(AllowedTaxRatesBps, bps) }

// ValidUPIID reports whether s looks like a UPI virtual payment address.
func ValidUPIID(s string) bool { return upiIDRe.MatchString(s) }

// ValidIFSC reports whether s (already upper-cased) is an IFSC code.
func ValidIFSC(s string) bool { return ifscRe.MatchString(s) }

// ValidAccountNumber reports whether s is a 9–18 digit bank account number.
func ValidAccountNumber(s string) bool { return accountRe.MatchString(s) }

// ParseDate parses a YYYY-MM-DD date and reports whether it is valid.
func ParseDate(s string) bool {
	t, err := time.ParseInLocation(DateLayout, s, Location)
	return err == nil && t.Format(DateLayout) == s
}

// maxSlugLen bounds generated slugs (a numeric suffix may follow).
const maxSlugLen = 60

// Slugify turns a shop name into a URL slug: lowercase ASCII letters and
// digits separated by single hyphens. Accents are dropped; a name with no
// usable characters gives "shop".
func Slugify(name string) string {
	decomposed := norm.NFKD.String(strings.ToLower(name))
	var b strings.Builder
	dash := false
	for _, r := range decomposed {
		switch {
		case r >= 'a' && r <= 'z', r >= '0' && r <= '9':
			b.WriteRune(r)
			dash = false
		case unicode.Is(unicode.Mn, r): // combining accent: drop
		case r == '&':
			if b.Len() > 0 && !dash {
				b.WriteByte('-')
			}
			b.WriteString("and-")
			dash = true
		default:
			if b.Len() > 0 && !dash {
				b.WriteByte('-')
				dash = true
			}
		}
	}
	s := strings.Trim(b.String(), "-")
	if len(s) > maxSlugLen {
		s = strings.TrimRight(s[:maxSlugLen], "-")
	}
	if s == "" {
		return "shop"
	}
	return s
}

// cleanText trims s and collapses internal runs of whitespace.
func cleanText(s string) string {
	return strings.Join(strings.Fields(s), " ")
}

func runeLen(s string) int { return utf8.RuneCountInString(s) }

// Image content types accepted for the payment QR.
const (
	ContentTypePNG  = "image/png"
	ContentTypeJPEG = "image/jpeg"
	ContentTypeWebP = "image/webp"
)

// MaxQRImageBytes is the largest accepted QR image (decoded).
const MaxQRImageBytes = 300 * 1024

// ImageMatches reports whether data starts with the magic bytes of contentType.
func ImageMatches(contentType string, data []byte) bool {
	switch contentType {
	case ContentTypePNG:
		return bytes.HasPrefix(data, []byte("\x89PNG\r\n\x1a\n"))
	case ContentTypeJPEG:
		return bytes.HasPrefix(data, []byte{0xFF, 0xD8, 0xFF})
	case ContentTypeWebP:
		return len(data) >= 12 && bytes.Equal(data[0:4], []byte("RIFF")) && bytes.Equal(data[8:12], []byte("WEBP"))
	}
	return false
}
