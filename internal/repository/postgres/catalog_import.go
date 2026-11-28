package postgres

import (
	"context"
	"errors"
	"fmt"
	"regexp"
	"strconv"
	"time"

	"github.com/jackc/pgx/v5"
	"sweetshop/internal/domain"
)

var catalogDisposableName = regexp.MustCompile(`^shop_test_[0-9a-f]{24}$`)

// A randomly named, explicitly attested test database and dedicated test role
// are required at every import entry point. There is no production override.
// The comment contains this database's OID as protection against accidental
// reuse of an attestation after a database is recreated with the same name.
func verifyCatalogTarget(ctx context.Context, q rowQuerier, expected string) (string, error) {
	var name, role, comment, oid, owner string
	err := q.QueryRow(ctx, `SELECT current_database(),current_user,COALESCE(shobj_description(oid,'pg_database'),''),oid::text,pg_get_userbyid(datdba) FROM pg_database WHERE datname=current_database()`).Scan(&name, &role, &comment, &oid, &owner)
	if err != nil {
		return "", err
	}
	if role != "shop_test_admin" || owner != role || !catalogDisposableName.MatchString(name) || comment != "shop-catalog-disposable-v1:"+name+":"+oid || (expected != "" && expected != name) {
		return "", errors.New("catalog import requires an attested disposable test database")
	}
	return name, nil
}
func (s *Store) VerifyCatalogImportTarget(ctx context.Context, expected string) error {
	_, err := verifyCatalogTarget(ctx, s.pool, expected)
	return err
}

func (s *Store) CatalogImportSnapshot(ctx context.Context) (domain.CatalogImportSnapshot, error) {
	tx, err := s.pool.BeginTx(ctx, pgx.TxOptions{IsoLevel: pgx.RepeatableRead, AccessMode: pgx.ReadOnly})
	if err != nil {
		return domain.CatalogImportSnapshot{}, err
	}
	defer tx.Rollback(ctx)
	return catalogSnapshot(ctx, tx)
}
func catalogSnapshot(ctx context.Context, tx pgx.Tx) (domain.CatalogImportSnapshot, error) {
	s := domain.CatalogImportSnapshot{Products: []domain.AdminProduct{}, Dictionaries: []domain.ImportDictionary{}, Bindings: []domain.ProductImportBinding{}, ManufacturerBindings: map[string]string{}}
	var err error
	s.Target, err = verifyCatalogTarget(ctx, tx, "")
	if err != nil {
		return s, err
	}
	var count int
	var latest string
	if err := tx.QueryRow(ctx, `SELECT count(*),max(version),string_agg(version||':'||checksum||':'||outcome,',' ORDER BY version) FROM schema_migrations`).Scan(&count, &latest, &s.Schema); err != nil {
		return s, err
	}
	if count != 22 || latest != "022_catalog_import_sources" {
		return s, errors.New("catalog import requires schema 022 exactly; migrate separately")
	}
	if err := tx.QueryRow(ctx, `SELECT oid::text||':'||(SELECT system_identifier::text FROM pg_control_system()) FROM pg_database WHERE datname=current_database()`).Scan(&s.Identity); err != nil {
		return s, err
	}
	var auxiliary string
	if err := tx.QueryRow(ctx, `SELECT jsonb_build_object(
		'manufacturerSources',(SELECT COALESCE(jsonb_agg(to_jsonb(t) ORDER BY source_id COLLATE "C"),'[]') FROM manufacturer_import_sources t),
		'brands',(SELECT COALESCE(jsonb_agg(to_jsonb(t) ORDER BY id),'[]') FROM brands t),
		'collections',(SELECT COALESCE(jsonb_agg(to_jsonb(t) ORDER BY id),'[]') FROM collections t),
		'categories',(SELECT COALESCE(jsonb_agg(to_jsonb(t) ORDER BY id),'[]') FROM categories t),
		'manufacturers',(SELECT COALESCE(jsonb_agg(to_jsonb(t) ORDER BY id),'[]') FROM manufacturers t)
	)::text`).Scan(&auxiliary); err != nil {
		return s, err
	}
	s.AuxiliaryHash = domain.ImportHash(auxiliary)
	rows, err := tx.Query(ctx, "SELECT "+adminProductColumns+productJoins+" ORDER BY p.id")
	if err != nil {
		return s, err
	}
	for rows.Next() {
		p, err := scanAdminProduct(rows)
		if err != nil {
			rows.Close()
			return s, err
		}
		s.Products = append(s.Products, p)
	}
	rows.Close()
	if rows.Err() != nil {
		return s, rows.Err()
	}
	rows, err = tx.Query(ctx, `SELECT 'category',id,slug,name,COALESCE(parent_id,''),revision,archived_at IS NOT NULL FROM categories UNION ALL SELECT 'manufacturer',id,slug,name,'',revision,archived_at IS NOT NULL FROM manufacturers UNION ALL SELECT 'brand',id,slug,name,manufacturer_id,revision,archived_at IS NOT NULL FROM brands UNION ALL SELECT 'collection',id,slug,name,'',revision,archived_at IS NOT NULL FROM collections ORDER BY 1,2`)
	if err != nil {
		return s, err
	}
	for rows.Next() {
		var d domain.ImportDictionary
		if err := rows.Scan(&d.Kind, &d.ID, &d.Slug, &d.Name, &d.ParentKey, &d.Revision, &d.Archived); err != nil {
			rows.Close()
			return s, err
		}
		s.Dictionaries = append(s.Dictionaries, d)
	}
	rows.Close()
	if rows.Err() != nil {
		return s, rows.Err()
	}
	rows, err = tx.Query(ctx, `SELECT source_id,product_id,evidence,last_applied_fingerprint,owned_baseline,inventory_initialized,operation_hash FROM product_import_sources WHERE source_system=$1 ORDER BY source_id COLLATE "C"`, domain.CatalogSourceSystem)
	if err != nil {
		return s, err
	}
	for rows.Next() {
		var b domain.ProductImportBinding
		if err := rows.Scan(&b.SourceID, &b.ProductID, &b.Evidence, &b.Fingerprint, &b.Baseline, &b.InventoryInitialized, &b.OperationHash); err != nil {
			rows.Close()
			return s, err
		}
		s.Bindings = append(s.Bindings, b)
	}
	rows.Close()
	if rows.Err() != nil {
		return s, rows.Err()
	}
	rows, err = tx.Query(ctx, `SELECT source_id,manufacturer_id FROM manufacturer_import_sources WHERE source_system=$1 ORDER BY source_id COLLATE "C"`, domain.CatalogSourceSystem)
	if err != nil {
		return s, err
	}
	for rows.Next() {
		var source, id string
		if err := rows.Scan(&source, &id); err != nil {
			rows.Close()
			return s, err
		}
		s.ManufacturerBindings[source] = id
	}
	rows.Close()
	return s, rows.Err()
}

// Hold one dedicated connection for the session lock. Callback transactions use
// another pool connection. Release on cancellation with a fresh bounded context.
func (s *Store) WithCatalogImportLock(ctx context.Context, target, expectedHash string, work func() error) error {
	conn, err := s.pool.Acquire(ctx)
	if err != nil {
		return err
	}
	defer conn.Release()
	const key = "sweetshop/catalog-import-apply"
	if _, err := conn.Exec(ctx, `SELECT pg_advisory_lock(hashtextextended($1,0))`, key); err != nil {
		return err
	}
	defer func() {
		unlockCtx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		defer cancel()
		if _, err := conn.Exec(unlockCtx, `SELECT pg_advisory_unlock(hashtextextended($1,0))`, key); err != nil {
			_ = conn.Conn().Close(unlockCtx)
		}
	}()
	if _, err := verifyCatalogTarget(ctx, conn, target); err != nil {
		return err
	}
	snapshot, err := s.CatalogImportSnapshot(ctx)
	if err != nil {
		return err
	}
	if domain.ImportHash(snapshot) != expectedHash {
		return fmt.Errorf("target changed before apply: %w", domain.ErrConflict)
	}
	return work()
}

func importSourceLock(ctx context.Context, tx StaffTx, kind, source string) error {
	_, err := tx.Exec(ctx, `SELECT pg_advisory_xact_lock(hashtextextended($1,0))`, "sweetshop/import/"+domain.CatalogSourceSystem+"/"+kind+"/"+source)
	return err
}

func (s *Store) ImportCatalogDictionary(ctx context.Context, mutation domain.StaffMutation, d domain.ImportDictionary, id, parent string, ds domain.CatalogImportDataset) (string, error) {
	if !mutation.Valid() || mutation.Action() != domain.AuditAction(d.Kind+".import") || (d.Kind != "category" && d.Kind != "manufacturer") {
		return "", domain.ErrForbidden
	}
	if err := s.VerifyCatalogImportTarget(ctx, ""); err != nil {
		return "", err
	}
	operation := domain.ImportHash(struct {
		Dictionary      domain.ImportDictionary
		Source, Mapping string
	}{d, ds.SourceSHA256, ds.MappingSHA256})
	_, err := s.InStaffMutation(ctx, mutation, func(ctx context.Context, tx StaffTx) (domain.AuditTarget, error) {
		if err := importSourceLock(ctx, tx, d.Kind, d.Key); err != nil {
			return domain.AuditTarget{}, err
		}
		if d.Kind == "manufacturer" {
			var bound string
			err := tx.QueryRow(ctx, `SELECT manufacturer_id FROM manufacturer_import_sources WHERE source_system=$1 AND source_id=$2`, domain.CatalogSourceSystem, d.SourceID).Scan(&bound)
			if err == nil {
				return domain.AuditTarget{}, domain.ErrConflict
			}
			if !errors.Is(err, pgx.ErrNoRows) {
				return domain.AuditTarget{}, err
			}
			if err := createManufacturerTx(ctx, tx, id, domain.ManufacturerInput{Slug: d.Slug, Name: d.Name}); err != nil {
				return domain.AuditTarget{}, err
			}
			if _, err := tx.Exec(ctx, `INSERT INTO manufacturer_import_sources(source_system,source_id,manufacturer_id,raw_name,snapshot_date,source_sha256,mapping_version,mapping_sha256,operation_hash) VALUES($1,$2,$3,$4,$5::date,$6,$7,$8,$9)`, domain.CatalogSourceSystem, d.SourceID, id, d.Name, ds.SnapshotDate, ds.SourceSHA256, ds.Version, ds.MappingSHA256, operation); err != nil {
				return domain.AuditTarget{}, err
			}
		} else {
			if err := createCategoryTx(ctx, tx, id, domain.CategoryInput{Slug: d.Slug, Name: d.Name, ParentID: parent}); err != nil {
				return domain.AuditTarget{}, err
			}
		}
		return domain.AuditTarget{Type: d.Kind, ID: id}, nil
	})
	if err != nil {
		// A commit error can be an acknowledgement loss. Prove this exact operation
		// durable instead of issuing a second insert. No blind write retries.
		readCtx, cancel := context.WithTimeout(context.WithoutCancel(ctx), 5*time.Second)
		defer cancel()
		if d.Kind == "manufacturer" {
			var found string
			if readErr := s.pool.QueryRow(readCtx, `SELECT manufacturer_id FROM manufacturer_import_sources WHERE source_system=$1 AND source_id=$2 AND operation_hash=$3 AND manufacturer_id=$4`, domain.CatalogSourceSystem, d.SourceID, operation, id).Scan(&found); readErr == nil {
				return found, nil
			}
		}
		if d.Kind == "category" {
			var found string
			if readErr := s.pool.QueryRow(readCtx, `SELECT c.id FROM categories c WHERE c.id=$1 AND c.slug=$2 AND c.name=$3 AND EXISTS(SELECT 1 FROM staff_audit_events a WHERE a.entity_id=c.id AND a.action='category.import' AND a.staff_user_id=$4)`, id, d.Slug, d.Name, mutation.Actor()).Scan(&found); readErr == nil {
				return found, nil
			}
		}
		return "", err
	}
	return id, nil
}

func importBinding(ctx context.Context, q rowQuerier, source string) (domain.ProductImportBinding, error) {
	var b domain.ProductImportBinding
	err := q.QueryRow(ctx, `SELECT source_id,product_id,evidence,last_applied_fingerprint,owned_baseline,inventory_initialized,operation_hash FROM product_import_sources WHERE source_system=$1 AND source_id=$2`, domain.CatalogSourceSystem, source).Scan(&b.SourceID, &b.ProductID, &b.Evidence, &b.Fingerprint, &b.Baseline, &b.InventoryInitialized, &b.OperationHash)
	return b, err
}

func (s *Store) ImportCatalogProduct(ctx context.Context, mutation domain.StaffMutation, c domain.ImportCandidate, d domain.ImportDecision, id, operation string) error {
	if !mutation.Valid() || mutation.Action() != domain.AuditAction("product.import") {
		return domain.ErrForbidden
	}
	if err := s.VerifyCatalogImportTarget(ctx, ""); err != nil {
		return err
	}
	if c.SourceID != d.SourceID || c.ExcludedReason != "" || d.Fingerprint != domain.ImportHash(c) {
		return domain.ErrConflict
	}
	_, err := s.InStaffMutation(ctx, mutation, func(ctx context.Context, tx StaffTx) (domain.AuditTarget, error) {
		if err := importSourceLock(ctx, tx, "product", c.SourceID); err != nil {
			return domain.AuditTarget{}, err
		}
		b, bindingErr := importBinding(ctx, tx, c.SourceID)
		if d.Action == "create" {
			if bindingErr == nil {
				return domain.AuditTarget{}, domain.ErrConflict
			}
			if !errors.Is(bindingErr, pgx.ErrNoRows) {
				return domain.AuditTarget{}, bindingErr
			}
		} else if d.Action == "update" {
			if bindingErr != nil {
				return domain.AuditTarget{}, bindingErr
			}
			if b.ProductID != id || d.ProductID != id {
				return domain.AuditTarget{}, domain.ErrConflict
			}
			if _, err := lockProductRevision(ctx, tx, id, d.ExpectedRevision); err != nil {
				return domain.AuditTarget{}, err
			}
			current, err := adminProduct(ctx, tx, id)
			if err != nil {
				return domain.AuditTarget{}, err
			}
			if domain.ImportHash(current) != d.ExpectedProductHash {
				return domain.AuditTarget{}, domain.ErrStaleRevision
			}
			if current.IsDraft != d.Input.IsDraft {
				return domain.AuditTarget{}, domain.ErrConflict
			}
			if b.InventoryInitialized && d.InitializeInventory {
				return domain.AuditTarget{}, domain.ErrConflict
			}
			// The planned input includes preserved staff fields. Verify this again
			// under lock, protecting callers as well as the application planner.
			preserved := domain.ImportOwned(current.Input()).Set(d.Input)
			preserved.Stock = current.Stock
			if domain.ImportHash(preserved) != domain.ImportHash(current.Input()) {
				return domain.AuditTarget{}, errors.New("import tried to change staff-owned fields")
			}
			if !d.InitializeInventory && d.Input.Stock != current.Stock {
				return domain.AuditTarget{}, errors.New("import tried to reset initialized stock")
			}
		} else {
			return domain.AuditTarget{}, domain.ErrConflict
		}
		in, err := domain.ValidateProductInput(d.Input)
		if err != nil {
			return domain.AuditTarget{}, err
		}
		initialized := d.InitializeInventory || b.InventoryInitialized
		if !in.IsDraft {
			if err := c.Evidence.ValidatePublication(in, initialized); err != nil {
				return domain.AuditTarget{}, err
			}
		}
		if d.InitializeInventory && (!c.InitializeInventory || c.Evidence.WholeBoxes == nil || in.Stock != *c.Evidence.WholeBoxes) {
			return domain.AuditTarget{}, errors.New("unverified inventory initialization")
		}
		if d.Action == "create" {
			if _, err := createProductTx(ctx, tx, domain.NewProduct{ID: id, Input: in}); err != nil {
				return domain.AuditTarget{}, err
			}
		} else {
			if err := checkProductWrite(ctx, tx, id, in); err != nil {
				return domain.AuditTarget{}, err
			}
			if _, err := updateProductFieldsTx(ctx, tx, id, in); err != nil {
				return domain.AuditTarget{}, err
			}
		}
		if err := writeImportBinding(ctx, tx, c, d, id, operation, initialized); err != nil {
			return domain.AuditTarget{}, err
		}
		return domain.AuditTarget{Type: "product", ID: id}, nil
	})
	if err != nil {
		// Product, evidence, binding and audit have a common commit. Only the exact
		// operation receipt proves an uncertain commit; a matching name never does.
		readCtx, cancel := context.WithTimeout(context.WithoutCancel(ctx), 5*time.Second)
		defer cancel()
		b, readErr := importBinding(readCtx, s.pool, c.SourceID)
		if readErr == nil && b.ProductID == id && b.OperationHash == operation && b.Fingerprint == d.Fingerprint {
			return nil
		}
	}
	return err
}

func writeImportBinding(ctx context.Context, tx StaffTx, c domain.ImportCandidate, d domain.ImportDecision, id, operation string, initialized bool) error {
	e := c.Evidence
	var price *int64
	if e.BoxPriceMinor > 0 {
		v := e.BoxPriceMinor
		price = &v
	}
	// NULL factor/stock/remainder denotes unknown, independently of technical 0.
	args := []any{domain.CatalogSourceSystem, c.SourceID, id, e.RawCode, e.RawArticle, e.SnapshotDate, e.SourceSHA256, e.MappingVersion, e.MappingSHA256, e.MappingCSV_SHA256, e.CartonFactor, e.CoefficientStatus, price, e.RawStockBase, e.WholeBoxes, e.RemainderBase, initialized, e, e.Decisions, d.Fingerprint, d.Baseline, operation}
	_, err := tx.Exec(ctx, `INSERT INTO product_import_sources(source_system,source_id,product_id,raw_code,raw_article,snapshot_date,source_sha256,mapping_version,mapping_sha256,mapping_csv_sha256,carton_factor,coefficient_status,box_price_minor,raw_stock_base,whole_boxes,remainder_base,inventory_initialized,evidence,unresolved_decisions,last_applied_fingerprint,owned_baseline,operation_hash)
 VALUES($1,$2,$3,$4,$5,$6::date,$7,$8,$9,$10,$11::numeric,$12,$13,$14::numeric,$15,$16::numeric,$17,$18,$19,$20,$21,$22)
 ON CONFLICT(source_system,source_id) DO UPDATE SET raw_code=EXCLUDED.raw_code,raw_article=EXCLUDED.raw_article,snapshot_date=EXCLUDED.snapshot_date,source_sha256=EXCLUDED.source_sha256,mapping_version=EXCLUDED.mapping_version,mapping_sha256=EXCLUDED.mapping_sha256,mapping_csv_sha256=EXCLUDED.mapping_csv_sha256,carton_factor=EXCLUDED.carton_factor,coefficient_status=EXCLUDED.coefficient_status,box_price_minor=EXCLUDED.box_price_minor,raw_stock_base=EXCLUDED.raw_stock_base,whole_boxes=EXCLUDED.whole_boxes,remainder_base=EXCLUDED.remainder_base,inventory_initialized=EXCLUDED.inventory_initialized,evidence=EXCLUDED.evidence,unresolved_decisions=EXCLUDED.unresolved_decisions,last_applied_fingerprint=EXCLUDED.last_applied_fingerprint,owned_baseline=EXCLUDED.owned_baseline,operation_hash=EXCLUDED.operation_hash,updated_at=now()
 WHERE product_import_sources.product_id=EXCLUDED.product_id`, args...)
	return err
}

func (s *Store) checkImportedPublication(ctx context.Context, tx StaffTx, id string, in domain.ProductInput) error {
	var e domain.ImportEvidence
	var initialized bool
	err := tx.QueryRow(ctx, `SELECT evidence,inventory_initialized FROM product_import_sources WHERE product_id=$1`, id).Scan(&e, &initialized)
	if errors.Is(err, pgx.ErrNoRows) {
		return nil
	}
	if err != nil {
		return err
	}
	if _, err := verifyCatalogTarget(ctx, tx, ""); err != nil {
		return err
	}
	if err := e.ValidatePublication(in, initialized); err != nil {
		return fieldError("isDraft", err.Error())
	}
	return nil
}

// Kept here so attestation instructions can use the same format without
// exporting any database credentials.
func CatalogDisposableAttestation(name string, oid uint32) string {
	return "shop-catalog-disposable-v1:" + name + ":" + strconv.FormatUint(uint64(oid), 10)
}
