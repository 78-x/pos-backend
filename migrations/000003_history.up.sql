CREATE TABLE product_history (
 id BIGINT GENERATED ALWAYS AS IDENTITY PRIMARY KEY,
 product_id BIGINT NOT NULL REFERENCES products(id) ON DELETE RESTRICT,
 barcode TEXT NOT NULL CHECK (btrim(barcode) <> ''),
 name TEXT NOT NULL CHECK (btrim(name) <> ''),
 price BIGINT NOT NULL CHECK (price >= 0),
 created_at TIMESTAMPTZ NOT NULL,
 updated_at TIMESTAMPTZ NOT NULL,
 operation TEXT NOT NULL CHECK (operation IN ('BASELINE','CREATE','UPDATE')),
 changed_at TIMESTAMPTZ NOT NULL DEFAULT clock_timestamp()
);
CREATE INDEX product_history_product_idx ON product_history(product_id, id);
INSERT INTO product_history(product_id,barcode,name,price,created_at,updated_at,operation)
SELECT id,barcode,name,price,created_at,updated_at,'BASELINE' FROM products;
