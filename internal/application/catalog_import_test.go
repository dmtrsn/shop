package application

import (
	"context"
	"errors"
	"reflect"
	"sweetshop/internal/domain"
	"testing"
)

func importPlannerFixture() (domain.CatalogImportDataset, domain.CatalogImportSnapshot) {
	factor := "2.500"
	stock := 4
	rem := "0.00"
	c := domain.ImportCandidate{SourceID: "AbC", CategoryKey: "cat-candy", InitializeInventory: true, Input: domain.ProductInput{Slug: "1c-product-abc", SKU: "1C-AbC", Name: "Same name", CategoryID: "cat-candy", Unit: "коробка", PriceMinor: 10000, Stock: 4, MinimumQuantity: 1, QuantityStep: 1}, Evidence: domain.ImportEvidence{SourceSHA256: ApprovedCatalogSourceSHA256, MappingSHA256: ApprovedCatalogMappingSHA256, MappingCSV_SHA256: ApprovedCatalogCSV_SHA256, MappingVersion: "i1-r1-v1", SnapshotDate: "2026-08-17", Scope: "disposable_snapshot", RawCode: "кириллица 01", RawManufacturerID: "0", CartonFactor: &factor, CoefficientStatus: "explicit_source_box_unit", CoefficientEvidence: "verified box unit", CategoryConfidence: "high", CategoryEvidence: "accepted category", WholeBoxes: &stock, RemainderBase: &rem, RawStockBase: "10.000", BoxPriceMinor: 10000, SalePrice: &domain.ImportPrice{RecordID: "P", Type: "Бакалейные", TypeID: "C", CurrencyID: "1", AmountRUB: "100.00", UnitID: "U", PriceDate: "20260817"}, PricedUnit: &domain.ImportUnit{ID: "U", Factor: factor}, CategoryKey: "cat-candy", CategoryAccepted: true, IdentityResolved: true, SourceAccepted: true, Decisions: []string{}}}
	ds := domain.CatalogImportDataset{Version: "i1-r1-v1", SourceSHA256: ApprovedCatalogSourceSHA256, MappingSHA256: ApprovedCatalogMappingSHA256, MappingCSV_SHA256: ApprovedCatalogCSV_SHA256, SnapshotDate: "2026-08-17", Candidates: []domain.ImportCandidate{c}, Dictionaries: []domain.ImportDictionary{{Kind: "category", Key: "cat-candy", ID: "cat-candy", Slug: "candy", Name: "Конфеты", Existing: true}}}
	snapshot := domain.CatalogImportSnapshot{Target: "test", Schema: "022", Products: []domain.AdminProduct{}, Bindings: []domain.ProductImportBinding{}, Dictionaries: []domain.ImportDictionary{{Kind: "category", ID: "cat-candy", Slug: "candy", Name: "Конфеты"}}, ManufacturerBindings: map[string]string{}}
	return ds, snapshot
}

func TestCatalogPlannerThreeWayOwnership(t *testing.T) {
	ds, s := importPlannerFixture()
	first, err := PlanCatalogImport(ds, s)
	if err != nil {
		t.Fatal(err)
	}
	d := first.Products[0]
	current := domain.AdminProduct{ID: "prd_existing", Revision: 1, Slug: d.Input.Slug, SKU: d.Input.SKU, Name: d.Input.Name, PriceMinor: d.Input.PriceMinor, Unit: d.Input.Unit, Category: domain.Reference{ID: d.Input.CategoryID}, MinimumQuantity: 1, QuantityStep: 1, Stock: 4, Description: "staff description", Image: "staff image"}
	s.Products = []domain.AdminProduct{current}
	s.Bindings = []domain.ProductImportBinding{{SourceID: ds.Candidates[0].SourceID, ProductID: current.ID, Baseline: d.Baseline, Fingerprint: d.Fingerprint, InventoryInitialized: true, Evidence: ds.Candidates[0].Evidence}}
	for _, tc := range []struct {
		name                   string
		currentPrice, incoming int64
		action                 string
		want                   int64
	}{
		{"identical", 10000, 10000, "unchanged", 10000}, {"manual price", 11000, 10000, "unchanged", 11000}, {"source only", 10000, 12000, "update", 12000}, {"conflict", 11000, 12000, "conflict", 11000}, {"convergent", 12000, 12000, "update", 12000},
	} {
		t.Run(tc.name, func(t *testing.T) {
			s.Products[0].PriceMinor = tc.currentPrice
			ds.Candidates[0].Input.PriceMinor = tc.incoming
			ds.Candidates[0].Evidence.BoxPriceMinor = tc.incoming
			p, err := PlanCatalogImport(ds, s)
			if err != nil {
				t.Fatal(err)
			}
			got := p.Products[0]
			if got.Action != tc.action || got.Input.PriceMinor != tc.want || got.Input.Description != "staff description" {
				t.Fatalf("%+v", got)
			}
		})
	}
}

func TestCatalogPlannerInventoryAndManualState(t *testing.T) {
	ds, s := importPlannerFixture()
	p, _ := PlanCatalogImport(ds, s)
	d := p.Products[0]
	s.Products = []domain.AdminProduct{{ID: "prd_x", Revision: 7, IsDraft: true, Archived: true, Slug: d.Input.Slug, SKU: d.Input.SKU, Name: d.Input.Name, PriceMinor: d.Input.PriceMinor, Unit: "коробка", Category: domain.Reference{ID: "cat-candy"}, Stock: 1, MinimumQuantity: 1, QuantityStep: 1}}
	s.Bindings = []domain.ProductImportBinding{{SourceID: "AbC", ProductID: "prd_x", Baseline: d.Baseline, Fingerprint: d.Fingerprint, InventoryInitialized: true, Evidence: ds.Candidates[0].Evidence}}
	p, _ = PlanCatalogImport(ds, s)
	got := p.Products[0]
	if got.Action != "unchanged" || got.InitializeInventory || !got.Input.IsDraft || got.Input.Stock != 1 || got.InventoryWarning == "" {
		t.Fatalf("H/O/P/X: %+v", got)
	}
	ds.Candidates[0].Input.Name = "changed source name"
	p, _ = PlanCatalogImport(ds, s)
	if p.Products[0].Input.Stock != 1 || !p.Products[0].Input.IsDraft || p.Products[0].InitializeInventory {
		t.Fatal("reimport reset manual stock or state")
	}
	factor := "5.000"
	ds.Candidates[0].Evidence.CartonFactor = &factor
	p, _ = PlanCatalogImport(ds, s)
	if p.Products[0].Action != "requires_review" || p.Products[0].Input.Stock != 1 {
		t.Fatal("changed carton silently reinterpreted initialized inventory")
	}
}

func TestCatalogPlannerDeterminismAndIdentity(t *testing.T) {
	ds, s := importPlannerFixture()
	c := ds.Candidates[0]
	c.SourceID = "abc"
	c.Input.SKU = "1C-abc" // Case-sensitive source identity, colliding application identifier.
	ds.Candidates = append(ds.Candidates, c)
	p, err := PlanCatalogImport(ds, s)
	if err != nil {
		t.Fatal(err)
	}
	q, _ := PlanCatalogImport(ds, s)
	if !reflect.DeepEqual(p, q) || p.Hash != q.Hash || p.Summary["conflict"] != 1 {
		t.Fatal("case identity/collision or deterministic plan failed")
	}
	s.Products = []domain.AdminProduct{{ID: "demo", Slug: ds.Candidates[0].Input.Slug}}
	p, _ = PlanCatalogImport(ds, s)
	if p.Summary["conflict"] != 2 {
		t.Fatal("demo adoption was allowed")
	}
}

func TestImportedPublicationEvidence(t *testing.T) {
	ds, _ := importPlannerFixture()
	c := ds.Candidates[0]
	if err := c.Evidence.ValidatePublication(c.Input, true); err != nil {
		t.Fatal(err)
	}
	for _, change := range []func(*domain.ImportCandidate){func(c *domain.ImportCandidate) { c.Evidence.CartonFactor = nil }, func(c *domain.ImportCandidate) { c.Evidence.Decisions = []string{"unresolved"} }, func(c *domain.ImportCandidate) { c.Evidence.CategoryAccepted = false }, func(c *domain.ImportCandidate) { c.Evidence.IdentityResolved = false }, func(c *domain.ImportCandidate) { c.Evidence.SourceAccepted = false }, func(c *domain.ImportCandidate) {
		c.Evidence.SalePrice = &domain.ImportPrice{Type: "Закупочные"}
	}, func(c *domain.ImportCandidate) { c.Input.Unit = "шт" }} {
		candidate := c
		change(&candidate)
		if candidate.Evidence.ValidatePublication(candidate.Input, true) == nil {
			t.Fatal("G: evidence bypass")
		}
	}
	if c.Evidence.ValidatePublication(c.Input, false) == nil {
		t.Fatal("Q: uninitialized stock published")
	}
}

type catalogFake struct {
	snapshot domain.CatalogImportSnapshot
	locked   bool
}

func (f *catalogFake) CatalogImportSnapshot(context.Context) (domain.CatalogImportSnapshot, error) {
	return f.snapshot, nil
}
func (f *catalogFake) WithCatalogImportLock(context.Context, string, string, func() error) error {
	f.locked = true
	return errors.New("unexpected apply")
}
func (f *catalogFake) ImportCatalogDictionary(context.Context, domain.StaffMutation, domain.ImportDictionary, string, string, domain.CatalogImportDataset) (string, error) {
	panic("unexpected write")
}
func (f *catalogFake) ImportCatalogProduct(context.Context, domain.StaffMutation, domain.ImportCandidate, domain.ImportDecision, string, string) error {
	panic("unexpected write")
}
func TestCatalogApplyRejectsHashBeforeWrites(t *testing.T) {
	ds, s := importPlannerFixture()
	f := &catalogFake{snapshot: s}
	a := NewCatalogImporter(f)
	err := a.Apply(context.Background(), ds, "wrong", s.Target, domain.StaffUser{ID: "stf_00000000000000000000000000000001"})
	if !errors.Is(err, domain.ErrConflict) || f.locked {
		t.Fatal("T: bad plan reached mutations", err)
	}
}
