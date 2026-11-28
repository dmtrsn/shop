LOCK TABLE product_import_sources, manufacturer_import_sources IN ACCESS EXCLUSIVE MODE;
DO $$ BEGIN
 IF EXISTS (SELECT 1 FROM product_import_sources) OR EXISTS (SELECT 1 FROM manufacturer_import_sources) THEN
  RAISE EXCEPTION 'refusing rollback: permanent import identity/provenance exists';
 END IF;
END $$;
DROP TABLE product_import_sources;
DROP TABLE manufacturer_import_sources;
DROP FUNCTION protect_catalog_import_identity();
