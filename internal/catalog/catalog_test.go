package catalog

import (
	"errors"
	"slices"
	"testing"

	"go.mongodb.org/mongo-driver/v2/bson"

	"github.com/mr-keshavraj/avenza-backend/internal/inventory"
	"github.com/mr-keshavraj/avenza-backend/internal/membership"
	"github.com/mr-keshavraj/avenza-backend/internal/platform/authctx"
	"github.com/mr-keshavraj/avenza-backend/internal/platform/patch"
	"github.com/mr-keshavraj/avenza-backend/internal/platform/validation"
)

func i64(v int64) *int64 { return &v }

func TestFormatSKU(t *testing.T) {
	tests := []struct {
		seq  int64
		want string
	}{
		{1, "SKU-000001"}, {123, "SKU-000123"}, {999999, "SKU-999999"}, {1234567, "SKU-1234567"},
	}
	for _, tt := range tests {
		got := FormatSKU(tt.seq)
		if got != tt.want {
			t.Errorf("FormatSKU(%d) = %q, want %q", tt.seq, got, tt.want)
		}
		if !ValidSKU(got) {
			t.Errorf("generated SKU %q is not a valid SKU", got)
		}
	}
}

func TestSKUAndCodeFormats(t *testing.T) {
	for _, tt := range []struct {
		in   string
		want string
		ok   bool
	}{
		{" abc-12 ", "ABC-12", true},
		{"RICE/5KG", "RICE/5KG", true},
		{"-lead", "-LEAD", false},
		{"has space", "HAS SPACE", false},
		{"", "", false},
	} {
		got := NormalizeSKU(tt.in)
		if got != tt.want || ValidSKU(got) != tt.ok {
			t.Errorf("SKU %q -> %q valid=%v", tt.in, got, ValidSKU(got))
		}
	}
	for code, ok := range map[string]bool{"8901234567890": true, "AB-12": true, "12": false, "a b": false} {
		if ValidBarcode(code) != ok {
			t.Errorf("ValidBarcode(%q) != %v", code, ok)
		}
	}
	for code, ok := range map[string]bool{"1006": true, "30049099": true, "100": false, "123456789": false, "12a4": false} {
		if ValidHSN(code) != ok {
			t.Errorf("ValidHSN(%q) != %v", code, ok)
		}
	}
	for d, ok := range map[string]bool{"2027-03": true, "2027-12": true, "2027-13": false, "2027-00": false, "27-03": false, "2027-03-01": false} {
		if ValidExpiry(d) != ok {
			t.Errorf("ValidExpiry(%q) != %v", d, ok)
		}
	}
}

func TestChangedPriceFields(t *testing.T) {
	cur := Product{SellingPricePaise: 5000, MRPPaise: i64(6000), TaxRateBps: 500}
	tests := []struct {
		name string
		p    ProductPatch
		want []string
	}{
		{"no price fields", ProductPatch{Name: patch.Of("Rice")}, nil},
		{"same values are not changes", ProductPatch{SellingPricePaise: patch.Of[int64](5000), MRPPaise: patch.Of[int64](6000), TaxRateBps: patch.Of(500)}, nil},
		{"selling price", ProductPatch{SellingPricePaise: patch.Of[int64](4500)}, []string{"sellingPricePaise"}},
		{"clearing mrp", ProductPatch{MRPPaise: patch.Null[int64]()}, []string{"mrpPaise"}},
		{"setting purchase price", ProductPatch{PurchasePricePaise: patch.Of[int64](3000)}, []string{"purchasePricePaise"}},
		{"clearing unset purchase price", ProductPatch{PurchasePricePaise: patch.Null[int64]()}, nil},
		{"tax rate", ProductPatch{TaxRateBps: patch.Of(1800)}, []string{"taxRateBps"}},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			if got := ChangedPriceFields(tt.p, cur); !slices.Equal(got, tt.want) {
				t.Errorf("got %v, want %v", got, tt.want)
			}
		})
	}
}

func TestCheckPatchAllowed(t *testing.T) {
	cur := Product{SellingPricePaise: 5000, TaxRateBps: 500, PurchasePricePaise: i64(3000)}
	owner := Caller{CanViewCost: true, CanUpdatePrice: true}
	noPrice := Caller{CanViewCost: true}
	noCost := Caller{CanUpdatePrice: true}
	tests := []struct {
		name    string
		c       Caller
		p       ProductPatch
		allowed bool
	}{
		{"owner changes price", owner, ProductPatch{SellingPricePaise: patch.Of[int64](4000)}, true},
		{"without price.update: price change", noPrice, ProductPatch{SellingPricePaise: patch.Of[int64](4000)}, false},
		{"without price.update: tax change", noPrice, ProductPatch{TaxRateBps: patch.Of(1800)}, false},
		{"without price.update: mrp change", noPrice, ProductPatch{MRPPaise: patch.Of[int64](9000)}, false},
		{"without price.update: unchanged price resent", noPrice, ProductPatch{SellingPricePaise: patch.Of[int64](5000)}, true},
		{"without price.update: name only", noPrice, ProductPatch{Name: patch.Of("Rice")}, true},
		{"without cost.view: purchase price sent", noCost, ProductPatch{PurchasePricePaise: patch.Of[int64](3000)}, false},
		{"without cost.view: other price", noCost, ProductPatch{SellingPricePaise: patch.Of[int64](4000)}, true},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			err := CheckPatchAllowed(tt.c, tt.p, cur)
			if tt.allowed && err != nil {
				t.Fatalf("unexpected %v", err)
			}
			if !tt.allowed && !errors.Is(err, ErrPriceForbidden) {
				t.Fatalf("err = %v, want ErrPriceForbidden", err)
			}
		})
	}
}

func TestCallerFromTenant(t *testing.T) {
	owner := CallerFrom(authctx.Tenant{Permissions: membership.DefaultPermissions(membership.RoleOwner)})
	if !owner.CanViewCost || !owner.CanUpdatePrice {
		t.Errorf("owner caller = %+v", owner)
	}
	emp := CallerFrom(authctx.Tenant{Permissions: membership.DefaultPermissions(membership.RoleEmployee)})
	if emp.CanViewCost || emp.CanUpdatePrice {
		t.Errorf("employee caller = %+v", emp)
	}
}

func TestProductViewRedactsCost(t *testing.T) {
	cat := bson.NewObjectID()
	p := Product{ID: bson.NewObjectID(), Name: "Rice", SKU: "SKU-000001", Unit: UnitKg, CategoryID: &cat,
		SellingPricePaise: 5000, PurchasePricePaise: i64(4000), Status: ProductActive, Version: 3}
	stock := inventory.Level{Available: 2, LowStockThreshold: 5}

	if v := ToProductView(p, "Grains", stock, Caller{}); v.PurchasePricePaise != nil {
		t.Error("purchase price shown without catalog.cost.view")
	}
	v := ToProductView(p, "Grains", stock, Caller{CanViewCost: true})
	if v.PurchasePricePaise == nil || *v.PurchasePricePaise != 4000 {
		t.Error("purchase price hidden from a caller with catalog.cost.view")
	}
	if *v.CategoryName != "Grains" || !v.Stock.IsLow || v.Stock.IsOut || v.Version != 3 || v.Barcode != nil {
		t.Errorf("view = %+v", v)
	}
	*v.PurchasePricePaise = 1
	if *p.PurchasePricePaise != 4000 {
		t.Error("view aliases the product's purchase price")
	}

	totals := StockTotals{Products: 2, StockValuePaise: 12345}
	if s := ToSummaryView(totals, Caller{}); s.StockValuePaise != nil {
		t.Error("stock value shown without catalog.cost.view")
	}
	if s := ToSummaryView(totals, Caller{CanViewCost: true}); s.StockValuePaise == nil || *s.StockValuePaise != 12345 {
		t.Error("stock value hidden from a caller with catalog.cost.view")
	}
}

func TestBuildProductList(t *testing.T) {
	shopID := bson.NewObjectID()
	o, err := BuildProductList(shopID, ProductQuery{})
	if err != nil {
		t.Fatal(err)
	}
	if o.Filter[0].Key != "shopId" || o.Filter[0].Value != shopID {
		t.Error("filter must start with the tenant's shopId")
	}
	if o.Sort[0].Key != "name" || !o.Collate || o.SortByStock || o.StockState != "" {
		t.Errorf("default options = %+v", o)
	}

	o, err = BuildProductList(shopID, ProductQuery{Q: "a.b*", Status: "active", Stock: "in", Sort: "-stock"})
	if err != nil {
		t.Fatal(err)
	}
	if o.StockState != inventory.StateOK || !o.SortByStock || len(o.Filter) != 3 {
		t.Errorf("options = %+v", o)
	}

	_, err = BuildProductList(shopID, ProductQuery{Status: "archived", Stock: "some", Sort: "price", CategoryID: "x"})
	var verr *validation.Error
	if !errors.As(err, &verr) || len(verr.Fields) != 4 {
		t.Errorf("err = %v", err)
	}
}

func TestCategorySlug(t *testing.T) {
	for in, want := range map[string]string{"Biscuits & Snacks": "biscuits-and-snacks", "!!!": "category", "Shop items": "shop-items"} {
		if got := categorySlug(in); got != want {
			t.Errorf("categorySlug(%q) = %q, want %q", in, got, want)
		}
	}
}
