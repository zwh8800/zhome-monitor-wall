package main

import (
	"context"
	"errors"
	"flag"
	"log"
	"net/http"
	"os"
	"os/signal"
	"syscall"
	"time"
)

func envOr(key, fallback string) string {
	if value := os.Getenv(key); value != "" {
		return value
	}
	return fallback
}

func envDuration(key string, fallback time.Duration) time.Duration {
	value := os.Getenv(key)
	if value == "" {
		return fallback
	}
	d, err := time.ParseDuration(value)
	if err != nil {
		log.Fatalf("invalid %s=%q: %v", key, value, err)
	}
	return d
}

func main() {
	log.SetPrefix("zhome-monitor-wall: ")
	log.SetFlags(log.LstdFlags)

	addr := flag.String("addr", envOr("MONITOR_WALL_ADDR", ":8787"), "HTTP 监听地址")
	configPath := flag.String("config", envOr("MONITOR_WALL_CONFIG", "/etc/zhome-monitor-wall/config.yaml"), "配置文件路径")
	refresh := flag.Duration("refresh", envDuration("MONITOR_WALL_REFRESH", 15*time.Second), "后台缓存刷新与前端轮询间隔")
	flag.Parse()

	if *refresh < time.Second {
		log.Fatalf("refresh interval must be >= 1s, got %s", *refresh)
	}
	cfg, err := loadConfig(*configPath)
	if err != nil {
		log.Fatalf("load config: %v", err)
	}
	prom, err := NewPrometheus(cfg.PrometheusURL)
	if err != nil {
		log.Fatalf("configure Prometheus: %v", err)
	}
	application, err := newApp(prom, cfg, *refresh)
	if err != nil {
		log.Fatalf("embed web assets: %v", err)
	}

	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()

	if err := application.refreshSnapshot(ctx); err != nil {
		log.Printf("initial snapshot: %v (will retry every %s)", err, *refresh)
	}
	go application.runCache(ctx)

	srv := &http.Server{
		Addr:              *addr,
		Handler:           application.handler(),
		ReadHeaderTimeout: 5 * time.Second,
		ReadTimeout:       30 * time.Second,
		WriteTimeout:      45 * time.Second,
		IdleTimeout:       60 * time.Second,
	}

	serverErr := make(chan error, 1)
	go func() {
		log.Printf("listening on %s (prometheus=%s, refresh=%s)", *addr, prom.source, *refresh)
		serverErr <- srv.ListenAndServe()
	}()

	select {
	case err := <-serverErr:
		if !errors.Is(err, http.ErrServerClosed) {
			log.Fatalf("server: %v", err)
		}
	case <-ctx.Done():
		log.Printf("shutting down")
		shutdownCtx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
		defer cancel()
		if err := srv.Shutdown(shutdownCtx); err != nil {
			log.Printf("shutdown: %v", err)
		}
		if err := <-serverErr; err != nil && !errors.Is(err, http.ErrServerClosed) {
			log.Printf("server: %v", err)
		}
	}
}
