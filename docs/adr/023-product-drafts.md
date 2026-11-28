# ADR 023: Product drafts and optional catalog references

Status: Implemented in I2-A. Date: 2026-11-28.

The existing product model must represent incomplete assortment records without offering them for sale. A product can also genuinely have no manufacturer or brand. I2-A provides these capabilities in the existing admin, application and repository paths. Importing source records and approving imported products require I2-B.

## Database and domain

Migration `021_product_drafts` adds `products.is_draft boolean NOT NULL DEFAULT false`. It drops NOT NULL from category, manufacturer and brand references while preserving all simple foreign keys and the initially deferred composite brand/manufacturer foreign key. Three checks enforce:

- `is_draft OR category_id IS NOT NULL`;
- `is_draft OR price_minor > 0`;
- `brand_id IS NULL OR manufacturer_id IS NOT NULL`.

The existing nonnegative price, stock and positive quantity checks remain. Existing products retain their IDs, revisions, archive state, references, stock, prices and timestamps. Existing incompatible zero-price rows would make the up migration fail rather than silently change their state. The down migration locks the table and refuses any draft, missing reference or nonpositive price; it never deletes or fills fields to force a downgrade.

`domain.ValidateProductInput` is the shared field validator, also called under the publish lock. `application.ValidateProductInput` delegates to it. Public products require category and a price from 1 to 1,000,000,000 kopecks; drafts allow category absence and zero price. Every state retains the existing identity, text, unit, stock, minimum and step bounds. Present references must exist; a present brand requires its matching manufacturer. Unknown source packaging is not validated by this foundation.

Optional references retain the existing value structs internally: empty ID means absent. PostgreSQL LEFT JOIN projections consistently coalesce missing reference fields to empty internal values, and reference JSON serializers emit `null` for an empty ID. No placeholder dictionary rows are created. Writes translate empty IDs to SQL NULL. The complete admin document requires `isDraft`; each dictionary ID member remains required but accepts null or an empty string for absence. Admin response references and current-product references can be null. Immutable order-item manufacturer strings retain their historical contract.

## State transitions and staff transactions

| Operation | Publication state | Archive state |
| --- | --- | --- |
| Create | Explicit `isDraft`; valid public or draft fields | Initially unarchived |
| Generic update | Can retain state or demote public to draft; cannot promote a draft | Preserved |
| Archive | Preserved | Archived |
| Restore | Preserved, including incomplete drafts | Unarchived |
| `POST /api/admin/v1/products/{product}/publish` | Complete draft becomes public | Must already be unarchived |

Publish requires `expectedRevision` and `product.publish` authorization. HTTP uses the existing staff cookie, Origin/CSRF and expected staff identity protections. `InStaffMutation` locks and revalidates the active staff actor; the repository locks the product FOR UPDATE and checks revision, validates current fields, then takes the existing identifier/reference locks in their normal order. Publication requires all present category/manufacturer/brand references to be active. It changes only draft state, revision and update timestamp. One audit event commits with the state change; any validation, stale revision, inactive actor or audit failure rolls everything back. Repeating publication conflicts without revision/audit churn.

Generic edits retain the existing policy allowing an unchanged archived dictionary reference. They cannot use that policy to promote a draft. Archive restoration never clears `is_draft`. Product images, gallery and managed media remain outside generic product replacement; explicit publication also leaves descriptions and all other product fields untouched. Normal staff replacement can still intentionally edit descriptions.

## Customer paths

`Product.Public()` means neither drafted nor archived. Stock is independent: a published zero-stock product remains visible.

| Path | Guard |
| --- | --- |
| Catalog, product search, collection product lists | PostgreSQL `productWhere` requires unarchived and `NOT is_draft`; memory filtering uses `Public()` |
| Product suggestions | Same catalog filter / memory `Public()`; dictionary suggestions remain independent dictionary records |
| Category/manufacturer/brand facets and price ranges | Filtered public products only; absent manufacturer/brand contributes no invented facet |
| Category/manufacturer/brand counts | Public products only |
| Collection IDs and counts | Draft/archived products excluded, membership itself preserved |
| ID, slug, case-insensitive SKU lookup | Drafts return not found |
| Bulk lookup and repeat preview | Drafts omitted; historical lines remain discontinued snapshot placeholders |
| Favorites | Hidden from rendered results; enabling a favorite for a draft is refused; existing membership and removal remain available |
| Cart add, quantity patch, repeat v1 additions | Product lock plus public-state guard; memory uses its mutex |
| Existing cart rendering | Draft line retained as unavailable, available stock zero, excluded from payable totals |
| Cart selection/removal | Kept usable to deselect or remove an unavailable line; selection never authorizes purchase |
| Checkout | Rechecks draft/archive, positive price, stock, quantities and review expectation against the complete selected cart under product locks |
| Repeat v2 commit | Filters public rows in the locked product query and applies shared `PlanRepeatV2` checks; memory planner rechecks public state under the store mutex |
| Order history | Reads immutable snapshots independently of current product visibility |

PostgreSQL and memory share a customer-path contract test, including a draft with positive price and stock and a product demoted while in a cart. Additional PostgreSQL lock-wait tests change publication state while checkout/repeat wait and verify rejection without an order/receipt. The memory demo adapter remains a customer repository; it does not acquire a second staff administration/write implementation.

## Deployment boundary

Apply migration 021 before the new binary. Keep draft creation/demotion and optional-reference product creation disabled operationally until every serving backend replica uses the new guards and clients accept nullable references. Older binaries can expose complete drafts because they do not filter `is_draft`; a mixed-version rollout is not safe for new draft data. Drain old replicas before staff use these capabilities. I2-A does not deploy or enable a live catalog import.

## Clients

Admin forms create/edit drafts, show draft and archive state independently, accept absent manufacturers/brands and offer an explicit publish action. A loaded draft cannot be published by unchecking its form control. Publishing requires saved fields and the loaded revision; validation and stale results use the existing UI flow.

Storefront product, cart and favorite parsers accept null references. Cards/detail omit absent lineage and links; cart grouping accepts a genuine null manufacturer. The existing quick-order manufacturer chooser remains manufacturer-based: unassigned products do not appear under an invented manufacturer. They remain discoverable through catalog/search and usable through normal cart controls. The legacy client also preserves explicit null manufacturer/brand instead of falling back to demo identities.

## Required I2-B integration contract

I2-A implements no importer, provenance or source-binding table. August 2026 proposals are disposable validation inputs, not live sales authorization. **Imported draft publication is not ready: I2-B must add evidence guards before imported products can be written or published.**

1. **Identity.** Permanent, case-sensitive `(source_system, source_id)`, initially `1c-trade-main` plus the original source ID, binds to a normal generated product ID. Unique source key and `(source_system, product_id)` prevent duplicate identities. Manufacturer bindings use their own stable source IDs. Do not adopt demo products, merge on names, retarget bindings or treat source code/article/SKU as identity. Initial proposed SKU is `1C-<sourceId>`, initial slug `1c-product-<lowercase sourceId>`; normal identifier collision checks still apply. Preserve raw source code/article exactly as provenance.
2. **Atomicity and locks.** Extract transaction-scoped product/dictionary helpers from the existing repositories; reuse the existing validators, identifier/reference checks and staff mutation/audit transaction. Product fields, permanent binding, whitelisted evidence, last applied owned-field baseline/fingerprint and audit must commit atomically. Calling a self-committing `ProductAdmin.Create` and then writing a binding is forbidden. Lock actor → source key → product/revision → existing product identifier lock → references in their established order. Dictionary setup is separately audited before product transactions. A unique binding race or stale revision is a conflict; an uncertain commit is reconciled by rereading the binding/fingerprint.
3. **Ownership.** Creation uses approved source identity/name/category/manufacturer, exact normalized RUB box price and verified whole-box inventory. Never multiply the already normalized price again. Preserve staff descriptions, ingredients/nutrition, images/gallery/managed media, brands, collections, editorial labels and manual archive state on reimport. Source-controlled mutable fields need stored last-applied baselines. Compare old baseline, current store value and incoming source value: identical rerun preserves manual corrections; concurrent source/manual changes conflict rather than overwrite. An unchanged run writes no revision, timestamp, audit or inventory change. Explicit reviewed ownership changes are separate decisions.
4. **Inventory once.** Store `inventory_initialized` independently of technical stock. Known-box stock can initialize once, including on a draft. Unknown coefficients remain unknown in evidence; technical draft stock 0 does not mean initialization occurred. When evidence resolves, initialize once under product lock/revision before publication. Once initialized, reimport must preserve checkout decrements and cancellation restocks. An old source snapshot cannot reset stock; a newer snapshot needs a separate reconciliation decision. There is no inventory movement ledger to reconstruct a safe reset automatically.
5. **Evidence and publication.** Persist exact source snapshot/checksum, manifest version/hash, raw code and unit references, verified carton factor (exact decimal/NUMERIC), accepted coefficient evidence, customer sale-price type/unit/date/currency evidence, chosen retail category and confidence, outstanding decisions, stock/remainder evidence and initialization state. Unknown factors stay NULL; purchase costs never become sale prices. Extend the locked publish transition to require resolved product identity/type, reviewed retail category, verified whole-box conversion, approved positive box sale price, accepted source/snapshot evidence and completed one-time inventory initialization. Staff generic edits, restore and alternate publication paths must not bypass this check. Test an imported draft with superficially valid price/stock but unresolved evidence.
6. **Planner and apply.** Strictly verify the source and frozen manifest, resolve actual dictionary IDs without reparenting categories, and classify create/update/unchanged/conflict/skipped/requires review deterministically. Dry run uses a read-only target snapshot and emits reports without SQL mutations, audit events, sequence use or rollback-based trial inserts. Apply is explicitly limited to a named disposable database and an expected plan hash for the next slice. Do not auto-migrate from the importer. Start with a small mixed batch, verify repeatability and inventory preservation, then validate the approved 2,744 public proposals / 21 drafts / 3 exclusions. Current stock reconciliation and live publication remain a separate operational decision.
