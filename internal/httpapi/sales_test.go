package httpapi

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"math"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"example.com/pos/internal/product"
	"example.com/pos/internal/sale"
	"github.com/jackc/pgx/v5/pgxpool"
)

type brokenSales struct{}

func (brokenSales) Create(context.Context) (sale.Sale, error) {
	return sale.Sale{}, errors.New("private SQL")
}
func (brokenSales) Add(context.Context, int64, string) (sale.Sale, error) {
	return sale.Sale{}, errors.New("private SQL")
}

func post(h http.Handler, path, body string) *httptest.ResponseRecorder {
	w := httptest.NewRecorder()
	h.ServeHTTP(w, httptest.NewRequest("POST", "/api/sales"+path, strings.NewReader(body)))
	return w
}

func TestSaleErrors(t *testing.T) {
	h := New(nil, brokenSales{}, slog.New(slog.NewTextHandler(io.Discard, nil)))
	for _, tc := range []struct {
		path, body string
		status     int
		code       string
	}{
		{"", "", 500, "internal_server_error"},
		{"", `{"total":0}`, 400, "invalid_request"},
		{"/0/items", "{}", 400, "invalid_sale_id"},
		{"/x/items", "{}", 400, "invalid_sale_id"},
		{"/1/items", "{", 400, "invalid_request"},
		{"/1/items", "{}", 400, "invalid_request"},
		{"/1/items", `{"barcode":"01","price":2}`, 400, "invalid_request"},
		{"/1/items", `{"barcode":"01"}{}`, 400, "invalid_request"},
		{"/1/items", `{"barcode":"01"}`, 500, "internal_server_error"},
	} {
		w := post(h, tc.path, tc.body)
		if w.Code != tc.status || strings.TrimSpace(w.Body.String()) != `{"error":"`+tc.code+`"}` {
			t.Fatal(tc, w.Code, w.Body)
		}
	}
}

func TestSalePostgres(t *testing.T) {
	dsn := os.Getenv("TEST_DATABASE_URL")
	if dsn == "" {
		t.Skip("set TEST_DATABASE_URL")
	}
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	cfg, err := pgxpool.ParseConfig(dsn)
	if err != nil {
		t.Fatal(err)
	}
	// Apply the isolated search path to every connection, including concurrent scans.
	schema := fmt.Sprintf("sales_test_%d", time.Now().UnixNano())
	cfg.ConnConfig.RuntimeParams["search_path"] = schema
	cfg.MaxConns = 4
	pool, err := pgxpool.NewWithConfig(ctx, cfg)
	if err != nil {
		t.Fatal(err)
	}
	defer pool.Close()
	exec := func(q string, args ...any) {
		t.Helper()
		if _, err := pool.Exec(ctx, q, args...); err != nil {
			t.Fatal(err)
		}
	}
	exec("CREATE SCHEMA " + schema)
	defer exec("DROP SCHEMA " + schema + " CASCADE")
	files, err := filepath.Glob("../../migrations/*.up.sql")
	if err != nil {
		t.Fatal(err)
	}
	apply := func(path string) {
		data, err := os.ReadFile(path)
		if err != nil {
			t.Fatal(err)
		}
		exec(string(data))
	}
	for _, file := range files {
		apply(file)
	}
	h := New(product.NewStore(pool), sale.NewStore(pool), slog.Default())
	check := func(w *httptest.ResponseRecorder, status int, code string) {
		t.Helper()
		if w.Code != status || (code != "" && strings.TrimSpace(w.Body.String()) != `{"error":"`+code+`"}`) {
			t.Fatal(status, code, w.Code, w.Body)
		}
	}
	for _, body := range []string{`{"barcode":"001","name":"Milk","price":550}`, `{"barcode":"002","name":"Bread","price":300}`, `{"barcode":"003","name":"Max","price":9223372036854775807}`} {
		w := httptest.NewRecorder()
		h.ServeHTTP(w, httptest.NewRequest("POST", "/api/products", strings.NewReader(body)))
		check(w, 201, "")
	}
	var count int
	if err := pool.QueryRow(ctx, "SELECT count(*) FROM product_history WHERE operation='CREATE'").Scan(&count); err != nil || count != 3 {
		t.Fatal(count, err)
	}
	w := httptest.NewRecorder()
	h.ServeHTTP(w, httptest.NewRequest("GET", "/api/products/barcode/001", nil))
	check(w, 200, "")
	decode := func(w *httptest.ResponseRecorder, status int) sale.Sale {
		check(w, status, "")
		var s sale.Sale
		if err := json.Unmarshal(w.Body.Bytes(), &s); err != nil {
			t.Fatal(err)
		}
		return s
	}
	open := func() int64 {
		s := decode(post(h, "", ""), 201)
		if s.ID <= 0 || s.Status != "OPEN" || s.Items == nil || len(s.Items) != 0 || s.Total != 0 {
			t.Fatal(s)
		}
		return s.ID
	}
	scan := func(id int64, b string) *httptest.ResponseRecorder {
		return post(h, fmt.Sprintf("/%d/items", id), `{"barcode":"`+b+`"}`)
	}
	id := open()
	check(scan(999, "001"), 404, "sale_not_found")
	check(scan(id, "missing"), 404, "product_not_found")
	first := decode(scan(id, "001"), 200)
	if first.Total != 550 || len(first.Items) != 1 || first.Items[0].Quantity != 1 {
		t.Fatal(first)
	}
	exec("UPDATE products SET name='New',price=900,updated_at=now() WHERE barcode='001'")
	twice := decode(scan(id, "001"), 200)
	if twice.Total != 1100 || len(twice.Items) != 1 || twice.Items[0].Quantity != 2 {
		t.Fatal(twice)
	}
	both := decode(scan(id, "002"), 200)
	if both.ID != id || both.Total != 1400 || len(both.Items) != 2 || both.Items[0].Name != "Milk" || both.Items[0].Price != 550 || both.Items[0].Subtotal != 1100 || both.Items[1].Name != "Bread" {
		t.Fatal(both)
	}
	exec("UPDATE sales SET status='COMPLETED' WHERE id=$1", id)
	check(scan(id, "001"), 409, "sale_not_open")

	concurrent := open()
	responses := make(chan *httptest.ResponseRecorder, 2)
	start := make(chan struct{})
	for range 2 {
		go func() { <-start; responses <- scan(concurrent, "002") }()
	}
	close(start)
	a, b := decode(<-responses, 200), decode(<-responses, 200)
	if len(a.Items) != 1 || len(b.Items) != 1 || a.Items[0].ID != b.Items[0].ID || a.Total+b.Total != 900 || a.Items[0].Quantity+b.Items[0].Quantity != 3 {
		t.Fatal(a, b)
	}

	limit := open()
	if s := decode(scan(limit, "003"), 200); s.Total != math.MaxInt64 {
		t.Fatal(s)
	}
	check(scan(limit, "003"), 409, "sale_limit_exceeded")
	check(scan(limit, "002"), 409, "sale_limit_exceeded")
	verify := func(q int64) {
		var n, quantity int64
		err := pool.QueryRow(ctx, "SELECT count(*),sum(quantity) FROM sale_items WHERE sale_id=$1", limit).Scan(&n, &quantity)
		if err != nil || n != 1 || quantity != q {
			t.Fatal(n, quantity, err)
		}
	}
	verify(1)
	exec("UPDATE sale_items SET quantity=2147483647, price_at_sale=0 WHERE sale_id=$1", limit)
	check(scan(limit, "003"), 409, "sale_limit_exceeded")
	verify(math.MaxInt32)
	for i := len(files) - 1; i >= 0; i-- {
		apply(strings.Replace(files[i], ".up.sql", ".down.sql", 1))
	}
}
