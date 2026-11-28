package domain

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"math/big"
	"regexp"
	"time"
)

const CatalogSourceSystem = "1c-trade-main"

// Import records are permanent bindings to the ordinary catalog, not catalog rows.
// Only this explicit whitelist of source evidence may be persisted.
type ImportUnit struct {
	ID      string  `json:"id"`
	Name    string  `json:"name"`
	Factor  string  `json:"factor"`
	Weight  string  `json:"weight"`
	Barcode *string `json:"barcode"`
}

type ImportPrice struct {
	RecordID     string `json:"priceRecordId"`
	Type         string `json:"type"`
	TypeID       string `json:"typeId"`
	AmountRUB    string `json:"amountRub"`
	SourceAmount string `json:"sourceAmount"`
	CurrencyID   string `json:"currencyId"`
	UnitID       string `json:"unitId"`
	PriceDate    string `json:"priceDate"`
	UnitDate     string `json:"unitDate"`
	UnitFactor   string `json:"unitFactor,omitempty"`
}

type ImportEvidence struct {
	SnapshotDate           string        `json:"snapshotDate"`
	SourceSHA256           string        `json:"sourceSHA256"`
	MappingVersion         string        `json:"mappingVersion"`
	MappingSHA256          string        `json:"mappingSHA256"`
	MappingCSV_SHA256      string        `json:"mappingCSV_SHA256"`
	Scope                  string        `json:"scope"`
	RawCode                string        `json:"rawCode"`
	RawArticle             *string       `json:"rawArticle"`
	RawManufacturerID      string        `json:"rawManufacturerId"`
	BaseUnit               *ImportUnit   `json:"baseUnit"`
	PrimaryUnit            *ImportUnit   `json:"primaryUnit"`
	BoxUnit                *ImportUnit   `json:"boxUnit"`
	Units                  []ImportUnit  `json:"units"`
	CartonFactor           *string       `json:"cartonFactor"`
	CoefficientStatus      string        `json:"coefficientStatus"`
	CoefficientEvidence    string        `json:"coefficientEvidence"`
	CandidateFactor        string        `json:"candidateFactor"`
	SalePrice              *ImportPrice  `json:"salePrice"`
	PriceCandidates        []ImportPrice `json:"priceCandidates"`
	PricedUnit             *ImportUnit   `json:"pricedUnit"`
	BoxPriceMinor          int64         `json:"boxPriceMinor"`
	RawStockBase           string        `json:"rawStockBase"`
	RemainderBase          *string       `json:"remainderBase"`
	WholeBoxes             *int          `json:"wholeBoxes"`
	ReconstructedStockBase *string       `json:"reconstructedStockBase"`
	CategoryKey            string        `json:"categoryKey"`
	CategoryProposal       string        `json:"categoryProposal"`
	CategoryConfidence     string        `json:"categoryConfidence"`
	CategoryEvidence       string        `json:"categoryEvidence"`
	WeightBasis            string        `json:"weightBasis"`
	SourceFlags            []string      `json:"sourceFlags"`
	IdentityResolved       bool          `json:"identityResolved"`
	CategoryAccepted       bool          `json:"categoryAccepted"`
	SourceAccepted         bool          `json:"sourceAccepted"`
	Decisions              []string      `json:"decisions"`
	ReviewQuestion         string        `json:"reviewQuestion"`
}

// ValidatePublication is shared by initial import creation and locked publish.
// Snapshot acceptance is confined to a separately verified disposable database.
func (e ImportEvidence) ValidatePublication(in ProductInput, initialized bool) error {
	if e.Scope != "disposable_snapshot" || !e.SourceAccepted || !e.IdentityResolved || !e.CategoryAccepted ||
		!initialized || len(e.Decisions) != 0 || e.CartonFactor == nil || e.SalePrice == nil || e.PricedUnit == nil ||
		e.BoxPriceMinor <= 0 || in.PriceMinor <= 0 || in.CategoryID == "" ||
		e.WholeBoxes == nil || e.RemainderBase == nil || e.CategoryKey == "" || e.CategoryEvidence == "" ||
		(e.CategoryConfidence != "high" && e.CategoryConfidence != "medium") ||
		(e.CoefficientStatus != "explicit_source_box_unit" && e.CoefficientStatus != "resolved_explicit_carton_equation") || e.CoefficientEvidence == "" ||
		in.Unit != "коробка" || in.MinimumQuantity != 1 || in.QuantityStep != 1 {
		return fmt.Errorf("import publication evidence is unresolved or differs from accepted fields: %w", ErrConflict)
	}
	f, ok := new(big.Rat).SetString(*e.CartonFactor)
	unitFactor, unitOK := new(big.Rat).SetString(e.PricedUnit.Factor)
	amount, amountOK := new(big.Rat).SetString(e.SalePrice.AmountRUB)
	if !ok || f.Sign() <= 0 || !unitOK || unitFactor.Sign() <= 0 || !amountOK || amount.Sign() <= 0 ||
		e.SalePrice.Type != "Бакалейные" || e.SalePrice.TypeID != "C" || e.SalePrice.CurrencyID != "1" ||
		e.SalePrice.RecordID == "" || e.SalePrice.UnitID != e.PricedUnit.ID ||
		!importChecksumPattern.MatchString(e.SourceSHA256) || !importChecksumPattern.MatchString(e.MappingSHA256) ||
		!importChecksumPattern.MatchString(e.MappingCSV_SHA256) || e.MappingVersion != "i1-r1-v1" {
		return fmt.Errorf("invalid import publication evidence: %w", ErrConflict)
	}
	if _, err := time.Parse("2006-01-02", e.SnapshotDate); err != nil {
		return fmt.Errorf("invalid import snapshot date: %w", ErrConflict)
	}
	if _, err := time.Parse("20060102", e.SalePrice.PriceDate); err != nil {
		return fmt.Errorf("invalid import sale date: %w", ErrConflict)
	}
	return nil
}

var importChecksumPattern = regexp.MustCompile(`^[0-9a-f]{64}$`)

// Stock, publication/archive state, editorial fields and media are deliberately
// absent. Stock has an independent one-time initialization policy.
type ImportOwnedFields struct {
	Slug            string
	SKU             string
	Name            string
	CategoryID      string
	ManufacturerID  string
	PriceMinor      int64
	Unit            string
	WeightGrams     int
	MinimumQuantity int
	QuantityStep    int
}

func ImportOwned(in ProductInput) ImportOwnedFields {
	return ImportOwnedFields{in.Slug, in.SKU, in.Name, in.CategoryID, in.ManufacturerID, in.PriceMinor, in.Unit, in.WeightGrams, in.MinimumQuantity, in.QuantityStep}
}

func (o ImportOwnedFields) Set(in ProductInput) ProductInput {
	in.Slug, in.SKU, in.Name, in.CategoryID, in.ManufacturerID, in.PriceMinor, in.Unit, in.WeightGrams, in.MinimumQuantity, in.QuantityStep = o.Slug, o.SKU, o.Name, o.CategoryID, o.ManufacturerID, o.PriceMinor, o.Unit, o.WeightGrams, o.MinimumQuantity, o.QuantityStep
	return in
}

type ProductImportBinding struct {
	SourceID             string
	ProductID            string
	Evidence             ImportEvidence
	Fingerprint          string
	Baseline             ImportOwnedFields
	InventoryInitialized bool
	OperationHash        string
}

type ImportCandidate struct {
	SourceID             string
	ManufacturerSourceID string
	CategoryKey          string
	Input                ProductInput
	Evidence             ImportEvidence
	ExcludedReason       string
	InitializeInventory  bool
}

type ImportDictionary struct {
	Kind      string
	Key       string
	SourceID  string
	ID        string
	Slug      string
	Name      string
	ParentKey string
	Existing  bool
	Revision  int64
	Archived  bool
}

type CatalogImportDataset struct {
	SourceSHA256      string
	MappingSHA256     string
	MappingCSV_SHA256 string
	Version           string
	SnapshotDate      string
	Candidates        []ImportCandidate
	Dictionaries      []ImportDictionary
}

type CatalogImportSnapshot struct {
	Target               string
	Identity             string
	Schema               string
	AuxiliaryHash        string
	Products             []AdminProduct
	Dictionaries         []ImportDictionary
	Bindings             []ProductImportBinding
	ManufacturerBindings map[string]string
}

type ImportFieldDiff struct {
	Field      string
	Baseline   any
	Current    any
	Incoming   any
	Conflict   bool
	Resolution string
}

type ImportDecision struct {
	SourceID            string
	Action              string
	Reason              string
	ProductID           string
	ExpectedRevision    int64
	ExpectedProductHash string
	Input               ProductInput
	Baseline            ImportOwnedFields
	Fingerprint         string
	InitializeInventory bool
	Diffs               []ImportFieldDiff
	Decisions           []string
	ReviewQuestion      string
	InventoryWarning    string
}

type ImportDictionaryDecision struct {
	Dictionary ImportDictionary
	Action     string
	Reason     string
}

type CatalogImportPlan struct {
	Version           string
	SourceSHA256      string
	MappingSHA256     string
	MappingCSV_SHA256 string
	Target            string
	TargetHash        string
	Hash              string
	Summary           map[string]int
	Dictionaries      []ImportDictionaryDecision
	Products          []ImportDecision
}

// ImportHash uses canonical JSON (sorted map keys, explicit ordered slices),
// never wall-clock time, generated IDs or credentials.
func ImportHash(value any) string {
	b, err := json.Marshal(value)
	if err != nil {
		panic(err)
	} // Only concrete, JSON-safe domain values enter here.
	h := sha256.Sum256(b)
	return hex.EncodeToString(h[:])
}
