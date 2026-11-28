package application

import (
	"context"
	"fmt"
	"regexp"
	"strings"
	"unicode"
	"unicode/utf8"

	"sweetshop/internal/domain"
)

// Staff product actions. Each mutation is authorized and audited under its
// own action (ADR 012, ADR 013).
const (
	ProductRead    = "product.read"
	ProductCreate  = domain.AuditAction("product.create")
	ProductUpdate  = domain.AuditAction("product.update")
	ProductArchive = domain.AuditAction("product.archive")
	ProductPublish = domain.AuditAction("product.publish")
	ProductRestore = domain.AuditAction("product.restore")
)

// Bounds keep every order total inside int64: at most MaxStock units at
// MaxPriceMinor each.
const (
	MaxPriceMinor     int64 = domain.MaxPriceMinor
	MaxStock                = domain.MaxStock
	MaxQuantityRule         = domain.MaxQuantityRule
	MaxAdminPageLimit       = 100
	defaultAdminLimit       = 50
)

// ProductAdminStore is the staff product port; only PostgreSQL implements
// it. Every mutation runs inside one audited staff transaction, rechecks
// the expected revision under the product row lock and increments it.
type ProductAdminStore interface {
	AdminProducts(ctx context.Context, filter domain.AdminProductFilter) (domain.AdminProductPage, error)
	// AdminProduct returns archived products too; a missing one is ErrNotFound.
	AdminProduct(ctx context.Context, id string) (domain.AdminProduct, error)
	// CreateProduct returns a ValidationError for unknown references or a
	// used slug or SKU.
	CreateProduct(ctx context.Context, mutation domain.StaffMutation, product domain.NewProduct) (domain.AdminProduct, error)
	// UpdateProduct and SetProductArchived return ErrNotFound, ErrStaleRevision,
	// a ValidationError, or (archive of an archived product, restore of an
	// active one) ErrConflict, changing nothing.
	UpdateProduct(ctx context.Context, mutation domain.StaffMutation, id string, expectedRevision int64, input domain.ProductInput) (domain.AdminProduct, error)
	PublishProduct(ctx context.Context, mutation domain.StaffMutation, id string, expectedRevision int64) (domain.AdminProduct, error)
	SetProductArchived(ctx context.Context, mutation domain.StaffMutation, id string, expectedRevision int64, archived bool) (domain.AdminProduct, error)
	AdminCatalogOptions(ctx context.Context) (domain.CatalogOptions, error)
}

// ProductAdmin is the staff product use case.
type ProductAdmin struct {
	store ProductAdminStore
}

func NewProductAdmin(store ProductAdminStore) *ProductAdmin {
	return &ProductAdmin{store: store}
}

func (a *ProductAdmin) List(ctx context.Context, filter domain.AdminProductFilter) (domain.AdminProductPage, error) {
	fields := []domain.FieldError{}
	switch filter.Status {
	case "":
		filter.Status = domain.AdminProductsActive
	case domain.AdminProductsActive, domain.AdminProductsArchived, domain.AdminProductsAll:
	default:
		fields = append(fields, domain.FieldError{Field: "status", Message: "Допустимо: active, archived, all"})
	}
	filter.Query = strings.TrimSpace(filter.Query)
	if utf8.RuneCountInString(filter.Query) > 100 || !singleLine(filter.Query) {
		fields = append(fields, domain.FieldError{Field: "q", Message: "Запрос: до 100 символов в одну строку"})
	}
	if filter.Page == 0 {
		filter.Page = 1
	}
	if filter.Limit == 0 {
		filter.Limit = defaultAdminLimit
	}
	if filter.Page < 1 || filter.Page > 10_000 {
		fields = append(fields, domain.FieldError{Field: "page", Message: "Страница: от 1 до 10000"})
	}
	if filter.Limit < 1 || filter.Limit > MaxAdminPageLimit {
		fields = append(fields, domain.FieldError{Field: "limit", Message: fmt.Sprintf("Размер страницы: от 1 до %d", MaxAdminPageLimit)})
	}
	if len(fields) > 0 {
		return domain.AdminProductPage{}, &domain.ValidationError{Fields: fields}
	}
	return a.store.AdminProducts(ctx, filter)
}

// CatalogOptions lists the references a product may use.
func (a *ProductAdmin) CatalogOptions(ctx context.Context) (domain.CatalogOptions, error) {
	return a.store.AdminCatalogOptions(ctx)
}

func (a *ProductAdmin) Get(ctx context.Context, id string) (domain.AdminProduct, error) {
	return a.store.AdminProduct(ctx, id)
}

func (a *ProductAdmin) Create(ctx context.Context, mutation domain.StaffMutation, input domain.ProductInput) (domain.AdminProduct, error) {
	if err := requireAction(mutation, ProductCreate); err != nil {
		return domain.AdminProduct{}, err
	}
	input, err := ValidateProductInput(input)
	if err != nil {
		return domain.AdminProduct{}, err
	}
	id, err := newAccountID("prd_")
	if err != nil {
		return domain.AdminProduct{}, err
	}
	return a.store.CreateProduct(ctx, mutation, domain.NewProduct{ID: id, Input: input})
}

func (a *ProductAdmin) Update(ctx context.Context, mutation domain.StaffMutation, id string, expectedRevision int64, input domain.ProductInput) (domain.AdminProduct, error) {
	if err := requireAction(mutation, ProductUpdate); err != nil {
		return domain.AdminProduct{}, err
	}
	fields := revisionFields(expectedRevision)
	input, err := ValidateProductInput(input)
	if validation, ok := err.(*domain.ValidationError); ok {
		fields = append(fields, validation.Fields...)
	} else if err != nil {
		return domain.AdminProduct{}, err
	}
	if len(fields) > 0 {
		return domain.AdminProduct{}, &domain.ValidationError{Fields: fields}
	}
	return a.store.UpdateProduct(ctx, mutation, id, expectedRevision, input)
}

// Archive withdraws the product from sale; Restore returns it. Neither
// deletes anything.
func (a *ProductAdmin) Archive(ctx context.Context, mutation domain.StaffMutation, id string, expectedRevision int64) (domain.AdminProduct, error) {
	return a.setArchived(ctx, mutation, ProductArchive, id, expectedRevision, true)
}

func (a *ProductAdmin) Restore(ctx context.Context, mutation domain.StaffMutation, id string, expectedRevision int64) (domain.AdminProduct, error) {
	return a.setArchived(ctx, mutation, ProductRestore, id, expectedRevision, false)
}

// Publish is the only transition from draft to published. The store validates
// the current fields again while holding the product lock.
func (a *ProductAdmin) Publish(ctx context.Context, mutation domain.StaffMutation, id string, expectedRevision int64) (domain.AdminProduct, error) {
	if err := requireAction(mutation, ProductPublish); err != nil {
		return domain.AdminProduct{}, err
	}
	if fields := revisionFields(expectedRevision); len(fields) > 0 {
		return domain.AdminProduct{}, &domain.ValidationError{Fields: fields}
	}
	return a.store.PublishProduct(ctx, mutation, id, expectedRevision)
}

func (a *ProductAdmin) setArchived(ctx context.Context, mutation domain.StaffMutation, action domain.AuditAction, id string, expectedRevision int64, archived bool) (domain.AdminProduct, error) {
	if err := requireAction(mutation, action); err != nil {
		return domain.AdminProduct{}, err
	}
	if fields := revisionFields(expectedRevision); len(fields) > 0 {
		return domain.AdminProduct{}, &domain.ValidationError{Fields: fields}
	}
	return a.store.SetProductArchived(ctx, mutation, id, expectedRevision, archived)
}

// requireAction keeps a mutation authorized for one action out of another.
func requireAction(mutation domain.StaffMutation, action domain.AuditAction) error {
	if !mutation.Valid() || mutation.Action() != action {
		return fmt.Errorf("staff mutation for %q used for %q", mutation.Action(), action)
	}
	return nil
}

func revisionFields(expectedRevision int64) []domain.FieldError {
	if expectedRevision < 1 {
		return []domain.FieldError{{Field: "expectedRevision", Message: "Укажите ревизию, на основе которой сделано изменение"}}
	}
	return nil
}

var (
	productSlugPattern = regexp.MustCompile(`^[a-z0-9]+(?:-[a-z0-9]+)*$`)
	referencePattern   = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9._-]*$`)
)

// ValidateProductInput shares the domain policy with locked repository transitions.
func ValidateProductInput(input domain.ProductInput) (domain.ProductInput, error) {
	return domain.ValidateProductInput(input)
}

func singleLine(value string) bool {
	return utf8.ValidString(value) && !strings.ContainsFunc(value, unicode.IsControl)
}

func multiLine(value string) bool {
	return utf8.ValidString(value) && !strings.ContainsFunc(value, func(r rune) bool {
		return unicode.IsControl(r) && r != '\n' && r != '\r' && r != '\t'
	})
}
