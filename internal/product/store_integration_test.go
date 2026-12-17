package product_test

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"testing"
	"time"

	"example.com/pos/internal/product"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"
	"github.com/jackc/pgx/v5/pgxpool"
)

// Uses an isolated schema: never deletes or changes existing product data.
func TestPostgresLookup(t *testing.T) {
	dsn := os.Getenv("TEST_DATABASE_URL")
	if dsn == "" {
		t.Skip("set TEST_DATABASE_URL to run against PostgreSQL")
	}
	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
	defer cancel()
	cfg, err := pgxpool.ParseConfig(dsn)
	if err != nil {
		t.Fatal(err)
	}
	cfg.MaxConns = 1
	pool, err := pgxpool.NewWithConfig(ctx, cfg)
	if err != nil {
		t.Fatal(err)
	}
	defer pool.Close()
	// A single connection keeps the isolated schema's search_path consistent.
	schema := pgx.Identifier{fmt.Sprintf("pos_test_%d", time.Now().UnixNano())}.Sanitize()
	if _, err := pool.Exec(ctx, "CREATE SCHEMA "+schema); err != nil {
		t.Fatal(err)
	}
	defer func() {
		cleanup, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		defer cancel()
		if _, err := pool.Exec(cleanup, "DROP SCHEMA "+schema+" CASCADE"); err != nil {
			t.Errorf("clean up test schema: %v", err)
		}
	}()
	if _, err := pool.Exec(ctx, "SET search_path TO "+schema); err != nil {
		t.Fatal(err)
	}
	sql, err := os.ReadFile(filepath.Join("..", "..", "migrations", "000001_create_products.up.sql"))
	if err != nil {
		t.Fatal(err)
	}
	if _, err := pool.Exec(ctx, string(sql)); err != nil {
		t.Fatal(err)
	}
	runFile := func(path string) {
		t.Helper()
		data, err := os.ReadFile("../../" + path)
		if err != nil {
			t.Fatal(err)
		}
		if _, err := pool.Exec(ctx, string(data)); err != nil {
			t.Fatal(err)
		}
	}
	if _, err := pool.Exec(ctx, "INSERT INTO products(barcode,name,price,created_at) VALUES ('007','Old',42,'2020-01-01 UTC')"); err != nil {
		t.Fatal(err)
	}
	runFile("migrations/000002_updated_at.up.sql")
	runFile("migrations/000003_history.up.sql")
	s := product.NewStore(pool)
	old, err := s.ByBarcode(ctx, "007")
	if err != nil || old.CreatedAt.Year() != 2020 || !old.CreatedAt.Equal(old.UpdatedAt) {
		t.Fatal(old, err)
	}
	created, err := s.Create(ctx, "00123", "Milk", 500)
	if err != nil {
		t.Fatal(err)
	}
	p, err := s.ByBarcode(ctx, "00123")
	if err != nil {
		t.Fatal(err)
	}
	if created.CreatedAt.IsZero() || !created.CreatedAt.Equal(created.UpdatedAt) || created != p || p.ID <= 0 || p.Barcode != "00123" || p.Name != "Milk" || p.Price != 500 {
		t.Fatalf("unexpected product: %+v", p)
	}
	if _, err := s.ByBarcode(ctx, "missing"); !errors.Is(err, product.ErrNotFound) {
		t.Fatalf("unknown barcode: %v", err)
	}
	if _, err := s.ByBarcode(ctx, "' OR 1=1 --"); !errors.Is(err, product.ErrNotFound) {
		t.Fatalf("SQL input was not treated as data: %v", err)
	}
	if _, err := s.Create(ctx, "00123", "Duplicate", 600); !errors.Is(err, product.ErrBarcodeExists) {
		t.Fatalf("duplicate: %v", err)
	}
	runFile("seeds/products.sql")
	runFile("seeds/products.sql")
	for barcode, op := range map[string]string{"007": "BASELINE", "00123": "CREATE", "4820001234567": "CREATE"} {
		var count, matching int
		err := pool.QueryRow(ctx, `SELECT count(*),count(*) FILTER (WHERE h.operation=$2
 AND (h.barcode,h.name,h.price,h.created_at,h.updated_at)=(p.barcode,p.name,p.price,p.created_at,p.updated_at)
 AND h.changed_at>=p.created_at)
 FROM products p JOIN product_history h ON h.product_id=p.id WHERE p.barcode=$1`, barcode, op).Scan(&count, &matching)
		if err != nil || count != 1 || matching != 1 {
			t.Fatal(barcode, count, matching, err)
		}
	}
	if _, err := pool.Exec(ctx, "ALTER TABLE product_history ADD CHECK (barcode <> 'fail')"); err != nil {
		t.Fatal(err)
	}
	if _, err := s.Create(ctx, "fail", "Rollback", 1); err == nil {
		t.Fatal("history failure ignored")
	}
	if _, err := s.ByBarcode(ctx, "fail"); !errors.Is(err, product.ErrNotFound) {
		t.Fatal("insert survived rollback", err)
	}
	var pgErr *pgconn.PgError
	_, err = pool.Exec(ctx, `INSERT INTO products (barcode, name, price) VALUES ('negative', 'Invalid', -1)`)
	if !errors.As(err, &pgErr) || pgErr.Code != "23514" {
		t.Fatalf("expected check violation, got %v", err)
	}
	runFile("migrations/000003_history.down.sql")
	runFile("migrations/000002_updated_at.down.sql")
	down, err := os.ReadFile(filepath.Join("..", "..", "migrations", "000001_create_products.down.sql"))
	if err != nil {
		t.Fatal(err)
	}
	if _, err := pool.Exec(ctx, string(down)); err != nil {
		t.Fatal(err)
	}
}
