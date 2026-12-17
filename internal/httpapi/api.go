package httpapi

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"log/slog"
	"net/http"
	"strings"
	"time"

	"example.com/pos/internal/product"
)

type ProductStore interface {
	Create(context.Context, string, string, int64) (product.Product, error)
	ByBarcode(context.Context, string) (product.Product, error)
}

func New(store ProductStore, sales SaleStore, logger *slog.Logger) http.Handler {
	mux := http.NewServeMux()
	mux.HandleFunc("GET /api/products/barcode/{barcode}", func(w http.ResponseWriter, r *http.Request) {
		ctx, cancel := context.WithTimeout(r.Context(), 3*time.Second)
		defer cancel()
		p, err := store.ByBarcode(ctx, r.PathValue("barcode"))
		switch {
		case errors.Is(err, product.ErrNotFound):
			writeJSON(w, http.StatusNotFound, map[string]string{"error": "product_not_found"})
		case err != nil:
			logger.Error("product lookup failed", "error", err)
			writeJSON(w, http.StatusInternalServerError, map[string]string{"error": "internal_server_error"})
		default:
			writeJSON(w, http.StatusOK, p)
		}
	})
	mux.HandleFunc("POST /api/products", func(w http.ResponseWriter, r *http.Request) {
		var input struct {
			Barcode string `json:"barcode"`
			Name    string `json:"name"`
			Price   *int64 `json:"price"` // Distinguish zero from a missing or null price.
		}
		dec := json.NewDecoder(r.Body)
		if dec.Decode(&input) != nil || dec.Decode(new(json.RawMessage)) != io.EOF ||
			strings.TrimSpace(input.Barcode) == "" || strings.TrimSpace(input.Name) == "" ||
			strings.ContainsRune(input.Barcode, 0) || strings.ContainsRune(input.Name, 0) ||
			input.Price == nil || *input.Price < 0 {
			writeJSON(w, http.StatusBadRequest, map[string]string{"error": "invalid_product"})
			return
		}
		ctx, cancel := context.WithTimeout(r.Context(), 3*time.Second)
		defer cancel()
		p, err := store.Create(ctx, input.Barcode, input.Name, *input.Price)
		switch {
		case errors.Is(err, product.ErrBarcodeExists):
			writeJSON(w, http.StatusConflict, map[string]string{"error": "barcode_already_exists"})
		case err != nil:
			logger.Error("product creation failed", "error", err)
			writeJSON(w, http.StatusInternalServerError, map[string]string{"error": "internal_server_error"})
		default:
			writeJSON(w, http.StatusCreated, p)
		}
	})
	registerSales(mux, sales, logger)
	return mux
}

func writeJSON(w http.ResponseWriter, status int, value any) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(status)
	// These responses contain only strings and integers; encoding cannot fail.
	// A write failure means the client disconnected after headers were sent.
	_ = json.NewEncoder(w).Encode(value)
}
