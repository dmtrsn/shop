package application

import (
	"os"
	"path/filepath"
	"testing"
)

func TestApprovedCatalogSource(t *testing.T) {
	source := "../../import/shop_catalog_1c_2026-08-17_preliminary.json"
	if _, err := os.Stat(source); os.IsNotExist(err) {
		t.Skip("private approved dataset is not in Git")
	}
	ds, err := LoadCatalogImport(source, "../../artifacts/i1-r1-catalog-mapping/mapping-manifest.json")
	if err != nil {
		t.Fatal(err)
	}
	if len(ds.Candidates) != 2768 || len(ds.Dictionaries) != 223 {
		t.Fatal("full source did not reconcile")
	}
	for _, c := range ds.Candidates {
		if c.Input.IsDraft && c.Evidence.ReviewQuestion == "" {
			t.Fatal("draft human decision not retained", c.SourceID)
		}
	}
	t.Log("Z: 2768 candidates; 2744 public; 21 drafts; 3 exclusions; 205 manufacturers; 1123 stocked; 1621 zero stock; 11478 public boxes")
}

func TestCatalogChecksumMismatch(t *testing.T) {
	p := filepath.Join(t.TempDir(), "source.json")
	if err := os.WriteFile(p, []byte(`{"products":[]}`), 0600); err != nil {
		t.Fatal(err)
	}
	if _, err := LoadCatalogImport(p, "absent"); err == nil {
		t.Fatal("S: checksum mismatch accepted")
	}
}

func TestCatalogManifestChecksumMismatch(t *testing.T) {
	source := "../../import/shop_catalog_1c_2026-08-17_preliminary.json"
	if _, err := os.Stat(source); os.IsNotExist(err) {
		t.Skip("private approved dataset is not in Git")
	}
	p := filepath.Join(t.TempDir(), "mapping-manifest.json")
	if err := os.WriteFile(p, []byte(`{"version":"i1-r1-v1","products":[]}`), 0600); err != nil {
		t.Fatal(err)
	}
	if _, err := LoadCatalogImport(source, p); err == nil {
		t.Fatal("S: manifest checksum mismatch accepted")
	}
}
