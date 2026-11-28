package contract

import (
	"context"
	"encoding/json"
	"errors"
	"reflect"
	"testing"

	"sweetshop/internal/application"
	"sweetshop/internal/domain"
)

// RunProductPublication runs identical customer-path assertions against both
// adapters. edit changes only the isolated test fixture under its adapter lock.
func RunProductPublication(t *testing.T, repo domain.Repository, edit func(domain.Product)) {
	t.Helper()
	ctx := context.Background()
	user := domain.DemoUserID
	service := application.New(repo, application.Options{AllowDemoAccount: true})
	original, err := repo.Product(ctx, "p01")
	if err != nil {
		t.Fatal(err)
	}
	history, err := repo.Order(ctx, user, "ord-2026-002")
	if err != nil {
		t.Fatal(err)
	}
	historyJSON, _ := json.Marshal(history)
	if !original.Public() || original.Brand.ID == "" {
		t.Fatal("A: ordinary product missing")
	}
	// B: absent optional references survive lookup and wire serialization.
	optional := original
	optional.Manufacturer = domain.Manufacturer{}
	optional.Brand = domain.Brand{}
	edit(optional)
	got, err := repo.Product(ctx, "p01")
	if err != nil {
		t.Fatal(err)
	}
	data, _ := json.Marshal(got)
	var wire map[string]any
	_ = json.Unmarshal(data, &wire)
	if wire["manufacturer"] != nil || wire["brand"] != nil {
		t.Fatal("B: absent references must be null")
	}
	if _, err := repo.SetCartItem(ctx, user, "p01", original.MinimumQuantity, true); err != nil {
		t.Fatal("B: cannot add unbranded product", err)
	}
	if _, err := repo.Cart(ctx, user); err != nil {
		t.Fatal(err)
	}
	if _, err := repo.SetFavorite(ctx, user, "p01", true); err != nil {
		t.Fatal(err)
	}
	// C: zero stock stays visible, but cannot be added.
	zero := optional
	zero.Stock = 0
	edit(zero)
	if _, err := repo.Product(ctx, "p01"); err != nil {
		t.Fatal("C: zero-stock product hidden", err)
	}
	if _, err := repo.SetCartItem(ctx, user, "p01", original.MinimumQuantity, true); !errors.Is(err, domain.ErrOutOfStock) {
		t.Fatal("C", err)
	}
	edit(original)
	if _, err := repo.ClearCart(ctx, user, false); err != nil {
		t.Fatal(err)
	}
	if _, err := repo.SetCartItem(ctx, user, "p01", original.MinimumQuantity, true); err != nil {
		t.Fatal(err)
	}
	categoriesBefore, _ := repo.ListCategories(ctx)
	makersBefore, _ := repo.ListManufacturers(ctx)
	// D/E: empty and complete drafts both remain non-public; J: existing cart.
	for _, incomplete := range []bool{false, true} {
		draft := original
		draft.IsDraft = true
		if incomplete {
			draft.Category = domain.Category{}
			draft.Manufacturer = domain.Manufacturer{}
			draft.Brand = domain.Brand{}
			draft.PriceMinor = 0
			draft.OldPriceMinor = 0
		}
		edit(draft)
		for _, identity := range []string{original.ID, original.Slug, original.SKU} {
			if _, err := repo.Product(ctx, identity); !errors.Is(err, domain.ErrNotFound) {
				t.Fatalf("F: lookup %s: %v", identity, err)
			}
		}
		products, err := repo.Products(ctx, []string{"p01"})
		if err != nil || len(products) != 0 {
			t.Fatal("F: bulk lookup", err)
		}
		for _, filter := range []domain.ProductFilter{{Limit: 100}, {Query: original.SKU, Limit: 100}, {Manufacturer: original.Manufacturer.ID, Limit: 100}, {Category: original.Category.ID, Limit: 100}, {Collection: "col-gifts", Limit: 100}} {
			page, err := repo.ListProducts(ctx, filter)
			if err != nil {
				t.Fatal(err)
			}
			for _, p := range page.Items {
				if p.ID == "p01" {
					t.Fatal("G: catalog/search/quick-order/collection leaked draft")
				}
			}
		}
		suggestions, err := repo.Suggestions(ctx, original.SKU, 20)
		if err != nil {
			t.Fatal(err)
		}
		for _, s := range suggestions {
			if s.Type == "product" && s.ID == "p01" {
				t.Fatal("G: suggested draft")
			}
		}
		facets, err := repo.CatalogFacets(ctx, domain.ProductFilter{Query: original.SKU})
		if err != nil || len(facets.Categories)+len(facets.Manufacturers)+len(facets.Brands) != 0 {
			t.Fatal("G: draft facets", err)
		}
		cats, err := repo.ListCategories(ctx)
		if err != nil {
			t.Fatal(err)
		}
		for _, before := range categoriesBefore {
			for _, c := range cats {
				if c.ID == before.ID && (c.ID == original.Category.ID || c.ID == original.Category.ParentID) && c.ProductCount != before.ProductCount-1 {
					t.Fatal("G: category count")
				}
			}
		}
		makers, err := repo.ListManufacturers(ctx)
		if err != nil {
			t.Fatal(err)
		}
		for _, before := range makersBefore {
			for _, m := range makers {
				if m.ID == original.Manufacturer.ID && m.ID == before.ID && m.ProductCount != before.ProductCount-1 {
					t.Fatal("G: manufacturer count")
				}
			}
		}
		collections, err := repo.ListCollections(ctx)
		if err != nil {
			t.Fatal(err)
		}
		for _, c := range collections {
			for _, id := range c.ProductIDs {
				if id == "p01" {
					t.Fatal("G: collection membership")
				}
			}
		}
		favorites, err := repo.Favorites(ctx, user)
		if err != nil {
			t.Fatal(err)
		}
		for _, p := range favorites.Items {
			if p.ID == "p01" {
				t.Fatal("G: favorites")
			}
		}
		if _, err := repo.SetFavorite(ctx, user, "p01", true); !errors.Is(err, domain.ErrNotFound) {
			t.Fatal("G: favorite add", err)
		}
		if _, err := repo.SetCartItem(ctx, user, "p01", original.MinimumQuantity, true); !errors.Is(err, domain.ErrNotFound) {
			t.Fatal("H: cart add", err)
		}
		q := original.MinimumQuantity
		if _, err := repo.PatchCartItem(ctx, user, "p01", domain.CartPatch{Quantity: &q}); !errors.Is(err, domain.ErrNotFound) {
			t.Fatal("H: cart update", err)
		}
		if _, err := repo.AddCartItems(ctx, user, []domain.CartMutation{{ProductID: "p01", Quantity: 1, Selected: true}}); !errors.Is(err, domain.ErrNotFound) {
			t.Fatal("H: repeat v1 add", err)
		}
		cart, err := repo.Cart(ctx, user)
		if err != nil || len(cart.Items) != 1 || cart.Items[0].Issue == "" || cart.Items[0].Available != 0 || cart.Summary.TotalMinor != 0 {
			t.Fatalf("J: unavailable cart %+v %v", cart, err)
		}
		if _, _, err := repo.CreateOrder(ctx, user, domain.CheckoutInput{DeliveryAddress: "Test"}); !errors.Is(err, domain.ErrOutOfStock) {
			t.Fatal("H: checkout", err)
		}
		for _, v2 := range []bool{false, true} {
			if v2 {
				preview, err := service.RepeatPreviewV2(ctx, user, history.ID)
				if err != nil {
					t.Fatal(err)
				}
				for _, line := range preview.Items {
					if line.ProductID == "p01" && (line.Product != nil || line.Status != "discontinued") {
						t.Fatal("I: repeat v2 preview")
					}
				}
			} else {
				preview, err := service.RepeatPreview(ctx, user, history.ID)
				if err != nil {
					t.Fatal(err)
				}
				for _, line := range preview.Items {
					if line.Product.ID == "p01" && line.Status != "discontinued" {
						t.Fatal("I: repeat preview")
					}
				}
			}
		}
		var source domain.OrderItem
		for _, line := range history.Items {
			if line.ProductID == "p01" {
				source = line
				break
			}
		}
		if source.ProductID == "" {
			t.Fatal("missing historical p01")
		}
		position, existing, price := source.SourcePosition, original.MinimumQuantity, original.PriceMinor
		input := domain.RepeatV2Input{IdempotencyKey: "draft-repeat-key", RequestDigest: "draft-test", Items: []domain.RepeatV2Selection{{SourcePosition: &position, ProductID: "p01", Quantity: original.QuantityStep, ExpectedExistingCartQuantity: &existing, ExpectedUnitPriceMinor: &price, ExpectedCurrency: original.Currency, ExpectedMinimumQuantity: original.MinimumQuantity, ExpectedQuantityStep: original.QuantityStep}}}
		if _, err := repo.CommitRepeatV2(ctx, user, history.ID, input); !errors.Is(err, domain.ErrRepeatChanged) {
			t.Fatal("I: repeat commit", err)
		}
		after, err := repo.Order(ctx, user, history.ID)
		afterJSON, _ := json.Marshal(after)
		if err != nil || !reflect.DeepEqual(historyJSON, afterJSON) {
			t.Fatal("O: historical snapshot changed", err)
		}
	}
	edit(original)
}
