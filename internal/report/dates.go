package report

import (
	"strings"
	"time"

	"github.com/mr-keshavraj/avenza-backend/internal/platform/validation"
	"github.com/mr-keshavraj/avenza-backend/internal/shop"
)

// MaxRangeDays is the longest report range, both ends included.
const MaxRangeDays = 366

// Range is an inclusive range of Asia/Kolkata dates (YYYY-MM-DD).
type Range struct {
	From string
	To   string
}

func parseDate(s string) time.Time {
	t, _ := time.ParseInLocation(shop.DateLayout, s, shop.Location)
	return t
}

func formatDate(t time.Time) string { return t.In(shop.Location).Format(shop.DateLayout) }

// addDays adds n days to a valid YYYY-MM-DD date.
func addDays(date string, n int) string { return formatDate(parseDate(date).AddDate(0, 0, n)) }

// monthBounds returns the first and last day of date's month.
func monthBounds(date string) (string, string) {
	t := parseDate(date)
	first := time.Date(t.Year(), t.Month(), 1, 0, 0, 0, 0, shop.Location)
	return formatDate(first), formatDate(first.AddDate(0, 1, -1))
}

// weekStart returns the Monday of date's week (weeks run Monday–Sunday).
func weekStart(date string) string {
	t := parseDate(date)
	return addDays(date, -((int(t.Weekday()) + 6) % 7))
}

// lastMonthToDate returns the previous month from its 1st to the same day
// of the month as date, clamped to that month's length (Mar 31 → Feb 1–28).
func lastMonthToDate(date string) (string, string) {
	t := parseDate(date)
	first := time.Date(t.Year(), t.Month()-1, 1, 0, 0, 0, 0, shop.Location)
	last := first.AddDate(0, 1, -1)
	day := min(t.Day(), last.Day())
	return formatDate(first), formatDate(time.Date(first.Year(), first.Month(), day, 0, 0, 0, 0, shop.Location))
}

// startOfDay is the instant date begins in Asia/Kolkata.
func startOfDay(date string) time.Time { return parseDate(date).UTC() }

// ParseRange validates a report's from/to query values. Both empty means
// the current month (Asia/Kolkata) of now. Only from: to is the last day of
// from's month. Only to: from is the first day of to's month. A malformed
// date, from after to, or more than MaxRangeDays days is a validation
// error on from or to.
func ParseRange(rawFrom, rawTo string, now time.Time) (Range, error) {
	from, to := strings.TrimSpace(rawFrom), strings.TrimSpace(rawTo)
	verr := &validation.Error{}
	if from != "" && !shop.ParseDate(from) {
		verr.Add("from", "date", "Must be a date in YYYY-MM-DD format.")
	}
	if to != "" && !shop.ParseDate(to) {
		verr.Add("to", "date", "Must be a date in YYYY-MM-DD format.")
	}
	if err := verr.OrNil(); err != nil {
		return Range{}, err
	}
	switch {
	case from == "" && to == "":
		from, to = monthBounds(shop.Today(now))
	case from == "":
		from, _ = monthBounds(to)
	case to == "":
		_, to = monthBounds(from)
	}
	r := Range{From: from, To: to}
	switch {
	case from > to:
		return Range{}, validation.Field("to", "gtefield", "Must be on or after from.")
	case r.NumDays() > MaxRangeDays:
		return Range{}, validation.Field("to", "max_range", "The range can be at most 366 days.")
	}
	return r, nil
}

// NumDays is the number of days in the range, both ends included.
func (r Range) NumDays() int {
	// Asia/Kolkata has no DST, so every day is exactly 24 hours.
	return int(parseDate(r.To).Sub(parseDate(r.From)).Hours()/24) + 1
}

// Start is the instant the range begins (From at 00:00 Asia/Kolkata).
func (r Range) Start() time.Time { return startOfDay(r.From) }

// End is the instant just after the range (the day after To at 00:00
// Asia/Kolkata), for half-open [Start, End) timestamp queries.
func (r Range) End() time.Time { return startOfDay(addDays(r.To, 1)) }

// Days lists every date in the range, oldest first.
func (r Range) Days() []string {
	out := make([]string, 0, r.NumDays())
	for d := r.From; d <= r.To; d = addDays(d, 1) {
		out = append(out, d)
	}
	return out
}

// Months lists every month (YYYY-MM) the range touches, oldest first.
func (r Range) Months() []string {
	var out []string
	last := r.To[:7]
	for t := parseDate(r.From[:7] + "-01"); ; t = t.AddDate(0, 1, 0) {
		m := formatDate(t)[:7]
		out = append(out, m)
		if m >= last {
			return out
		}
	}
}
