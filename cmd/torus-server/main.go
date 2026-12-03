// Command torus-server serves the torus results API, pages and install.sh.
//
// It runs two listeners: the public one, and an operator-only admin one
// that defaults to loopback.
package main

import (
	"context"
	"errors"
	"flag"
	"fmt"
	"log/slog"
	"net"
	"net/http"
	"os"
	"os/signal"
	"syscall"
	"time"

	"github.com/HyperbolicLabs/torus/internal/server/admin"
	"github.com/HyperbolicLabs/torus/internal/server/httpx"
	"github.com/HyperbolicLabs/torus/internal/server/public"
	"github.com/HyperbolicLabs/torus/internal/store"
)

// version is set at build time with -ldflags "-X main.version=...".
var version = "dev"

func main() {
	log := slog.New(slog.NewJSONHandler(os.Stderr, nil)).With("version", version)
	if err := run(log, os.Args[1:]); err != nil {
		log.Error("torus-server", "err", err)
		os.Exit(1)
	}
}

func env(name, def string) string {
	if v, ok := os.LookupEnv(name); ok {
		return v
	}
	return def
}

func run(log *slog.Logger, args []string) error {
	fs := flag.NewFlagSet("torus-server", flag.ContinueOnError)
	publicAddr := fs.String("public-addr", env("TORUS_PUBLIC_ADDR", ":8080"), "public listen address (TORUS_PUBLIC_ADDR)")
	adminAddr := fs.String("admin-addr", env("TORUS_ADMIN_ADDR", "127.0.0.1:9090"), "admin listen address (TORUS_ADMIN_ADDR)")
	adminToken := fs.String("admin-token", env("TORUS_ADMIN_TOKEN", ""), "bearer token for the admin listener; required if it is not on loopback (TORUS_ADMIN_TOKEN)")
	dbURL := fs.String("database-url", env("TORUS_DATABASE_URL", ""), "PostgreSQL URL (TORUS_DATABASE_URL, required)")
	signupURL := fs.String("signup-url", env("TORUS_SIGNUP_URL", ""), "where the landing page's \"see every result\" button points (TORUS_SIGNUP_URL); empty shows \"accounts coming soon\"")
	baseURL := fs.String("base-url", env("TORUS_BASE_URL", ""), "public base URL for result links, e.g. https://torus.hyperbolic.ai (TORUS_BASE_URL)")
	pepper := fs.String("pepper", env("TORUS_PEPPER", ""), "root key for published digests (TORUS_PEPPER, required, secret)")
	if err := fs.Parse(args); err != nil {
		return err
	}
	if *dbURL == "" {
		return errors.New("--database-url (TORUS_DATABASE_URL) is required")
	}
	if *pepper == "" {
		return errors.New("--pepper (TORUS_PEPPER) is required")
	}
	if !isLoopback(*adminAddr) && *adminToken == "" {
		return fmt.Errorf("admin address %q is not loopback; set --admin-token (TORUS_ADMIN_TOKEN)", *adminAddr)
	}

	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()

	st, err := store.OpenPostgres(ctx, *dbURL)
	if err != nil {
		return fmt.Errorf("database: %w", err)
	}
	defer st.Close()

	servers := []*http.Server{
		newServer(*publicAddr, httpx.Log(log, public.New(st, public.Config{
			BaseURL: *baseURL, SignupURL: *signupURL, Pepper: []byte(*pepper), Logger: log,
		}))),
		newServer(*adminAddr, httpx.Log(log.With("listener", "admin"), admin.New(st, admin.Config{
			Token: *adminToken, Logger: log,
		}))),
	}
	errc := make(chan error, len(servers))
	for _, s := range servers {
		log.Info("listening", "addr", s.Addr)
		go func() { errc <- s.ListenAndServe() }()
	}
	select {
	case err = <-errc: // a listener failed to start or died
	case <-ctx.Done():
		log.Info("shutting down")
	}
	shutdownCtx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
	defer cancel()
	for _, s := range servers {
		s.Shutdown(shutdownCtx)
	}
	if errors.Is(err, http.ErrServerClosed) {
		err = nil
	}
	return err
}

func newServer(addr string, h http.Handler) *http.Server {
	return &http.Server{
		Addr:              addr,
		Handler:           h,
		ReadHeaderTimeout: 10 * time.Second,
		ReadTimeout:       60 * time.Second,
		WriteTimeout:      60 * time.Second,
		IdleTimeout:       120 * time.Second,
	}
}

// isLoopback reports whether addr binds only to loopback. An empty host
// binds every interface.
func isLoopback(addr string) bool {
	host, _, err := net.SplitHostPort(addr)
	if err != nil {
		return false
	}
	if host == "localhost" {
		return true
	}
	ip := net.ParseIP(host)
	return ip != nil && ip.IsLoopback()
}
