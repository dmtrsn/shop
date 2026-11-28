package domain

import "testing"

func TestDraftValidationAndOptionalReferences(t *testing.T) {
	valid := ProductInput{Slug: "box", SKU: "BOX-1", Name: "Box", Unit: "box", PriceMinor: 100, CategoryID: "cat", MinimumQuantity: 1, QuantityStep: 1}
	for _, test := range []struct {
		name   string
		change func(*ProductInput)
		valid  bool
	}{
		{"public optional manufacturer and brand", func(*ProductInput) {}, true},
		{"public zero stock", func(p *ProductInput) { p.Stock = 0 }, true},
		{"draft incomplete", func(p *ProductInput) { p.IsDraft = true; p.CategoryID = ""; p.PriceMinor = 0 }, true},
		{"draft positive stock price", func(p *ProductInput) { p.IsDraft = true; p.Stock = 10 }, true},
		{"public missing price", func(p *ProductInput) { p.PriceMinor = 0 }, false},
		{"public missing category", func(p *ProductInput) { p.CategoryID = "" }, false},
		{"brand without maker", func(p *ProductInput) { p.BrandID = "brand" }, false},
		{"draft negative price", func(p *ProductInput) { p.IsDraft = true; p.PriceMinor = -1 }, false},
		{"draft bad step", func(p *ProductInput) { p.IsDraft = true; p.QuantityStep = 0 }, false},
		{"draft bad reference", func(p *ProductInput) { p.IsDraft = true; p.ManufacturerID = "../maker" }, false},
	} {
		t.Run(test.name, func(t *testing.T) {
			p := valid
			test.change(&p)
			_, err := ValidateProductInput(p)
			if (err == nil) != test.valid {
				t.Fatalf("valid=%v err=%v", test.valid, err)
			}
		})
	}
}
