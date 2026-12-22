package main

import (
	"context"
	"embed"
	"encoding/json"
	"io/fs"
	"log"
	"net/http"
	"sync"
	"time"
)

//go:embed web
var webAssets embed.FS

type app struct {
	prom    *Prometheus
	cfg     *Config
	refresh time.Duration
	files   http.Handler

	mu       sync.RWMutex
	snapshot *Snapshot
}

func newApp(prom *Prometheus, cfg *Config, refresh time.Duration) (*app, error) {
	sub, err := fs.Sub(webAssets, "web")
	if err != nil {
		return nil, err
	}
	return &app{
		prom:    prom,
		cfg:     cfg,
		refresh: refresh,
		files:   http.FileServer(http.FS(sub)),
	}, nil
}

func (a *app) handler() http.Handler {
	mux := http.NewServeMux()
	mux.HandleFunc("/healthz", func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodGet && r.Method != http.MethodHead {
			w.Header().Set("Allow", "GET, HEAD")
			writeJSON(w, http.StatusMethodNotAllowed, map[string]string{"error": "method not allowed"})
			return
		}
		writeJSON(w, http.StatusOK, map[string]bool{"ok": true})
	})
	mux.HandleFunc("/api/snapshot", a.handleSnapshot)
	mux.Handle("/", http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Cache-Control", "no-store")
		a.files.ServeHTTP(w, r)
	}))
	return withHeaders(mux)
}

func withHeaders(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("X-Content-Type-Options", "nosniff")
		w.Header().Set("Referrer-Policy", "same-origin")
		next.ServeHTTP(w, r)
	})
}

func (a *app) handleSnapshot(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodGet {
		w.Header().Set("Allow", "GET")
		writeJSON(w, http.StatusMethodNotAllowed, map[string]string{"error": "method not allowed"})
		return
	}
	a.mu.RLock()
	snapshot := a.snapshot
	a.mu.RUnlock()
	if snapshot == nil {
		writeJSON(w, http.StatusServiceUnavailable, map[string]string{"error": "snapshot not ready"})
		return
	}
	writeJSON(w, http.StatusOK, snapshot)
}

// refreshSnapshot fetches one snapshot from Prometheus and replaces the cache.
func (a *app) refreshSnapshot(ctx context.Context) error {
	ctx, cancel := context.WithTimeout(ctx, 30*time.Second)
	defer cancel()
	snapshot, err := collectSnapshot(ctx, a.prom, a.cfg, a.refresh)
	if err != nil {
		return err
	}
	a.mu.Lock()
	a.snapshot = snapshot
	a.mu.Unlock()
	return nil
}

// runCache refreshes the in-memory snapshot at the configured interval until ctx is canceled.
func (a *app) runCache(ctx context.Context) {
	timer := time.NewTimer(a.refresh)
	defer timer.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-timer.C:
			if err := a.refreshSnapshot(ctx); err != nil {
				log.Printf("refresh snapshot: %v", err)
			}
			timer.Reset(a.refresh)
		}
	}
}

func writeJSON(w http.ResponseWriter, status int, value any) {
	w.Header().Set("Content-Type", "application/json; charset=utf-8")
	w.Header().Set("Cache-Control", "no-store")
	w.WriteHeader(status)
	enc := json.NewEncoder(w)
	enc.SetEscapeHTML(false)
	_ = enc.Encode(value)
}
