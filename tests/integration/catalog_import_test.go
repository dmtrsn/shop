//go:build integration

package integration_test

import (
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"sync"
	"testing"

	"github.com/jackc/pgx/v5"
	"sweetshop/internal/application"
	"sweetshop/internal/domain"
	postgres "sweetshop/internal/repository/postgres"
)

func catalogDatabase(t *testing.T) *database {
	d := newDatabase(t, true)
	var name string
	var oid uint32
	if err := d.pool.QueryRow(d.ctx, `SELECT datname,oid FROM pg_database WHERE datname=current_database()`).Scan(&name, &oid); err != nil {
		t.Fatal(err)
	}
	attestation := postgres.CatalogDisposableAttestation(name, oid)
	d.exec(t, "COMMENT ON DATABASE "+pgx.Identifier{name}.Sanitize()+" IS '"+attestation+"'")
	d.exec(t, `INSERT INTO staff_users(id,email,display_name,password_hash) VALUES('stf_00000000000000000000000000000001','import@example.invalid','Catalog validator','not-a-login-credential')`)
	return d
}
func catalogActor() domain.StaffUser {
	return domain.StaffUser{ID: "stf_00000000000000000000000000000001"}
}
func catalogFixture() domain.CatalogImportDataset {
	ds := domain.CatalogImportDataset{Version: "i1-r1-v1", SourceSHA256: application.ApprovedCatalogSourceSHA256, MappingSHA256: application.ApprovedCatalogMappingSHA256, MappingCSV_SHA256: application.ApprovedCatalogCSV_SHA256, SnapshotDate: "2026-08-17", Dictionaries: []domain.ImportDictionary{{Kind: "category", Key: "cat-candy", ID: "cat-candy", Slug: "candy", Name: "Конфеты", Existing: true}}}
	for _, id := range []string{"A", "B", "C", "D", "E", "F"} {
		factor := "2.500"
		boxes := 4
		rem := "0.00000"
		in := domain.ProductInput{Slug: "1c-product-" + strings.ToLower(id), SKU: "1C-" + id, Name: "Same product name", CategoryID: "cat-candy", PriceMinor: 12345, Unit: "коробка", WeightGrams: 2500, Stock: 4, MinimumQuantity: 1, QuantityStep: 1}
		e := domain.ImportEvidence{SnapshotDate: ds.SnapshotDate, SourceSHA256: ds.SourceSHA256, MappingVersion: ds.Version, MappingSHA256: ds.MappingSHA256, MappingCSV_SHA256: ds.MappingCSV_SHA256, Scope: "disposable_snapshot", RawCode: "точный код 0" + id, RawManufacturerID: "0", CartonFactor: &factor, CoefficientStatus: "explicit_source_box_unit", CoefficientEvidence: "verified box unit", BoxPriceMinor: 12345, RawStockBase: "10.00000", WholeBoxes: &boxes, RemainderBase: &rem, SalePrice: &domain.ImportPrice{RecordID: "P" + id, Type: "Бакалейные", TypeID: "C", CurrencyID: "1", UnitID: "U" + id, AmountRUB: "123.45", PriceDate: "20260817"}, PricedUnit: &domain.ImportUnit{ID: "U" + id, Factor: factor}, CategoryKey: "cat-candy", CategoryConfidence: "high", CategoryEvidence: "accepted retail category", IdentityResolved: true, CategoryAccepted: true, SourceAccepted: true, Decisions: []string{}}
		c := domain.ImportCandidate{SourceID: id, CategoryKey: "cat-candy", Input: in, Evidence: e, InitializeInventory: true}
		switch id {
		case "A", "F":
			c.ManufacturerSourceID = id
			c.Evidence.RawManufacturerID = id
			c.Input.ManufacturerID = ""
		case "B":
			c.Input.Stock = 0
			z := 0
			c.Evidence.WholeBoxes = &z
			c.Evidence.RawStockBase = "0.00000"
		case "C":
			c.Input.IsDraft = true
			c.Input.PriceMinor = 0
			c.Evidence.BoxPriceMinor = 0
			c.Evidence.SalePrice = nil
			c.Evidence.PricedUnit = nil
			c.Evidence.Decisions = []string{"customer_box_sale_price_unverified"}
		case "D":
			c.Input.IsDraft = true
			c.Input.PriceMinor = 0
			c.Input.Stock = 0
			c.Evidence.BoxPriceMinor = 0
			c.Evidence.CartonFactor = nil
			c.Evidence.WholeBoxes = nil
			c.Evidence.RemainderBase = nil
			c.Evidence.CoefficientStatus = "unverified"
			c.Evidence.Decisions = []string{"carton_coefficient_or_role_unverified"}
			c.InitializeInventory = false
		case "E":
			c.Evidence.CoefficientStatus = "resolved_explicit_carton_equation"
		}
		ds.Candidates = append(ds.Candidates, c)
	}
	for _, id := range []string{"A", "F"} {
		ds.Dictionaries = append(ds.Dictionaries, domain.ImportDictionary{Kind: "manufacturer", Key: domain.CatalogSourceSystem + "/manufacturer/" + id, SourceID: id, Slug: "1c-manufacturer-" + strings.ToLower(id), Name: "Same manufacturer name"})
	}
	return ds
}
func (d *database) catalogPlan(t *testing.T, ds domain.CatalogImportDataset) domain.CatalogImportPlan {
	t.Helper()
	p, err := application.NewCatalogImporter(d.store).Plan(d.ctx, ds)
	if err != nil {
		t.Fatal(err)
	}
	return p
}
func (d *database) applyCatalog(t *testing.T, ds domain.CatalogImportDataset) {
	t.Helper()
	p := d.catalogPlan(t, ds)
	if err := application.NewCatalogImporter(d.store).Apply(d.ctx, ds, p.Hash, p.Target, catalogActor()); err != nil {
		t.Fatalf("apply: %v plan=%+v", err, p.Summary)
	}
}
func (d *database) importedID(t *testing.T, source string) string {
	t.Helper()
	return d.text(t, `SELECT product_id FROM product_import_sources WHERE source_system='1c-trade-main' AND source_id=$1`, source)
}
func (d *database) catalogDigest(t *testing.T) string {
	t.Helper()
	rows, err := d.pool.Query(d.ctx, `SELECT tablename FROM pg_tables WHERE schemaname='public' ORDER BY tablename`)
	if err != nil {
		t.Fatal(err)
	}
	tables := []string{}
	for rows.Next() {
		var table string
		if err := rows.Scan(&table); err != nil {
			t.Fatal(err)
		}
		tables = append(tables, table)
	}
	rows.Close()
	if rows.Err() != nil {
		t.Fatal(rows.Err())
	}
	data := map[string]string{}
	for _, table := range tables {
		var contents string
		if err := d.pool.QueryRow(d.ctx, `SELECT COALESCE(jsonb_agg(to_jsonb(t) ORDER BY to_jsonb(t)::text),'[]')::text FROM `+pgx.Identifier{table}.Sanitize()+` t`).Scan(&contents); err != nil {
			t.Fatal(err)
		}
		data[table] = contents
	}
	data["sequences"] = d.text(t, `SELECT COALESCE(jsonb_agg(to_jsonb(s) ORDER BY sequencename),'[]')::text FROM pg_sequences s WHERE schemaname='public'`)
	return domain.ImportHash(data)
}

func TestCatalogImportLifecycle(t *testing.T) {
	d := catalogDatabase(t)
	ds := catalogFixture()
	beforeHistory := d.text(t, `SELECT jsonb_agg(to_jsonb(i) ORDER BY order_id,position)::text FROM order_items i`)
	beforeDemo := d.text(t, `SELECT jsonb_agg(to_jsonb(p) ORDER BY id)::text FROM products p`)
	initial := d.catalogPlan(t, ds)
	before := d.catalogDigest(t)
	again := d.catalogPlan(t, ds)
	if !reflect.DeepEqual(initial, again) || before != d.catalogDigest(t) {
		t.Fatal("R: dry run changed database or plan")
	}
	d.applyCatalog(t, ds)
	if d.number(t, `SELECT count(*) FROM product_import_sources`) != 6 || d.number(t, `SELECT count(*) FROM manufacturer_import_sources`) != 2 || d.number(t, `SELECT count(DISTINCT manufacturer_id) FROM manufacturer_import_sources`) != 2 {
		t.Fatal("M/N: identities merged")
	}
	if demo := d.text(t, `SELECT jsonb_agg(to_jsonb(p) ORDER BY id)::text FROM products p WHERE id LIKE 'p__'`); demo != beforeDemo {
		t.Fatal("L: demo products changed")
	}
	a, b, c, e := d.importedID(t, "A"), d.importedID(t, "B"), d.importedID(t, "C"), d.importedID(t, "E")
	for _, id := range []string{a, b, e} {
		if _, err := d.store.Product(d.ctx, id); err != nil {
			t.Fatal("A/B/D: public product absent", err)
		}
	}
	if p := d.adminProduct(t, b); p.Stock != 0 || p.Manufacturer.ID != "" || p.Brand.ID != "" {
		t.Fatal("B/C: zero stock or optional references", p)
	}
	if p := d.adminProduct(t, c); !p.IsDraft || p.Stock != 4 || p.PriceMinor != 0 {
		t.Fatal("E: missing customer price not draft", p)
	}
	unchanged := d.catalogDigest(t)
	d.applyCatalog(t, ds)
	if unchanged != d.catalogDigest(t) {
		t.Fatal("H: identical run mutated rows, revisions, timestamps, audits or sequences")
	}
	// Manual price, editorial fields, old images/gallery, brands, collections and
	// archive/demotion all remain independently owned after source changes.
	admin := application.NewProductAdmin(d.store)
	current := d.adminProduct(t, a)
	brand, err := application.NewDictionaryAdmin(d.store).CreateBrand(d.ctx, mutationAs(t, catalogActor(), application.BrandCreate), domain.BrandInput{Slug: "staff-import-brand", Name: "Staff brand", ManufacturerID: current.Manufacturer.ID})
	if err != nil {
		t.Fatal(err)
	}
	asset := d.uploadMedia(t, catalogActor())
	if _, err := d.mediaLibrary(t).SetProductMedia(d.ctx, mutationAs(t, catalogActor(), application.ProductMediaUpdate), current.Revision, domain.ProductMedia{ProductID: a, PrimaryID: asset.ID, GalleryIDs: []string{}}); err != nil {
		t.Fatal(err)
	}
	current = d.adminProduct(t, a)
	in := current.Input()
	in.BrandID = brand.ID
	in.CollectionIDs = []string{"col-new"}
	in.PriceMinor = 20000
	in.Description = "staff description"
	in.Ingredients = "staff ingredients"
	in.Nutrition = "staff nutrition"
	in.Tags = []string{"editorial"}
	in.Badges = []string{"staff"}
	in.Featured = true
	edited, err := admin.Update(d.ctx, mutationAs(t, catalogActor(), application.ProductUpdate), a, current.Revision, in)
	if err != nil {
		t.Fatal(err)
	}
	d.exec(t, `UPDATE products SET image='/assets/staff.webp',gallery=ARRAY['/assets/gallery.webp'] WHERE id=$1`, a)
	manual := d.catalogDigest(t)
	d.applyCatalog(t, ds)
	if manual != d.catalogDigest(t) {
		t.Fatal("I/J: identical import changed manual correction or media")
	}
	ds.Candidates[0].Input.Name = "source changed name"
	d.applyCatalog(t, ds)
	got := d.adminProduct(t, a)
	if got.Name != "source changed name" || got.PriceMinor != 20000 || got.Description != "staff description" || got.Image != "/assets/staff.webp" || len(got.Gallery) != 1 || !got.Featured || got.Ingredients != in.Ingredients || got.Nutrition != in.Nutrition || !reflect.DeepEqual(got.Tags, in.Tags) || got.Brand.ID != brand.ID || got.ManagedMedia == nil || got.ManagedMedia.Primary == nil || got.ManagedMedia.Primary.ID != asset.ID || len(got.Collections) != 1 || got.Collections[0].ID != "col-new" {
		t.Fatal("J: staff fields overwritten", got)
	}
	ds.Candidates[0].ManufacturerSourceID, ds.Candidates[0].Evidence.RawManufacturerID = "F", "F"
	if p := d.catalogPlan(t, ds); p.Summary["conflict"] != 1 {
		t.Fatal("staff brand/source manufacturer conflict not planned", p.Summary)
	}
	ds.Candidates[0].ManufacturerSourceID, ds.Candidates[0].Evidence.RawManufacturerID = "A", "A"
	ds.Candidates[0].Input.PriceMinor = 30000
	ds.Candidates[0].Evidence.BoxPriceMinor = 30000
	p := d.catalogPlan(t, ds)
	if p.Summary["conflict"] != 1 {
		t.Fatal("K: divergent source/staff edit not conflict", p.Summary)
	}
	if err := application.NewCatalogImporter(d.store).Apply(d.ctx, ds, p.Hash, p.Target, catalogActor()); err == nil {
		t.Fatal("conflicting apply succeeded")
	}
	ds.Candidates[0].Input.PriceMinor = 12345
	ds.Candidates[0].Evidence.BoxPriceMinor = 12345
	current = d.adminProduct(t, a)
	in = current.Input()
	in.IsDraft = true
	edited, err = admin.Update(d.ctx, mutationAs(t, catalogActor(), application.ProductUpdate), a, current.Revision, in)
	if err != nil {
		t.Fatal(err)
	}
	archived, err := admin.Archive(d.ctx, mutationAs(t, catalogActor(), application.ProductArchive), a, edited.Revision)
	if err != nil {
		t.Fatal(err)
	}
	ds.Candidates[0].Input.Name = "source changed again"
	d.applyCatalog(t, ds)
	got = d.adminProduct(t, a)
	if !got.IsDraft || !got.Archived || got.ArchivedAt == nil || got.ArchivedAt.Equal(*archived.ArchivedAt) == false {
		t.Fatal("X: manual state lost")
	}
	if history := d.text(t, `SELECT jsonb_agg(to_jsonb(i) ORDER BY order_id,position)::text FROM order_items i`); history != beforeHistory {
		t.Fatal("W: historical snapshot changed")
	}
	// Permanent identity, initialized inventory, and rollback cannot be destroyed.
	for _, sql := range []string{`UPDATE product_import_sources SET source_id='other' WHERE source_id='A'`, `UPDATE product_import_sources SET product_id='p01' WHERE source_id='A'`, `UPDATE product_import_sources SET inventory_initialized=false WHERE source_id='A'`, `DELETE FROM product_import_sources WHERE source_id='A'`, `DELETE FROM manufacturer_import_sources WHERE source_id='A'`} {
		if _, err := d.pool.Exec(d.ctx, sql); err == nil {
			t.Fatal("identity/provenance guard bypass", sql)
		}
	}
	down, err := os.ReadFile("../../migrations/022_catalog_import_sources.down.sql")
	if err != nil {
		t.Fatal(err)
	}
	if _, err := d.pool.Exec(d.ctx, string(down)); err == nil {
		t.Fatal("lossy down allowed")
	}
}

func TestCatalogImportedPublicationGuards(t *testing.T) {
	d := catalogDatabase(t)
	ds := catalogFixture()
	d.applyCatalog(t, ds)
	id := d.importedID(t, "D")
	admin := application.NewProductAdmin(d.store)
	current := d.adminProduct(t, id)
	in := current.Input()
	in.PriceMinor = 22222
	in.Stock = 3
	edited, err := admin.Update(d.ctx, mutationAs(t, catalogActor(), application.ProductUpdate), id, current.Revision, in)
	if err != nil {
		t.Fatal(err)
	}
	handler := d.staffServer(t, nil)
	login := d.signedInStaff(t, handler)
	before := d.catalogDigest(t)
	if _, err := admin.Publish(d.ctx, mutationAs(t, catalogActor(), application.ProductPublish), id, edited.Revision); err == nil {
		t.Fatal("G: unresolved imported draft published with positive price/stock")
	}
	if response := adminRequest(handler, login, "POST", "/api/admin/v1/products/"+id+"/publish", fmt.Sprintf(`{"expectedRevision":%d}`, edited.Revision)); response.Code != 422 {
		t.Fatal("G: HTTP imported publication bypass", response.Code, response.Body.String())
	}
	in.IsDraft = false
	if _, err := admin.Update(d.ctx, mutationAs(t, catalogActor(), application.ProductUpdate), id, edited.Revision, in); err == nil {
		t.Fatal("G: generic edit bypass")
	}
	if before != d.catalogDigest(t) {
		t.Fatal("failed guard wrote rows/audit")
	}
	archived, err := admin.Archive(d.ctx, mutationAs(t, catalogActor(), application.ProductArchive), id, edited.Revision)
	if err != nil {
		t.Fatal(err)
	}
	restored, err := admin.Restore(d.ctx, mutationAs(t, catalogActor(), application.ProductRestore), id, archived.Revision)
	if err != nil || !restored.IsDraft {
		t.Fatal("G: restore published draft", err)
	}
	// Reviewed resolution initializes inventory once. Manual stock before this
	// point was only technical draft stock and did not mark initialization.
	idx := 3
	resolved := &ds.Candidates[idx]
	factor := "2.500"
	boxes := 4
	rem := "0.00000"
	resolved.Evidence.CartonFactor = &factor
	resolved.Evidence.CoefficientStatus = "explicit_source_box_unit"
	resolved.Evidence.WholeBoxes = &boxes
	resolved.Evidence.RemainderBase = &rem
	resolved.Evidence.Decisions = []string{}
	resolved.Evidence.BoxPriceMinor = 12345
	resolved.Input.PriceMinor = 12345
	resolved.Input.Stock = 4
	resolved.InitializeInventory = true
	// The baseline price was 0 and staff corrected it concurrently: report the
	// conflict until the explicit manual decision agrees with the accepted price.
	plan := d.catalogPlan(t, ds)
	if plan.Summary["conflict"] != 1 {
		t.Fatal("resolved evidence silently replaced manual price")
	}
	current = d.adminProduct(t, id)
	in = current.Input()
	in.PriceMinor = 12345
	if _, err := admin.Update(d.ctx, mutationAs(t, catalogActor(), application.ProductUpdate), id, current.Revision, in); err != nil {
		t.Fatal(err)
	}
	d.applyCatalog(t, ds)
	current = d.adminProduct(t, id)
	if current.Stock != 4 || !current.IsDraft || d.number(t, `SELECT count(*) FROM product_import_sources WHERE source_id='D' AND inventory_initialized`) != 1 {
		t.Fatal("Q: resolution did not initialize once")
	}
	published, err := admin.Publish(d.ctx, mutationAs(t, catalogActor(), application.ProductPublish), id, current.Revision)
	if err != nil || published.IsDraft {
		t.Fatal("resolved draft publish", err)
	}
	d.exec(t, `UPDATE products SET stock=1,revision=revision+1 WHERE id=$1`, id)
	before = d.catalogDigest(t)
	d.applyCatalog(t, ds)
	if before != d.catalogDigest(t) {
		t.Fatal("Q: rerun initialized a second time")
	}
	// Snapshot publication can never be used outside the attested environment.
	var name string
	if err := d.pool.QueryRow(d.ctx, "SELECT current_database()").Scan(&name); err != nil {
		t.Fatal(err)
	}
	current = d.adminProduct(t, id)
	in = current.Input()
	in.IsDraft = true
	if _, err := admin.Update(d.ctx, mutationAs(t, catalogActor(), application.ProductUpdate), id, current.Revision, in); err != nil {
		t.Fatal(err)
	}
	d.exec(t, "COMMENT ON DATABASE "+pgx.Identifier{name}.Sanitize()+" IS NULL")
	current = d.adminProduct(t, id)
	if _, err := admin.Publish(d.ctx, mutationAs(t, catalogActor(), application.ProductPublish), id, current.Revision); err == nil {
		t.Fatal("Y: imported August draft published outside validation target")
	}
}

func TestCatalogImportInventoryWithCheckoutAndCancellation(t *testing.T) {
	d := catalogDatabase(t)
	ds := catalogFixture()
	d.applyCatalog(t, ds)
	id := d.importedID(t, "A")
	order := d.placeOrder(t, "usr-demo", line{product: id, qty: 1})
	if p := d.adminProduct(t, id); p.Stock != 3 {
		t.Fatal("checkout did not decrement")
	}
	before := d.catalogDigest(t)
	d.applyCatalog(t, ds)
	if before != d.catalogDigest(t) {
		t.Fatal("O: reimport changed checkout inventory")
	}
	ds.Candidates[0].Input.Name = "updated name after sale"
	d.applyCatalog(t, ds)
	if p := d.adminProduct(t, id); p.Stock != 3 {
		t.Fatal("source field update reset checkout stock")
	}
	if _, err := application.NewOrderAdmin(d.store).Cancel(d.ctx, mutationAs(t, catalogActor(), application.OrderCancel), order.ID, 1); err != nil {
		t.Fatal(err)
	}
	if p := d.adminProduct(t, id); p.Stock != 4 {
		t.Fatal("cancellation did not restore")
	}
	before = d.catalogDigest(t)
	d.applyCatalog(t, ds)
	if before != d.catalogDigest(t) {
		t.Fatal("P: reimport changed cancellation restock")
	}
	// A newer inventory observation is evidence for reconciliation, never reset.
	boxes := 99
	ds.Candidates[0].Input.Stock = boxes
	ds.Candidates[0].Evidence.WholeBoxes = &boxes
	ds.Candidates[0].Evidence.RawStockBase = "247.50000"
	plan := d.catalogPlan(t, ds)
	if plan.Products[0].InventoryWarning == "" {
		t.Fatal("incoming stock difference unreported")
	}
	d.applyCatalog(t, ds)
	if p := d.adminProduct(t, id); p.Stock != 4 {
		t.Fatal("new stock reset inventory")
	}
}

func TestCatalogImportAtomicFailuresAndResume(t *testing.T) {
	for _, failure := range []string{"product", "binding", "audit", "manufacturer_binding", "dictionary_audit"} {
		t.Run(failure, func(t *testing.T) {
			d := catalogDatabase(t)
			ds := catalogFixture()
			ds.Candidates = ds.Candidates[:1]
			table, condition := "products", "NEW.sku LIKE '1C-%'"
			switch failure {
			case "binding":
				table = "product_import_sources"
				condition = "true"
			case "audit":
				table = "staff_audit_events"
				condition = "NEW.action='product.import'"
			case "manufacturer_binding":
				table = "manufacturer_import_sources"
				condition = "true"
			case "dictionary_audit":
				table = "staff_audit_events"
				condition = "NEW.action='manufacturer.import'"
			}
			d.exec(t, `CREATE FUNCTION reject_import() RETURNS trigger LANGUAGE plpgsql AS $$ BEGIN IF `+condition+` THEN RAISE EXCEPTION 'injected import failure'; END IF; RETURN NEW; END $$; CREATE TRIGGER reject_import BEFORE INSERT ON `+table+` FOR EACH ROW EXECUTE FUNCTION reject_import()`)
			p := d.catalogPlan(t, ds)
			if err := application.NewCatalogImporter(d.store).Apply(d.ctx, ds, p.Hash, p.Target, catalogActor()); err == nil {
				t.Fatal("injected failure ignored")
			}
			if d.number(t, `SELECT count(*) FROM products WHERE sku LIKE '1C-%'`) != 0 || d.number(t, `SELECT count(*) FROM product_import_sources`) != 0 || d.number(t, `SELECT count(*) FROM staff_audit_events WHERE action='product.import'`) != 0 {
				t.Fatal("V: product/binding/audit partial commit")
			}
			if failure == "manufacturer_binding" || failure == "dictionary_audit" {
				if d.number(t, `SELECT count(*) FROM manufacturers WHERE slug LIKE '1c-manufacturer-%'`) != 0 || d.number(t, `SELECT count(*) FROM manufacturer_import_sources`) != 0 {
					t.Fatal("dictionary identity partial commit")
				}
			}
			d.exec(t, `DROP TRIGGER reject_import ON `+table)
			d.applyCatalog(t, ds)
			if d.number(t, `SELECT count(*) FROM products WHERE sku LIKE '1C-%'`) != 1 || d.number(t, `SELECT count(*) FROM manufacturer_import_sources`) != 1 {
				t.Fatal("interrupted setup did not resume")
			}
			if d.number(t, `SELECT count(*) FROM staff_audit_events WHERE action='manufacturer.import'`) != 1 {
				t.Fatal("resumed dictionary duplicated audit")
			}
		})
	}
}

func TestCatalogImportConcurrentIdentityAndStalePlan(t *testing.T) {
	d := catalogDatabase(t)
	ds := catalogFixture()
	ds.Candidates = ds.Candidates[:1]
	p := d.catalogPlan(t, ds)
	a := application.NewCatalogImporter(d.store)
	start := make(chan struct{})
	errs := make(chan error, 2)
	var wg sync.WaitGroup
	for i := 0; i < 2; i++ {
		wg.Add(1)
		go func() { defer wg.Done(); <-start; errs <- a.Apply(d.ctx, ds, p.Hash, p.Target, catalogActor()) }()
	}
	close(start)
	wg.Wait()
	close(errs)
	success := 0
	for err := range errs {
		if err == nil {
			success++
		} else if !errors.Is(err, domain.ErrConflict) {
			t.Fatal(err)
		}
	}
	if success != 1 || d.number(t, `SELECT count(*) FROM product_import_sources`) != 1 || d.number(t, `SELECT count(*) FROM staff_audit_events WHERE action='product.import'`) != 1 {
		t.Fatal("U: concurrent duplicate import", success)
	}
	// Direct repository race exercises source-key uniqueness below the coordinator.
	candidate := ds.Candidates[0]
	candidate.SourceID = "Race"
	candidate.Input.Slug = "1c-product-race"
	candidate.Input.SKU = "1C-Race"
	candidate.ManufacturerSourceID = ""
	ds.Candidates = []domain.ImportCandidate{candidate}
	p = d.catalogPlan(t, ds)
	decision := p.Products[0]
	mutation := mutationAs(t, catalogActor(), application.ProductImport)
	errs = make(chan error, 2)
	for i := 0; i < 2; i++ {
		wg.Add(1)
		go func(i int) {
			defer wg.Done()
			errs <- d.store.ImportCatalogProduct(d.ctx, mutation, candidate, decision, fmt.Sprintf("prd_race_%d", i), domain.ImportHash(i))
		}(i)
	}
	wg.Wait()
	close(errs)
	success = 0
	for err := range errs {
		if err == nil {
			success++
		}
	}
	if success != 1 || d.number(t, `SELECT count(*) FROM product_import_sources WHERE source_id='Race'`) != 1 {
		t.Fatal("unique source binding race created duplicates")
	}
	// A preplanned update refuses a stale product after a real checkout.
	ds = catalogFixture()
	ds.Candidates = ds.Candidates[:1]
	ds.Candidates[0].Input.Name = "incoming name"
	p = d.catalogPlan(t, ds)
	id := d.importedID(t, "A")
	d.placeOrder(t, "usr-demo", line{product: id, qty: 1})
	decision = p.Products[0]
	if err := d.store.ImportCatalogProduct(d.ctx, mutation, ds.Candidates[0], decision, id, domain.ImportHash("stale")); !errors.Is(err, domain.ErrStaleRevision) {
		t.Fatal("stale row did not conflict", err)
	}
	if err := a.Apply(d.ctx, ds, p.Hash, p.Target, catalogActor()); !errors.Is(err, domain.ErrConflict) {
		t.Fatal("changed target plan accepted", err)
	}
}

func TestCatalogImportUnsafeTarget(t *testing.T) {
	d := newDatabase(t, true)
	ds := catalogFixture()
	if _, err := application.NewCatalogImporter(d.store).Plan(d.ctx, ds); err == nil {
		t.Fatal("Y: unattested test database accepted")
	}
}

func TestCatalogImportFullDryRun(t *testing.T) {
	source := "../../import/shop_catalog_1c_2026-08-17_preliminary.json"
	if _, err := os.Stat(source); os.IsNotExist(err) {
		t.Skip("private approved dataset absent")
	}
	ds, err := application.LoadCatalogImport(source, "../../artifacts/i1-r1-catalog-mapping/mapping-manifest.json")
	if err != nil {
		t.Fatal(err)
	}
	d := catalogDatabase(t)
	before := d.catalogDigest(t)
	p := d.catalogPlan(t, ds)
	again := d.catalogPlan(t, ds)
	if !reflect.DeepEqual(p, again) || before != d.catalogDigest(t) {
		t.Fatal("R/Z: full dry run not deterministic or mutated database")
	}
	want := map[string]int{"create": 2765, "skipped": 3, "public_proposals": 2744, "draft_proposals": 21, "public_positive_stock": 1123, "public_zero_stock": 1621, "public_whole_boxes": 11478}
	for k, v := range want {
		if p.Summary[k] != v {
			t.Fatalf("%s=%d want %d; summary %+v", k, p.Summary[k], v, p.Summary)
		}
	}
	manufacturers, categories := 0, 0
	for _, x := range p.Dictionaries {
		if x.Action == "create" {
			if x.Dictionary.Kind == "manufacturer" {
				manufacturers++
			} else {
				categories++
			}
		}
	}
	if manufacturers != 205 || categories != 8 {
		t.Fatalf("dictionary totals %d/%d", manufacturers, categories)
	}
	if p.Summary["conflict"] != 0 || p.Summary["requires_review"] != 0 {
		t.Fatal(p.Summary)
	}
	if dir := os.Getenv("CATALOG_IMPORT_REPORT_DIR"); dir != "" {
		if err := application.WriteCatalogImportReports(filepath.Join(dir, "full-dry-run"), p); err != nil {
			t.Fatal(err)
		}
		b, _ := json.MarshalIndent(map[string]any{"beforeDigest": before, "afterDigest": d.catalogDigest(t), "summary": p.Summary, "manufacturerIdentities": manufacturers, "newCategories": categories, "planHash": p.Hash}, "", "  ")
		if err := os.WriteFile(filepath.Join(dir, "full-dry-run-evidence.json"), b, 0600); err != nil {
			t.Fatal(err)
		}
	}
	t.Logf("Z: %+v; manufacturers=%d; categories=%d; plan=%s", p.Summary, manufacturers, categories, p.Hash)
	// Only a small real mixed batch is allowed in I2-B. The full dataset above
	// remains a dry run. This batch includes recovered and unresolved cartons,
	// absent manufacturer, purchase-only price, ambiguous category and duplicates.
	mixed := []string{"1HD", "9KP", "QXH", "ADR", "OC7", "GEE", "OLW", "U3Z", "U5W"}
	for _, c := range ds.Candidates {
		if c.ManufacturerSourceID == "" && c.ExcludedReason == "" && !c.Input.IsDraft {
			mixed = append(mixed, c.SourceID)
			break
		}
	}
	small, err := application.SelectCatalogImportBatch(ds, mixed)
	if err != nil {
		t.Fatal(err)
	}
	d.applyCatalog(t, small)
	before = d.catalogDigest(t)
	d.applyCatalog(t, small)
	if before != d.catalogDigest(t) {
		t.Fatal("real mixed batch not idempotent")
	}
	if d.number(t, `SELECT count(*) FROM product_import_sources`) != int64(len(mixed)) {
		t.Fatal("mixed batch count")
	}
}

func TestCatalogImportRevalidatesAfterInventoryLockWait(t *testing.T) {
	for _, operation := range []string{"checkout", "cancellation"} {
		t.Run(operation, func(t *testing.T) {
			d := catalogDatabase(t)
			ds := catalogFixture()
			ds.Candidates = ds.Candidates[:1]
			d.applyCatalog(t, ds)
			id := d.importedID(t, "A")
			var order domain.Order
			if operation == "cancellation" {
				order = d.placeOrder(t, "usr-demo", line{product: id, qty: 1})
			} else {
				if _, err := d.store.ClearCart(d.ctx, "usr-demo", false); err != nil {
					t.Fatal(err)
				}
				d.set(t, "usr-demo", id, 1, true)
			}
			ds.Candidates[0].Input.Name = "incoming after inventory mutation"
			plan := d.catalogPlan(t, ds)
			decision := plan.Products[0]
			inventoryStore, gate := d.gatedStore(t, "commit")
			inventoryDone := make(chan error, 1)
			go func() {
				if operation == "checkout" {
					_, err := application.New(inventoryStore, application.Options{AllowDemoAccount: true}).Checkout(d.ctx, "usr-demo", domain.CheckoutInput{DeliveryAddress: "Test"})
					inventoryDone <- err
				} else {
					_, err := application.NewOrderAdmin(inventoryStore).Cancel(d.ctx, mutationAs(t, catalogActor(), application.OrderCancel), order.ID, 1)
					inventoryDone <- err
				}
			}()
			gate.wait(t, d.ctx) // Real checkout/cancellation holds product locks before commit.
			importDone := make(chan error, 1)
			go func() {
				importDone <- d.store.ImportCatalogProduct(d.ctx, mutationAs(t, catalogActor(), application.ProductImport), ds.Candidates[0], decision, id, domain.ImportHash(operation))
			}()
			d.waitForLockWaiters(t, 1)
			gate.release()
			if err := <-inventoryDone; err != nil {
				t.Fatal(err)
			}
			if err := <-importDone; !errors.Is(err, domain.ErrStaleRevision) {
				t.Fatal("inventory change was overwritten after lock wait", err)
			}
			want := 3
			if operation == "cancellation" {
				want = 4
			}
			if p := d.adminProduct(t, id); p.Stock != want || p.Name == ds.Candidates[0].Input.Name {
				t.Fatal("lock-wait import changed inventory or fields")
			}
			d.applyCatalog(t, ds)
			if p := d.adminProduct(t, id); p.Stock != want {
				t.Fatal("fresh plan reset inventory")
			}
		})
	}
}

func TestCatalogImportCLI(t *testing.T) {
	source := "../../import/shop_catalog_1c_2026-08-17_preliminary.json"
	if _, err := os.Stat(source); os.IsNotExist(err) {
		t.Skip("private approved dataset absent")
	}
	d := catalogDatabase(t)
	report := filepath.Join(t.TempDir(), "catalog-report")
	args := []string{"catalog", "import", "--source", source, "--mapping", "../../artifacts/i1-r1-catalog-mapping/mapping-manifest.json", "--report-dir", report, "--source-ids", "1HD,QXH,ADR"}
	before := d.catalogDigest(t)
	r := d.shopctl(t, "demo", "", args...)
	if r.code != 0 {
		t.Fatalf("CLI dry run: %+v", r)
	}
	if before != d.catalogDigest(t) {
		t.Fatal("R: default CLI dry run wrote to database")
	}
	var out struct {
		PlanHash, Target string
		Applied          bool
		Summary          map[string]int
	}
	if err := json.Unmarshal([]byte(r.stdout), &out); err != nil {
		t.Fatal(err)
	}
	if out.Applied || out.Summary["create"] != 3 || out.PlanHash == "" {
		t.Fatal("default was not a deterministic dry run", r.stdout)
	}
	apply := append(append([]string{}, args...), "--apply", "--expected-plan-hash", out.PlanHash, "--disposable-target", out.Target, "--staff-email", "import@example.invalid")
	production := d.shopctl(t, "production", "", apply...)
	if production.code == 0 {
		t.Fatal("Y: production mode apply accepted")
	}
	wrong := append(append([]string{}, args...), "--apply", "--expected-plan-hash", strings.Repeat("0", 64), "--disposable-target", out.Target, "--staff-email", "import@example.invalid")
	rejected := d.shopctl(t, "demo", "", wrong...)
	if rejected.code != 3 || before != d.catalogDigest(t) {
		t.Fatal("T: wrong plan accepted or wrote rows", rejected)
	}
	applied := d.shopctl(t, "demo", "", apply...)
	if applied.code != 0 || d.number(t, `SELECT count(*) FROM product_import_sources`) != 3 {
		t.Fatalf("CLI apply: %+v", applied)
	}
	stale := d.shopctl(t, "demo", "", apply...)
	if stale.code != 3 {
		t.Fatal("changed target state accepted stale plan", stale)
	}
	for _, name := range []string{"summary.txt", "plan.json", "product-decisions.json", "dictionary-plan.json", "conflicts.json", "draft-decisions.json", "inventory-warnings.json"} {
		if _, err := os.Stat(filepath.Join(report, name)); err != nil {
			t.Fatal(err)
		}
	}
	r.assertNoSecrets(t, "not-a-login-credential", d.dsn())
	applied.assertNoSecrets(t, "not-a-login-credential", d.dsn())
}

func TestCatalogImportBindingConstraintsAndMigration(t *testing.T) {
	d := catalogDatabase(t)
	legacy := func() string {
		return d.text(t, `SELECT jsonb_build_object('products',(SELECT jsonb_agg(to_jsonb(t) ORDER BY id) FROM products t),'manufacturers',(SELECT jsonb_agg(to_jsonb(t) ORDER BY id) FROM manufacturers t),'categories',(SELECT jsonb_agg(to_jsonb(t) ORDER BY id) FROM categories t),'orders',(SELECT jsonb_agg(to_jsonb(t) ORDER BY id) FROM orders t),'items',(SELECT jsonb_agg(to_jsonb(t) ORDER BY order_id,position) FROM order_items t))::text`)
	}
	before := legacy()
	down, err := os.ReadFile("../../migrations/022_catalog_import_sources.down.sql")
	if err != nil {
		t.Fatal(err)
	}
	d.exec(t, string(down))
	if legacy() != before {
		t.Fatal("empty down changed catalog/history")
	}
	up, err := os.ReadFile("../../migrations/022_catalog_import_sources.up.sql")
	if err != nil {
		t.Fatal(err)
	}
	d.exec(t, string(up))
	if legacy() != before {
		t.Fatal("migration changed existing catalog/history")
	}
	ds := catalogFixture()
	ds.Candidates = ds.Candidates[:1]
	rawArticle := "Артикул 00 / пробелы"
	ds.Candidates[0].Evidence.RawArticle = &rawArticle
	d.applyCatalog(t, ds)
	if d.text(t, `SELECT raw_code FROM product_import_sources WHERE source_id='A'`) != "точный код 0A" || d.text(t, `SELECT raw_article FROM product_import_sources WHERE source_id='A'`) != rawArticle {
		t.Fatal("exact raw provenance lost")
	}
	beforeDigest := d.catalogDigest(t)
	for _, sql := range []string{
		`UPDATE product_import_sources SET carton_factor=-1 WHERE source_id='A'`,
		`UPDATE product_import_sources SET carton_factor='NaN' WHERE source_id='A'`,
		`UPDATE product_import_sources SET carton_factor='Infinity' WHERE source_id='A'`,
		`UPDATE product_import_sources SET evidence=evidence-'sourceAccepted' WHERE source_id='A'`,
		`UPDATE product_import_sources SET evidence=evidence||'{"unrelatedCustomerData":[]}'::jsonb WHERE source_id='A'`,
		`UPDATE product_import_sources SET evidence=jsonb_set(evidence,'{scope}','null') WHERE source_id='A'`,
		`UPDATE product_import_sources SET evidence=jsonb_set(evidence,'{sourceSHA256}','null') WHERE source_id='A'`,
		`UPDATE product_import_sources SET evidence=jsonb_set(evidence,'{rawCode}','null') WHERE source_id='A'`,
		`UPDATE product_import_sources SET raw_code='coerced' WHERE source_id='A'`,
		`UPDATE product_import_sources SET raw_article=NULL WHERE source_id='A'`,
		`UPDATE product_import_sources SET box_price_minor=1 WHERE source_id='A'`,
		`UPDATE product_import_sources SET whole_boxes=99 WHERE source_id='A'`,
		`UPDATE manufacturer_import_sources SET manufacturer_id='m-north' WHERE source_id='A'`,
	} {
		if _, err := d.pool.Exec(d.ctx, sql); err == nil {
			t.Fatal("binding constraint bypass", sql)
		}
	}
	if beforeDigest != d.catalogDigest(t) {
		t.Fatal("rejected constraint changed database")
	}
	// Source identity is unique, and each normal catalog target has at most one
	// identity in this source system. FKs refuse orphan bindings/target deletion.
	if _, err := d.pool.Exec(d.ctx, `INSERT INTO product_import_sources SELECT source_system,'Other',product_id,raw_code,raw_article,snapshot_date,source_sha256,mapping_version,mapping_sha256,mapping_csv_sha256,carton_factor,coefficient_status,box_price_minor,raw_stock_base,whole_boxes,remainder_base,inventory_initialized,evidence,unresolved_decisions,last_applied_fingerprint,owned_baseline,operation_hash,created_at,updated_at FROM product_import_sources WHERE source_id='A'`); err == nil {
		t.Fatal("duplicate target identity accepted")
	}
	if _, err := d.pool.Exec(d.ctx, `DELETE FROM products WHERE id=(SELECT product_id FROM product_import_sources WHERE source_id='A')`); err == nil {
		t.Fatal("orphan binding allowed")
	}
}
