// Package config holds the site settings that are the same for every cluster
// the console creates, such as the Proxmox template, the node network and the
// BGP peers. Settings that differ per cluster come from the create form.
//
// The settings are read from a YAML file, see config.example.yaml. The
// built-in defaults hold only what fits any site, like chart versions and
// machine sizes. What describes the site, like the network, the Proxmox
// template and the domain, has to be in the file. Secrets are only read from
// the environment, so the file can live in a ConfigMap or a Helm chart's
// values.
package config

import (
	"bytes"
	"cmp"
	"encoding/json"
	"errors"
	"fmt"
	"net/netip"
	"net/url"
	"os"
	"regexp"
	"slices"
	"strconv"
	"strings"

	"sigs.k8s.io/yaml"
)

type Config struct {
	// The main domain. The DNS zone defaults to k8s.<domain>, and the NetBird
	// proxy domain to <domain>. Optional: without a domain or a DNS zone, the
	// Gateways get no hostname and no certificate.
	Domain string `json:"domain"`
	UI     UI     `json:"ui"`
	// The namespace in the management cluster that holds every cluster.
	Namespace   string      `json:"namespace"`
	Proxmox     Proxmox     `json:"proxmox"`
	Network     Network     `json:"network"`
	Talos       Talos       `json:"talos"`
	Kubernetes  Kubernetes  `json:"kubernetes"`
	Cilium      Cilium      `json:"cilium"`
	CertManager CertManager `json:"certManager"`
	NetBird     NetBird     `json:"netbird"`
	DNS         DNS         `json:"dns"`
	Gateway     Gateway     `json:"gateway"`
	// OIDCDiscovery is the capi-oidc-discovery chart, an optional add-on per
	// cluster that publishes its service account issuer, for workload
	// identity federation. It needs a DNS zone, which the issuer is under.
	OIDCDiscovery Chart        `json:"oidcDiscovery"`
	ControlPlane  MachineSize  `json:"controlPlane"`
	Workers       WorkerLimits `json:"workers"`

	// Path is the file the settings were read from.
	Path string `json:"-"`
}

type UI struct {
	// Footer is the text at the bottom of every page. Empty hides the footer.
	Footer string `json:"footer"`
}

type Proxmox struct {
	// The Proxmox nodes VMs may be placed on.
	AllowedNodes []string `json:"allowedNodes"`
	// The Proxmox node the template lives on, and its VM ID.
	SourceNode string `json:"sourceNode"`
	TemplateID int    `json:"templateID"`
	Storage    string `json:"storage"`
	Format     string `json:"format"`
	Bridge     string `json:"bridge"`
	// VLAN tag of the node network. 0 means untagged.
	VLAN int `json:"vlan"`
	// Percentage of a host's memory the Proxmox provider may allocate.
	MemoryAdjustment int `json:"memoryAdjustment"`
}

type Network struct {
	// The node subnet prefix length, gateway and DNS servers. The subnet is
	// split into /28 slots, one per cluster. Slot 0 is reserved for the
	// gateway and other hosts on the network.
	Prefix     int      `json:"prefix"`
	Gateway    string   `json:"gateway"`
	DNSServers []string `json:"dnsServers"`
	// The name of the node's network interface, for the VIP.
	Link string `json:"link"`
	// The LoadBalancer pool of slot 1. Slot n gets the /24 that is n-1 /24s
	// after it, so 10.0.100.0 gives 10.0.100.0/24, 10.0.101.0/24, and so on.
	LoadBalancerBase string `json:"loadBalancerBase"`
}

type Talos struct {
	Version string `json:"version"`
	// The installer image without a tag, e.g. factory.talos.dev/nocloud-installer/<schematic>.
	InstallerImage string `json:"installerImage"`
	// The disk Talos installs to.
	InstallDisk string `json:"installDisk"`
	// URL of the Talos cloud controller manager manifest.
	CCMManifest string `json:"ccmManifest"`
}

type Kubernetes struct {
	// The versions offered in the create form. The first is the default.
	// Each must be one the Talos version supports, see talosKubernetes.
	Versions []KubernetesVersion `json:"versions"`
}

// KubernetesVersion is a version offered in the create form. In the config
// file it is either a version, like v1.36.7, or an object with a warning.
type KubernetesVersion struct {
	Version string `json:"version"`
	// Warning is shown in the create form when the version is picked, like
	// for a version Cilium doesn't officially support.
	Warning string `json:"warning,omitempty"`
}

func (v *KubernetesVersion) UnmarshalJSON(b []byte) error {
	var s string
	if err := json.Unmarshal(b, &s); err == nil {
		*v = KubernetesVersion{Version: s}
		return nil
	}
	type plain KubernetesVersion
	dec := json.NewDecoder(bytes.NewReader(b))
	dec.DisallowUnknownFields()
	return dec.Decode((*plain)(v))
}

// Sorted returns the versions from the oldest to the newest, for showing
// them. The default is still the first one in the config.
func (k Kubernetes) Sorted() []KubernetesVersion {
	out := slices.Clone(k.Versions)
	slices.SortStableFunc(out, func(a, b KubernetesVersion) int {
		return cmp.Compare(versionKey(a.Version), versionKey(b.Version))
	})
	return out
}

var patchRe = regexp.MustCompile(`^v?1\.(\d+)\.(\d+)$`)

// versionKey orders versions like v1.36.7 by minor, then patch.
func versionKey(v string) int {
	m := patchRe.FindStringSubmatch(v)
	if m == nil {
		return 0
	}
	minor, _ := strconv.Atoi(m[1])
	patch, _ := strconv.Atoi(m[2])
	return minor*10000 + patch
}

// Version returns the offered version with that name.
func (k Kubernetes) Version(v string) (KubernetesVersion, bool) {
	for _, kv := range k.Versions {
		if kv.Version == v {
			return kv, true
		}
	}
	return KubernetesVersion{}, false
}

// talosKubernetes are the Kubernetes minor versions each Talos minor version
// supports, from Talos' own compatibility checks, like
// pkg/machinery/compatibility/talos114 for 1.14.
var talosKubernetes = map[int][2]int{
	10: {28, 33},
	11: {29, 34},
	12: {30, 35},
	13: {31, 36},
	14: {32, 37},
}

var versionRe = regexp.MustCompile(`^v?1\.(\d+)\.\d+$`)

// checkKubernetesVersions refuses Kubernetes versions the Talos version
// doesn't support. A Talos version missing from talosKubernetes isn't checked.
func checkKubernetesVersions(talos string, versions []KubernetesVersion) error {
	m := versionRe.FindStringSubmatch(talos)
	if m == nil {
		return fmt.Errorf("talos.version %q isn't a version like v1.14.7", talos)
	}
	talosMinor, _ := strconv.Atoi(m[1])
	supported, known := talosKubernetes[talosMinor]
	for _, kv := range versions {
		m := versionRe.FindStringSubmatch(kv.Version)
		if m == nil {
			return fmt.Errorf("kubernetes.versions: %q isn't a version like v1.36.7", kv.Version)
		}
		minor, _ := strconv.Atoi(m[1])
		if known && (minor < supported[0] || minor > supported[1]) {
			return fmt.Errorf("kubernetes.versions: Talos %s supports Kubernetes 1.%d to 1.%d, not %s",
				talos, supported[0], supported[1], kv.Version)
		}
	}
	return nil
}

type Cilium struct {
	ChartRepo    string `json:"chartRepo"`
	ChartName    string `json:"chartName"`
	ChartVersion string `json:"chartVersion"`
	LocalASN     int    `json:"localASN"`
	Peers        []Peer `json:"peers"`
	Timers       Timers `json:"timers"`
}

type CertManager struct {
	ChartRepo    string `json:"chartRepo"`
	ChartName    string `json:"chartName"`
	ChartVersion string `json:"chartVersion"`
}

// NetBird is the NetBird add-ons, only installed when the API key is set, in
// the NETBIRD_API_KEY environment variable: the NetBird proxy operator, and
// NetBird's own Kubernetes operator when Operator.Enabled is set.
type NetBird struct {
	// NetBird's Kubernetes operator, from the capi-netbird chart. Off by
	// default: turning it off uninstalls it from every cluster.
	Operator     NetBirdOperator `json:"operator"`
	ChartRepo    string          `json:"chartRepo"`
	ChartName    string          `json:"chartName"`
	ChartVersion string          `json:"chartVersion"`
	// The NetBird management URL. Empty is NetBird Cloud.
	ManagementURL string `json:"managementURL"`
	// An existing custom DNS zone in NetBird. When set, and the operator is
	// enabled, every cluster gets a NetworkRouter that creates its records in
	// this zone.
	DNSZone string `json:"dnsZone"`
	// The access token of a NetBird service user, from NETBIRD_API_KEY.
	APIKey string `json:"-"`
	// The NetBird proxy operator, which publishes Services through the NetBird
	// reverse proxy from ProxyService resources. Installed with NetBird.
	ProxyOperator Chart `json:"proxyOperator"`
	// A domain the NetBird reverse proxy serves. The whoami demo suggests
	// whoami-<cluster>.<proxyDomain>.
	ProxyDomain string `json:"proxyDomain"`
}

// APIURL is the URL of the NetBird management API, NetBird Cloud by default.
func (n NetBird) APIURL() string {
	if n.ManagementURL == "" {
		return "https://api.netbird.io"
	}
	return strings.TrimRight(n.ManagementURL, "/")
}

// Chart is a Helm chart in a chart repository.
// DNS is the zone Forge answers for: <anything>.<cluster>.<zone> is the
// address of the cluster's default Gateway. A DNS server forwards the zone to
// Forge. With no zone, Forge doesn't answer DNS, and the Gateways get no
// hostname.
type DNS struct {
	Zone string `json:"zone"`
	// Listen is the address the DNS server listens on, UDP and TCP.
	Listen string `json:"listen"`
}

// Gateway is the capi-gateway chart, installed in every cluster: a shared
// Gateway on the first address of the cluster's LoadBalancer pool, serving
// *.<cluster>.<dns zone>. With a Cloudflare API token, in the
// CLOUDFLARE_API_TOKEN environment variable, it serves HTTPS with a Let's
// Encrypt certificate, and redirects HTTP to it.
type Gateway struct {
	ChartRepo    string `json:"chartRepo"`
	ChartName    string `json:"chartName"`
	ChartVersion string `json:"chartVersion"`
	// The ACME server, like Let's Encrypt's staging server while testing.
	ACMEServer string `json:"acmeServer"`
	// An email for the ACME account. Optional.
	ACMEEmail string `json:"acmeEmail"`
	// From CLOUDFLARE_API_TOKEN: Zone > DNS > Edit and Zone > Zone > Read,
	// for the DNS zone's domain.
	CloudflareAPIToken string `json:"-"`
}

// TLS reports whether the Gateways serve HTTPS: they need a hostname, and a
// token to prove the domain is ours.
func (c Config) GatewayTLS() bool {
	return c.DNS.Zone != "" && c.Gateway.CloudflareAPIToken != ""
}

// OIDCDiscoveryPublic reports whether the OIDC discovery add-on also
// publishes the issuer through the NetBird reverse proxy: that needs the
// NetBird add-ons, and a proxy domain the issuer's hostnames are under.
func (c Config) OIDCDiscoveryPublic() bool {
	d := c.NetBird.ProxyDomain
	return c.NetBird.APIKey != "" && d != "" && c.DNS.Zone != "" &&
		(c.DNS.Zone == d || strings.HasSuffix(c.DNS.Zone, "."+d))
}

type NetBirdOperator struct {
	Enabled bool `json:"enabled"`
}

// NetBirdOperator reports whether NetBird's Kubernetes operator is installed.
func (c Config) NetBirdOperator() bool {
	return c.NetBird.APIKey != "" && c.NetBird.Operator.Enabled
}

type Chart struct {
	ChartRepo    string `json:"chartRepo"`
	ChartName    string `json:"chartName"`
	ChartVersion string `json:"chartVersion"`
}

type Peer struct {
	Name    string `json:"name"`
	Address string `json:"address"`
	ASN     int    `json:"asn"`
}

type Timers struct {
	ConnectRetryTimeSeconds int `json:"connectRetryTimeSeconds"`
	HoldTimeSeconds         int `json:"holdTimeSeconds"`
	KeepAliveTimeSeconds    int `json:"keepAliveTimeSeconds"`
}

type MachineSize struct {
	Cores     int `json:"cores"`
	MemoryMiB int `json:"memoryMiB"`
	DiskGB    int `json:"diskGB"`
}

// WorkerLimits are the defaults and upper limits of the worker fields in the create form.
type WorkerLimits struct {
	Default      MachineSize `json:"default"`
	MaxReplicas  int         `json:"maxReplicas"`
	MaxCores     int         `json:"maxCores"`
	MaxMemoryMiB int         `json:"maxMemoryMiB"`
	MaxDiskGB    int         `json:"maxDiskGB"`
}

// Default returns the built-in settings, which fit any site. The settings
// that describe the site are empty, and the config file has to set them, see
// validate.
func Default() Config {
	return Config{
		Namespace: "clusters",
		Proxmox: Proxmox{
			Storage:          "local-zfs",
			Format:           "raw",
			Bridge:           "vmbr0",
			MemoryAdjustment: 85,
		},
		Network: Network{
			Prefix: 24,
			Link:   "eth0",
		},
		Talos: Talos{
			Version:     "v1.14.7",
			InstallDisk: "/dev/sda",
			CCMManifest: "https://raw.githubusercontent.com/siderolabs/talos-cloud-controller-manager/v1.14.0/docs/deploy/cloud-controller-manager.yml",
		},
		Kubernetes: Kubernetes{
			Versions: []KubernetesVersion{
				{Version: "v1.36.7"},
				{Version: "v1.35.11"},
				{
					Version: "v1.37.3",
					Warning: "Cilium 1.20 doesn't officially support Kubernetes 1.37. The cluster runs, " +
						"but Cilium hasn't been tested with this version.",
				},
			},
		},
		Cilium: Cilium{
			ChartRepo:    "https://kerwood.github.io/helm-charts",
			ChartName:    "capi-cilium",
			ChartVersion: "1.0.5",
			Timers:       Timers{ConnectRetryTimeSeconds: 5, HoldTimeSeconds: 9, KeepAliveTimeSeconds: 3},
		},
		CertManager: CertManager{
			ChartRepo:    "https://charts.jetstack.io",
			ChartName:    "cert-manager",
			ChartVersion: "v1.21.3",
		},
		NetBird: NetBird{
			ChartRepo:    "https://kerwood.github.io/helm-charts",
			ChartName:    "capi-netbird",
			ChartVersion: "1.0.1",
			ProxyOperator: Chart{
				ChartRepo:    "https://kerwood.github.io/helm-charts",
				ChartName:    "netbird-proxy-operator",
				ChartVersion: "0.1.2",
			},
		},
		// Not 5353, which is mDNS, open on most desktops.
		DNS: DNS{Listen: ":8053"},
		Gateway: Gateway{
			ChartRepo:    "https://kerwood.github.io/helm-charts",
			ChartName:    "capi-gateway",
			ChartVersion: "1.0.2",
			ACMEServer:   "https://acme-v02.api.letsencrypt.org/directory",
		},
		OIDCDiscovery: Chart{
			ChartRepo:    "https://kerwood.github.io/helm-charts",
			ChartName:    "capi-oidc-discovery",
			ChartVersion: "1.0.0",
		},
		// 4 GB, the size Talos recommends. With 2 GB the node runs out of memory
		// while a new cluster comes up, since everything is scheduled on it until
		// the cloud controller manager has initialized the workers.
		ControlPlane: MachineSize{Cores: 2, MemoryMiB: 4096, DiskGB: 10},
		Workers: WorkerLimits{
			Default:      MachineSize{Cores: 2, MemoryMiB: 4096, DiskGB: 10},
			MaxReplicas:  10, // A slot has room for 11 nodes, including the control plane.
			MaxCores:     16,
			MaxMemoryMiB: 65536,
			MaxDiskGB:    500,
		},
	}
}

// Load reads the config file on top of the defaults, and the secrets from
// the environment.
func Load(path string) (Config, error) {
	cfg := Default()
	cfg.NetBird.APIKey = os.Getenv("NETBIRD_API_KEY")
	cfg.Gateway.CloudflareAPIToken = os.Getenv("CLOUDFLARE_API_TOKEN")
	if path == "" {
		return cfg, errors.New("config: no config file, start Forge with -config <file>, see config.example.yaml")
	}
	data, err := os.ReadFile(path)
	if err != nil {
		return cfg, fmt.Errorf("reading config: %w", err)
	}
	if err := yaml.UnmarshalStrict(data, &cfg); err != nil {
		return cfg, fmt.Errorf("parsing config %s: %w", path, err)
	}
	cfg.Path = path
	cfg.derive()
	if errs := cfg.validate(); len(errs) > 0 {
		msg := fmt.Sprintf("config %s has %d problem(s):", path, len(errs))
		for _, e := range errs {
			msg += "\n  - " + e.Error()
		}
		return cfg, errors.New(msg)
	}
	return cfg, nil
}

// derive fills in the settings that follow from others, unless they are set.
func (c *Config) derive() {
	c.Domain = strings.TrimSuffix(strings.ToLower(c.Domain), ".")
	if c.Domain != "" {
		if c.DNS.Zone == "" {
			c.DNS.Zone = "k8s." + c.Domain
		}
		if c.NetBird.ProxyDomain == "" {
			c.NetBird.ProxyDomain = c.Domain
		}
	}
	c.DNS.Zone = strings.TrimSuffix(strings.ToLower(c.DNS.Zone), ".")
}

var dnsNameRe = regexp.MustCompile(`^([a-z0-9]([a-z0-9-]{0,61}[a-z0-9])?\.)+[a-z]{2,63}$`)

// validate returns every problem with the settings, so they can be fixed in
// one go.
func (c Config) validate() []error {
	var errs []error
	add := func(format string, args ...any) { errs = append(errs, fmt.Errorf(format, args...)) }
	required := func(field, value string) {
		if strings.TrimSpace(value) == "" {
			add("%s is required", field)
		}
	}
	ipv4 := func(field, value string) {
		if value == "" {
			add("%s is required", field)
		} else if a, err := netip.ParseAddr(value); err != nil || !a.Is4() {
			add("%s: %q is not an IPv4 address", field, value)
		}
	}
	dnsName := func(field, value string) {
		if value != "" && !dnsNameRe.MatchString(value) {
			add("%s: %q is not a domain name", field, value)
		}
	}
	httpURL := func(field, value string) {
		if value == "" {
			return
		}
		if u, err := url.Parse(value); err != nil || (u.Scheme != "http" && u.Scheme != "https") || u.Host == "" {
			add("%s: %q is not an http(s) URL", field, value)
		}
	}

	required("namespace", c.Namespace)
	dnsName("domain", c.Domain)
	dnsName("dns.zone", c.DNS.Zone)
	dnsName("netbird.proxyDomain", c.NetBird.ProxyDomain)

	if len(c.Proxmox.AllowedNodes) == 0 {
		add("proxmox.allowedNodes needs at least one node")
	}
	required("proxmox.sourceNode", c.Proxmox.SourceNode)
	if c.Proxmox.TemplateID <= 0 {
		add("proxmox.templateID is required")
	}
	required("proxmox.storage", c.Proxmox.Storage)
	required("proxmox.bridge", c.Proxmox.Bridge)
	if c.Proxmox.VLAN < 0 || c.Proxmox.VLAN > 4094 {
		add("proxmox.vlan must be between 0 (untagged) and 4094")
	}

	if c.Network.Prefix < 16 || c.Network.Prefix > 27 {
		add("network.prefix must be between 16 and 27, to hold more than one /28 slot")
	}
	ipv4("network.gateway", c.Network.Gateway)
	if len(c.Network.DNSServers) == 0 {
		add("network.dnsServers needs at least one server")
	}
	for i, d := range c.Network.DNSServers {
		ipv4(fmt.Sprintf("network.dnsServers[%d]", i), d)
	}
	required("network.link", c.Network.Link)
	ipv4("network.loadBalancerBase", c.Network.LoadBalancerBase)

	required("talos.installerImage", c.Talos.InstallerImage)
	required("talos.installDisk", c.Talos.InstallDisk)
	httpURL("talos.ccmManifest", c.Talos.CCMManifest)

	if len(c.Kubernetes.Versions) == 0 {
		add("kubernetes.versions needs at least one version")
	} else if err := checkKubernetesVersions(c.Talos.Version, c.Kubernetes.Versions); err != nil {
		errs = append(errs, err)
	}

	if c.Cilium.LocalASN <= 0 {
		add("cilium.localASN is required")
	}
	if len(c.Cilium.Peers) == 0 {
		add("cilium.peers needs at least one BGP peer")
	}
	for i, p := range c.Cilium.Peers {
		required(fmt.Sprintf("cilium.peers[%d].name", i), p.Name)
		ipv4(fmt.Sprintf("cilium.peers[%d].address", i), p.Address)
		if p.ASN <= 0 {
			add("cilium.peers[%d].asn is required", i)
		}
	}

	httpURL("netbird.managementURL", c.NetBird.ManagementURL)
	httpURL("gateway.acmeServer", c.Gateway.ACMEServer)
	if c.Gateway.CloudflareAPIToken != "" {
		if c.DNS.Zone == "" {
			add("CLOUDFLARE_API_TOKEN is set, but there is no domain or dns.zone to get a certificate for")
		}
		required("gateway.acmeServer", c.Gateway.ACMEServer)
	}
	return errs
}
