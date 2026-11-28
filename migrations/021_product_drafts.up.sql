ALTER TABLE products
    ADD COLUMN is_draft boolean NOT NULL DEFAULT false,
    ALTER COLUMN category_id DROP NOT NULL,
    ALTER COLUMN manufacturer_id DROP NOT NULL,
    ALTER COLUMN brand_id DROP NOT NULL,
    ADD CONSTRAINT products_published_category CHECK (is_draft OR category_id IS NOT NULL),
    ADD CONSTRAINT products_published_price CHECK (is_draft OR price_minor > 0),
    ADD CONSTRAINT products_brand_requires_manufacturer CHECK (brand_id IS NULL OR manufacturer_id IS NOT NULL);
-- Existing simple and composite foreign keys remain intact, including the
-- deferred brand/manufacturer association. Existing rows default to published.
