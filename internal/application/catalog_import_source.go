package application

import (
	"bytes"
	"crypto/sha256"
	"encoding/csv"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"math/big"
	"os"
	"path/filepath"
	"regexp"
	"sort"
	"strconv"
	"strings"
	"time"

	"sweetshop/internal/domain"
)

const (
	ApprovedCatalogSourceSHA256  = "d5b57d86462f9ddec8b14a3768f664b6efb6823cca628b655f898b5afeeb65c7"
	ApprovedCatalogMappingSHA256 = "22edef8625802c0f773a4082f8b67be96c980edaf87ad7ff8534e57865c2f7ca"
	ApprovedCatalogCSV_SHA256    = "cba47859685700805fd3accb2ff27b6b3c52ee28047bc5f608596f46a66899c7"
	ApprovedCatalogReviewSHA256  = "903df5c7847d5fa2b05b3158e6542607f34e6a5f21af2f7726b242ee979e7ed7"
)

// This release accepts the reviewed R1 envelope only. A future snapshot needs
// separately reviewed approval, not a caller-supplied checksum that approves itself.
func readApproved(path, want string) ([]byte, error) {
	f, err := os.Open(path)
	if err != nil {
		return nil, fmt.Errorf("read import input: %w", err)
	}
	defer f.Close()
	b, err := io.ReadAll(io.LimitReader(f, 64<<20))
	if err != nil {
		return nil, err
	}
	h := sha256.Sum256(b)
	if hex.EncodeToString(h[:]) != want {
		return nil, errors.New("import input checksum mismatch")
	}
	return b, nil
}

type catalogSource struct {
	FormatVersion int    `json:"formatVersion"`
	Purpose       string `json:"purpose"`
	Source        struct {
		SnapshotDate string `json:"snapshotDate"`
	} `json:"source"`
	Products []catalogSourceProduct `json:"products"`
}
type catalogSourceProduct struct {
	ID           string  `json:"sourceId"`
	Code         string  `json:"sourceCode"`
	Article      *string `json:"article"`
	Name         string  `json:"name"`
	Manufacturer *struct {
		ID   string `json:"sourceId"`
		Name string `json:"name"`
	} `json:"manufacturer"`
	ManufacturerID string               `json:"sourceManufacturerId"`
	Base           *domain.ImportUnit   `json:"baseUnit"`
	Primary        *domain.ImportUnit   `json:"primaryUnit"`
	Box            *domain.ImportUnit   `json:"boxUnit"`
	Units          []domain.ImportUnit  `json:"sourceUnits"`
	Stock          string               `json:"sourceStockBase"`
	Reconstructed  *string              `json:"movementReconstructedStockBase"`
	Prices         []domain.ImportPrice `json:"sourcePrices"`
	Status         string               `json:"status"`
}
type catalogManifestProduct struct {
	ID                  string   `json:"source_product_id"`
	SKU                 string   `json:"proposed_sku"`
	Slug                string   `json:"proposed_slug"`
	Name                string   `json:"product_name"`
	Manufacturer        *string  `json:"manufacturer_target_key"`
	Category            *string  `json:"category_mapping"`
	Factor              *string  `json:"carton_coefficient"`
	Status              string   `json:"coefficient_status"`
	CoefficientEvidence string   `json:"coefficient_evidence"`
	Price               *int64   `json:"price_minor"`
	Stock               *int     `json:"whole_box_stock"`
	Weight              *int     `json:"weight_grams"`
	Publication         string   `json:"intended_publication_status"`
	Action              string   `json:"proposed_import_action"`
	Decisions           []string `json:"remaining_review_reasons"`
}
type catalogManifest struct {
	Version   string `json:"version"`
	System    string `json:"source_system"`
	SourceSHA string `json:"source_json_sha256"`
	Taxonomy  []struct {
		Key    string `json:"category_key"`
		Name   string `json:"name"`
		Parent string `json:"proposed_parent_key"`
		State  string `json:"dictionary_state"`
		Slug   string `json:"slug"`
	} `json:"taxonomy"`
	Manufacturers []struct {
		System       string `json:"source_system"`
		ID           string `json:"source_manufacturer_id"`
		Name         string `json:"source_name"`
		Key          string `json:"target_mapping_key"`
		Slug         string `json:"proposed_slug"`
		ProposedName string `json:"proposed_name"`
	} `json:"manufacturers"`
	Products []catalogManifestProduct `json:"products"`
}

func importCSV(b []byte) (map[string]map[string]string, error) {
	records, err := csv.NewReader(bytes.NewReader(b)).ReadAll()
	if err != nil {
		return nil, err
	}
	if len(records) < 2 {
		return nil, errors.New("empty mapping")
	}
	seen := map[string]bool{}
	for _, k := range records[0] {
		if k == "" || seen[k] {
			return nil, errors.New("duplicate/empty CSV column")
		}
		seen[k] = true
	}
	out := map[string]map[string]string{}
	for _, r := range records[1:] {
		row := map[string]string{}
		for j, k := range records[0] {
			row[k] = r[j]
		}
		id := row["source_product_id"]
		if id == "" || out[id] != nil {
			return nil, errors.New("duplicate/absent mapping identity")
		}
		out[id] = row
	}
	return out, nil
}

var importDecimalPattern = regexp.MustCompile(`^-?[0-9]+(?:\.[0-9]+)?$`)

func exactImportDecimal(v string) (*big.Rat, error) {
	if len(v) > 80 || !importDecimalPattern.MatchString(v) {
		return nil, errors.New("invalid exact source decimal")
	}
	r, ok := new(big.Rat).SetString(v)
	if !ok {
		return nil, errors.New("invalid exact source decimal")
	}
	return r, nil
}

// LoadCatalogImport parses the entire source, manifest, product mapping and
// manual-review file before returning any candidate. Only catalog data is read.
func LoadCatalogImport(sourcePath, mappingPath string) (domain.CatalogImportDataset, error) {
	var out domain.CatalogImportDataset
	sb, err := readApproved(sourcePath, ApprovedCatalogSourceSHA256)
	if err != nil {
		return out, err
	}
	mb, err := readApproved(mappingPath, ApprovedCatalogMappingSHA256)
	if err != nil {
		return out, err
	}
	cb, err := readApproved(filepath.Join(filepath.Dir(mappingPath), "product-mapping.csv"), ApprovedCatalogCSV_SHA256)
	if err != nil {
		return out, err
	}
	rb, err := readApproved(filepath.Join(filepath.Dir(mappingPath), "manual-review.csv"), ApprovedCatalogReviewSHA256)
	if err != nil {
		return out, err
	}
	var src catalogSource
	var manifest catalogManifest
	if err = json.Unmarshal(sb, &src); err != nil {
		return out, err
	}
	if err = json.Unmarshal(mb, &manifest); err != nil {
		return out, err
	}
	rows, err := importCSV(cb)
	if err != nil {
		return out, err
	}
	reviews, err := importCSV(rb)
	if err != nil {
		return out, err
	}
	if manifest.Version != "i1-r1-v1" || manifest.System != domain.CatalogSourceSystem || manifest.SourceSHA != ApprovedCatalogSourceSHA256 || src.FormatVersion != 1 || src.Source.SnapshotDate != "2026-08-17" || len(src.Products) != 2768 || len(manifest.Products) != 2768 || len(rows) != 2768 || len(reviews) != 21 {
		return out, errors.New("unapproved import envelope")
	}
	out = domain.CatalogImportDataset{SourceSHA256: manifest.SourceSHA, MappingSHA256: ApprovedCatalogMappingSHA256, MappingCSV_SHA256: ApprovedCatalogCSV_SHA256, Version: manifest.Version, SnapshotDate: src.Source.SnapshotDate}
	cats := map[string]bool{}
	for _, c := range manifest.Taxonomy {
		if cats[c.Key] || c.Key == "" || (c.State != "existing" && c.State != "proposed") {
			return out, errors.New("invalid category mapping")
		}
		cats[c.Key] = true
		d := domain.ImportDictionary{Kind: "category", Key: c.Key, Slug: c.Slug, Name: c.Name, ParentKey: c.Parent, Existing: c.State == "existing"}
		if d.Existing {
			d.ID = c.Key
			d.ParentKey = ""
		} // Existing hierarchy is never reparented.
		out.Dictionaries = append(out.Dictionaries, d)
	}
	mfr := map[string]string{}
	for _, m := range manifest.Manufacturers {
		if m.System != domain.CatalogSourceSystem || m.ID == "" || mfr[m.ID] != "" || m.Name != m.ProposedName || m.Key != domain.CatalogSourceSystem+"/manufacturer/"+m.ID || m.Slug != "1c-manufacturer-"+strings.ToLower(m.ID) {
			return out, errors.New("invalid manufacturer mapping")
		}
		if _, err := ValidateManufacturer(domain.ManufacturerInput{Slug: m.Slug, Name: m.Name}); err != nil {
			return out, err
		}
		mfr[m.ID] = m.Name
		out.Dictionaries = append(out.Dictionaries, domain.ImportDictionary{Kind: "manufacturer", Key: m.Key, SourceID: m.ID, Slug: m.Slug, Name: m.Name})
	}
	sourceByID := map[string]catalogSourceProduct{}
	for _, p := range src.Products {
		if p.ID == "" {
			return out, errors.New("absent source identity")
		}
		if _, ok := sourceByID[p.ID]; ok {
			return out, errors.New("duplicate source identity")
		}
		sourceByID[p.ID] = p
	}
	used := map[string]bool{}
	counts := map[string]int{}
	for _, m := range manifest.Products {
		p, ok := sourceByID[m.ID]
		r := rows[m.ID]
		if !ok || r == nil || used[m.ID] {
			return out, errors.New("inconsistent source identities")
		}
		used[m.ID] = true
		c, err := catalogCandidate(p, m, r, reviews[m.ID], mfr, cats, out)
		if err != nil {
			return out, fmt.Errorf("candidate %s: %w", m.ID, err)
		}
		out.Candidates = append(out.Candidates, c)
		counts[m.Action]++
		if !c.Input.IsDraft && c.ExcludedReason == "" {
			if c.Input.Stock > 0 {
				counts["stocked"]++
			} else {
				counts["zero"]++
			}
			counts["boxes"] += c.Input.Stock
		}
	}
	if len(mfr) != 205 || counts["create_published"] != 2744 || counts["create_draft"] != 21 || counts["skipped"] != 3 || counts["stocked"] != 1123 || counts["zero"] != 1621 || counts["boxes"] != 11478 {
		return out, errors.New("approved assortment totals differ")
	}
	sort.Slice(out.Candidates, func(i, j int) bool { return out.Candidates[i].SourceID < out.Candidates[j].SourceID })
	return out, nil
}

func catalogCandidate(p catalogSourceProduct, m catalogManifestProduct, r, review map[string]string, mfr map[string]string, cats map[string]bool, ds domain.CatalogImportDataset) (domain.ImportCandidate, error) {
	var c domain.ImportCandidate
	fail := func() (domain.ImportCandidate, error) {
		return c, errors.New("inconsistent approved mapping/source evidence")
	}
	if r["source_system"] != domain.CatalogSourceSystem || r["source_snapshot_date"] != ds.SnapshotDate || r["source_code"] != p.Code || r["source_name"] != strings.ReplaceAll(p.Name, "\r\n", "\n") || r["proposed_sku"] != m.SKU || r["proposed_slug"] != m.Slug || m.SKU != "1C-"+m.ID || m.Slug != "1c-product-"+strings.ToLower(m.ID) || m.Name != strings.Join(strings.Fields(p.Name), " ") || r["product_name"] != m.Name || r["proposed_import_action"] != m.Action || r["intended_publication_status"] != m.Publication {
		return fail()
	}
	article := ""
	if p.Article != nil {
		article = *p.Article
	}
	if r["source_article"] != article {
		return fail()
	}
	c.SourceID = m.ID
	var sourceFlags []string
	if err := json.Unmarshal([]byte(r["source_flags"]), &sourceFlags); err != nil {
		return c, err
	}
	c.Evidence = domain.ImportEvidence{SnapshotDate: ds.SnapshotDate, SourceSHA256: ds.SourceSHA256, MappingVersion: ds.Version, MappingSHA256: ds.MappingSHA256, MappingCSV_SHA256: ds.MappingCSV_SHA256, Scope: "disposable_snapshot", RawCode: p.Code, PriceCandidates: p.Prices, SourceFlags: sourceFlags, WeightBasis: r["weight_basis"], RawArticle: p.Article, RawManufacturerID: p.ManufacturerID, BaseUnit: p.Base, PrimaryUnit: p.Primary, BoxUnit: p.Box, Units: p.Units, CartonFactor: m.Factor, CoefficientStatus: m.Status, CoefficientEvidence: m.CoefficientEvidence, CandidateFactor: r["candidate_coefficient_not_accepted"], RawStockBase: p.Stock, ReconstructedStockBase: p.Reconstructed, CategoryConfidence: r["category_confidence"], CategoryEvidence: r["category_evidence"], Decisions: m.Decisions, SourceAccepted: true}
	if m.Action == "skipped" {
		if m.Publication != "excluded" || p.Status != "exclude_service_or_container" {
			return fail()
		}
		c.ExcludedReason = "approved service/container exclusion"
		return c, nil
	}
	if m.Action != "create_published" && m.Action != "create_draft" {
		return fail()
	}
	if m.Manufacturer != nil {
		if p.Manufacturer == nil || p.ManufacturerID != p.Manufacturer.ID || mfr[p.ManufacturerID] != p.Manufacturer.Name || *m.Manufacturer != domain.CatalogSourceSystem+"/manufacturer/"+p.ManufacturerID || r["manufacturer_source_id"] != p.ManufacturerID {
			return fail()
		}
		c.ManufacturerSourceID = p.ManufacturerID
	} else if p.Manufacturer != nil || p.ManufacturerID != "0" {
		return fail()
	}
	if m.Category != nil {
		c.CategoryKey = *m.Category
		if !cats[c.CategoryKey] || r["category_mapping"] != c.CategoryKey {
			return fail()
		}
	}
	c.Evidence.CategoryKey = c.CategoryKey
	c.Evidence.CategoryProposal = r["category_proposal"]
	c.Evidence.CategoryAccepted = c.CategoryKey != "" && r["category_confidence"] != "low"
	c.Evidence.IdentityResolved = c.Evidence.CategoryAccepted
	c.Input = domain.ProductInput{IsDraft: m.Action == "create_draft", SKU: m.SKU, Slug: m.Slug, Name: m.Name, Unit: "коробка", MinimumQuantity: 1, QuantityStep: 1, CategoryID: c.CategoryKey}
	if m.Weight != nil {
		c.Input.WeightGrams = *m.Weight
	}
	if m.Price != nil {
		c.Input.PriceMinor = *m.Price
	}
	if m.Stock != nil {
		c.Input.Stock = *m.Stock
	}
	if r["sale_unit"] != "коробка" || r["minimum_quantity"] != "1" || r["quantity_step"] != "1" || r["brand_id"] != "" {
		return fail()
	}
	if c.Input.IsDraft {
		if review == nil || review["blocks_publication"] != "True" || len(m.Decisions) == 0 {
			return fail()
		}
		var reviewedReasons []string
		if err := json.Unmarshal([]byte(review["remaining_reasons"]), &reviewedReasons); err != nil {
			return c, err
		}
		if review["sku"] != m.SKU || review["name"] != m.Name || review["human_decision_required"] == "" || domain.ImportHash(reviewedReasons) != domain.ImportHash(m.Decisions) {
			return fail()
		}
		c.Evidence.ReviewQuestion = review["human_decision_required"]
	} else if review != nil || m.Publication != "published" || len(m.Decisions) != 0 {
		return fail()
	}
	var priceEvidence struct {
		Sale *domain.ImportPrice `json:"selectedSaleRecord"`
		Unit *domain.ImportUnit  `json:"pricedUnit"`
	}
	if err := json.Unmarshal([]byte(r["sale_price_provenance"]), &priceEvidence); err != nil {
		return c, err
	}
	c.Evidence.SalePrice = priceEvidence.Sale
	c.Evidence.PricedUnit = priceEvidence.Unit
	c.Evidence.BoxPriceMinor = c.Input.PriceMinor
	if m.Factor == nil {
		if m.Stock != nil || m.Price != nil || r["carton_coefficient"] != "" || r["inventory_initialized"] != "False" || c.Input.Stock != 0 || !c.Input.IsDraft {
			return fail()
		}
	} else {
		factor, err := exactImportDecimal(*m.Factor)
		if err != nil || factor.Sign() <= 0 || r["carton_coefficient"] != *m.Factor {
			return fail()
		}
		if m.Status == "explicit_source_box_unit" {
			if p.Box == nil || p.Box.Factor != *m.Factor || r["source_box_unit_id"] != p.Box.ID {
				return fail()
			}
		} else if m.Status != "resolved_explicit_carton_equation" {
			return fail()
		}
		stock, err := exactImportDecimal(p.Stock)
		if err != nil {
			return c, err
		}
		if stock.Sign() < 0 {
			stock.SetInt64(0)
		}
		q := new(big.Rat).Quo(stock, factor)
		boxes := new(big.Int).Quo(q.Num(), q.Denom())
		if !boxes.IsInt64() || m.Stock == nil || boxes.Int64() != int64(*m.Stock) || r["whole_box_stock"] != strconv.Itoa(*m.Stock) {
			return fail()
		}
		remainder := new(big.Rat).Sub(stock, new(big.Rat).Mul(new(big.Rat).SetInt(boxes), factor))
		rem, err := exactImportDecimal(r["remainder_base"])
		if err != nil || rem.Cmp(remainder) != 0 {
			return fail()
		}
		remString := r["remainder_base"]
		c.Evidence.RemainderBase = &remString
		c.Evidence.WholeBoxes = m.Stock
		c.InitializeInventory = true
		if r["inventory_initialized"] != "True" {
			return fail()
		}
	}
	if c.Input.PriceMinor > 0 {
		sale := priceEvidence.Sale
		unit := priceEvidence.Unit
		if sale == nil || unit == nil || sale.Type != "Бакалейные" || sale.CurrencyID != "1" || sale.UnitID != unit.ID || r["currency"] != "RUB" {
			return fail()
		}
		found := false
		for _, v := range p.Prices {
			if v.RecordID == sale.RecordID && v.Type == sale.Type && v.AmountRUB == sale.AmountRUB && v.UnitID == sale.UnitID && v.PriceDate == sale.PriceDate {
				found = true
			}
		}
		if !found {
			return fail()
		}
		if _, err := time.Parse("20060102", sale.PriceDate); err != nil {
			return c, err
		}
		found = false
		for _, u := range p.Units {
			if u.ID == unit.ID && u.Factor == unit.Factor {
				found = true
			}
		}
		if !found {
			return fail()
		}
		amount, err := exactImportDecimal(sale.AmountRUB)
		if err != nil || amount.Sign() <= 0 {
			return fail()
		}
		pricedFactor, err := exactImportDecimal(unit.Factor)
		if err != nil || pricedFactor.Sign() <= 0 || m.Factor == nil {
			return fail()
		}
		factor, _ := exactImportDecimal(*m.Factor)
		minor := new(big.Rat).Mul(amount, factor)
		minor.Quo(minor, pricedFactor)
		minor.Mul(minor, big.NewRat(100, 1))
		rounded := new(big.Int).Quo(new(big.Int).Add(new(big.Int).Mul(minor.Num(), big.NewInt(2)), minor.Denom()), new(big.Int).Mul(minor.Denom(), big.NewInt(2)))
		if !rounded.IsInt64() || rounded.Int64() != c.Input.PriceMinor || r["price_minor"] != strconv.FormatInt(c.Input.PriceMinor, 10) {
			return fail()
		}
	} else if !c.Input.IsDraft {
		return fail()
	}
	if _, err := domain.ValidateProductInput(c.Input); err != nil {
		return c, err
	}
	if !c.Input.IsDraft {
		if err := c.Evidence.ValidatePublication(c.Input, c.InitializeInventory); err != nil {
			return c, err
		}
	}
	return c, nil
}
