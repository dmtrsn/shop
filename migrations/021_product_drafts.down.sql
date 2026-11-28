-- Refuse loss of draft state or optional-reference data. No deletion/coercion.
LOCK TABLE products IN ACCESS EXCLUSIVE MODE;
DO $$ BEGIN
    IF EXISTS (SELECT 1 FROM products WHERE is_draft OR category_id IS NULL
               OR manufacturer_id IS NULL OR brand_id IS NULL OR price_minor <= 0) THEN
        RAISE EXCEPTION 'Cannot roll back product drafts: incompatible products exist';
    END IF;
END $$;
ALTER TABLE products
    ALTER COLUMN category_id SET NOT NULL,
    ALTER COLUMN manufacturer_id SET NOT NULL,
    ALTER COLUMN brand_id SET NOT NULL,
    DROP CONSTRAINT products_published_category,
    DROP CONSTRAINT products_published_price,
    DROP CONSTRAINT products_brand_requires_manufacturer,
    DROP COLUMN is_draft;
