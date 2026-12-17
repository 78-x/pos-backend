package main

import (
	"context"
	"errors"
	"log/slog"
	"net/http"
	"os"
	"os/signal"
	"time"

	"example.com/pos/internal/httpapi"
	"example.com/pos/internal/product"
	"example.com/pos/internal/sale"
	"github.com/jackc/pgx/v5/pgxpool"
)

func main() {
	// Starting. If run sends error, send it in the log. Closing programm with error code "1"
	if err := run(); err != nil {
		slog.Error("API stopped", "error", err)
		os.Exit(1)
	}
}

func run() error {
	// Read the PostgreSQL connection string from the environment.
	// If DATABASE_URL is not set, stop startup and return an error.
	dsn := os.Getenv("DATABASE_URL")
	if dsn == "" {
		return errors.New("DATABASE_URL must be set")
	}
	// Create the main application context.
	// It will be cancelled when the program receives Ctrl+C.
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt)
	defer stop()

	// Give the startup process a maximum of 5 seconds.
	startup, cancel := context.WithTimeout(ctx, 5*time.Second)
	defer cancel()

	// Create a PostgreSQL connection pool using DATABASE_URL.
	// If pool creation fails, return the error to main.

	pool, err := pgxpool.New(startup, dsn)
	if err != nil {
		return err
	}
	defer pool.Close()
	// Pool creation is lazy; Ping verifies that PostgreSQL is reachable now.
	if err := pool.Ping(startup); err != nil {
		return err
	}
	// Get HTTP_ADDR from environment.
	// If it is not set, use localhost:8080.

	addr := os.Getenv("HTTP_ADDR")
	if addr == "" {
		addr = "127.0.0.1:8080"
	}

	server := &http.Server{
		Addr:    addr,
		Handler: httpapi.New(product.NewStore(pool), sale.NewStore(pool), slog.Default()),

		ReadHeaderTimeout: 5 * time.Second,
		ReadTimeout:       10 * time.Second,
		WriteTimeout:      10 * time.Second,
		IdleTimeout:       60 * time.Second,
	}

	// Create a channel for receiving a server error.
	result := make(chan error, 1)

	// Start the HTTP server in a separate goroutine,
	// so ListenAndServe can keep waiting for incoming requests
	// without blocking the rest of run().
	go func() {
		result <- server.ListenAndServe()
	}()

	// Log that the API is starting and show its address.
	slog.Info("starting API", "address", addr)

	// Wait for either:
	// 1. the HTTP server to stop with an error;
	// 2. the application context to be cancelled, for example by Ctrl+C.
	select {
	case err := <-result:
		return err

	case <-ctx.Done():
		// Give the server up to 5 seconds to shut down gracefully.
		shutdown, cancel := context.WithTimeout(
			context.Background(),
			5*time.Second,
		)
		defer cancel()

		// Stop accepting new requests and let active requests finish.
		if err := server.Shutdown(shutdown); err != nil {
			// If graceful shutdown fails, force the server to close.
			_ = server.Close()
			return err
		}

		// The server stopped successfully.
		return nil
	}
}
