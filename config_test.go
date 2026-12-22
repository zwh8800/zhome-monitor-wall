package main

import (
	"os"
	"path/filepath"
	"testing"
)

func TestLoadConfigYAML(t *testing.T) {
	cfg, err := loadConfig("config.example.yaml")
	if err != nil {
		t.Fatal(err)
	}
	if cfg.PrometheusURL != "http://prometheus:9090" || len(cfg.Hosts) != 2 || len(cfg.ContainerHosts) != 2 {
		t.Fatalf("unexpected config: %+v", cfg)
	}
	if cfg.Hosts[0].IP != "192.0.2.10" || cfg.Hosts[0].Role != "主站" {
		t.Fatalf("unexpected first host: %+v", cfg.Hosts[0])
	}
}

func TestLoadConfigRejectsUnknownField(t *testing.T) {
	path := filepath.Join(t.TempDir(), "config.yaml")
	if err := os.WriteFile(path, []byte("prometheus_url: http://prometheus:9090\nunknown_field: true\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	if _, err := loadConfig(path); err == nil {
		t.Fatal("expected unknown YAML field to be rejected")
	}
}
