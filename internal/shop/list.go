package shop

import (
	"regexp"
	"strings"

	"go.mongodb.org/mongo-driver/v2/bson"

	"github.com/mr-keshavraj/avenza-backend/internal/platform/validation"
)

// List status filters. "expired" is computed: validTo before today.
const (
	FilterActive    = "active"
	FilterSuspended = "suspended"
	FilterExpired   = "expired"
)

// ListQuery is an admin shop search.
type ListQuery struct {
	Q      string
	Status string // "", active, suspended, expired
	Sort   string // -createdAt (default), createdAt, name, -name, validTo, -validTo
	Skip   int64
	Limit  int64
}

// maxQueryLen bounds the search text.
const maxQueryLen = 100

var sorts = map[string]bson.D{
	"-createdAt": {{Key: "createdAt", Value: -1}, {Key: "_id", Value: -1}},
	"createdAt":  {{Key: "createdAt", Value: 1}, {Key: "_id", Value: 1}},
	"name":       {{Key: "name", Value: 1}, {Key: "_id", Value: 1}},
	"-name":      {{Key: "name", Value: -1}, {Key: "_id", Value: -1}},
	"validTo":    {{Key: "validTo", Value: 1}, {Key: "_id", Value: 1}},
	"-validTo":   {{Key: "validTo", Value: -1}, {Key: "_id", Value: -1}},
}

// activeStatuses are the stored states that count as active.
var activeStatuses = bson.A{StatusActive, StatusPendingSetup}

// notExpired matches shops whose validity has not ended (or has no end).
func notExpired(today string) bson.E {
	return bson.E{Key: "validTo", Value: bson.D{{Key: "$not", Value: bson.D{{Key: "$lt", Value: today}}}}}
}

// expiredFilter matches shops whose validTo is before today (D8).
func expiredFilter(today string) bson.D {
	return bson.D{{Key: "validTo", Value: bson.D{{Key: "$lt", Value: today}}}}
}

// activeFilter matches active shops whose validity has not ended.
func activeFilter(today string) bson.D {
	return bson.D{{Key: "status", Value: bson.D{{Key: "$in", Value: activeStatuses}}}, notExpired(today)}
}

// suspendedFilter matches suspended shops (whatever their validity).
func suspendedFilter() bson.D {
	return bson.D{{Key: "status", Value: StatusSuspended}}
}

// expiringSoonFilter matches shops whose validity ends between today and
// lastDay (inclusive), so they are not expired yet.
func expiringSoonFilter(today, lastDay string) bson.D {
	return bson.D{{Key: "validTo", Value: bson.D{{Key: "$gte", Value: today}, {Key: "$lte", Value: lastDay}}}}
}

// searchFields are matched by ?q (case-insensitive substring).
var searchFields = []string{"name", "ownerName", "contact.phone", "contact.email", "owner.email", "owner.phone", "address.pinCode", "address.district"}

// BuildListOptions validates q and turns it into repository options.
func BuildListOptions(q ListQuery, today string) (ListOptions, error) {
	verr := &validation.Error{}
	sort, ok := sorts[q.Sort]
	if q.Sort == "" {
		sort, ok = sorts["-createdAt"], true
	}
	if !ok {
		verr.Add("sort", "oneof", "Must be one of: -createdAt, createdAt, name, -name, validTo, -validTo.")
	}
	var filter bson.D
	switch q.Status {
	case "":
	case FilterActive:
		filter = activeFilter(today)
	case FilterSuspended:
		filter = suspendedFilter()
	case FilterExpired:
		filter = expiredFilter(today)
	default:
		verr.Add("status", "oneof", "Must be one of: active, suspended, expired.")
	}
	text := cleanText(q.Q)
	if runeLen(text) > maxQueryLen {
		verr.Add("q", "max", "Must be at most 100 characters.")
	}
	if len(verr.Fields) > 0 {
		return ListOptions{}, verr
	}
	if text != "" {
		filter = append(filter, bson.E{Key: "$or", Value: searchOr(text)})
	}
	return ListOptions{Filter: filter, Sort: sort, Collate: strings.Contains(q.Sort, "name"), Skip: q.Skip, Limit: q.Limit}, nil
}

// searchOr builds the $or clause for a search. The text is escaped, so it
// is matched literally. A search that looks like a phone number also
// matches the stored E.164 form without its country code.
func searchOr(text string) bson.A {
	patterns := []string{regexp.QuoteMeta(text)}
	if digits := digitsOnly(text); len(digits) >= 4 && len(digits) <= 12 && len(digits) != len(text) {
		patterns = append(patterns, regexp.QuoteMeta(digits))
	}
	or := bson.A{}
	for _, f := range searchFields {
		for _, p := range patterns {
			or = append(or, bson.D{{Key: f, Value: bson.Regex{Pattern: p, Options: "i"}}})
		}
	}
	return or
}

func digitsOnly(s string) string {
	var b strings.Builder
	for _, r := range s {
		if r >= '0' && r <= '9' {
			b.WriteRune(r)
		}
	}
	return b.String()
}
