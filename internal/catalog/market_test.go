package catalog

import "testing"

func TestCompareKey(t *testing.T) {
	tests := []struct {
		barcode, name string
		unit          Unit
		pack, want    string
	}{
		{" 8901058000290 ", "Maggi", UnitPcs, "", "8901058000290"},
		{"", "Parle-G  Biscuit (Family)", UnitPack, "100 g", "parle g biscuit family|pack|100g"},
		{"", "TATA salt!", UnitPack, "1KG", "tata salt|pack|1kg"},
		{"", "Tata Salt", UnitPack, "1 kg", "tata salt|pack|1kg"},
		{"", "Tata Salt", UnitKg, "1 kg", "tata salt|kg|1kg"},
		{"", "आटा  चक्की", UnitKg, "", "आटा चक्की|kg|"},
		{"", "  ", UnitPcs, "", "|pcs|"},
	}
	for _, tt := range tests {
		if got := CompareKey(tt.barcode, tt.name, tt.unit, tt.pack); got != tt.want {
			t.Errorf("CompareKey(%q, %q, %q, %q) = %q, want %q", tt.barcode, tt.name, tt.unit, tt.pack, got, tt.want)
		}
	}
	// Only A-Z is lowercased, like MongoDB's $toLower.
	if got := NormalizeName("ÉCLAIR Bar"); got != "Éclair bar" {
		t.Errorf("non-ASCII lowercasing: %q", got)
	}
}
