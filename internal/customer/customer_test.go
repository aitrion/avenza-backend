package customer

import (
	"testing"

	"go.mongodb.org/mongo-driver/v2/bson"

	"github.com/mr-keshavraj/avenza-backend/internal/platform/validation"
)

func TestSearchClauses(t *testing.T) {
	if SearchClauses("", "name", "phone") != nil {
		t.Error("empty search should match everything")
	}
	or := SearchClauses("Asha", "name", "phone")
	if len(or) != 1 {
		t.Fatalf("name-only search: %v", or)
	}
	or = SearchClauses("+91 98765", "name", "phone")
	if len(or) != 2 {
		t.Fatalf("phone search: %v", or)
	}
	re := or[1].(bson.D)[0].Value.(bson.Regex)
	if re.Pattern != "9198765" {
		t.Errorf("digits pattern = %q", re.Pattern)
	}
	// Regex metacharacters are matched literally.
	re = SearchClauses("a.b*", "name", "phone")[0].(bson.D)[0].Value.(bson.Regex)
	if re.Pattern != `a\.b\*` || re.Options != "i" {
		t.Errorf("name pattern = %+v", re)
	}
}

func TestFieldChecks(t *testing.T) {
	verr := &validation.Error{}
	if p := NormalizePhone(verr, "phone", "98765 43210"); p != "+919876543210" {
		t.Errorf("phone = %q", p)
	}
	if g := CheckGSTIN(verr, "gstin", " 27aapfu0939f1zv "); g != "27AAPFU0939F1ZV" {
		t.Errorf("gstin = %q", g)
	}
	if e := checkEmail(verr, " Asha@Example.COM "); e != "asha@example.com" {
		t.Errorf("email = %q", e)
	}
	if verr.OrNil() != nil {
		t.Fatalf("valid input rejected: %v", verr)
	}
	NormalizePhone(verr, "phone", "12345")
	CheckGSTIN(verr, "gstin", "XYZ")
	checkEmail(verr, "not-an-email")
	checkName(verr, "   ")
	if len(verr.Fields) != 4 {
		t.Errorf("fields = %+v", verr.Fields)
	}
}
