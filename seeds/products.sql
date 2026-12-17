WITH inserted AS (
    INSERT INTO products (barcode, name, price)
    VALUES ('4820001234567', 'Coca-Cola 0.5L', 500)
    ON CONFLICT (barcode) DO NOTHING
    RETURNING id, barcode, name, price, created_at, updated_at
)
INSERT INTO product_history(product_id, barcode, name, price, created_at, updated_at, operation)
SELECT id, barcode, name, price, created_at, updated_at, 'CREATE' FROM inserted;
