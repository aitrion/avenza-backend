package patch

import (
	"encoding/json"
	"testing"
)

func TestFieldUnmarshal(t *testing.T) {
	type body struct {
		Name Field[string] `json:"name"`
		Age  Field[int]    `json:"age"`
	}
	tests := []struct {
		in                string
		nameSet, nameNull bool
		name              string
		ageSet            bool
	}{
		{`{}`, false, false, "", false},
		{`{"name":null}`, true, true, "", false},
		{`{"name":"Asha","age":3}`, true, false, "Asha", true},
		{`{"name":""}`, true, false, "", false},
	}
	for _, tt := range tests {
		var b body
		if err := json.Unmarshal([]byte(tt.in), &b); err != nil {
			t.Fatalf("%s: %v", tt.in, err)
		}
		if b.Name.Set != tt.nameSet || b.Name.Null != tt.nameNull || b.Name.Value != tt.name || b.Age.Set != tt.ageSet {
			t.Errorf("%s: got %+v %+v", tt.in, b.Name, b.Age)
		}
	}
	var b body
	if err := json.Unmarshal([]byte(`{"age":"x"}`), &b); err == nil {
		t.Error("wrong type accepted")
	}
}
