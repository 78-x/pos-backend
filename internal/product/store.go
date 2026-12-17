package product

import (
	"context"
	"errors"
	"fmt"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"
	"github.com/jackc/pgx/v5/pgxpool"
)

var ErrNotFound = errors.New("product not found")
var ErrBarcodeExists = errors.New("barcode already exists")

func (s *Store) Create(ctx context.Context, barcode, name string, price int64) (Product, error) {
	var p Product
	err := pgx.BeginFunc(ctx, s.pool, func(tx pgx.Tx) error {
		err := tx.QueryRow(ctx, `INSERT INTO products (barcode,name,price)
 VALUES ($1,$2,$3) RETURNING id,barcode,name,price,created_at,updated_at`, barcode, name, price).Scan(&p.ID, &p.Barcode, &p.Name, &p.Price, &p.CreatedAt, &p.UpdatedAt)
		if err != nil {
			return err
		}
		_, err = tx.Exec(ctx, `INSERT INTO product_history
(product_id,barcode,name,price,created_at,updated_at,operation)
VALUES ($1,$2,$3,$4,$5,$6,'CREATE')`, p.ID, p.Barcode, p.Name, p.Price, p.CreatedAt, p.UpdatedAt)
		return err
	})
	if err != nil {
		var pgErr *pgconn.PgError
		if errors.As(err, &pgErr) && pgErr.Code == "23505" && pgErr.ConstraintName == "products_barcode_key" {
			return Product{}, ErrBarcodeExists
		}
		return Product{}, fmt.Errorf("create product: %w", err)
	}
	return p, nil
}

type Product struct {
	CreatedAt time.Time `json:"-"`
	UpdatedAt time.Time `json:"-"`
	ID        int64     `json:"id"`
	Barcode   string    `json:"barcode"`
	Name      string    `json:"name"`
	Price     int64     `json:"price"` // Whole AMD, never floating point.
}

type Store struct {
	pool *pgxpool.Pool
}

func NewStore(pool *pgxpool.Pool) *Store {
	return &Store{pool: pool}
}

func (s *Store) ByBarcode(ctx context.Context, barcode string) (Product, error) {
	var p Product
	err := s.pool.QueryRow(ctx,
		`SELECT id, barcode, name, price, created_at, updated_at FROM products WHERE barcode = $1`, barcode,
	).Scan(&p.ID, &p.Barcode, &p.Name, &p.Price, &p.CreatedAt, &p.UpdatedAt)
	if errors.Is(err, pgx.ErrNoRows) {
		return Product{}, ErrNotFound
	}
	if err != nil {
		return Product{}, fmt.Errorf("find product by barcode: %w", err)
	}
	return p, nil
}
