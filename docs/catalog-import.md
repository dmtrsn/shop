# Catalog import operator runbook

The supported input is the frozen August 17, 2026 source and approved R1 mapping. Use this importer only in the dedicated disposable environment below. It preserves ordinary catalog products and historical order snapshots. The full assortment application belongs to I3; I2-B validates the full plan and applies only small mixed test batches.

## Inputs and output

`--source` names `import/shop_catalog_1c_2026-08-17_preliminary.json`. `--mapping` names `artifacts/i1-r1-catalog-mapping/mapping-manifest.json`; the frozen `product-mapping.csv` and `manual-review.csv` must be beside it. All four files are checksum-pinned and fully parsed. `--source-ids A,B` optionally selects an explicit small batch after full validation. Missing references stay NULL and zero-stock public products remain public. No image, brand, country, description or packaging claim is invented.

Default execution is a read-only dry run. Reports include `summary.txt`, `plan.json`, complete `product-decisions.json`, `conflicts.json`, `draft-decisions.json`, `dictionary-plan.json` and `inventory-warnings.json`. The plan contains checksums, expected target/product state and a deterministic hash. `create` draft decisions can carry unresolved publication questions without blocking safe draft creation. `conflict` and `requires_review` block apply. Stock warnings require a separate reconciliation decision and never reset initialized stock.

The database needs schema 022 already applied. The importer does not migrate. Apply requires `--apply`, `--expected-plan-hash`, `--disposable-target`, `--staff-email`, and `APP_MODE=demo` or `development`. The active staff actor is rechecked in every audited transaction. A changed plan, target snapshot, product revision or binding conflicts. Exit codes: 0 success; 1 infrastructure/apply failure; 2 usage/configuration/input validation; 3 plan conflict or hash mismatch. An interrupted batch is resumed by generating and reviewing a new plan; do not reuse the old hash.

## Exact I3 disposable setup

Run from the repository root, as the regular user. This creates a private PostgreSQL cluster and a fresh random database, using no host service and no Docker. PostgreSQL 16 can be selected if installed and separately validated; the I2-B evidence uses installed 14.24. These commands do not connect to an existing store or read `.env`.

```sh
set -euo pipefail
PG_BIN=/usr/lib/postgresql/14/bin
GO=/usr/local/go/bin/go
validation_root=$(mktemp -d /tmp/shop-i3.XXXXXX)
"$PG_BIN/initdb" -D "$validation_root/data" -U shop_test_admin -A trust --no-locale -E UTF8 > "$validation_root/init.log"
"$PG_BIN/pg_ctl" -D "$validation_root/data" -l "$validation_root/server.log" \
  -o "-F -c listen_addresses='' -k $validation_root" -w start
export PGHOST="$validation_root" PGUSER=shop_test_admin PGDATABASE=postgres PGPORT=5432
validation_db="shop_test_$(openssl rand -hex 12)"
"$PG_BIN/createdb" -T template0 "$validation_db"
"$PG_BIN/psql" -X -v ON_ERROR_STOP=1 -v validation_db="$validation_db" <<'SQL'
SELECT format('COMMENT ON DATABASE %I IS %L', datname,
  'shop-catalog-disposable-v1:' || datname || ':' || oid::text)
FROM pg_database WHERE datname=:'validation_db' \gexec
SQL
export DATABASE_URL="host=$validation_root port=5432 user=shop_test_admin dbname=$validation_db sslmode=disable"
export APP_MODE=demo MIGRATIONS_DIR=migrations
mkdir -p artifacts/i3-catalog-validation
"$GO" build -o artifacts/i3-catalog-validation/shopctl ./cmd/shopctl
SHOPCTL="$PWD/artifacts/i3-catalog-validation/shopctl"
"$SHOPCTL" migrate
openssl rand -base64 32 | "$SHOPCTL" staff create \
  --email catalog-validator@example.invalid --name 'Catalog validator' --password-stdin
```

The role, database name, ownership and OID-bound comment are required by the repository. The plan also binds to the cluster identity. An existing production/store target cannot be selected with an importer override flag; no such flag exists.

## Exact dry-run and I3 apply commands

First generate the full read-only plan:

```sh
"$SHOPCTL" catalog import \
  --source import/shop_catalog_1c_2026-08-17_preliminary.json \
  --mapping artifacts/i1-r1-catalog-mapping/mapping-manifest.json \
  --dry-run --report-dir artifacts/i3-catalog-validation/plan
```

Review the reports. On a fresh fixture target expect 2,765 creations, 2,744 public proposals, 21 draft proposals, 3 skips, 205 manufacturer identities, eight category creations, 1,123 stocked public products, 1,621 zero-stock public products and 11,478 public boxes. Demo products remain separate. The mapping never reparents an existing category. Stable source manufacturer bindings preserve distinct IDs even when names match.

After I3 full-disposable-application authorization, use the exact reviewed hash:

```sh
expected_plan_hash=$(python3 -c 'import json; print(json.load(open("artifacts/i3-catalog-validation/plan/plan.json"))["Hash"])')
"$SHOPCTL" catalog import \
  --source import/shop_catalog_1c_2026-08-17_preliminary.json \
  --mapping artifacts/i1-r1-catalog-mapping/mapping-manifest.json \
  --report-dir artifacts/i3-catalog-validation/applied-plan \
  --apply --expected-plan-hash "$expected_plan_hash" \
  --disposable-target "$validation_db" --staff-email catalog-validator@example.invalid
```

For a small mixed batch, add the identical `--source-ids` list to both planning and apply. A different batch has a different plan hash. After any application or interruption, run a new dry run. An identical rerun should be unchanged, with inventory warnings possible after checkout/cancellation or staff stock corrections; such warnings are not permission to reset inventory.

Stop only the cluster created above when validation ends. This leaves its evidence/data directory available for inspection and deletes no unrelated resource:

```sh
"$PG_BIN/pg_ctl" -D "$validation_root/data" -m fast -w stop
```

## Publication and future inputs

Imported drafts need accepted identity/category, verified carton conversion, accepted positive customer box-price evidence, accepted source/snapshot evidence, completed one-time inventory initialization and no blocking decisions. Editing technical price/stock, restoring an archive or rerunning import cannot publish an unresolved draft. Resolved imported publication remains restricted to the attested disposable target. Staff price corrections remain editable and are preserved on identical reruns.

A new snapshot or amendment to the 21 draft decisions requires separately reviewed input approval and a new trusted checksum envelope in code. The current CLI intentionally accepts only the approved frozen files. Its three-way comparison and one-time inventory handling are tested with changed source values and resolved packaging evidence, but a new source cannot self-authorize through a flag. An initialized product never resets stock automatically, even from newer evidence. Live sales, current stock reconciliation, and a production cutover are outside I2-B and I3 disposable validation.

Before creating imports in any serving environment, apply 022 and replace/drain all backend replicas lacking the imported-evidence guard; an I2-A binary can otherwise attempt publication without it. A changed or newly unknown carton factor after inventory initialization requires separate review, because existing box counts cannot safely be reinterpreted automatically.
