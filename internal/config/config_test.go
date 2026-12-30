package config

import (
	"os"
	"path/filepath"
	"reflect"
	"regexp"
	"slices"
	"strings"
	"testing"

	"sigs.k8s.io/yaml"
)

func TestExampleIsValid(t *testing.T) {
	// The example's Cloudflare solver and NetBird need their tokens.
	t.Setenv("ACME_DNS01_API_TOKEN", "token")
	t.Setenv("NETBIRD_API_KEY", "nbp_key")
	cfg, err := Load("../../config.example.yaml")
	if err != nil {
		t.Fatalf("config.example.yaml: %v", err)
	}
	if cfg.Kubernetes.Minors != 3 || cfg.Kubernetes.Default != "v1.36" || len(cfg.Kubernetes.Versions) != 0 {
		t.Errorf("the example looks up three minors, v1.36 by default: %+v", cfg.Kubernetes)
	}
	if cfg.DNS.Zone != "k8s.example.org" || cfg.NetBird.ProxyDomain != "example.org" {
		t.Errorf("the zone and proxy domain should come from the domain, got %q and %q", cfg.DNS.Zone, cfg.NetBird.ProxyDomain)
	}
}

// The Helm chart's values hold Forge's settings next to the chart's own,
// written out to guide the reader. They must load, and give what Forge's
// defaults give, except for the names: the chart shows example.org.
func TestChartValues(t *testing.T) {
	data, err := os.ReadFile("../../chart/values.yaml")
	if err != nil {
		t.Fatal(err)
	}
	var values map[string]any
	if err := yaml.Unmarshal(data, &values); err != nil {
		t.Fatal(err)
	}
	// The chart's own values, which chart/templates/configmap.yaml leaves out,
	// and the secrets, which the chart leaves out of the config file.
	for _, k := range []string{"image", "imagePullSecrets", "service", "dnsService", "ingress", "httpRoute",
		"resources", "podAnnotations", "podLabels", "nodeSelector", "tolerations", "affinity"} {
		delete(values, k)
	}
	delete(values["netbird"].(map[string]any), "apiKey")
	delete(values["netbird"].(map[string]any), "existingSecret")
	delete(values["acme"].(map[string]any), "credentials")
	delete(values["acme"].(map[string]any), "existingSecret")
	// The one setting the values leave to the user.
	values["proxmox"].(map[string]any)["templateID"] = 9000
	settings, err := yaml.Marshal(values)
	if err != nil {
		t.Fatal(err)
	}
	got, err := load(t, string(settings))
	if err != nil {
		t.Fatalf("chart/values.yaml: %v", err)
	}
	path := filepath.Join(t.TempDir(), "defaults.yaml")
	if err := os.WriteFile(path, []byte("domain: example.org\nproxmox:\n  templateID: 9000\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	want, err := Load(path)
	if err != nil {
		t.Fatal(err)
	}
	got.Path, want.Path = "", ""
	if g, w := nonEmpty(t, got), nonEmpty(t, want); !reflect.DeepEqual(g, w) {
		gy, _ := yaml.Marshal(g)
		wy, _ := yaml.Marshal(w)
		t.Errorf("chart/values.yaml gives other settings than Forge's defaults:\n%s\nwant:\n%s", gy, wy)
	}
}

// The chart's ConfigMap writes Forge's config file section by section, so
// every section of Config must be in it, or the chart drops its values.
func TestChartConfigMap(t *testing.T) {
	data, err := os.ReadFile("../../chart/templates/configmap.yaml")
	if err != nil {
		t.Fatal(err)
	}
	ct := reflect.TypeFor[Config]()
	for i := range ct.NumField() {
		name, _, _ := strings.Cut(ct.Field(i).Tag.Get("json"), ",")
		if name == "" || name == "-" {
			continue
		}
		if !regexp.MustCompile(`(?m)^    ` + name + `:`).Match(data) {
			t.Errorf("chart/templates/configmap.yaml doesn't write the %s section", name)
		}
	}
}

// The chart's values show the add-on charts commented out, since Forge
// manages them: the versions they show must be the ones Forge ships with.
func TestChartValuesCharts(t *testing.T) {
	data, err := os.ReadFile("../../chart/values.yaml")
	if err != nil {
		t.Fatal(err)
	}
	var block []string
	for _, line := range strings.Split(string(data), "\n") {
		if line == "# charts:" {
			block = append(block, "charts:")
		} else if len(block) > 0 && (line == "#" || strings.HasPrefix(line, "#  ")) {
			block = append(block, strings.TrimPrefix(strings.TrimPrefix(line, "#"), " "))
		} else if len(block) > 0 {
			break
		}
	}
	if len(block) == 0 {
		t.Fatal("chart/values.yaml has no commented-out charts section")
	}
	var got Config
	if err := yaml.UnmarshalStrict([]byte(strings.Join(block, "\n")), &got); err != nil {
		t.Fatalf("the commented-out charts section: %v", err)
	}
	if !reflect.DeepEqual(got.Charts, Default().Charts) {
		t.Errorf("the commented-out charts in chart/values.yaml differ from Forge's:\n%+v\nwant:\n%+v", got.Charts, Default().Charts)
	}
}

// nonEmpty is the settings as a map without the empty values, so an empty
// list in the values is the same as a setting left out.
func nonEmpty(t *testing.T, cfg Config) any {
	data, err := yaml.Marshal(cfg)
	if err != nil {
		t.Fatal(err)
	}
	var m any
	if err := yaml.Unmarshal(data, &m); err != nil {
		t.Fatal(err)
	}
	var prune func(v any) any
	prune = func(v any) any {
		switch v := v.(type) {
		case map[string]any:
			for k, e := range v {
				if e = prune(e); e == nil {
					delete(v, k)
				} else {
					v[k] = e
				}
			}
			if len(v) == 0 {
				return nil
			}
		case []any:
			if len(v) == 0 {
				return nil
			}
		case string:
			if v == "" {
				return nil
			}
		case float64:
			if v == 0 {
				return nil
			}
		}
		return v
	}
	return prune(m)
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
		t.Fatal("a file without the template ID should be refused")
	}
	for _, field := range []string{
		"proxmox.templateID",
	} {
		if !strings.Contains(err.Error(), field) {
			t.Errorf("the error should name %s, got:\n%v", field, err)
		}
	}
	// These have defaults, or follow from other settings.
	for _, field := range []string{"proxmox.allowedNodes", "proxmox.sourceNode", "nodes.network", "nodes.gateway", "nodes.dnsServers",
		"loadBalancers.network", "loadBalancers.bgp", "talos.schematic"} {
		if strings.Contains(err.Error(), field) {
			t.Errorf("the error shouldn't name %s, got:\n%v", field, err)
		}
	}
}

// The smallest site is the template: the rest has defaults, or follows from
// other settings.
func TestSiteDefaults(t *testing.T) {
	path := filepath.Join(t.TempDir(), "config.yaml")
	if err := os.WriteFile(path, []byte("proxmox:\n  templateID: 9000\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	cfg, err := Load(path)
	if err != nil {
		t.Fatal(err)
	}
	if cfg.Nodes.Network != "192.168.1.0/24" || cfg.LoadBalancers.Network != "10.200.0.0/20" || cfg.LoadBalancers.Announce != AnnounceBGP {
		t.Errorf("the networks should be 192.168.1.0/24 and 10.200.0.0/20 with BGP, got %+v", cfg.LoadBalancers)
	}
	want := BGP{LocalASN: 64513, Peers: []Peer{{Name: "router", Address: "192.168.1.1", ASN: 64512}}, Timers: Default().LoadBalancers.BGP.Timers}
	if !reflect.DeepEqual(cfg.LoadBalancers.BGP, want) {
		t.Errorf("the nodes should peer with the gateway, got %+v", cfg.LoadBalancers.BGP)
	}
	if p := cfg.Proxmox; !slices.Equal(p.AllowedNodes, []string{"proxmox"}) || p.SourceNode != "proxmox" {
		t.Errorf("VMs should go on proxmox, the template too, got %v and %q", p.AllowedNodes, p.SourceNode)
	}
	if n := cfg.Nodes; n.Gateway != "192.168.1.1" || !slices.Equal(n.DNSServers, []string{"1.1.1.1", "8.8.8.8"}) {
		t.Errorf("the gateway should be the network's first address, with public DNS servers, got %q and %v", n.Gateway, n.DNSServers)
	}
	if got := cfg.Talos.Installer(); got != "factory.talos.dev/nocloud-installer/"+QEMUGuestAgentSchematic+":v1.14.7" {
		t.Errorf("the installer should have the qemu-guest-agent extension, got %s", got)
	}

	cfg, err = load(t, "proxmox:\n  allowedNodes: [pve2, pve1]\n  templateID: 9000\n")
	if err != nil {
		t.Fatal(err)
	}
	if cfg.Proxmox.SourceNode != "pve2" {
		t.Errorf("the template should be on the first allowed node, got %q", cfg.Proxmox.SourceNode)
	}
	cfg, err = load(t, "proxmox:\n  allowedNodes: [pve2]\n  sourceNode: pve9\n  templateID: 9000\n")
	if err != nil {
		t.Fatal(err)
	}
	if cfg.Proxmox.SourceNode != "pve9" {
		t.Errorf("a set source node should stay, got %q", cfg.Proxmox.SourceNode)
	}

	// The peer follows the gateway, and set BGP settings are kept.
	cfg, err = load(t, "nodes:\n  network: 10.0.0.0/24\nloadBalancers:\n  bgp:\n    localASN: 65001\n")
	if err != nil {
		t.Fatal(err)
	}
	if b := cfg.LoadBalancers.BGP; b.LocalASN != 65001 || len(b.Peers) != 1 || b.Peers[0].Address != "10.0.0.1" {
		t.Errorf("the peer should be 10.0.0.1, with the ASN kept, got %+v", b)
	}
	if cfg.Nodes.Gateway != "10.0.0.1" {
		t.Errorf("the default gateway should follow the network, got %s", cfg.Nodes.Gateway)
	}

	// The default gateway follows a network it would be outside slot 0 of,
	// stays where it fits, and a gateway that is set stays, even outside it.
	for network, want := range map[string]string{"192.168.0.0/23": "192.168.0.1", "192.168.1.0/25": "192.168.1.1"} {
		cfg, err = load(t, "nodes:\n  network: "+network+"\n")
		if err != nil {
			t.Fatal(err)
		}
		if cfg.Nodes.Gateway != want {
			t.Errorf("the default gateway in %s should be %s, got %s", network, want, cfg.Nodes.Gateway)
		}
	}
	if _, err := load(t, "nodes:\n  network: 10.0.0.0/24\n  gateway: 10.0.1.1\n"); err == nil || !strings.Contains(err.Error(), "outside the node network") {
		t.Errorf("a gateway outside the network should be refused, got %v", err)
	}

	// With L2 there is no BGP to fill in.
	cfg, err = load(t, "nodes:\n  network: 192.168.1.0/25\nloadBalancers:\n  network: 192.168.1.128/25\n  announce: l2\n")
	if err != nil {
		t.Fatal(err)
	}
	if b := cfg.LoadBalancers.BGP; len(b.Peers) != 0 {
		t.Errorf("L2 should get no BGP peer, got %+v", b)
	}

	// With L2 the BGP settings aren't used, so they aren't checked.
	l2 := "nodes:\n  network: 192.168.1.0/25\nloadBalancers:\n  network: 192.168.1.128/25\n  announce: l2\n  bgp:\n    "
	if _, err := load(t, l2+"localASN: 65001\n    peers: [{name: r, asn: 2}]\n"); err != nil {
		t.Errorf("L2 should ignore the BGP settings, got %v", err)
	}
}

func TestValidation(t *testing.T) {
	cases := map[string]struct {
		yaml, want string
	}{
		"bad domain":      {"domain: not_a_domain\n", "domain"},
		"bad URL":         {"netbird:\n  managementURL: netbird.example.com\n", "netbird.managementURL"},
		"peer without IP": {bgpSection("localASN: 1\n    peers: [{name: r, asn: 2}]"), "loadBalancers.bgp.peers[0].address"},
	}
	for name, tc := range cases {
		_, err := load(t, tc.yaml)
		if err == nil || !strings.Contains(err.Error(), tc.want) {
			t.Errorf("%s: the error should name %s, got %v", name, tc.want, err)
		}
	}
}

func TestNetworkValidation(t *testing.T) {
	// networks gives the nodes and loadBalancers sections of a valid site,
	// with fields set like "nodes.gateway: 192.168.2.1".
	networks := func(set string) string {
		fields := map[string]map[string]string{
			"nodes":         {"network": "192.168.1.0/24", "gateway": "192.168.1.1", "dnsServers": "[192.168.1.1]"},
			"loadBalancers": {"network": "10.0.96.0/20", "bgp": "{localASN: 64513, peers: [{name: router, address: 192.168.1.1, asn: 64512}]}"},
		}
		for _, line := range strings.Split(set, "\n") {
			if k, v, ok := strings.Cut(line, ": "); ok {
				section, field, _ := strings.Cut(k, ".")
				fields[section][field] = v
			}
		}
		out := ""
		for _, section := range []string{"nodes", "loadBalancers"} {
			out += section + ":\n"
			for k, v := range fields[section] {
				out += "  " + k + ": " + v + "\n"
			}
		}
		return out
	}
	cases := map[string]struct{ set, want string }{
		"host bits":            {"nodes.network: 192.168.1.1/24", "did you mean 192.168.1.0/24"},
		"not a network":        {"nodes.network: 192.168.1.0", "nodes.network"},
		"gateway outside":      {"nodes.gateway: 192.168.2.1", "outside the node network"},
		"gateway not in slot0": {"nodes.gateway: 192.168.1.100", "must be in slot 0, 192.168.1.0/28"},
		"bad DNS server":       {"nodes.dnsServers: [dns.local]", "nodes.dnsServers[0]"},
		"slot too small":       {"nodes.slotSize: 30", "nodes.slotSize"},
		"slot as big as net":   {"nodes.slotSize: 24", "no room for /24 slots"},
		"bad vlan":             {"nodes.vlan: 5000", "nodes.vlan"},
		"overlap":              {"loadBalancers.network: 192.168.0.0/16", "overlaps the node network"},
		"LB in Service range":  {"loadBalancers.network: 10.100.0.0/20", "loadBalancers.network: 10.100.0.0/20 overlaps the clusters' Service range 10.96.0.0/12"},
		"LB in pod range":      {"loadBalancers.network: 10.244.16.0/20", "loadBalancers.network: 10.244.16.0/20 overlaps the clusters' pod range 10.244.0.0/16"},
		"nodes in Service rng": {"nodes.network: 10.96.5.0/24\nnodes.gateway: 10.96.5.1", "nodes.network: 10.96.5.0/24 overlaps the clusters' Service range"},
		"pools too small":      {"loadBalancers.network: 10.0.96.0/26", "gives /30 pools, smaller than a /29. Use a /25 or larger"},
		"bad announce":         {"loadBalancers.announce: arp", `loadBalancers.announce: "arp" must be bgp or l2`},
	}
	for name, tc := range cases {
		_, err := load(t, networks(tc.set))
		if err == nil || !strings.Contains(err.Error(), tc.want) {
			t.Errorf("%s: the error should say %q, got %v", name, tc.want, err)
		}
	}
	// A /27 slot halves the slots, so a /21 is enough.
	if _, err := load(t, networks("nodes.slotSize: 27\nloadBalancers.network: 10.0.96.0/21")); err != nil {
		t.Errorf("/27 slots with a /21: %v", err)
	}
	// L2 needs no BGP: a /25 of nodes, and the other /25 for /28 pools.
	l2 := "nodes.network: 192.168.1.0/25\nloadBalancers.network: 192.168.1.128/25\nloadBalancers.announce: l2\nloadBalancers.bgp: {}"
	if _, err := load(t, networks(l2)); err != nil {
		t.Errorf("L2 without BGP: %v", err)
	}
}

func TestTalosAndKubernetes(t *testing.T) {
	cfg, err := load(t, "")
	if err != nil {
		t.Fatal(err)
	}
	if got := cfg.Talos.Installer(); got != "factory.talos.dev/nocloud-installer/"+QEMUGuestAgentSchematic+":v1.14.7" {
		t.Errorf("installer %s", got)
	}
	if cfg.Kubernetes.Minors != 3 || cfg.Kubernetes.Default != "" || len(cfg.Kubernetes.Versions) != 0 {
		t.Errorf("by default three minors are looked up: %+v", cfg.Kubernetes)
	}
	cfg, err = load(t, "talos:\n  installerImage: registry.example.com/talos/installer\n  schematic: \"\"\n")
	if err != nil {
		t.Fatal(err)
	}
	if got := cfg.Talos.Installer(); got != "registry.example.com/talos/installer:v1.14.7" {
		t.Errorf("an own image gets the version as tag: %s", got)
	}
	cfg, err = load(t, "talos:\n  installerImage: registry.example.com/factory/nocloud-installer\n")
	if err != nil {
		t.Fatal(err)
	}
	if got := cfg.Talos.Installer(); got != "registry.example.com/factory/nocloud-installer/"+QEMUGuestAgentSchematic+":v1.14.7" {
		t.Errorf("a mirror of the Image Factory gets the schematic: %s", got)
	}
	cases := map[string]struct{ yaml, want string }{
		"bad schematic":    {"talos:\n  schematic: abc\n", "not a schematic ID"},
		"no schematic":     {"talos:\n  schematic: \"\"\n", "talos.schematic is required with the Image Factory's installer"},
		"image with a tag": {"talos:\n  installerImage: registry.example.com:5000/installer:v1.14.7\n", "without a tag"},
		"unknown default":  {"kubernetes:\n  versions: [v1.36.7]\n  default: v1.34\n", "kubernetes.default: v1.34 isn't one of"},
		"bad default":      {"kubernetes:\n  default: latest\n", "isn't a version like v1.36"},
		"bad format":       {"proxmox:\n  allowedNodes: [pve]\n  sourceNode: pve\n  templateID: 100\n  format: img\n", "proxmox.format: \"img\" must be raw, qcow2 or vmdk"},
		"no minors":        {"kubernetes:\n  minors: 0\n", "kubernetes.minors must be between 1 and 10"},
	}
	for name, tc := range cases {
		if _, err := load(t, tc.yaml); err == nil || !strings.Contains(err.Error(), tc.want) {
			t.Errorf("%s: want %q, got %v", name, tc.want, err)
		}
	}
}

func TestBGPValidation(t *testing.T) {
	cases := map[string]struct{ yaml, want string }{
		"same name":    {bgpSection("localASN: 64513\n    peers: [{name: r, address: 192.168.1.1, asn: 64512}, {name: r, address: 192.168.1.2, asn: 64512}]"), `loadBalancers.bgp.peers[1].name: "r" is also loadBalancers.bgp.peers[0]'s name`},
		"same address": {bgpSection("localASN: 64513\n    peers: [{name: a, address: 192.168.1.1, asn: 64512}, {name: b, address: 192.168.1.1, asn: 64512}]"), "loadBalancers.bgp.peers[1].address: 192.168.1.1 is also loadBalancers.bgp.peers[0]'s address"},
		"ASN too big":  {bgpSection("localASN: 4294967295\n    peers: [{name: a, address: 192.168.1.1, asn: 64512}]"), "loadBalancers.bgp.localASN: 4294967295 is not an ASN"},
		"negative ASN": {bgpSection("localASN: 64513\n    peers: [{name: a, address: 192.168.1.1, asn: -1}]"), "loadBalancers.bgp.peers[0].asn: -1 is not an ASN"},
	}
	for name, tc := range cases {
		if _, err := load(t, tc.yaml); err == nil || !strings.Contains(err.Error(), tc.want) {
			t.Errorf("%s: want %q, got %v", name, tc.want, err)
		}
	}
	// A 4-byte ASN is fine.
	if _, err := load(t, bgpSection("localASN: 4200000000\n    peers: [{name: a, address: 192.168.1.1, asn: 64512}]")); err != nil {
		t.Errorf("4-byte ASN: %v", err)
	}
}

func TestCharts(t *testing.T) {
	cfg, err := load(t, "charts:\n  gateway:\n    version: 1.0.3\n")
	if err != nil {
		t.Fatal(err)
	}
	if g := cfg.Charts.Gateway; g.Version != "1.0.3" || g.Name != "capi-gateway" || g.Repo != "https://kerwood.github.io/helm-charts" {
		t.Errorf("a set version keeps the default repo and name: %+v", g)
	}
	if _, err := load(t, "charts:\n  cilium:\n    version: \"\"\n    repo: charts.example.com\n"); err == nil ||
		!strings.Contains(err.Error(), "charts.cilium.repo") || !strings.Contains(err.Error(), "charts.cilium.version is required") {
		t.Errorf("want repo and version errors, got %v", err)
	}
}

func TestDNSServer(t *testing.T) {
	cfg, err := load(t, "domain: example.org\n")
	if err != nil {
		t.Fatal(err)
	}
	if !cfg.DNSServer() {
		t.Error("with a zone, Forge answers DNS by default")
	}
	cfg, err = load(t, "domain: example.org\ndns:\n  server: false\n")
	if err != nil {
		t.Fatal(err)
	}
	if cfg.DNSServer() || cfg.DNS.Zone != "k8s.example.org" {
		t.Errorf("without the server the zone stays, for the names: server %v, zone %q", cfg.DNSServer(), cfg.DNS.Zone)
	}
	cfg, err = load(t, "")
	if err != nil {
		t.Fatal(err)
	}
	if cfg.DNSServer() {
		t.Error("without a zone there is nothing to answer")
	}
}

func TestNetBirdEnabled(t *testing.T) {
	if _, err := load(t, "netbird:\n  enabled: true\n"); err == nil || !strings.Contains(err.Error(), "netbird.enabled needs") {
		t.Errorf("enabled without a key should be refused, got %v", err)
	}
	t.Setenv("NETBIRD_API_KEY", "nbp_key")
	cfg, err := load(t, "domain: example.org\n")
	if err != nil {
		t.Fatal(err)
	}
	if cfg.NetBirdEnabled() || cfg.OIDCPublicAvailable() {
		t.Error("a key alone doesn't turn NetBird on")
	}
	cfg, err = load(t, "domain: example.org\nnetbird:\n  enabled: true\n")
	if err != nil {
		t.Fatal(err)
	}
	if !cfg.NetBirdEnabled() || !cfg.OIDCPublicAvailable() {
		t.Error("enabled with a key turns NetBird on, and OIDC discovery public")
	}
}

func TestOIDCDiscoveryAccess(t *testing.T) {
	cfg, err := load(t, `netbird:
  oidcDiscovery:
    crowdsec: enforce
    rules:
      - {action: allow, country: DK}
      - {action: allow, cidr: 198.51.100.17/24}
      - {action: block, ip: 203.0.113.7}
      - {action: block, ip: "2001:db8::1"}
      - {action: allow, country: DK}
`)
	if err != nil {
		t.Fatal(err)
	}
	got := cfg.NetBird.OIDCDiscovery.Restrictions()
	want := map[string]any{
		"crowdsec":         "enforce",
		"allowedCountries": []string{"DK"},
		"allowedCidrs":     []string{"198.51.100.0/24"},
		"blockedCidrs":     []string{"203.0.113.7/32", "2001:db8::1/128"},
	}
	if !reflect.DeepEqual(got, want) {
		t.Errorf("got %v, want %v", got, want)
	}
	if (ProxyAccess{}).Restrictions() != nil {
		t.Error("no rules, no restrictions")
	}
	_, err = load(t, `netbird:
  oidcDiscovery:
    crowdsec: block
    rules:
      - {action: deny, country: DK}
      - {action: allow, country: dk}
      - {action: allow, country: DK, ip: 1.2.3.4}
      - {action: block, ip: 1.2.3}
      - {action: block, cidr: 10.0.0.0/33}
`)
	for _, want := range []string{
		`crowdsec: "block" must be off, observe or enforce`,
		`rules[0].action: "deny" must be allow or block`,
		`rules[1].country: "dk" isn't a country code`,
		`rules[2] needs exactly one of country, ip or cidr`,
		`rules[3].ip: "1.2.3" isn't an IP address`,
		`rules[4].cidr: "10.0.0.0/33" isn't a CIDR block`,
	} {
		if err == nil || !strings.Contains(err.Error(), want) {
			t.Errorf("want %q, got %v", want, err)
		}
	}
}

func TestACME(t *testing.T) {
	cloudflare := "acme:\n  dns01:\n    cloudflare:\n      apiTokenSecretRef: {name: acme-dns01, key: api-token}\n"
	if _, err := load(t, cloudflare); err == nil || !strings.Contains(err.Error(), "no domain or dns.zone") {
		t.Errorf("a solver without a zone should be refused, got %v", err)
	}
	t.Setenv("ACME_DNS01_API_TOKEN", "token")
	t.Setenv("ACME_DNS01_SECRET_ACCESS_KEY", "secret")
	cfg, err := load(t, "domain: example.com\n"+cloudflare)
	if err != nil {
		t.Fatal(err)
	}
	if !cfg.GatewayTLS() || cfg.ACME.DNS01Provider() != "cloudflare" {
		t.Errorf("TLS %v, provider %q", cfg.GatewayTLS(), cfg.ACME.DNS01Provider())
	}
	if cfg.ACME.Credentials["api-token"] != "token" || cfg.ACME.Credentials["secret-access-key"] != "secret" {
		t.Errorf("credentials %v", cfg.ACME.Credentials)
	}
	if _, err := load(t, "domain: example.com\n"); err == nil || !strings.Contains(err.Error(), "acme.dns01 is empty") {
		t.Errorf("credentials without a solver should be refused, got %v", err)
	}
	if _, err := load(t, "domain: example.com\nacme:\n  dns01:\n    cloudflare:\n      apiTokenSecretRef: {name: cloudflare, key: api-token}\n"); err == nil ||
		!strings.Contains(err.Error(), `acme.dns01.cloudflare.apiTokenSecretRef.name: "cloudflare" must be acme-dns01`) {
		t.Errorf("another Secret name should be refused, got %v", err)
	}
	if _, err := load(t, "domain: example.com\nacme:\n  dns01:\n    cloudflare:\n      apiTokenSecretRef: {name: acme-dns01, key: cf-token}\n"); err == nil ||
		!strings.Contains(err.Error(), `"cf-token" isn't set, it comes from the variable ACME_DNS01_CF_TOKEN`) {
		t.Errorf("a key without a variable should be refused, got %v", err)
	}
	if _, err := load(t, "domain: example.com\nacme:\n  dns01:\n    cnameStrategy: Follow\n"); err == nil || !strings.Contains(err.Error(), "no DNS provider") {
		t.Errorf("a solver without a provider should be refused, got %v", err)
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
	if cfg.Domain != "" || cfg.DNS.Zone != "" {
		t.Errorf("without a domain there are no names, got domain %q zone %q", cfg.Domain, cfg.DNS.Zone)
	}
}

// The sections of the smallest valid site. A test that sets a section
// replaces it.
var siteSections = map[string]string{
	"proxmox":       "proxmox:\n  allowedNodes: [pve]\n  sourceNode: pve\n  templateID: 100\n",
	"nodes":         "nodes:\n  network: 192.168.1.0/24\n  gateway: 192.168.1.1\n  dnsServers: [192.168.1.1]\n",
	"loadBalancers": bgpSection("localASN: 64513\n    peers: [{name: router, address: 192.168.1.1, asn: 64512}]"),
}

// bgpSection is the loadBalancers section of a site, with these BGP settings,
// indented under bgp.
func bgpSection(bgp string) string {
	return "loadBalancers:\n  network: 10.0.96.0/20\n  bgp:\n    " + bgp + "\n"
}

// load reads the test's settings on top of a minimal valid site.
func load(t *testing.T, settings string) (Config, error) {
	t.Helper()
	text := settings
	for _, key := range []string{"proxmox", "nodes", "loadBalancers"} {
		if !strings.Contains(settings, key+":\n") {
			text += siteSections[key]
		}
	}
	path := filepath.Join(t.TempDir(), "config.yaml")
	if err := os.WriteFile(path, []byte(text), 0o600); err != nil {
		t.Fatal(err)
	}
	return Load(path)
}

func TestKubernetesVersionsInConfigFile(t *testing.T) {
	cfg, err := load(t, "kubernetes:\n  versions: [v1.35.11, v1.37.3]\n")
	if err != nil {
		t.Fatal(err)
	}
	if !slices.Equal(cfg.Kubernetes.Versions, []string{"v1.35.11", "v1.37.3"}) {
		t.Errorf("got %v", cfg.Kubernetes.Versions)
	}
	if _, err := load(t, "kubernetes:\n  versions:\n    - version: v1.36.7\n"); err == nil {
		t.Error("the old form with version objects should be refused")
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

func TestSortAndPickVersions(t *testing.T) {
	vs := []string{"v1.36.7", "v1.35.11", "v1.37.3", "v1.35.9"}
	SortVersions(vs)
	if want := []string{"v1.35.9", "v1.35.11", "v1.36.7", "v1.37.3"}; !slices.Equal(vs, want) {
		t.Errorf("got %v, want %v", vs, want)
	}
	cases := map[string]string{
		"":         "v1.37.3",
		"v1.35":    "v1.35.11",
		"v1.36.7":  "v1.36.7",
		"v1.34":    "v1.37.3", // not offered: the newest
		"v1.36.99": "v1.37.3",
	}
	for want, got := range cases {
		if v := PickVersion(vs, want); v != got {
			t.Errorf("PickVersion(%q) = %s, want %s", want, v, got)
		}
	}
	if PickVersion(nil, "v1.36") != "" {
		t.Error("nothing offered, nothing picked")
	}
}

func TestMachineValidation(t *testing.T) {
	cases := map[string]struct{ yaml, want string }{
		"small control plane": {"controlPlane:\n  memoryMiB: 1024\n", "controlPlane.memoryMiB: 1024 is too small, the least is 2048 MiB"},
		"no cores":            {"controlPlane:\n  cores: 0\n", "controlPlane.cores: 0 is too small"},
		"small disk":          {"controlPlane:\n  diskGB: 5\n", "controlPlane.diskGB: 5 is too small, the least is 10 GB"},
		"default over max":    {"workers:\n  default:\n    cores: 32\n", "workers.default.cores: 32 is more than workers.maxCores, 16"},
		"memory not whole GB": {"workers:\n  default:\n    memoryMiB: 1536\n", "workers.default.memoryMiB: 1536 must be whole GB"},
		"max memory too big":  {"workers:\n  maxMemoryMiB: 2048\n", "workers.default.memoryMiB: 4096 is more than workers.maxMemoryMiB, 2048"},
		"disk over max":       {"workers:\n  maxDiskGB: 8\n", "workers.maxDiskGB: 8 is too small"},
	}
	for name, tc := range cases {
		if _, err := load(t, tc.yaml); err == nil || !strings.Contains(err.Error(), tc.want) {
			t.Errorf("%s: want %q, got %v", name, tc.want, err)
		}
	}
	// The setting is gone: an old values file stops Forge with its name.
	if _, err := load(t, "workers:\n  maxReplicas: 10\n"); err == nil || !strings.Contains(err.Error(), "maxReplicas") {
		t.Errorf("workers.maxReplicas should be an unknown field, got %v", err)
	}
}

// dns.listen is gone, the -dns-listen flag sets the address: an old values
// file stops Forge with its name.
func TestDNSListenRemoved(t *testing.T) {
	if _, err := load(t, "dns:\n  listen: \":8053\"\n"); err == nil || !strings.Contains(err.Error(), "listen") {
		t.Errorf("dns.listen should be an unknown field, got %v", err)
	}
}
