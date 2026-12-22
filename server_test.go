package main

import (
	"context"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"sync/atomic"
	"testing"
	"time"
)

func fakePrometheus(t *testing.T, hits *atomic.Int64) *Prometheus {
	t.Helper()
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		hits.Add(1)
		w.Header().Set("Content-Type", "application/json")
		_, _ = io.WriteString(w, `{"status":"success","data":{"resultType":"vector","result":[]}}`)
	}))
	t.Cleanup(srv.Close)
	prom, err := NewPrometheus(srv.URL)
	if err != nil {
		t.Fatal(err)
	}
	return prom
}

func testConfig() *Config {
	return &Config{
		PrometheusURL: "http://prometheus.example:9090",
		Hosts: []HostConfig{
			{IP: "192.0.2.10", Role: "主站"},
			{IP: "192.0.2.11", Role: "备份"},
		},
		ProbeLocations: []string{"site-a", "site-b"},
		DomainOrder:    []string{"www"},
		DomainSuffixes: []string{".example.com"},
		ContainerHosts: []ContainerHost{
			{Host: "host-a", Label: "主机 A"},
			{Host: "host-b", Label: "主机 B"},
		},
	}
}

func TestSnapshotServedFromCache(t *testing.T) {
	var hits atomic.Int64
	application, err := newApp(fakePrometheus(t, &hits), testConfig(), time.Second)
	if err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	if err := application.refreshSnapshot(ctx); err != nil {
		t.Fatalf("refreshSnapshot: %v", err)
	}
	afterRefresh := hits.Load()
	if afterRefresh == 0 {
		t.Fatal("expected refreshSnapshot to query Prometheus")
	}

	handler := application.handler()
	for i := 0; i < 3; i++ {
		rec := httptest.NewRecorder()
		handler.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/api/snapshot", nil))
		if rec.Code != http.StatusOK {
			t.Fatalf("GET /api/snapshot = %d, want 200: %s", rec.Code, rec.Body.String())
		}
		var snapshot Snapshot
		if err := json.Unmarshal(rec.Body.Bytes(), &snapshot); err != nil {
			t.Fatalf("decode snapshot: %v", err)
		}
		if snapshot.GeneratedAt == "" || snapshot.RefreshMS != 1000 {
			t.Fatalf("unexpected snapshot metadata: generated_at=%q refresh_ms=%d", snapshot.GeneratedAt, snapshot.RefreshMS)
		}
		if got := hits.Load(); got != afterRefresh {
			t.Fatalf("handler queried Prometheus: hits %d -> %d", afterRefresh, got)
		}
	}
}

func TestSnapshotBeforeInitialCache(t *testing.T) {
	var hits atomic.Int64
	application, err := newApp(fakePrometheus(t, &hits), testConfig(), time.Second)
	if err != nil {
		t.Fatal(err)
	}
	rec := httptest.NewRecorder()
	application.handler().ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/api/snapshot", nil))
	if rec.Code != http.StatusServiceUnavailable {
		t.Fatalf("GET /api/snapshot = %d, want 503", rec.Code)
	}
	if got := hits.Load(); got != 0 {
		t.Fatalf("handler queried Prometheus before cache was ready: hits=%d", got)
	}
}

func TestRefreshFailureKeepsCachedSnapshot(t *testing.T) {
	var fail atomic.Bool
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if fail.Load() {
			http.Error(w, "Prometheus unavailable", http.StatusInternalServerError)
			return
		}
		w.Header().Set("Content-Type", "application/json")
		_, _ = io.WriteString(w, `{"status":"success","data":{"resultType":"vector","result":[]}}`)
	}))
	t.Cleanup(srv.Close)
	prom, err := NewPrometheus(srv.URL)
	if err != nil {
		t.Fatal(err)
	}
	application, err := newApp(prom, testConfig(), time.Second)
	if err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	if err := application.refreshSnapshot(ctx); err != nil {
		t.Fatalf("initial refreshSnapshot: %v", err)
	}
	application.mu.RLock()
	before := application.snapshot
	application.mu.RUnlock()

	fail.Store(true)
	if err := application.refreshSnapshot(ctx); err == nil {
		t.Fatal("refreshSnapshot succeeded while Prometheus was failing")
	}
	rec := httptest.NewRecorder()
	application.handler().ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/api/snapshot", nil))
	if rec.Code != http.StatusOK {
		t.Fatalf("GET /api/snapshot = %d, want 200 from last cached snapshot", rec.Code)
	}
	application.mu.RLock()
	after := application.snapshot
	application.mu.RUnlock()
	if after != before {
		t.Fatal("failed refresh replaced the cached snapshot")
	}
}
