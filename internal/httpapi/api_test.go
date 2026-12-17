package httpapi

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"log/slog"
	"net/http/httptest"
	"strings"
	"testing"

	"example.com/pos/internal/product"
)

type fakeStore struct {
	find   func(context.Context, string) (product.Product, error)
	create func(context.Context, string, string, int64) (product.Product, error)
}

func (f fakeStore) Create(ctx context.Context, b, n string, p int64) (product.Product, error) {
	return f.create(ctx, b, n, p)
}

func (f fakeStore) ByBarcode(ctx context.Context, barcode string) (product.Product, error) {
	return f.find(ctx, barcode)
}

func TestLookup(t *testing.T) {
	for _, tc := range []struct {
		name   string
		err    error
		status int
		body   string
	}{
		{"found", nil, 200, `{"id":1,"barcode":"00123","name":"Milk","price":500}`},
		{"missing", product.ErrNotFound, 404, `{"error":"product_not_found"}`},
		{"database failure", errors.New("private database details"), 500, `{"error":"internal_server_error"}`},
	} {
		t.Run(tc.name, func(t *testing.T) {
			finder := fakeStore{find: func(ctx context.Context, barcode string) (product.Product, error) {
				if barcode != "00123" {
					t.Fatalf("barcode = %q", barcode)
				}
				if _, ok := ctx.Deadline(); !ok {
					t.Fatal("missing database timeout")
				}
				return product.Product{ID: 1, Barcode: barcode, Name: "Milk", Price: 500}, tc.err
			}}
			h := New(finder, nil, slog.New(slog.NewTextHandler(io.Discard, nil)))
			w := httptest.NewRecorder()
			h.ServeHTTP(w, httptest.NewRequest("GET", "/api/products/barcode/00123", nil))
			if w.Code != tc.status {
				t.Fatalf("status = %d, want %d", w.Code, tc.status)
			}
			if w.Header().Get("Content-Type") != "application/json" {
				t.Fatal("expected JSON content type")
			}
			var got, want any
			if err := json.Unmarshal(w.Body.Bytes(), &got); err != nil {
				t.Fatal(err)
			}
			if err := json.Unmarshal([]byte(tc.body), &want); err != nil {
				t.Fatal(err)
			}
			gotJSON, _ := json.Marshal(got)
			wantJSON, _ := json.Marshal(want)
			if string(gotJSON) != string(wantJSON) {
				t.Fatalf("body = %s, want %s", gotJSON, wantJSON)
			}
		})
	}
}

func TestWrongMethod(t *testing.T) {
	h := New(fakeStore{find: func(context.Context, string) (product.Product, error) {
		t.Fatal("wrong method must not query database")
		return product.Product{}, nil
	}}, nil, slog.Default())
	w := httptest.NewRecorder()
	h.ServeHTTP(w, httptest.NewRequest("POST", "/api/products/barcode/00123", nil))
	if w.Code != 405 {
		t.Fatalf("status = %d, want 405", w.Code)
	}
}

func TestCreate(t *testing.T) {
	const valid = `{"barcode":"001","name":"Milk","price":0}`
	const invalid = `{"error":"invalid_product"}`
	for _, tc := range []struct {
		name, body string
		err        error
		status     int
		want       string
	}{
		{"created", valid, nil, 201, `{"id":7,"barcode":"001","name":"Milk","price":0}`},
		{"duplicate", valid, product.ErrBarcodeExists, 409, `{"error":"barcode_already_exists"}`},
		{"failure", valid, errors.New("private SQL details"), 500, `{"error":"internal_server_error"}`},
		{"missing barcode", `{"name":"Milk","price":5}`, nil, 400, invalid},
		{"missing name", `{"barcode":"001","price":5}`, nil, 400, invalid},
		{"missing price", `{"barcode":"001","name":"Milk"}`, nil, 400, invalid},
		{"negative", `{"barcode":"001","name":"Milk","price":-1}`, nil, 400, invalid},
		{"fraction", `{"barcode":"001","name":"Milk","price":1.5}`, nil, 400, invalid},
		{"numeric barcode", `{"barcode":1,"name":"Milk","price":1}`, nil, 400, invalid},
		{"malformed", "{", nil, 400, invalid},
		{"trailing", valid + "{}", nil, 400, invalid},
	} {
		t.Run(tc.name, func(t *testing.T) {
			store := fakeStore{create: func(ctx context.Context, b, n string, p int64) (product.Product, error) {
				if tc.status == 400 || b != "001" || n != "Milk" || p != 0 {
					t.Fatalf("unexpected insert %q %q %d", b, n, p)
				}
				return product.Product{ID: 7, Barcode: b, Name: n, Price: p}, tc.err
			}}
			w := httptest.NewRecorder()
			New(store, nil, slog.New(slog.NewTextHandler(io.Discard, nil))).ServeHTTP(w, httptest.NewRequest("POST", "/api/products", strings.NewReader(tc.body)))
			if w.Code != tc.status || strings.TrimSpace(w.Body.String()) != tc.want || w.Header().Get("Content-Type") != "application/json" {
				t.Fatalf("got %d %s", w.Code, w.Body.String())
			}
		})
	}
}
