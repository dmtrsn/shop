package application

import (
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"sweetshop/internal/domain"
)

// Reports contain approved catalog fields and opaque target hashes only; no
// connection configuration or staff credential is accepted by this function.
func WriteCatalogImportReports(dir string, p domain.CatalogImportPlan) error {
	if err := os.MkdirAll(dir, 0700); err != nil {
		return err
	}
	conflicts, decisions, warnings := []domain.ImportDecision{}, []domain.ImportDecision{}, []domain.ImportDecision{}
	for _, d := range p.Products {
		if d.Action == "conflict" || d.Action == "requires_review" {
			conflicts = append(conflicts, d)
		}
		if len(d.Decisions) > 0 {
			decisions = append(decisions, d)
		}
		if d.InventoryWarning != "" {
			warnings = append(warnings, d)
		}
	}
	files := []struct {
		Name  string
		Value any
	}{{"plan.json", p}, {"product-decisions.json", p.Products}, {"conflicts.json", conflicts}, {"draft-decisions.json", decisions}, {"dictionary-plan.json", p.Dictionaries}, {"inventory-warnings.json", warnings}}
	for _, f := range files {
		b, err := json.MarshalIndent(f.Value, "", "  ")
		if err != nil {
			return err
		}
		b = append(b, '\n')
		if err := os.WriteFile(filepath.Join(dir, f.Name), b, 0600); err != nil {
			return err
		}
	}
	text := fmt.Sprintf("Catalog import %s\nTarget: %s\nTarget state: %s\nSource: %s\nMapping: %s\nMapping CSV: %s\nPlan hash: %s\n\n", p.Version, p.Target, p.TargetHash, p.SourceSHA256, p.MappingSHA256, p.MappingCSV_SHA256, p.Hash)
	b, _ := json.MarshalIndent(p.Summary, "", "  ")
	text += string(b) + "\n\nAugust snapshot: disposable validation only. Dry run writes no database rows.\n"
	return os.WriteFile(filepath.Join(dir, "summary.txt"), []byte(text), 0600)
}

// SelectCatalogImportBatch selects an explicit mixed validation batch after
// validating the entire frozen dataset. Empty IDs means the full assortment.
func SelectCatalogImportBatch(ds domain.CatalogImportDataset, ids []string) (domain.CatalogImportDataset, error) {
	if len(ids) == 0 {
		return ds, nil
	}
	want := map[string]bool{}
	for _, id := range ids {
		if id == "" || want[id] {
			return ds, fmt.Errorf("empty or repeated batch identity")
		}
		want[id] = true
	}
	selected := []domain.ImportCandidate{}
	for _, c := range ds.Candidates {
		if want[c.SourceID] {
			selected = append(selected, c)
			delete(want, c.SourceID)
		}
	}
	if len(want) > 0 {
		return ds, fmt.Errorf("batch contains unknown source identities")
	}
	ds.Candidates = selected
	return ds, nil
}
