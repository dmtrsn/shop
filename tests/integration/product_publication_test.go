//go:build integration

package integration_test

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"sweetshop/internal/application"
	"sweetshop/internal/domain"
	postgres "sweetshop/internal/repository/postgres"
	"sweetshop/tests/contract"
	"testing"
)

func TestProductPublicationParity(t *testing.T) {
	d := newDatabase(t, true)
	contract.RunProductPublication(t, d.store, func(p domain.Product) {
		d.exec(t, `UPDATE products SET is_draft=$2,price_minor=$3,old_price_minor=$4,stock=$5,category_id=NULLIF($6,''),manufacturer_id=NULLIF($7,''),brand_id=NULLIF($8,'') WHERE id=$1`, p.ID, p.IsDraft, p.PriceMinor, p.OldPriceMinor, p.Stock, p.Category.ID, p.Manufacturer.ID, p.Brand.ID)
	})
}

func TestDraftAdminTransitions(t *testing.T) {
	d := newDatabase(t, true)
	handler := d.staffServer(t, nil)
	login := d.signedInStaff(t, handler)
	admin := application.NewProductAdmin(d.store)
	staff := domain.StaffUser{ID: login.id}
	in := d.adminProduct(t, "p01").Input()
	in.Slug = "draft-foundation"
	in.SKU = "DRAFT-FOUNDATION"
	in.IsDraft = true
	in.CategoryID = ""
	in.ManufacturerID = ""
	in.BrandID = ""
	in.PriceMinor = 0
	in.OldPriceMinor = 0
	draft, err := admin.Create(d.ctx, mutationAs(t, staff, application.ProductCreate), in)
	if err != nil || !draft.IsDraft || draft.Category.ID != "" || draft.Manufacturer.ID != "" || draft.Brand.ID != "" {
		t.Fatalf("create incomplete draft: %+v %v", draft, err)
	}
	if ex := adminRequest(handler, login, "GET", "/api/admin/v1/products/"+draft.ID, ""); ex.Code != 200 || ex.body["category"] != nil || ex.body["manufacturer"] != nil || ex.body["brand"] != nil {
		t.Fatalf("nullable draft API %d %s", ex.Code, ex.Body.String())
	}
	baseEvents := len(d.auditTrail(t))
	if _, err := admin.Publish(d.ctx, mutationAs(t, staff, application.ProductPublish), draft.ID, draft.Revision); err == nil {
		t.Fatal("L: incomplete publish accepted")
	}
	if got := d.adminProduct(t, draft.ID); got.Revision != draft.Revision || !got.IsDraft || len(d.auditTrail(t)) != baseEvents {
		t.Fatal("failed publication changed data/audit")
	}
	archived, err := admin.Archive(d.ctx, mutationAs(t, staff, application.ProductArchive), draft.ID, draft.Revision)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := admin.Publish(d.ctx, mutationAs(t, staff, application.ProductPublish), draft.ID, archived.Revision); !errors.Is(err, domain.ErrConflict) {
		t.Fatal("archived draft published", err)
	}
	restored, err := admin.Restore(d.ctx, mutationAs(t, staff, application.ProductRestore), draft.ID, archived.Revision)
	if err != nil || !restored.IsDraft || restored.Archived {
		t.Fatal("K: restore published draft", err)
	}
	in.IsDraft = false
	in.CategoryID = "cat-bars"
	in.PriceMinor = 12345
	in.Stock = 12
	if _, err := admin.Update(d.ctx, mutationAs(t, staff, application.ProductUpdate), draft.ID, restored.Revision, in); err == nil {
		t.Fatal("generic update bypassed publish")
	}
	in.IsDraft = true
	edited, err := admin.Update(d.ctx, mutationAs(t, staff, application.ProductUpdate), draft.ID, restored.Revision, in)
	if err != nil {
		t.Fatal(err)
	}
	// Existing managed descriptions/media are outside the publication write.
	d.exec(t, `UPDATE products SET description='staff description',image='/assets/staff.webp' WHERE id=$1`, draft.ID)
	if _, err := admin.Publish(d.ctx, mutationAs(t, staff, application.ProductPublish), draft.ID, restored.Revision); !errors.Is(err, domain.ErrStaleRevision) {
		t.Fatal("stale publish", err)
	}
	if _, err := admin.Publish(d.ctx, mutationAs(t, staff, application.ProductUpdate), draft.ID, edited.Revision); err == nil {
		t.Fatal("wrong action accepted")
	}
	// Publication and audit must roll back together.
	d.exec(t, `CREATE FUNCTION reject_publish_audit() RETURNS trigger LANGUAGE plpgsql AS $$ BEGIN IF NEW.action='product.publish' THEN RAISE EXCEPTION 'test audit failure'; END IF; RETURN NEW; END $$; CREATE TRIGGER reject_publish_audit BEFORE INSERT ON staff_audit_events FOR EACH ROW EXECUTE FUNCTION reject_publish_audit()`)
	if _, err := admin.Publish(d.ctx, mutationAs(t, staff, application.ProductPublish), draft.ID, edited.Revision); err == nil {
		t.Fatal("audit failure ignored")
	}
	if p := d.adminProduct(t, draft.ID); !p.IsDraft || p.Revision != edited.Revision {
		t.Fatal("publication survived audit failure")
	}
	d.exec(t, `DROP TRIGGER reject_publish_audit ON staff_audit_events`)
	published, err := admin.Publish(d.ctx, mutationAs(t, staff, application.ProductPublish), draft.ID, edited.Revision)
	if err != nil || published.IsDraft || published.Revision != edited.Revision+1 || published.Description != "staff description" || published.Image != "/assets/staff.webp" {
		t.Fatalf("M: publish %+v %v", published, err)
	}
	if p, err := d.store.Product(d.ctx, draft.ID); err != nil || p.Manufacturer.ID != "" || p.Brand.ID != "" {
		t.Fatal("B: published optional refs", err)
	}
	if _, err := admin.Publish(d.ctx, mutationAs(t, staff, application.ProductPublish), draft.ID, published.Revision); !errors.Is(err, domain.ErrConflict) {
		t.Fatal("repeat publication", err)
	}
	// N: both application and database reject brand/NULL-manufacturer bypass.
	in.IsDraft = false
	in.BrandID = "b-atelier-noir"
	in.ManufacturerID = ""
	if _, err := admin.Update(d.ctx, mutationAs(t, staff, application.ProductUpdate), draft.ID, published.Revision, in); err == nil {
		t.Fatal("brand without manufacturer")
	}
	if _, err := d.pool.Exec(d.ctx, `UPDATE products SET brand_id='b-atelier-noir' WHERE id=$1`, draft.ID); err == nil {
		t.Fatal("SQL NULL brand consistency bypass")
	}
	in.ManufacturerID = "m-north"
	if _, err := admin.Update(d.ctx, mutationAs(t, staff, application.ProductUpdate), draft.ID, published.Revision, in); err == nil {
		t.Fatal("foreign brand")
	}
	// Active-reference publication guard, even when an edit retained an archived reference.
	in.BrandID = ""
	in.ManufacturerID = ""
	in.IsDraft = true
	edited, err = admin.Update(d.ctx, mutationAs(t, staff, application.ProductUpdate), draft.ID, published.Revision, in)
	if err != nil {
		t.Fatal(err)
	}
	d.exec(t, `UPDATE categories SET archived_at=now() WHERE id='cat-bars'`)
	if _, err := admin.Publish(d.ctx, mutationAs(t, staff, application.ProductPublish), draft.ID, edited.Revision); err == nil {
		t.Fatal("archived category publication")
	}
}

func TestDraftMigrationPreservesLegacyAndRefusesLossyRollback(t *testing.T) {
	d := newDatabase(t, false)
	dir := t.TempDir()
	files, err := filepath.Glob("../../migrations/*.up.sql")
	if err != nil {
		t.Fatal(err)
	}
	for _, f := range files {
		if strings.HasPrefix(filepath.Base(f), "021_") {
			continue
		}
		b, err := os.ReadFile(f)
		if err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(dir, filepath.Base(f)), b, 0600); err != nil {
			t.Fatal(err)
		}
	}
	if err := (postgres.Migrator{Directory: dir, Fixtures: postgres.FixtureApply}).Migrate(d.ctx, d.pool); err != nil {
		t.Fatal(err)
	}
	snapshot := func() string {
		var x string
		if err := d.pool.QueryRow(d.ctx, `SELECT jsonb_build_object('products',(SELECT jsonb_agg(to_jsonb(p) - 'is_draft' ORDER BY id) FROM products p),'orders',(SELECT jsonb_agg(to_jsonb(o) ORDER BY id) FROM orders o),'items',(SELECT jsonb_agg(to_jsonb(i) ORDER BY order_id,position) FROM order_items i))::text`).Scan(&x); err != nil {
			t.Fatal(err)
		}
		return x
	}
	before := snapshot()
	if err := (postgres.Migrator{Directory: "../../migrations", Fixtures: postgres.FixtureApply}).Migrate(d.ctx, d.pool); err != nil {
		t.Fatal(err)
	}
	if after := snapshot(); after != before {
		t.Fatal("Q: migration changed existing products/history")
	}
	if d.number(t, "SELECT count(*) FROM products WHERE is_draft") != 0 || d.number(t, "SELECT count(*) FROM products") != 24 {
		t.Fatal("Q: existing state changed")
	}
	down, err := os.ReadFile("../../migrations/021_product_drafts.down.sql")
	if err != nil {
		t.Fatal(err)
	}
	d.exec(t, "UPDATE products SET is_draft=true WHERE id='p01'")
	if _, err := d.pool.Exec(d.ctx, string(down)); err == nil {
		t.Fatal("lossy rollback accepted")
	}
	if d.number(t, "SELECT count(*) FROM products WHERE is_draft") != 1 {
		t.Fatal("rollback coerced draft")
	}
	d.exec(t, "UPDATE products SET is_draft=false WHERE id='p01'")
	d.exec(t, string(down))
	if snapshot() != before {
		t.Fatal("compatible down changed data")
	}
}

func TestDraftPurchaseRevalidatesAfterLockWait(t *testing.T) {
	for _, operation := range []string{"checkout", "repeat"} {
		t.Run(operation, func(t *testing.T) {
			d := newDatabase(t, true)
			input := repeatReview(t, d)
			tx, err := d.pool.Begin(d.ctx)
			if err != nil {
				t.Fatal(err)
			}
			defer tx.Rollback(context.Background())
			if _, err := tx.Exec(d.ctx, `UPDATE products SET is_draft=true WHERE id='p01'`); err != nil {
				t.Fatal(err)
			}
			done := make(chan error, 1)
			go func() {
				var err error
				if operation == "checkout" {
					_, _, err = d.store.CreateOrder(d.ctx, domain.DemoUserID, domain.CheckoutInput{DeliveryAddress: "Test"})
				} else {
					_, err = d.service.CommitRepeatV2(d.ctx, domain.DemoUserID, "ord-2026-002", input)
				}
				done <- err
			}()
			d.waitForBlocked(t, 1)
			if err := tx.Commit(d.ctx); err != nil {
				t.Fatal(err)
			}
			want := domain.ErrOutOfStock
			if operation == "repeat" {
				want = domain.ErrRepeatChanged
			}
			if err := receiveError(t, d.ctx, done); !errors.Is(err, want) {
				t.Fatalf("%s after draft commit: %v", operation, err)
			}
			if d.number(t, "SELECT count(*) FROM repeat_commits") != 0 || d.number(t, "SELECT count(*) FROM orders") != 1 {
				t.Fatal("draft purchase wrote an order or receipt")
			}
		})
	}
}
