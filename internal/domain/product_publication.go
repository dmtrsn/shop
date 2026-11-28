package domain

import "encoding/json"

// Public is independent of inventory: zero-stock published products stay visible.
func (p Product) Public() bool { return !p.IsDraft && !p.Archived }

// Optional references use a zero ID internally and JSON null at the boundary.
// No placeholder dictionary rows or display names are manufactured.
func (v Category) MarshalJSON() ([]byte, error) {
	if v.ID == "" {
		return []byte("null"), nil
	}
	type plain Category
	return json.Marshal(plain(v))
}
func (v Manufacturer) MarshalJSON() ([]byte, error) {
	if v.ID == "" {
		return []byte("null"), nil
	}
	type plain Manufacturer
	return json.Marshal(plain(v))
}
func (v Brand) MarshalJSON() ([]byte, error) {
	if v.ID == "" {
		return []byte("null"), nil
	}
	type plain Brand
	return json.Marshal(plain(v))
}
func (v Reference) MarshalJSON() ([]byte, error) {
	if v.ID == "" {
		return []byte("null"), nil
	}
	type plain Reference
	return json.Marshal(plain(v))
}

// Input reconstructs editable fields for validation of a locked publish transition.
func (p AdminProduct) Input() ProductInput {
	ids := make([]string, 0, len(p.Collections))
	for _, c := range p.Collections {
		ids = append(ids, c.ID)
	}
	return ProductInput{IsDraft: p.IsDraft, Slug: p.Slug, SKU: p.SKU, Name: p.Name, ShortName: p.ShortName, Description: p.Description, PriceMinor: p.PriceMinor, OldPriceMinor: p.OldPriceMinor, Unit: p.Unit, WeightGrams: p.WeightGrams, CategoryID: p.Category.ID, ManufacturerID: p.Manufacturer.ID, BrandID: p.Brand.ID, CollectionIDs: ids, Series: p.Series, Tags: p.Tags, Badges: p.Badges, Ingredients: p.Ingredients, Nutrition: p.Nutrition, ShelfLifeDays: p.ShelfLifeDays, Stock: p.Stock, MinimumQuantity: p.MinimumQuantity, QuantityStep: p.QuantityStep, Featured: p.Featured}
}
