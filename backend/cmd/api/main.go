// Command api is the entry point for the Nexpulse HTTP API.
//
// It loads its configuration, opens a Postgres connection pool, starts the
// background checker and the HTTP server, and shuts down cleanly when the
// process receives SIGINT (Ctrl+C) or SIGTERM.
package main

import (
	"context"
	"errors"
	"fmt"
	"log"
	"net/http"
	"os"
	"os/signal"
	"strconv"
	"syscall"
	"time"

	"github.com/jackc/pgx/v5/pgxpool"
	"github.com/joho/godotenv"

	"github.com/JohnMHoyt24/nexpulse/backend/internal/checker"
	"github.com/JohnMHoyt24/nexpulse/backend/internal/db"
	"github.com/JohnMHoyt24/nexpulse/backend/internal/server"
)

func main() {
	// Load local configuration if present. The error is ignored on purpose so
	// the app still starts when that file doesn't exist.
	_ = godotenv.Load()

	dbURL := os.Getenv("DATABASE_URL")
	if dbURL == "" {
		log.Fatal("DATABASE_URL is not set")
	}

	port := os.Getenv("PORT")
	if port == "" {
		port = "8080"
	}

	serverCfg, err := loadServerConfig()
	if err != nil {
		log.Fatal(err)
	}

	// ctx is cancelled when the process receives SIGINT or SIGTERM. Everything
	// below waits on it to know when to start shutting down.
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()

	// pgxpool.New only parses the config and sets up the pool; it does not
	// open a connection yet, so a bad host or password won't fail here.
	pool, err := pgxpool.New(ctx, dbURL)
	if err != nil {
		log.Fatalf("unable to connect to database: %v", err)
	}
	defer pool.Close()

	// Ping forces a real connection so we fail fast at startup if the database
	// is unreachable, instead of on the first request.
	pingCtx, cancelPing := context.WithTimeout(ctx, 10*time.Second)
	defer cancelPing()
	if err := pool.Ping(pingCtx); err != nil {
		log.Fatalf("unable to ping database: %v", err)
	}

	log.Println("connected to database")

	queries := db.New(pool)

	// The checker runs until ctx is cancelled. checkerDone lets shutdown wait
	// for in-flight checks before the pool is closed underneath them.
	checks := checker.New(queries, checker.NewSafeClient())
	checkerDone := make(chan struct{})
	go func() {
		defer close(checkerDone)
		checks.Run(ctx)
	}()

	// The timeouts stop slow or stalled clients from holding connections open
	// forever (ReadHeaderTimeout in particular guards against Slowloris).
	srv := &http.Server{
		Addr:              ":" + port,
		Handler:           server.New(pool, queries, serverCfg),
		ReadHeaderTimeout: 5 * time.Second,
		ReadTimeout:       10 * time.Second,
		WriteTimeout:      10 * time.Second,
		IdleTimeout:       60 * time.Second,
	}

	// Run the server in its own goroutine so main can block on the shutdown
	// signal. ErrServerClosed is the expected result of calling Shutdown, so
	// it is not treated as a failure.
	go func() {
		log.Printf("Nexpulse API listening on %s", srv.Addr)
		if err := srv.ListenAndServe(); err != nil && !errors.Is(err, http.ErrServerClosed) {
			log.Fatalf("server error: %v", err)
		}
	}()

	// Block until a shutdown signal arrives.
	<-ctx.Done()
	log.Println("shutting down...")

	// Give in-flight requests up to 10 seconds to finish. A fresh context is
	// used because ctx has already been cancelled.
	shutdownCtx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()

	if err := srv.Shutdown(shutdownCtx); err != nil {
		log.Printf("server shutdown error: %v", err)
	}

	log.Println("server stopped")

	// ctx is already cancelled, so in-flight checks are being abandoned; this
	// only waits for them to return.
	<-checkerDone
	log.Println("checker stopped")
}

// defaultMaxMonitorsPerUser applies when MAX_MONITORS_PER_USER is unset.
const defaultMaxMonitorsPerUser = 20

// loadServerConfig reads the API's optional settings from the environment.
// Both defaults are the safe choice for a public deployment.
func loadServerConfig() (server.Config, error) {
	cfg := server.Config{CookieSecure: true, MaxMonitorsPerUser: defaultMaxMonitorsPerUser}

	// SESSION_COOKIE_SECURE=false lets the session cookie work over plain
	// HTTP, for local development only.
	if raw := os.Getenv("SESSION_COOKIE_SECURE"); raw != "" {
		secure, err := strconv.ParseBool(raw)
		if err != nil {
			return server.Config{}, fmt.Errorf("SESSION_COOKIE_SECURE must be true or false, got %q", raw)
		}
		cfg.CookieSecure = secure
	}

	if raw := os.Getenv("MAX_MONITORS_PER_USER"); raw != "" {
		limit, err := strconv.Atoi(raw)
		if err != nil || limit < 1 {
			return server.Config{}, fmt.Errorf("MAX_MONITORS_PER_USER must be a positive integer, got %q", raw)
		}
		cfg.MaxMonitorsPerUser = limit
	}
	return cfg, nil
}
