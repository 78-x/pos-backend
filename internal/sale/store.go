package sale

import (
	"context"
	"errors"
	"math"

	"example.com/pos/internal/product"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"
)

var (
	ErrNotFound = errors.New("sale not found")
	ErrNotOpen  = errors.New("sale is not open")
	ErrLimit    = errors.New("sale limit exceeded")
)

type Sale struct {
	ID     int64  `json:"id"`
	Status string `json:"status"`
	Items  []Item `json:"items"`
	Total  int64  `json:"total"`
}

type Item struct {
	ID        int64  `json:"id"`
	ProductID int64  `json:"product_id"`
	Name      string `json:"name"`
	Price     int64  `json:"price"`
	Quantity  int64  `json:"quantity"`
	Subtotal  int64  `json:"subtotal"`
}

type Store struct{ pool *pgxpool.Pool }

func NewStore(pool *pgxpool.Pool) *Store { return &Store{pool: pool} }

func (s *Store) Create(ctx context.Context) (Sale, error) {
	result := Sale{Items: []Item{}}
	err := s.pool.QueryRow(ctx, "INSERT INTO sales DEFAULT VALUES RETURNING id,status").Scan(&result.ID, &result.Status)
	return result, err
}

func (s *Store) Add(ctx context.Context, id int64, barcode string) (Sale, error) {
	result := Sale{ID: id}
	err := pgx.BeginFunc(ctx, s.pool, func(tx pgx.Tx) error {
		// Every writer, including future checkout, must acquire this lock first.
		err := tx.QueryRow(ctx, "SELECT status FROM sales WHERE id=$1 FOR UPDATE", id).Scan(&result.Status)
		if errors.Is(err, pgx.ErrNoRows) {
			return ErrNotFound
		}
		if err != nil {
			return err
		}
		if result.Status != "OPEN" {
			return ErrNotOpen
		}

		var productID, price int64
		var name string
		err = tx.QueryRow(ctx, "SELECT id,name,price FROM products WHERE barcode=$1", barcode).Scan(&productID, &name, &price)
		if errors.Is(err, pgx.ErrNoRows) {
			return product.ErrNotFound
		}
		if err != nil {
			return err
		}

		tag, err := tx.Exec(ctx, `INSERT INTO sale_items(sale_id,product_id,product_name_at_sale,price_at_sale)
    VALUES ($1,$2,$3,$4)
    ON CONFLICT (sale_id,product_id) DO UPDATE
    SET quantity = sale_items.quantity + 1
    WHERE sale_items.quantity < $5`, id, productID, name, price, math.MaxInt32)
		if err != nil {
			return err
		}
		if tag.RowsAffected() == 0 {
			return ErrLimit
		}
		return result.loadItems(ctx, tx)
	})
	if err != nil {
		return Sale{}, err
	}
	return result, nil
}

func (s *Sale) loadItems(ctx context.Context, tx pgx.Tx) error {
	rows, err := tx.Query(ctx, `SELECT id,product_id,product_name_at_sale,price_at_sale,quantity
 FROM sale_items WHERE sale_id=$1 ORDER BY id`, s.ID)
	if err != nil {
		return err
	}
	defer rows.Close()
	for rows.Next() {
		var item Item
		if err := rows.Scan(&item.ID, &item.ProductID, &item.Name, &item.Price, &item.Quantity); err != nil {
			return err
		}
		// Positive quantities and nonnegative prices are guaranteed by SQL checks.
		if item.Price > math.MaxInt64/item.Quantity {
			return ErrLimit
		}
		item.Subtotal = item.Price * item.Quantity
		if item.Subtotal > math.MaxInt64-s.Total {
			return ErrLimit
		}
		s.Total += item.Subtotal
		s.Items = append(s.Items, item)
	}
	return rows.Err()
}
