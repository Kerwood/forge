package kube

import (
	"testing"

	"github.com/kerwood/forge/internal/config"
)

// testConfig is config.example.yaml with the homelab-1 network, without
// secrets from the environment. The golden files in testdata are rendered
// from it.
func testConfig(t *testing.T) config.Config {
	t.Helper()
	// The example's Cloudflare solver and NetBird need their tokens.
	t.Setenv("ACME_DNS01_API_TOKEN", "token")
	t.Setenv("NETBIRD_API_KEY", "nbp_key")
	cfg, err := config.Load("../../config.example.yaml")
	if err != nil {
		t.Fatal(err)
	}
	cfg.NetBird.APIKey = ""
	// The homelab-1 network the golden files in testdata come from, which
	// are known to work. The example uses other addresses.
	cfg.Network.NodeNetwork = "10.5.30.0/24"
	cfg.Network.Gateway = "10.5.30.1"
	cfg.Network.VLAN = 30
	cfg.Network.DNSServers = []string{"10.5.10.53"}
	cfg.Network.LoadBalancerNetwork = "10.0.96.0/20"
	cfg.BGP.Peers = []config.Peer{{Name: "router", Address: "10.5.30.1", ASN: 64512}}
	// HTTP only: the TLS tests set a solver and credentials.
	cfg.ACME.DNS01 = nil
	cfg.ACME.Credentials = nil
	// What ResolveCCMManifest finds at startup, without the network.
	cfg.Talos.CCMManifest = "https://raw.githubusercontent.com/siderolabs/talos-cloud-controller-manager/v1.14.0/docs/deploy/cloud-controller-manager.yml"
	return cfg
}

// testVersions are the Kubernetes versions the create form offers in tests.
var testVersions = []string{"v1.35.11", "v1.36.7", "v1.37.3"}
