package main

import (
	"bytes"
	"fmt"
	"os"
	"strings"

	"gopkg.in/yaml.v3"
)

// HostConfig maps one monitored node instance IP to its display role.
type HostConfig struct {
	IP   string `yaml:"ip"`
	Role string `yaml:"role"`
}

// ContainerHost maps a cAdvisor host label to its dashboard label.
type ContainerHost struct {
	Host  string `yaml:"host"`
	Label string `yaml:"label"`
}

// Config holds deployment-specific values. The real file is mounted into the
// container and is intentionally not part of the repository.
type Config struct {
	PrometheusURL  string          `yaml:"prometheus_url"`
	Hosts          []HostConfig    `yaml:"hosts"`
	ProbeLocations []string        `yaml:"probe_locations"`
	DomainOrder    []string        `yaml:"domain_order"`
	DomainSuffixes []string        `yaml:"domain_suffixes"`
	ContainerHosts []ContainerHost `yaml:"container_hosts"`
}

func loadConfig(path string) (*Config, error) {
	raw, err := os.ReadFile(path)
	if err != nil {
		return nil, err
	}
	decoder := yaml.NewDecoder(bytes.NewReader(raw))
	decoder.KnownFields(true)
	var cfg Config
	if err := decoder.Decode(&cfg); err != nil {
		return nil, fmt.Errorf("parse %s: %w", path, err)
	}
	if strings.TrimSpace(cfg.PrometheusURL) == "" {
		return nil, fmt.Errorf("%s: prometheus_url is required", path)
	}
	for i := range cfg.Hosts {
		if strings.TrimSpace(cfg.Hosts[i].IP) == "" {
			return nil, fmt.Errorf("%s: hosts[%d].ip is required", path, i)
		}
	}
	for i := range cfg.ContainerHosts {
		if strings.TrimSpace(cfg.ContainerHosts[i].Host) == "" {
			return nil, fmt.Errorf("%s: container_hosts[%d].host is required", path, i)
		}
		if cfg.ContainerHosts[i].Label == "" {
			cfg.ContainerHosts[i].Label = cfg.ContainerHosts[i].Host
		}
	}
	return &cfg, nil
}
