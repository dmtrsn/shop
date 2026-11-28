package domain

import (
	"fmt"
	"regexp"
	"strings"
	"unicode"
	"unicode/utf8"
)

const (
	MaxPriceMinor      int64 = 1_000_000_000
	MaxStock                 = 1_000_000
	MaxQuantityRule          = 10_000
	maxProductListSize       = 20
)

var (
	productSlugPattern = regexp.MustCompile(`^[a-z0-9]+(?:-[a-z0-9]+)*$`)
	productSKUPattern  = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9._-]*$`)
	referencePattern   = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9._-]*$`)
)

// ValidateProductInput trims text and checks every staff product rule. It
// reports all violations at once; references are checked again by the store
// for existence.
func ValidateProductInput(input ProductInput) (ProductInput, error) {
	fields := []FieldError{}
	fail := func(field, message string) {
		fields = append(fields, FieldError{Field: field, Message: message})
	}
	for _, text := range []*string{&input.Slug, &input.SKU, &input.Name, &input.ShortName, &input.Unit, &input.Series,
		&input.CategoryID, &input.ManufacturerID, &input.BrandID, &input.Description, &input.Ingredients, &input.Nutrition} {
		*text = strings.TrimSpace(*text)
	}
	if !productSlugPattern.MatchString(input.Slug) || len(input.Slug) > 120 {
		fail("slug", "Slug: до 120 символов a–z, 0–9 и дефисов между ними")
	}
	if !productSKUPattern.MatchString(input.SKU) || len(input.SKU) > 64 {
		fail("sku", "Артикул: до 64 символов A–Z, a–z, 0–9, «.», «_», «-»")
	}
	checkLine := func(field, value string, required bool, limit int) {
		switch {
		case required && value == "":
			fail(field, "Обязательное поле")
		case utf8.RuneCountInString(value) > limit || !singleLine(value):
			fail(field, fmt.Sprintf("До %d символов в одну строку", limit))
		}
	}
	checkLine("name", input.Name, true, 200)
	checkLine("shortName", input.ShortName, false, 100)
	checkLine("unit", input.Unit, true, 50)
	checkLine("series", input.Series, false, 100)
	for _, text := range []struct{ field, value string }{{"description", input.Description}, {"ingredients", input.Ingredients}, {"nutrition", input.Nutrition}} {
		if utf8.RuneCountInString(text.value) > 5000 || !multiLine(text.value) {
			fail(text.field, "До 5000 символов без управляющих символов")
		}
	}
	if input.PriceMinor < 0 || (!input.IsDraft && input.PriceMinor == 0) || input.PriceMinor > MaxPriceMinor {
		fail("priceMinor", fmt.Sprintf("Цена в копейках: от 1 до %d", MaxPriceMinor))
	}
	// An old price is either absent (0) or a real discount.
	if input.OldPriceMinor != 0 && (input.OldPriceMinor <= input.PriceMinor || input.OldPriceMinor > MaxPriceMinor) {
		fail("oldPriceMinor", "Старая цена: 0 или больше текущей цены")
	}
	checkRange := func(field string, value, low, high int) {
		if value < low || value > high {
			fail(field, fmt.Sprintf("От %d до %d", low, high))
		}
	}
	checkRange("weightGrams", input.WeightGrams, 0, 1_000_000)
	checkRange("shelfLifeDays", input.ShelfLifeDays, 0, 3650)
	checkRange("stock", input.Stock, 0, MaxStock)
	checkRange("minimumQuantity", input.MinimumQuantity, 1, MaxQuantityRule)
	checkRange("quantityStep", input.QuantityStep, 1, MaxQuantityRule)
	for _, reference := range []struct{ field, value string }{{"categoryId", input.CategoryID}, {"manufacturerId", input.ManufacturerID}, {"brandId", input.BrandID}} {
		if reference.value == "" && (reference.field != "categoryId" || input.IsDraft) {
			continue
		}
		if !referencePattern.MatchString(reference.value) || len(reference.value) > 100 {
			fail(reference.field, "Укажите существующий справочник")
		}
	}
	if input.BrandID != "" && input.ManufacturerID == "" {
		fail("manufacturerId", "Для бренда нужен производитель")
	}
	var message string
	if input.CollectionIDs, message = normalizeList(input.CollectionIDs, func(id string) bool { return referencePattern.MatchString(id) && len(id) <= 100 }); message != "" {
		fail("collectionIds", message)
	}
	label := func(value string) bool { return utf8.RuneCountInString(value) <= 50 && singleLine(value) }
	if input.Tags, message = normalizeList(input.Tags, label); message != "" {
		fail("tags", message)
	}
	if input.Badges, message = normalizeList(input.Badges, label); message != "" {
		fail("badges", message)
	}
	if len(fields) > 0 {
		return ProductInput{}, &ValidationError{Fields: fields}
	}
	return input, nil
}

// normalizeList trims, rejects empty, invalid and repeated entries, and
// bounds the length; the order is kept.
func normalizeList(values []string, valid func(string) bool) ([]string, string) {
	if len(values) > maxProductListSize {
		return nil, fmt.Sprintf("Не больше %d значений", maxProductListSize)
	}
	result := make([]string, 0, len(values))
	seen := map[string]bool{}
	for _, value := range values {
		value = strings.TrimSpace(value)
		if value == "" || !valid(value) {
			return nil, "Пустое или недопустимое значение"
		}
		if seen[value] {
			return nil, "Значения не должны повторяться"
		}
		seen[value] = true
		result = append(result, value)
	}
	return result, ""
}

func singleLine(value string) bool {
	return utf8.ValidString(value) && !strings.ContainsFunc(value, unicode.IsControl)
}

func multiLine(value string) bool {
	return utf8.ValidString(value) && !strings.ContainsFunc(value, func(r rune) bool {
		return unicode.IsControl(r) && r != '\n' && r != '\r' && r != '\t'
	})
}
