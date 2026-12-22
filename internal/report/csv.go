package report

import (
	"bytes"
	"encoding/csv"
	"strconv"
	"strings"
	"time"

	"github.com/mr-keshavraj/avenza-backend/internal/shop"
)

// Table is a report as CSV: a header row and data rows of ready-made
// cells. Build text cells with Text (formula-injection guard) and money
// cells with Money.
type Table struct {
	Header []string
	Rows   [][]string
}

// utf8BOM lets spreadsheet apps detect UTF-8 (customer names in Hindi etc.).
const utf8BOM = "\ufeff"

// Bytes encodes the table as UTF-8 CSV (with a byte-order mark), RFC 4180
// quoting and CRLF line endings.
func (t Table) Bytes() ([]byte, error) {
	var buf bytes.Buffer
	buf.WriteString(utf8BOM)
	w := csv.NewWriter(&buf)
	w.UseCRLF = true
	if err := w.Write(t.Header); err != nil {
		return nil, err
	}
	if err := w.WriteAll(t.Rows); err != nil {
		return nil, err
	}
	return buf.Bytes(), nil
}

// Text is a text cell. A value starting with =, +, -, @, tab or carriage
// return is prefixed with ' so spreadsheets never read it as a formula.
// Only user-entered text goes through here; numbers the server formats
// (Money, Int) are written as they are.
func Text(s string) string {
	if s != "" && strings.ContainsRune("=+-@\t\r", rune(s[0])) {
		return "'" + s
	}
	return s
}

// Money formats paise as rupees with two decimals: 40900 → "409.00",
// -5 → "-0.05". No currency sign.
func Money(paise int64) string {
	// Divide first, then flip the sign: no overflow even for math.MinInt64.
	rupees, rest := paise/100, paise%100
	sign := ""
	if paise < 0 {
		sign, rupees, rest = "-", -rupees, -rest
	}
	return sign + strconv.FormatInt(rupees, 10) + "." + string(rune('0'+rest/10)) + string(rune('0'+rest%10))
}

// MoneyPtr is Money, or an empty cell for null.
func MoneyPtr(paise *int64) string {
	if paise == nil {
		return ""
	}
	return Money(*paise)
}

// Int formats a count.
func Int(n int64) string { return strconv.FormatInt(n, 10) }

// Percent formats basis points as a percentage with two decimals: 1800 → "18.00".
func Percent(bps int) string { return Money(int64(bps)) }

// Timestamp formats an instant in Asia/Kolkata as "YYYY-MM-DD HH:MM", or
// an empty cell for null.
func Timestamp(t *time.Time) string {
	if t == nil {
		return ""
	}
	return t.In(shop.Location).Format("2006-01-02 15:04")
}

// Filename is the CSV download name: avenza-{report}-{from}-to-{to}.csv.
func Filename(report string, r Range) string {
	return "avenza-" + report + "-" + r.From + "-to-" + r.To + ".csv"
}
