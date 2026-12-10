package kube

import (
	"testing"

	"github.com/kerwood/forge/internal/config"
)

// testConfig is the homelab in config.example.yaml, without secrets from the
// environment. The golden files in testdata are rendered from it.
func testConfig(t *testing.T) config.Config {
	t.Helper()
	cfg, err := config.Load("../../config.example.yaml")
	if err != nil {
		t.Fatal(err)
	}
	cfg.NetBird.APIKey = ""
	cfg.Gateway.CloudflareAPIToken = ""
	return cfg
}
