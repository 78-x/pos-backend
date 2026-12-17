package httpapi

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"log/slog"
	"net/http"
	"strconv"
	"strings"
	"time"

	"example.com/pos/internal/product"
	"example.com/pos/internal/sale"
)

type SaleStore interface {
	Create(context.Context) (sale.Sale, error)
	Add(context.Context, int64, string) (sale.Sale, error)
}

func registerSales(mux *http.ServeMux, store SaleStore, logger *slog.Logger) {
	mux.HandleFunc("POST /api/sales", func(w http.ResponseWriter, r *http.Request) {
		// Accept no body or an empty JSON object.
		dec := json.NewDecoder(r.Body)
		dec.DisallowUnknownFields()
		var body *struct{}
		if err := dec.Decode(&body); err != io.EOF && (err != nil || body == nil || dec.Decode(new(json.RawMessage)) != io.EOF) {
			writeJSON(w, 400, map[string]string{"error": "invalid_request"})
			return
		}
		ctx, cancel := context.WithTimeout(r.Context(), 3*time.Second)
		defer cancel()
		result, err := store.Create(ctx)
		if err != nil {
			saleError(w, logger, err)
			return
		}
		writeJSON(w, http.StatusCreated, result)
	})
	mux.HandleFunc("POST /api/sales/{saleID}/items", func(w http.ResponseWriter, r *http.Request) {
		id, err := strconv.ParseUint(r.PathValue("saleID"), 10, 63)
		if err != nil || id == 0 {
			writeJSON(w, 400, map[string]string{"error": "invalid_sale_id"})
			return
		}
		var input struct {
			Barcode string `json:"barcode"`
		}
		dec := json.NewDecoder(r.Body)
		dec.DisallowUnknownFields()
		if dec.Decode(&input) != nil || dec.Decode(new(json.RawMessage)) != io.EOF || strings.TrimSpace(input.Barcode) == "" || strings.ContainsRune(input.Barcode, 0) {
			writeJSON(w, 400, map[string]string{"error": "invalid_request"})
			return
		}
		ctx, cancel := context.WithTimeout(r.Context(), 3*time.Second)
		defer cancel()
		result, err := store.Add(ctx, int64(id), input.Barcode)
		if err != nil {
			saleError(w, logger, err)
			return
		}
		writeJSON(w, http.StatusOK, result)
	})
}

func saleError(w http.ResponseWriter, logger *slog.Logger, err error) {
	status, code := 500, "internal_server_error"
	switch {
	case errors.Is(err, sale.ErrNotFound):
		status, code = 404, "sale_not_found"
	case errors.Is(err, product.ErrNotFound):
		status, code = 404, "product_not_found"
	case errors.Is(err, sale.ErrNotOpen):
		status, code = 409, "sale_not_open"
	case errors.Is(err, sale.ErrLimit):
		status, code = 409, "sale_limit_exceeded"
	default:
		logger.Error("sale request failed", "error", err)
	}
	writeJSON(w, status, map[string]string{"error": code})
}
