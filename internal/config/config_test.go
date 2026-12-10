package config

import (
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"sigs.k8s.io/yaml"
)

func TestExampleIsValid(t *testing.T) {
	cfg, err := Load("../../config.example.yaml")
	if err != nil {
		t.Fatalf("config.example.yaml: %v", err)
	}
	v, ok := cfg.Kubernetes.Version("v1.37.3")
	if !ok || !strings.Contains(v.Warning, "Cilium") {
		t.Errorf("v1.37.3 should be offered with a Cilium warning, got %+v", v)
	}
	if cfg.Kubernetes.Versions[0].Version != "v1.36.7" {
		t.Errorf("the default should be v1.36.7, got %s", cfg.Kubernetes.Versions[0].Version)
	}
	if cfg.DNS.Zone != "k8s.tunnelr.net" || cfg.NetBird.ProxyDomain != "tunnelr.net" {
		t.Errorf("the zone and proxy domain should come from the domain, got %q and %q", cfg.DNS.Zone, cfg.NetBird.ProxyDomain)
	}
}

// The ConfigMap in deploy/ holds the same settings as the example.
func TestDeployConfigMatchesExample(t *testing.T) {
	manifests, err := os.ReadFile("../../deploy/deployment.yaml")
	if err != nil {
		t.Fatal(err)
	}
	example, err := os.ReadFile("../../config.example.yaml")
	if err != nil {
		t.Fatal(err)
	}
	for _, doc := range strings.Split(string(manifests), "\n---\n") {
		var cm struct {
			Kind string            `json:"kind"`
			Data map[string]string `json:"data"`
		}
		if err := yaml.Unmarshal([]byte(doc), &cm); err != nil {
			t.Fatal(err)
		}
		if cm.Kind == "ConfigMap" {
			if strings.TrimSpace(cm.Data["config.yaml"]) != strings.TrimSpace(string(example)) {
				t.Error("the ConfigMap's config.yaml differs from config.example.yaml")
			}
			return
		}
	}
	t.Error("no ConfigMap in deploy/deployment.yaml")
}

func TestNoConfigFile(t *testing.T) {
	if _, err := Load(""); err == nil || !strings.Contains(err.Error(), "-config") {
		t.Errorf("Forge should refuse to start without a config file, got %v", err)
	}
}

func TestRequiredSettings(t *testing.T) {
	path := filepath.Join(t.TempDir(), "config.yaml")
	if err := os.WriteFile(path, []byte("namespace: clusters\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	_, err := Load(path)
	if err == nil {
		t.Fatal("a file without the site settings should be refused")
	}
	for _, field := range []string{
		"proxmox.allowedNodes", "proxmox.sourceNode", "proxmox.templateID", "network.gateway",
		"network.dnsServers", "network.loadBalancerBase", "talos.installerImage", "cilium.localASN", "cilium.peers",
	} {
		if !strings.Contains(err.Error(), field) {
			t.Errorf("the error should name %s, got:\n%v", field, err)
		}
	}
}

func TestValidation(t *testing.T) {
	cases := map[string]struct {
		yaml, want string
	}{
		"bad gateway":     {"network:\n  gateway: 10.5.30\n", "network.gateway"},
		"bad DNS server":  {"network:\n  dnsServers: [dns.local]\n", "network.dnsServers[0]"},
		"bad prefix":      {"network:\n  prefix: 28\n", "network.prefix"},
		"bad domain":      {"domain: not_a_domain\n", "domain"},
		"bad URL":         {"netbird:\n  managementURL: netbird.example.com\n", "netbird.managementURL"},
		"peer without IP": {"cilium:\n  localASN: 1\n  peers: [{name: r, asn: 2}]\n", "cilium.peers[0].address"},
	}
	for name, tc := range cases {
		_, err := load(t, tc.yaml)
		if err == nil || !strings.Contains(err.Error(), tc.want) {
			t.Errorf("%s: the error should name %s, got %v", name, tc.want, err)
		}
	}
}

func TestCloudflareTokenNeedsZone(t *testing.T) {
	t.Setenv("CLOUDFLARE_API_TOKEN", "token")
	if _, err := load(t, ""); err == nil || !strings.Contains(err.Error(), "CLOUDFLARE_API_TOKEN") {
		t.Errorf("a token without a zone should be refused, got %v", err)
	}
	if _, err := load(t, "domain: example.com\n"); err != nil {
		t.Errorf("a token with a domain: %v", err)
	}
}

func TestDerivedSettings(t *testing.T) {
	cfg, err := load(t, "domain: Example.com.\ndns:\n  zone: lab.example.net\n")
	if err != nil {
		t.Fatal(err)
	}
	if cfg.Domain != "example.com" || cfg.DNS.Zone != "lab.example.net" || cfg.NetBird.ProxyDomain != "example.com" {
		t.Errorf("a set zone wins over the domain, got domain %q zone %q proxy %q", cfg.Domain, cfg.DNS.Zone, cfg.NetBird.ProxyDomain)
	}
	cfg, err = load(t, "")
	if err != nil {
		t.Fatal(err)
	}
	if cfg.DNS.Zone != "" {
		t.Errorf("without a domain there is no zone, got %q", cfg.DNS.Zone)
	}
}

// The sections of the smallest valid site. A test that sets a section
// replaces it, except talos, which keeps the installer image.
var siteSections = map[string]string{
	"proxmox": "proxmox:\n  allowedNodes: [pve]\n  sourceNode: pve\n  templateID: 100\n",
	"network": "network:\n  gateway: 192.168.1.1\n  dnsServers: [192.168.1.1]\n  loadBalancerBase: 10.0.100.0\n",
	"cilium":  "cilium:\n  localASN: 64513\n  peers: [{name: router, address: 192.168.1.1, asn: 64512}]\n",
	"talos":   "talos:\n  installerImage: factory.talos.dev/nocloud-installer/abc\n",
}

// load reads the test's settings on top of a minimal valid site.
func load(t *testing.T, settings string) (Config, error) {
	t.Helper()
	text := settings
	for _, key := range []string{"proxmox", "network", "cilium", "talos"} {
		switch {
		case !strings.Contains(settings, key+":\n"):
			text += siteSections[key]
		case key == "talos":
			text = strings.Replace(text, "talos:\n", siteSections["talos"], 1)
		}
	}
	path := filepath.Join(t.TempDir(), "config.yaml")
	if err := os.WriteFile(path, []byte(text), 0o600); err != nil {
		t.Fatal(err)
	}
	return Load(path)
}

func TestKubernetesVersionsInConfigFile(t *testing.T) {
	// Plain versions, as before, and versions with a warning.
	cfg, err := load(t, `
kubernetes:
  versions:
    - v1.35.11
    - version: v1.37.3
      warning: Not officially supported.
`)
	if err != nil {
		t.Fatal(err)
	}
	want := []KubernetesVersion{{Version: "v1.35.11"}, {Version: "v1.37.3", Warning: "Not officially supported."}}
	if len(cfg.Kubernetes.Versions) != 2 || cfg.Kubernetes.Versions[0] != want[0] || cfg.Kubernetes.Versions[1] != want[1] {
		t.Errorf("got %+v, want %+v", cfg.Kubernetes.Versions, want)
	}

	if _, err := load(t, "kubernetes:\n  versions:\n    - version: v1.36.7\n      warnin: typo\n"); err == nil {
		t.Error("an unknown field should be refused")
	}
}

func TestKubernetesVersionsMustFitTalos(t *testing.T) {
	cases := map[string]struct {
		yaml string
		ok   bool
	}{
		"oldest for Talos 1.14":   {"kubernetes:\n  versions: [v1.32.13]\n", true},
		"newest for Talos 1.14":   {"kubernetes:\n  versions: [v1.37.3]\n", true},
		"too old for Talos 1.14":  {"kubernetes:\n  versions: [v1.31.14]\n", false},
		"too new for Talos 1.14":  {"kubernetes:\n  versions: [v1.38.0]\n", false},
		"fits an older Talos":     {"talos:\n  version: v1.13.5\nkubernetes:\n  versions: [v1.31.14]\n", true},
		"too new for older Talos": {"talos:\n  version: v1.13.5\nkubernetes:\n  versions: [v1.37.3]\n", false},
		"Talos without a range":   {"talos:\n  version: v1.15.0\nkubernetes:\n  versions: [v1.38.0]\n", true},
		"not a version":           {"kubernetes:\n  versions: [latest]\n", false},
	}
	for name, tc := range cases {
		_, err := load(t, tc.yaml)
		if (err == nil) != tc.ok {
			t.Errorf("%s: err = %v", name, err)
		}
	}
	_, err := load(t, "kubernetes:\n  versions: [v1.38.0]\n")
	if err == nil || !strings.Contains(err.Error(), "supports Kubernetes 1.32 to 1.37") {
		t.Errorf("the error should say what Talos supports, got %v", err)
	}
}

func TestSortedVersions(t *testing.T) {
	k := Kubernetes{Versions: []KubernetesVersion{{Version: "v1.36.7"}, {Version: "v1.35.11"}, {Version: "v1.37.3"}, {Version: "v1.35.9"}}}
	var got []string
	for _, v := range k.Sorted() {
		got = append(got, v.Version)
	}
	want := []string{"v1.35.9", "v1.35.11", "v1.36.7", "v1.37.3"}
	if !slices.Equal(got, want) {
		t.Errorf("got %v, want %v", got, want)
	}
	if k.Versions[0].Version != "v1.36.7" {
		t.Error("Sorted must not reorder the config, whose first version is the default")
	}
}
