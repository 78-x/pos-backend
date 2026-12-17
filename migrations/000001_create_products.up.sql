CREATE TABLE products (
    id BIGINT GENERATED ALWAYS AS IDENTITY PRIMARY KEY,
    barcode TEXT NOT NULL UNIQUE CHECK (length(btrim(barcode)) > 0),
    name TEXT NOT NULL CHECK (length(btrim(name)) > 0),
    price BIGINT NOT NULL CHECK (price >= 0),
    created_at TIMESTAMPTZ NOT NULL DEFAULT now()
);

COMMENT ON COLUMN products.price IS 'Whole AMD; no fractional units in this version';
