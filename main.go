// Suivi d'une cave à vin : une API JSON, une PWA embarquée et une base SQLite,
// dans un seul binaire statique.
package main

import (
	"context"
	"errors"
	"fmt"
	"log"
	"net"
	"net/http"
	"os"
	"os/signal"
	"path/filepath"
	"syscall"
	"time"
)

func main() {
	addr := env("ADDR", ":8080")
	if len(os.Args) > 1 && os.Args[1] == "healthcheck" {
		if err := healthcheck(addr); err != nil {
			fmt.Fprintln(os.Stderr, err)
			os.Exit(1)
		}
		return
	}
	if err := run(addr); err != nil {
		log.Fatal(err)
	}
}

func run(addr string) error {
	dir := env("DATA_DIR", "data")
	if err := os.MkdirAll(dir, 0o750); err != nil {
		return err
	}
	store, err := openStore(filepath.Join(dir, "cave.db"))
	if err != nil {
		return err
	}
	defer store.Close()

	api := &API{store: store, lookup: newLookup(os.Getenv("OPENFOODFACTS_CONTACT"))}
	api.lookup.openFoodFacts = env("OPENFOODFACTS", "on") != "off"
	api.lookup.wineAPIKey = os.Getenv("WINEAPI_KEY")
	srv := &http.Server{
		Addr:              addr,
		Handler:           newHandler(api),
		ReadHeaderTimeout: 10 * time.Second,
		IdleTimeout:       2 * time.Minute,
	}

	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()
	failed := make(chan error, 1)
	go func() { failed <- srv.ListenAndServe() }()
	log.Printf("à l'écoute sur %s, données dans %s", addr, dir)

	select {
	case err := <-failed:
		return err
	case <-ctx.Done():
	}
	shutdown, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	if err := srv.Shutdown(shutdown); err != nil && !errors.Is(err, context.DeadlineExceeded) {
		return err
	}
	return nil
}

func newHandler(api *API) http.Handler {
	mux := http.NewServeMux()
	api.routes(mux)
	mux.Handle("GET /", staticHandler())

	// L'application n'a pas de mot de passe : on refuse au moins qu'un autre
	// site ouvert dans le navigateur puisse modifier la cave.
	csrf := http.NewCrossOriginProtection()
	return csrf.Handler(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		h := w.Header()
		h.Set("X-Content-Type-Options", "nosniff")
		h.Set("Referrer-Policy", "same-origin")
		h.Set("Content-Security-Policy", "default-src 'self'; script-src 'self' 'wasm-unsafe-eval'; "+
			"img-src 'self' blob:; object-src 'none'; base-uri 'none'; frame-ancestors 'none'")
		mux.ServeHTTP(w, r)
	}))
}

// healthcheck sert au HEALTHCHECK Docker : l'image scratch n'a ni curl ni wget.
func healthcheck(addr string) error {
	_, port, err := net.SplitHostPort(addr)
	if err != nil {
		return err
	}
	client := &http.Client{Timeout: 3 * time.Second}
	resp, err := client.Get("http://127.0.0.1:" + port + "/healthz")
	if err != nil {
		return err
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return fmt.Errorf("healthz : %s", resp.Status)
	}
	return nil
}

func env(key, fallback string) string {
	if v := os.Getenv(key); v != "" {
		return v
	}
	return fallback
}
