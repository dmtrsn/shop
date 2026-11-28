package application

import (
	"context"
	"errors"
	"fmt"
	"math/big"
	"reflect"
	"sort"
	"strings"

	"sweetshop/internal/domain"
)

const ProductImport = domain.AuditAction("product.import")

// CatalogImportStore exposes transaction-scoped catalog operations, never SQL
// to the CLI. The session lock serializes apply attempts; individual audited
// transactions remain resumable after interruption.
type CatalogImportStore interface {
	CatalogImportSnapshot(context.Context) (domain.CatalogImportSnapshot, error)
	WithCatalogImportLock(context.Context, string, string, func() error) error
	ImportCatalogDictionary(context.Context, domain.StaffMutation, domain.ImportDictionary, string, string, domain.CatalogImportDataset) (string, error)
	ImportCatalogProduct(context.Context, domain.StaffMutation, domain.ImportCandidate, domain.ImportDecision, string, string) error
}

type CatalogImporter struct{ store CatalogImportStore }

func NewCatalogImporter(s CatalogImportStore) *CatalogImporter { return &CatalogImporter{store: s} }
func (a *CatalogImporter) Plan(ctx context.Context, ds domain.CatalogImportDataset) (domain.CatalogImportPlan, error) {
	snapshot, err := a.store.CatalogImportSnapshot(ctx)
	if err != nil {
		return domain.CatalogImportPlan{}, err
	}
	return PlanCatalogImport(ds, snapshot)
}

// PlanCatalogImport is pure. New dictionary IDs are logical placeholders until
// apply, so identical input and snapshot always have identical reports and hash.
func PlanCatalogImport(ds domain.CatalogImportDataset, s domain.CatalogImportSnapshot) (domain.CatalogImportPlan, error) {
	p := domain.CatalogImportPlan{Version: ds.Version, SourceSHA256: ds.SourceSHA256, MappingSHA256: ds.MappingSHA256, MappingCSV_SHA256: ds.MappingCSV_SHA256, Target: s.Target, TargetHash: domain.ImportHash(s), Summary: map[string]int{}, Dictionaries: []domain.ImportDictionaryDecision{}, Products: []domain.ImportDecision{}}
	needed := map[string]bool{}
	dictSpecs := map[string]domain.ImportDictionary{}
	for _, d := range ds.Dictionaries {
		dictSpecs[d.Key] = d
	}
	for _, c := range ds.Candidates {
		if c.ExcludedReason == "" {
			if c.CategoryKey != "" {
				needed[c.CategoryKey] = true
			}
			if c.ManufacturerSourceID != "" {
				needed[domain.CatalogSourceSystem+"/manufacturer/"+c.ManufacturerSourceID] = true
			}
		}
	}
	for k := range needed {
		d := dictSpecs[k]
		if d.ParentKey != "" && !d.Existing {
			needed[d.ParentKey] = true
		}
	}
	resolved := map[string]string{}
	keys := make([]string, 0, len(needed))
	for k := range needed {
		keys = append(keys, k)
	}
	sort.Slice(keys, func(i, j int) bool {
		a, b := dictSpecs[keys[i]], dictSpecs[keys[j]]
		if (a.ParentKey == "") != (b.ParentKey == "") {
			return a.ParentKey == ""
		}
		return keys[i] < keys[j]
	})
	dictionaryConflict := false
	for _, k := range keys {
		d, ok := dictSpecs[k]
		if !ok {
			return p, fmt.Errorf("missing dictionary mapping %s", k)
		}
		action, reason := "create", ""
		id := ""
		if d.Existing {
			id = d.ID
		} else if d.Kind == "manufacturer" {
			id = s.ManufacturerBindings[d.SourceID]
		}
		var current *domain.ImportDictionary
		for i := range s.Dictionaries {
			x := &s.Dictionaries[i]
			if x.Kind == d.Kind && ((id != "" && x.ID == id) || (id == "" && x.Slug == d.Slug)) {
				current = x
				break
			}
		}
		if current != nil {
			if current.Archived {
				action, reason = "conflict", "dictionary archived"
			} else if id != "" {
				action = "reuse"
				id = current.ID
			} else if d.Kind == "category" && current.Name == d.Name && current.ParentKey == resolved[d.ParentKey] {
				action = "reuse"
				id = current.ID
			} else {
				action, reason = "conflict", "unbound dictionary slug collision"
			}
		} else if id != "" {
			action, reason = "conflict", "bound or required dictionary missing"
		}
		if action == "create" {
			id = "planned-" + d.Kind + "-" + d.Slug
		}
		if action == "conflict" {
			dictionaryConflict = true
		}
		d.ID = id
		resolved[k] = id
		p.Dictionaries = append(p.Dictionaries, domain.ImportDictionaryDecision{Dictionary: d, Action: action, Reason: reason})
		if d.Kind == "manufacturer" {
			p.Summary["manufacturer_identities"]++
		}
		if d.Kind == "category" && action == "create" {
			p.Summary["category_creations"]++
		}
	}
	bindings := map[string]domain.ProductImportBinding{}
	for _, b := range s.Bindings {
		bindings[b.SourceID] = b
	}
	products := map[string]domain.AdminProduct{}
	identifiers := map[string]string{}
	for _, x := range s.Products {
		products[x.ID] = x
		for _, v := range []string{x.ID, x.Slug, x.SKU} {
			identifiers[strings.ToLower(v)] = x.ID
		}
	}
	candidates := append([]domain.ImportCandidate(nil), ds.Candidates...)
	sort.Slice(candidates, func(i, j int) bool { return candidates[i].SourceID < candidates[j].SourceID })
	seen := map[string]bool{}
	for _, c := range candidates {
		if c.SourceID == "" || seen[c.SourceID] {
			return p, errors.New("duplicate/empty import identity")
		}
		seen[c.SourceID] = true
		d := domain.ImportDecision{SourceID: c.SourceID, Action: "create", Fingerprint: domain.ImportHash(c), InitializeInventory: c.InitializeInventory, Diffs: []domain.ImportFieldDiff{}, Decisions: c.Evidence.Decisions, ReviewQuestion: c.Evidence.ReviewQuestion}
		if c.ExcludedReason != "" {
			d.Action = "skipped"
			d.Reason = c.ExcludedReason
			p.Products = append(p.Products, d)
			p.Summary[d.Action]++
			continue
		}
		in := c.Input
		in.CategoryID = resolved[c.CategoryKey]
		in.ManufacturerID = resolved[domain.CatalogSourceSystem+"/manufacturer/"+c.ManufacturerSourceID]
		incoming := domain.ImportOwned(in)
		d.Input = in
		d.Baseline = incoming
		_, d.Diffs, _ = mergeImportOwned(domain.ImportOwnedFields{}, domain.ImportOwnedFields{}, incoming)
		if b, ok := bindings[c.SourceID]; ok {
			current, exists := products[b.ProductID]
			if !exists {
				return p, errors.New("orphan product source binding")
			}
			d.ProductID = b.ProductID
			d.ExpectedRevision = current.Revision
			d.ExpectedProductHash = domain.ImportHash(current)
			d.Input = current.Input()
			d.InitializeInventory = !b.InventoryInitialized && c.InitializeInventory
			merged, diffs, conflict := mergeImportOwned(b.Baseline, domain.ImportOwned(d.Input), incoming)
			d.Diffs = diffs
			d.Input = merged.Set(d.Input)
			// Publication/archive are manual decisions after creation. A rerun never
			// promotes a draft, restores an archive, or rewrites editorial fields.
			if d.InitializeInventory {
				d.Input.Stock = c.Input.Stock
			}
			if b.InventoryInitialized && c.Evidence.WholeBoxes != nil && current.Stock != *c.Evidence.WholeBoxes {
				d.InventoryWarning = fmt.Sprintf("incoming snapshot boxes %d; store stock %d preserved; separate reconciliation required", *c.Evidence.WholeBoxes, current.Stock)
			}
			switch {
			case conflict:
				d.Action = "conflict"
				d.Reason = "source and staff changed the same owned field"
			case b.InventoryInitialized && !sameImportCarton(b.Evidence.CartonFactor, c.Evidence.CartonFactor):
				d.Action = "requires_review"
				d.Reason = "carton conversion changed after inventory initialization; separate review required"
			case !current.IsDraft && c.Input.IsDraft && c.Evidence.ValidatePublication(d.Input, b.InventoryInitialized || d.InitializeInventory) != nil:
				d.Action = "requires_review"
				d.Reason = "new evidence cannot retain public state"
			case b.Fingerprint == d.Fingerprint && !d.InitializeInventory:
				d.Action = "unchanged"
				d.Input = current.Input()
				d.Baseline = b.Baseline
			default:
				d.Action = "update"
			}
		}
		for _, identifier := range []string{d.Input.Slug, d.Input.SKU} {
			if owner, ok := identifiers[strings.ToLower(identifier)]; ok && owner != d.ProductID {
				d.Action = "conflict"
				d.Reason = "product identifier collision"
			}
		}
		if d.Action == "create" {
			for _, v := range []string{d.Input.Slug, d.Input.SKU} {
				identifiers[strings.ToLower(v)] = "source:" + c.SourceID
			}
		}
		if dictionaryConflict {
			d.Action = "conflict"
			d.Reason = "dictionary plan has conflicts"
		}
		if d.Input.BrandID != "" {
			for _, ref := range s.Dictionaries {
				if ref.Kind == "brand" && ref.ID == d.Input.BrandID && ref.ParentKey != d.Input.ManufacturerID {
					d.Action, d.Reason = "conflict", "source manufacturer conflicts with staff-owned brand"
				}
			}
		}
		if _, err := domain.ValidateProductInput(d.Input); err != nil {
			d.Action = "requires_review"
			d.Reason = "merged product fails shared validation"
		}
		if !d.Input.IsDraft && d.Action != "unchanged" {
			if err := c.Evidence.ValidatePublication(d.Input, c.InitializeInventory); err != nil {
				d.Action = "requires_review"
				d.Reason = err.Error()
			}
		}
		p.Products = append(p.Products, d)
		p.Summary[d.Action]++
		if !c.Input.IsDraft {
			p.Summary["public_proposals"]++
			if c.Input.Stock > 0 {
				p.Summary["public_positive_stock"]++
			} else {
				p.Summary["public_zero_stock"]++
			}
			p.Summary["public_whole_boxes"] += c.Input.Stock
		} else {
			p.Summary["draft_proposals"]++
		}
	}
	p.Hash = domain.ImportHash(p)
	return p, nil
}

func sameImportCarton(a, b *string) bool {
	if a == nil || b == nil {
		return a == nil && b == nil
	}
	x, okX := new(big.Rat).SetString(*a)
	y, okY := new(big.Rat).SetString(*b)
	return okX && okY && x.Cmp(y) == 0
}

// Each field follows baseline/current/incoming; convergent edits are accepted,
// manual-only edits survive, and divergent edits block the entire product.
func mergeImportOwned(base, current, incoming domain.ImportOwnedFields) (domain.ImportOwnedFields, []domain.ImportFieldDiff, bool) {
	out := current
	bv, cv, nv, ov := reflect.ValueOf(base), reflect.ValueOf(current), reflect.ValueOf(incoming), reflect.ValueOf(&out).Elem()
	diffs := []domain.ImportFieldDiff{}
	conflict := false
	for i := 0; i < bv.NumField(); i++ {
		b, c, n := bv.Field(i).Interface(), cv.Field(i).Interface(), nv.Field(i).Interface()
		if reflect.DeepEqual(b, n) {
			if !reflect.DeepEqual(c, b) {
				diffs = append(diffs, domain.ImportFieldDiff{Field: bv.Type().Field(i).Name, Baseline: b, Current: c, Incoming: n, Resolution: "preserved_manual"})
			}
			continue
		}
		clash := !reflect.DeepEqual(c, b) && !reflect.DeepEqual(c, n)
		if clash {
			conflict = true
		} else {
			ov.Field(i).Set(nv.Field(i))
		}
		resolution := "apply_source"
		if clash {
			resolution = "conflict"
		} else if reflect.DeepEqual(c, n) {
			resolution = "converged"
		}
		diffs = append(diffs, domain.ImportFieldDiff{Field: bv.Type().Field(i).Name, Baseline: b, Current: c, Incoming: n, Conflict: clash, Resolution: resolution})
	}
	return out, diffs, conflict
}

// Apply verifies a freshly planned, complete target snapshot before dictionary
// setup. Expected revisions and hashes are rechecked inside every row lock.
func (a *CatalogImporter) Apply(ctx context.Context, ds domain.CatalogImportDataset, expected, target string, staff domain.StaffUser) error {
	if expected == "" || target == "" {
		return errors.New("apply requires expected plan hash and disposable target")
	}
	auth := NewStaffAuth(nil)
	mutation, err := auth.AuthorizeMutation(staff, ProductImport, "")
	if err != nil {
		return err
	}
	p, err := a.Plan(ctx, ds)
	if err != nil {
		return err
	}
	if p.Hash != expected || p.Target != target {
		return fmt.Errorf("plan hash or target changed: %w", domain.ErrConflict)
	}
	if p.Summary["conflict"] > 0 || p.Summary["requires_review"] > 0 {
		return fmt.Errorf("resolve plan conflicts before apply: %w", domain.ErrConflict)
	}
	return a.store.WithCatalogImportLock(ctx, target, p.TargetHash, func() error {
		resolved := map[string]string{}
		for _, dd := range p.Dictionaries {
			d := dd.Dictionary
			if dd.Action == "reuse" {
				resolved[d.ID] = d.ID
				resolved[d.Key] = d.ID
				continue
			}
			prefix := "cat_"
			action := domain.AuditAction("category.import")
			if d.Kind == "manufacturer" {
				prefix = "mfr_"
				action = "manufacturer.import"
			}
			id, err := newAccountID(prefix)
			if err != nil {
				return err
			}
			m, err := auth.AuthorizeMutation(staff, action, "")
			if err != nil {
				return err
			}
			parent := resolved[d.ParentKey]
			if d.Kind == "category" {
				if _, err := ValidateCategory(domain.CategoryInput{Slug: d.Slug, Name: d.Name, ParentID: parent}); err != nil {
					return err
				}
			} else if _, err := ValidateManufacturer(domain.ManufacturerInput{Slug: d.Slug, Name: d.Name}); err != nil {
				return err
			}
			actual, err := a.store.ImportCatalogDictionary(ctx, m, d, id, parent, ds)
			if err != nil {
				return err
			}
			resolved[d.ID] = actual
			resolved[d.Key] = actual
		}
		byID := map[string]domain.ImportCandidate{}
		for _, c := range ds.Candidates {
			byID[c.SourceID] = c
		}
		for _, d := range p.Products {
			if d.Action != "create" && d.Action != "update" {
				continue
			}
			if v, ok := resolved[d.Input.CategoryID]; ok {
				d.Input.CategoryID = v
			}
			if v, ok := resolved[d.Input.ManufacturerID]; ok {
				d.Input.ManufacturerID = v
			}
			if v, ok := resolved[d.Baseline.CategoryID]; ok {
				d.Baseline.CategoryID = v
			}
			if v, ok := resolved[d.Baseline.ManufacturerID]; ok {
				d.Baseline.ManufacturerID = v
			}
			id := d.ProductID
			if id == "" {
				id, err = newAccountID("prd_")
				if err != nil {
					return err
				}
			}
			operation := domain.ImportHash(struct{ Plan, Source string }{p.Hash, d.SourceID})
			if err := a.store.ImportCatalogProduct(ctx, mutation, byID[d.SourceID], d, id, operation); err != nil {
				return err
			}
		}
		return nil
	})
}
