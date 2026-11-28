-- Permanent, case-sensitive source identities. No catalog rows are changed.
CREATE TABLE manufacturer_import_sources (
 source_system text COLLATE "C" NOT NULL CHECK (source_system = '1c-trade-main'),
 source_id text COLLATE "C" NOT NULL CHECK (source_id ~ '^[A-Za-z0-9]{1,64}$'),
 manufacturer_id text NOT NULL REFERENCES manufacturers(id) ON DELETE RESTRICT,
 raw_name text NOT NULL CHECK (length(raw_name) BETWEEN 1 AND 200),
 snapshot_date date NOT NULL,
 source_sha256 text NOT NULL CHECK (source_sha256 ~ '^[0-9a-f]{64}$'),
 mapping_version text NOT NULL CHECK (mapping_version = 'i1-r1-v1'),
 mapping_sha256 text NOT NULL CHECK (mapping_sha256 ~ '^[0-9a-f]{64}$'),
 operation_hash text NOT NULL CHECK (operation_hash ~ '^[0-9a-f]{64}$'),
 created_at timestamptz NOT NULL DEFAULT now(),
 PRIMARY KEY(source_system, source_id),
 UNIQUE(source_system, manufacturer_id)
);

CREATE TABLE product_import_sources (
 source_system text COLLATE "C" NOT NULL CHECK (source_system = '1c-trade-main'),
 source_id text COLLATE "C" NOT NULL CHECK (source_id ~ '^[A-Za-z0-9]{1,64}$'),
 product_id text NOT NULL REFERENCES products(id) ON DELETE RESTRICT,
 raw_code text NOT NULL,
 raw_article text,
 snapshot_date date NOT NULL,
 source_sha256 text NOT NULL CHECK (source_sha256 ~ '^[0-9a-f]{64}$'),
 mapping_version text NOT NULL CHECK (mapping_version = 'i1-r1-v1'),
 mapping_sha256 text NOT NULL CHECK (mapping_sha256 ~ '^[0-9a-f]{64}$'),
 mapping_csv_sha256 text NOT NULL CHECK (mapping_csv_sha256 ~ '^[0-9a-f]{64}$'),
 carton_factor numeric CHECK (carton_factor > 0 AND carton_factor::text NOT IN ('NaN','Infinity','-Infinity')),
 coefficient_status text NOT NULL CHECK (coefficient_status IN ('unverified','explicit_source_box_unit','resolved_explicit_carton_equation')),
 box_price_minor bigint CHECK (box_price_minor BETWEEN 1 AND 1000000000),
 raw_stock_base numeric NOT NULL CHECK (raw_stock_base::text NOT IN ('NaN','Infinity','-Infinity')),
 whole_boxes integer CHECK (whole_boxes BETWEEN 0 AND 1000000),
 remainder_base numeric CHECK (remainder_base >= 0 AND remainder_base::text NOT IN ('NaN','Infinity','-Infinity')),
 inventory_initialized boolean NOT NULL,
 evidence jsonb NOT NULL CHECK (jsonb_typeof(evidence) = 'object' AND (evidence->>'scope') IS NOT DISTINCT FROM 'disposable_snapshot'),
 unresolved_decisions jsonb NOT NULL CHECK (jsonb_typeof(unresolved_decisions) = 'array'),
 last_applied_fingerprint text NOT NULL CHECK (last_applied_fingerprint ~ '^[0-9a-f]{64}$'),
 owned_baseline jsonb NOT NULL CHECK (jsonb_typeof(owned_baseline) = 'object'),
 operation_hash text NOT NULL CHECK (operation_hash ~ '^[0-9a-f]{64}$'),
 created_at timestamptz NOT NULL DEFAULT now(),
 updated_at timestamptz NOT NULL DEFAULT now(),
 PRIMARY KEY(source_system, source_id),
 UNIQUE(source_system, product_id),
 CHECK ((carton_factor IS NULL AND whole_boxes IS NULL AND remainder_base IS NULL AND NOT inventory_initialized)
     OR (carton_factor IS NOT NULL AND whole_boxes IS NOT NULL AND remainder_base IS NOT NULL)),
 CHECK (NOT inventory_initialized OR carton_factor IS NOT NULL),
 CHECK ((carton_factor IS NULL) = (coefficient_status = 'unverified')),
 CHECK (evidence ?& ARRAY['snapshotDate','sourceSHA256','mappingVersion','mappingSHA256','mappingCSV_SHA256','scope','rawCode','rawArticle','rawManufacturerId','baseUnit','primaryUnit','boxUnit','units','cartonFactor','coefficientStatus','coefficientEvidence','candidateFactor','salePrice','priceCandidates','pricedUnit','boxPriceMinor','rawStockBase','remainderBase','wholeBoxes','reconstructedStockBase','categoryKey','categoryProposal','categoryConfidence','categoryEvidence','weightBasis','sourceFlags','identityResolved','categoryAccepted','sourceAccepted','decisions','reviewQuestion'] AND evidence - ARRAY['snapshotDate','sourceSHA256','mappingVersion','mappingSHA256','mappingCSV_SHA256','scope','rawCode','rawArticle','rawManufacturerId','baseUnit','primaryUnit','boxUnit','units','cartonFactor','coefficientStatus','coefficientEvidence','candidateFactor','salePrice','priceCandidates','pricedUnit','boxPriceMinor','rawStockBase','remainderBase','wholeBoxes','reconstructedStockBase','categoryKey','categoryProposal','categoryConfidence','categoryEvidence','weightBasis','sourceFlags','identityResolved','categoryAccepted','sourceAccepted','decisions','reviewQuestion'] = '{}'::jsonb),
 CHECK (jsonb_typeof(evidence->'sourceAccepted')='boolean' AND jsonb_typeof(evidence->'identityResolved')='boolean' AND jsonb_typeof(evidence->'categoryAccepted')='boolean'),
 CHECK ((evidence->>'rawArticle') IS NOT DISTINCT FROM raw_article),
 CHECK ((evidence->>'cartonFactor')::numeric IS NOT DISTINCT FROM carton_factor),
 CHECK ((evidence->>'wholeBoxes')::integer IS NOT DISTINCT FROM whole_boxes),
 CHECK ((evidence->>'remainderBase')::numeric IS NOT DISTINCT FROM remainder_base),
 CHECK ((evidence->>'rawStockBase')::numeric IS NOT DISTINCT FROM raw_stock_base),
 CHECK (NULLIF((evidence->>'boxPriceMinor')::bigint,0) IS NOT DISTINCT FROM box_price_minor),
 CHECK ((evidence->>'sourceSHA256') IS NOT DISTINCT FROM source_sha256
     AND (evidence->>'mappingSHA256') IS NOT DISTINCT FROM mapping_sha256
     AND (evidence->>'mappingCSV_SHA256') IS NOT DISTINCT FROM mapping_csv_sha256
     AND (evidence->>'mappingVersion') IS NOT DISTINCT FROM mapping_version
     AND (evidence->>'snapshotDate')::date IS NOT DISTINCT FROM snapshot_date
     AND (evidence->>'rawCode') IS NOT DISTINCT FROM raw_code
     AND (evidence->>'coefficientStatus') IS NOT DISTINCT FROM coefficient_status
     AND (evidence->'decisions') IS NOT DISTINCT FROM unresolved_decisions),
 CHECK (owned_baseline ?& ARRAY['Slug','SKU','Name','CategoryID','ManufacturerID','PriceMinor','Unit','WeightGrams','MinimumQuantity','QuantityStep'] AND owned_baseline - ARRAY['Slug','SKU','Name','CategoryID','ManufacturerID','PriceMinor','Unit','WeightGrams','MinimumQuantity','QuantityStep'] = '{}'::jsonb)
);

-- Removing or retargeting a binding loses identity even when no product field
-- changes. Such operations require an explicit future migration, never reimport.
CREATE FUNCTION protect_catalog_import_identity() RETURNS trigger LANGUAGE plpgsql AS $$
BEGIN
 IF TG_OP = 'DELETE' THEN RAISE EXCEPTION 'permanent import identity cannot be deleted'; END IF;
 IF NEW.source_system IS DISTINCT FROM OLD.source_system OR NEW.source_id IS DISTINCT FROM OLD.source_id
    OR (TG_TABLE_NAME = 'product_import_sources' AND to_jsonb(NEW)->>'product_id' IS DISTINCT FROM to_jsonb(OLD)->>'product_id')
    OR (TG_TABLE_NAME = 'manufacturer_import_sources' AND to_jsonb(NEW)->>'manufacturer_id' IS DISTINCT FROM to_jsonb(OLD)->>'manufacturer_id') THEN
   RAISE EXCEPTION 'permanent import identity cannot be retargeted';
 END IF;
 IF TG_TABLE_NAME = 'product_import_sources' AND (to_jsonb(OLD)->>'inventory_initialized')::boolean AND NOT (to_jsonb(NEW)->>'inventory_initialized')::boolean THEN
   RAISE EXCEPTION 'inventory initialization cannot be reset';
 END IF;
 RETURN NEW;
END $$;
CREATE TRIGGER product_import_identity BEFORE UPDATE OR DELETE ON product_import_sources FOR EACH ROW EXECUTE FUNCTION protect_catalog_import_identity();
CREATE TRIGGER manufacturer_import_identity BEFORE UPDATE OR DELETE ON manufacturer_import_sources FOR EACH ROW EXECUTE FUNCTION protect_catalog_import_identity();
