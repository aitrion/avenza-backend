package catalog

import (
	"fmt"
	"regexp"
	"strconv"
	"strings"
	"unicode/utf8"

	"go.mongodb.org/mongo-driver/v2/bson"

	"github.com/mr-keshavraj/avenza-backend/internal/platform/validation"
	"github.com/mr-keshavraj/avenza-backend/internal/shop"
)

// Field limits.
const (
	maxProductNameLen  = 150
	maxCategoryNameLen = 60
	maxDescriptionLen  = 1000
	maxBrandLen        = 80
	maxPackSizeLen     = 40
	maxBatchLen        = 40
	maxQueryLen        = 100
	maxSortOrder       = 1_000_000
	// MaxPricePaise bounds any price (₹1,00,00,00,000).
	MaxPricePaise int64 = 100_000_000_000
)

var (
	skuRe     = regexp.MustCompile(`^[A-Z0-9][A-Z0-9._/-]{0,39}$`)
	barcodeRe = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9._/-]{2,63}$`)
	hsnRe     = regexp.MustCompile(`^[0-9]{4,8}$`)
	expiryRe  = regexp.MustCompile(`^(20[0-9]{2})-(0[1-9]|1[0-2])$`)
)

// SKUPrefix starts every generated SKU.
const SKUPrefix = "SKU-"

// FormatSKU renders a generated SKU from the shop's sequence: SKU-000123
// (at least six digits).
func FormatSKU(seq int64) string {
	return fmt.Sprintf("%s%06d", SKUPrefix, seq)
}

// NormalizeSKU trims and upper-cases a SKU.
func NormalizeSKU(s string) string { return strings.ToUpper(strings.TrimSpace(s)) }

// ValidSKU reports whether s (normalised) is 1–40 characters of A–Z, 0–9,
// ".", "_", "/" or "-", starting with a letter or digit.
func ValidSKU(s string) bool { return skuRe.MatchString(s) }

// ValidBarcode reports whether s is 3–64 characters of letters, digits,
// ".", "_", "/" or "-" (EAN/UPC codes and most Code 128 labels).
func ValidBarcode(s string) bool { return barcodeRe.MatchString(s) }

// ValidHSN reports whether s is a 4–8 digit HSN/SAC code.
func ValidHSN(s string) bool { return hsnRe.MatchString(s) }

// ValidExpiry reports whether s is a month in YYYY-MM form (2000–2099).
func ValidExpiry(s string) bool { return expiryRe.MatchString(s) }

func cleanText(s string) string { return strings.Join(strings.Fields(s), " ") }

func runeLen(s string) int { return utf8.RuneCountInString(s) }

func requiredText(verr *validation.Error, field, v string, maxLen int) string {
	s := cleanText(v)
	switch n := runeLen(s); {
	case n == 0:
		verr.Add(field, "required", "This field is required.")
	case n > maxLen:
		verr.Add(field, "max", fmt.Sprintf("Must be at most %d characters.", maxLen))
	}
	return s
}

func optionalText(verr *validation.Error, field, v string, maxLen int) string {
	s := cleanText(v)
	if runeLen(s) > maxLen {
		verr.Add(field, "max", fmt.Sprintf("Must be at most %d characters.", maxLen))
	}
	return s
}

// optionalLongText trims but keeps line breaks (descriptions).
func optionalLongText(verr *validation.Error, field, v string, maxLen int) string {
	s := strings.TrimSpace(v)
	if runeLen(s) > maxLen {
		verr.Add(field, "max", fmt.Sprintf("Must be at most %d characters.", maxLen))
	}
	return s
}

func money(verr *validation.Error, field string, v int64) int64 {
	if v < 0 || v > MaxPricePaise {
		verr.Add(field, "range", "Must be an amount in paise from 0.")
	}
	return v
}

func optionalMoney(verr *validation.Error, field string, v *int64) *int64 {
	if v == nil {
		return nil
	}
	x := money(verr, field, *v)
	return &x
}

func taxRate(verr *validation.Error, field string, v int) int {
	if !shop.ValidTaxRate(v) {
		verr.Add(field, "oneof", "Must be one of: "+joinInts(shop.AllowedTaxRatesBps)+".")
	}
	return v
}

func joinInts(xs []int) string {
	parts := make([]string, len(xs))
	for i, x := range xs {
		parts[i] = strconv.Itoa(x)
	}
	return strings.Join(parts, ", ")
}

func unit(verr *validation.Error, field, v string) Unit {
	u := Unit(strings.ToLower(strings.TrimSpace(v)))
	if !u.Valid() {
		verr.Add(field, "oneof", "Must be one of: pcs, box, strip, pack, dozen, kg, g, l, ml.")
	}
	return u
}

func sku(verr *validation.Error, field, v string) string {
	s := NormalizeSKU(v)
	if !ValidSKU(s) {
		verr.Add(field, "sku", "Use 1 to 40 characters: letters, digits, dot, underscore, slash or hyphen.")
	}
	return s
}

func optionalBarcode(verr *validation.Error, field, v string) string {
	s := strings.TrimSpace(v)
	if s != "" && !ValidBarcode(s) {
		verr.Add(field, "barcode", "Use 3 to 64 characters: letters, digits, dot, underscore, slash or hyphen.")
	}
	return s
}

func optionalHSN(verr *validation.Error, field, v string) string {
	s := strings.TrimSpace(v)
	if s != "" && !ValidHSN(s) {
		verr.Add(field, "hsn", "Must be a 4 to 8 digit HSN/SAC code.")
	}
	return s
}

func optionalExpiry(verr *validation.Error, field, v string) string {
	s := strings.TrimSpace(v)
	if s != "" && !ValidExpiry(s) {
		verr.Add(field, "expiry", "Must be a month in YYYY-MM format.")
	}
	return s
}

func quantity(verr *validation.Error, field string, v int64, maxQ int64) int64 {
	if v < 0 || v > maxQ {
		verr.Add(field, "gte", "Must be a whole number of at least 0.")
	}
	return v
}

// checkPrices enforces selling price <= MRP when an MRP is set (selling
// above MRP is not allowed in India).
func checkPrices(verr *validation.Error, p Product) {
	if p.MRPPaise != nil && p.SellingPricePaise > *p.MRPPaise && !hasField(verr, "sellingPricePaise") && !hasField(verr, "mrpPaise") {
		verr.Add("sellingPricePaise", "lte_mrp", "The selling price cannot be more than the MRP.")
	}
}

func hasField(verr *validation.Error, field string) bool {
	for _, f := range verr.Fields {
		if f.Field == field {
			return true
		}
	}
	return false
}

func parseID(verr *validation.Error, field, v string) *bson.ObjectID {
	s := strings.TrimSpace(v)
	if s == "" {
		return nil
	}
	id, err := bson.ObjectIDFromHex(s)
	if err != nil {
		verr.Add(field, "objectid", "Must be a valid ID.")
		return nil
	}
	return &id
}

// categorySlug derives a category's URL slug from its name.
func categorySlug(name string) string {
	s := shop.Slugify(name)
	if s == "shop" && !strings.Contains(strings.ToLower(name), "shop") {
		return "category"
	}
	return s
}
