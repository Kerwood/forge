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
	cfg.ACME.CloudflareAPIToken = ""
	// What ResolveCCMManifest finds at startup, without the network.
	cfg.Talos.CCMManifest = "https://raw.githubusercontent.com/siderolabs/talos-cloud-controller-manager/v1.14.0/docs/deploy/cloud-controller-manager.yml"
	return cfg
}

// testVersions are the Kubernetes versions the create form offers in tests.
var testVersions = []string{"v1.35.11", "v1.36.7", "v1.37.3"}
