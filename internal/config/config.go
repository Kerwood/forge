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
	"cmp"
	"errors"
	"fmt"
	"net/netip"
	"net/url"
	"os"
	"path"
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
	// The namespace in the management cluster that holds every cluster.
	Namespace string  `json:"namespace"`
	Proxmox   Proxmox `json:"proxmox"`
	// Nodes is the network the cluster nodes are on, split into slots.
	Nodes Nodes `json:"nodes"`
	// LoadBalancers is the IPs of LoadBalancer Services, and how they are
	// announced.
	LoadBalancers LoadBalancers `json:"loadBalancers"`
	Talos         Talos         `json:"talos"`
	Kubernetes    Kubernetes    `json:"kubernetes"`
	NetBird       NetBird       `json:"netbird"`
	DNS           DNS           `json:"dns"`
	ACME          ACME          `json:"acme"`
	// Charts are the add-ons' Helm charts.
	Charts       Charts       `json:"charts"`
	ControlPlane MachineSize  `json:"controlPlane"`
	Workers      WorkerLimits `json:"workers"`

	// Path is the file the settings were read from.
	Path string `json:"-"`
}

type Proxmox struct {
	// The Proxmox nodes VMs may be placed on.
	AllowedNodes []string `json:"allowedNodes"`
	// The Proxmox node the template lives on, by default the first of
	// AllowedNodes, and its VM ID.
	SourceNode string `json:"sourceNode"`
	TemplateID int    `json:"templateID"`
	Storage    string `json:"storage"`
	Format     string `json:"format"`
	Bridge     string `json:"bridge"`
	// Percentage of a host's memory the Proxmox provider may allocate.
	MemoryAdjustment int `json:"memoryAdjustment"`
}

// Nodes is the network the cluster nodes are on. It is split into slots, one
// per cluster, of SlotSize. Slot 0 holds the gateway and other hosts, and is
// never used for a cluster.
type Nodes struct {
	// The node network, like 10.5.30.0/24.
	Network string `json:"network"`
	// The node network's gateway, by default the network's first address. It
	// must be in slot 0.
	Gateway string `json:"gateway"`
	// The VLAN tag of the node network. 0 is untagged.
	VLAN       int      `json:"vlan"`
	DNSServers []string `json:"dnsServers"`
	// The node's network interface, for the control plane VIP and L2
	// announcements.
	Interface string `json:"interface"`
	// The prefix length of a slot. A /28 has 13 node IPs, of which 2 are kept
	// free for rolling updates. Existing clusters keep their addresses when
	// this changes: new clusters skip any slot that overlaps them, until they
	// are deleted.
	SlotSize int `json:"slotSize"`
}

// LoadBalancers is the IPs of LoadBalancer Services, and how they are made
// reachable. Network is split into one pool per slot, and slot n gets the
// nth.
type LoadBalancers struct {
	// Like 10.0.96.0/20: a /20 in 16 slots gives /24 pools. With bgp the
	// router must accept routes in it from the nodes. With l2 it must be in
	// the subnet the nodes share with the router.
	Network string `json:"network"`
	// How every cluster announces its LoadBalancer IPs: bgp, to the routers
	// in BGP, or l2, by answering ARP on the node network, which needs no
	// BGP router. Forge won't start when clusters exist that were created
	// with the other.
	Announce string `json:"announce"`
	// Only used with announce bgp.
	BGP BGP `json:"bgp"`
}

// Announce modes.
const (
	AnnounceBGP = "bgp"
	AnnounceL2  = "l2"
)

// minPoolBits is the smallest pool: a /29 has the Gateway's address and 5
// for other Services.
const minPoolBits = 29

// NodePrefix is the node network, if it is valid.
func (c Config) NodePrefix() (netip.Prefix, error) {
	p, err := netip.ParsePrefix(c.Nodes.Network)
	if err != nil || !p.Addr().Is4() {
		return netip.Prefix{}, fmt.Errorf("nodes.network: %q is not an IPv4 network like 10.5.30.0/24", c.Nodes.Network)
	}
	if p != p.Masked() {
		return netip.Prefix{}, fmt.Errorf("nodes.network: %q has host bits set, did you mean %s?", c.Nodes.Network, p.Masked())
	}
	return p, nil
}

// LoadBalancerPrefix is the LoadBalancer network, if it is valid.
func (c Config) LoadBalancerPrefix() (netip.Prefix, error) {
	p, err := netip.ParsePrefix(c.LoadBalancers.Network)
	if err != nil || !p.Addr().Is4() {
		return netip.Prefix{}, fmt.Errorf("loadBalancers.network: %q is not an IPv4 network like 10.0.96.0/20", c.LoadBalancers.Network)
	}
	if p != p.Masked() {
		return netip.Prefix{}, fmt.Errorf("loadBalancers.network: %q has host bits set, did you mean %s?", c.LoadBalancers.Network, p.Masked())
	}
	return p, nil
}

// Slots is the number of slots in the node network, slot 0 included.
func (c Config) Slots() int {
	p, err := c.NodePrefix()
	if err != nil || c.Nodes.SlotSize <= p.Bits() {
		return 0
	}
	return 1 << (c.Nodes.SlotSize - p.Bits())
}

// PoolBits is the prefix length of each slot's pool: the LoadBalancer network
// split into as many pools as there are slots.
func (c Config) PoolBits() int {
	lb, err := c.LoadBalancerPrefix()
	if err != nil || c.Slots() == 0 {
		return 0
	}
	return lb.Bits() + bitsFor(c.Slots())
}

type Talos struct {
	Version string `json:"version"`
	// The Image Factory schematic ID, from factory.talos.dev: which system
	// extensions the image has, like qemu-guest-agent. Empty for an
	// installer image of your own, with no schematic in its name.
	Schematic string `json:"schematic"`
	// The installer image, without the schematic and the tag: the installer
	// is <installerImage>/<schematic>:<version>, or
	// <installerImage>:<version> without a schematic.
	InstallerImage string `json:"installerImage"`
	// The disk Talos installs to.
	InstallDisk string `json:"installDisk"`
	// The URL of the Talos cloud controller manager manifest. Empty is the
	// newest CCM release for the Talos minor version, found at startup, see
	// ResolveCCMManifest.
	CCMManifest string `json:"ccmManifest"`
}

// Installer is the installer image, with the Talos version as its tag.
func (t Talos) Installer() string {
	image := t.InstallerImage
	if t.Schematic != "" {
		image += "/" + t.Schematic
	}
	return image + ":" + t.Version
}

// Kubernetes is the Kubernetes versions the create form offers. By default
// Forge looks them up: the newest patch of each of the newest Minors minor
// versions the Talos version supports, from Talos' kubelet images, see
// internal/kube/k8sversions.go. Versions is a fixed list instead.
type Kubernetes struct {
	// How many minor versions to offer, the newest the Talos version supports.
	Minors int `json:"minors"`
	// The version picked in the create form: a minor version, like v1.36, at
	// its newest offered patch, or an exact version. Empty is the newest.
	Default string `json:"default"`
	// A fixed list of versions, like v1.36.7, instead of looking them up.
	Versions []string `json:"versions,omitempty"`
}

// SortVersions sorts versions like v1.36.7 from the oldest to the newest.
func SortVersions(vs []string) {
	slices.SortStableFunc(vs, func(a, b string) int {
		return cmp.Compare(versionKey(a), versionKey(b))
	})
}

// PickVersion is the version of offered that want names: the newest patch of
// a minor version like v1.36, or an exact version. Without want, or when it
// isn't offered, it is the newest offered.
func PickVersion(offered []string, want string) string {
	best := ""
	for _, v := range offered {
		if want != "" && !versionMatches(v, want) {
			continue
		}
		if best == "" || versionKey(v) > versionKey(best) {
			best = v
		}
	}
	if best == "" && want != "" {
		return PickVersion(offered, "")
	}
	return best
}

// versionMatches reports whether v, like v1.36.7, is want: the same version,
// or a patch of a minor version like v1.36.
func versionMatches(v, want string) bool {
	return v == want || strings.HasPrefix(v, want+".")
}

// TalosKubernetes is the range of Kubernetes minor versions a Talos version
// supports, if Forge knows it.
func TalosKubernetes(talos string) (lowest, highest int, known bool) {
	m := versionRe.FindStringSubmatch(talos)
	if m == nil {
		return 0, 0, false
	}
	minor, _ := strconv.Atoi(m[1])
	r, ok := talosKubernetes[minor]
	return r[0], r[1], ok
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

var defaultRe = regexp.MustCompile(`^v1\.\d+(\.\d+)?$`)

// checkKubernetesVersions refuses Kubernetes versions the Talos version
// doesn't support. A Talos version missing from talosKubernetes isn't checked.
func checkKubernetesVersions(talos string, versions []string) error {
	m := versionRe.FindStringSubmatch(talos)
	if m == nil {
		return fmt.Errorf("talos.version %q isn't a version like v1.14.7", talos)
	}
	talosMinor, _ := strconv.Atoi(m[1])
	supported, known := talosKubernetes[talosMinor]
	for _, v := range versions {
		m := versionRe.FindStringSubmatch(v)
		if m == nil {
			return fmt.Errorf("kubernetes.versions: %q isn't a version like v1.36.7", v)
		}
		minor, _ := strconv.Atoi(m[1])
		if known && (minor < supported[0] || minor > supported[1]) {
			return fmt.Errorf("kubernetes.versions: Talos %s supports Kubernetes 1.%d to 1.%d, not %s",
				talos, supported[0], supported[1], v)
		}
	}
	return nil
}

// BGP is how the nodes announce the LoadBalancer pools, with Cilium's BGP
// control plane.
type BGP struct {
	// The nodes' ASN.
	LocalASN int64  `json:"localASN"`
	Peers    []Peer `json:"peers"`
	Timers   Timers `json:"timers"`
}

// Charts are the Helm charts of the add-ons. Each shared HelmChartProxy
// follows its chart, so a new version here upgrades every cluster.
type Charts struct {
	Cilium      Chart `json:"cilium"`
	CertManager Chart `json:"certManager"`
	// The default Gateway, in every cluster.
	Gateway Chart `json:"gateway"`
	// The OIDC discovery add-on, per cluster, see internal/kube/issuer.go.
	OIDCDiscovery Chart `json:"oidcDiscovery"`
	// The NetBird proxy operator, with NETBIRD_API_KEY.
	NetBirdProxyOperator Chart `json:"netbirdProxyOperator"`
}

// Chart is a Helm chart in a chart repository.
type Chart struct {
	Repo    string `json:"repo"`
	Name    string `json:"name"`
	Version string `json:"version"`
}

// NetBird is the NetBird proxy operator, which publishes Services through the
// NetBird reverse proxy. It is installed in every cluster when Enabled is
// set, which needs the API key, in the NETBIRD_API_KEY environment variable.
type NetBird struct {
	// Enabled installs the NetBird proxy operator. Off by default: turning it
	// off uninstalls it, once no cluster publishes anything through it.
	Enabled bool `json:"enabled"`
	// The NetBird management URL. Empty is NetBird Cloud.
	ManagementURL string `json:"managementURL"`
	// The access token of a NetBird service user, from NETBIRD_API_KEY.
	APIKey string `json:"-"`
	// A domain the NetBird reverse proxy serves. The whoami demo suggests
	// whoami-<cluster>.<proxyDomain>.
	ProxyDomain string `json:"proxyDomain"`
	// OIDCDiscovery limits who may reach the public OIDC discovery endpoints.
	OIDCDiscovery ProxyAccess `json:"oidcDiscovery"`
}

// ProxyAccess limits who may connect to a NetBird proxy service.
type ProxyAccess struct {
	// CrowdSec IP reputation: off, observe or enforce. Empty is off. Needs a
	// proxy domain that supports CrowdSec.
	CrowdSec string `json:"crowdsec,omitempty"`
	// Rules allow or block a country, an IP address or a CIDR block. With an
	// allow rule of a kind, only what such rules allow may connect, like only
	// the allowed countries.
	Rules []AccessRule `json:"rules,omitempty"`
}

// AccessRule allows or blocks one country, IP address or CIDR block.
type AccessRule struct {
	// Action is allow or block.
	Action string `json:"action"`
	// One of: a country as an ISO 3166-1 alpha-2 code, like DK, an IP
	// address, or a CIDR block.
	Country string `json:"country,omitempty"`
	IP      string `json:"ip,omitempty"`
	CIDR    string `json:"cidr,omitempty"`
}

var countryRe = regexp.MustCompile(`^[A-Z]{2}$`)

func (a ProxyAccess) validate(field string) []error {
	var errs []error
	add := func(format string, args ...any) { errs = append(errs, fmt.Errorf(format, args...)) }
	if a.CrowdSec != "" && !slices.Contains([]string{"off", "observe", "enforce"}, a.CrowdSec) {
		add("%s.crowdsec: %q must be off, observe or enforce", field, a.CrowdSec)
	}
	for i, r := range a.Rules {
		f := fmt.Sprintf("%s.rules[%d]", field, i)
		if r.Action != "allow" && r.Action != "block" {
			add("%s.action: %q must be allow or block", f, r.Action)
		}
		set := 0
		for _, v := range []string{r.Country, r.IP, r.CIDR} {
			if v != "" {
				set++
			}
		}
		if set != 1 {
			add("%s needs exactly one of country, ip or cidr", f)
			continue
		}
		switch {
		case r.Country != "" && !countryRe.MatchString(r.Country):
			add("%s.country: %q isn't a country code like DK", f, r.Country)
		case r.IP != "":
			if _, err := netip.ParseAddr(r.IP); err != nil {
				add("%s.ip: %q isn't an IP address", f, r.IP)
			}
		case r.CIDR != "":
			if _, err := netip.ParsePrefix(r.CIDR); err != nil {
				add("%s.cidr: %q isn't a CIDR block like 203.0.113.0/24", f, r.CIDR)
			}
		}
	}
	return errs
}

// Restrictions are the rules as the NetBird proxy takes them, the
// ProxyService's accessRestrictions: lists of allowed and blocked countries
// and CIDR blocks, an IP address as a CIDR block of one. Empty when there is
// nothing to restrict.
func (a ProxyAccess) Restrictions() map[string]any {
	out := map[string]any{}
	add := func(key, value string) {
		list, _ := out[key].([]string)
		if !slices.Contains(list, value) {
			out[key] = append(list, value)
		}
	}
	for _, r := range a.Rules {
		switch {
		case r.Country != "":
			add(r.Action+"edCountries", r.Country)
		case r.IP != "":
			if ip, err := netip.ParseAddr(r.IP); err == nil {
				add(r.Action+"edCidrs", netip.PrefixFrom(ip, ip.BitLen()).String())
			}
		case r.CIDR != "":
			if p, err := netip.ParsePrefix(r.CIDR); err == nil {
				add(r.Action+"edCidrs", p.Masked().String())
			}
		}
	}
	if a.CrowdSec != "" {
		out["crowdsec"] = a.CrowdSec
	}
	if len(out) == 0 {
		return nil
	}
	return out
}

// APIURL is the URL of the NetBird management API, NetBird Cloud by default.
func (n NetBird) APIURL() string {
	if n.ManagementURL == "" {
		return "https://api.netbird.io"
	}
	return strings.TrimRight(n.ManagementURL, "/")
}

// DNS is the zone the clusters' names are under: <anything>.<cluster>.<zone>
// is the address of the cluster's default Gateway. With no zone, the Gateways
// get no hostname. Forge answers DNS for the zone itself, and a DNS server
// forwards the zone to it, unless Server is false: then the records are made
// by hand.
type DNS struct {
	Zone string `json:"zone"`
	// Server is whether Forge answers DNS for the zone.
	Server bool `json:"server"`
}

// DNSServer reports whether Forge answers DNS for the zone.
func (c Config) DNSServer() bool {
	return c.DNS.Zone != "" && c.DNS.Server
}

// ACME is how the default Gateways get their certificates: from an ACME
// server, Let's Encrypt by default, with a DNS-01 challenge through any DNS
// provider cert-manager supports. With DNS01 set, the Gateways serve HTTPS,
// and redirect HTTP to it.
type ACME struct {
	// The ACME server, like Let's Encrypt's staging server while testing.
	Server string `json:"server"`
	// An email for the ACME account. Optional.
	Email string `json:"email"`
	// The DNS-01 solver, as cert-manager's Issuer takes it, like
	// {cloudflare: {apiTokenSecretRef: {name: acme-dns01, key: api-token}}}.
	// Forge doesn't read it, it goes to the capi-gateway chart as is.
	DNS01 map[string]any `json:"dns01,omitempty"`
	// Credentials are the keys of the Secret acme-dns01, which Forge puts in
	// each cluster for DNS01 to refer to. They come from the environment
	// variables ACME_DNS01_<KEY>: ACME_DNS01_API_TOKEN is the key api-token.
	Credentials map[string]string `json:"-"`
}

// ACMECredentialsPrefix starts the environment variables with the DNS
// provider's credentials.
const ACMECredentialsPrefix = "ACME_DNS01_"

// acmeCredentials reads the ACME_DNS01_<KEY> variables, like
// ACME_DNS01_API_TOKEN, as keys like api-token.
func acmeCredentials(environ []string) map[string]string {
	out := map[string]string{}
	for _, kv := range environ {
		name, value, ok := strings.Cut(kv, "=")
		if !ok || !strings.HasPrefix(name, ACMECredentialsPrefix) || len(name) == len(ACMECredentialsPrefix) {
			continue
		}
		key := strings.ToLower(strings.ReplaceAll(strings.TrimPrefix(name, ACMECredentialsPrefix), "_", "-"))
		out[key] = value
	}
	return out
}

// DNS01Provider is the DNS provider of the solver, like cloudflare, or "".
func (a ACME) DNS01Provider() string {
	var names []string
	for k := range a.DNS01 {
		// Solver options that aren't a provider.
		if k != "cnameStrategy" {
			names = append(names, k)
		}
	}
	slices.Sort(names)
	return strings.Join(names, ", ")
}

// GatewayTLS reports whether the Gateways serve HTTPS: they need a hostname,
// and a DNS-01 solver to prove the domain is ours.
func (c Config) GatewayTLS() bool {
	return c.DNS.Zone != "" && len(c.ACME.DNS01) > 0
}

// NetBirdEnabled reports whether the NetBird proxy operator is installed.
func (c Config) NetBirdEnabled() bool {
	return c.NetBird.Enabled && c.NetBird.APIKey != ""
}

// OIDCPublicAvailable reports whether a cluster's OIDC discovery endpoints
// can also be published through the NetBird reverse proxy, which each cluster
// chooses: that needs the NetBird proxy operator, and a proxy domain the
// issuer's hostnames are under.
func (c Config) OIDCPublicAvailable() bool {
	d := c.NetBird.ProxyDomain
	return c.NetBirdEnabled() && d != "" && c.DNS.Zone != "" &&
		(c.DNS.Zone == d || strings.HasSuffix(c.DNS.Zone, "."+d))
}

type Peer struct {
	Name    string `json:"name"`
	Address string `json:"address"`
	ASN     int64  `json:"asn"`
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
	MaxCores     int         `json:"maxCores"`
	MaxMemoryMiB int         `json:"maxMemoryMiB"`
	MaxDiskGB    int         `json:"maxDiskGB"`
}

// QEMUGuestAgentSchematic is the Image Factory schematic with only the
// qemu-guest-agent extension, which Proxmox needs to see a VM's addresses.
const QEMUGuestAgentSchematic = "ce4c980550dd2ab1b17bbf2b08801c7eb59418eafe8f279833297925d67c7515"

// FactoryInstaller is the Image Factory's installer image for Proxmox VMs.
const FactoryInstaller = "factory.talos.dev/nocloud-installer"

// kerwoodCharts is the repository of Forge's own charts.
const kerwoodCharts = "https://kerwood.github.io/helm-charts"

// Default returns the built-in settings, which fit a home network: only
// proxmox.templateID has to be set. Settings that follow from others are
// empty here, and derive fills them in.
func Default() Config {
	return Config{
		Namespace: "clusters",
		Proxmox: Proxmox{
			AllowedNodes:     []string{"proxmox"},
			Storage:          "local-zfs",
			Format:           "raw",
			Bridge:           "vmbr0",
			MemoryAdjustment: 85,
		},
		// A home router's usual network, and a private range for the
		// LoadBalancer IPs, which the router learns over BGP.
		Nodes: Nodes{
			Network:    "192.168.1.0/24",
			DNSServers: []string{"1.1.1.1", "8.8.8.8"},
			Interface:  "eth0",
			SlotSize:   28,
		},
		LoadBalancers: LoadBalancers{
			Network:  "10.200.0.0/20",
			Announce: AnnounceBGP,
			BGP: BGP{
				LocalASN: DefaultLocalASN,
				Timers:   Timers{ConnectRetryTimeSeconds: 5, HoldTimeSeconds: 9, KeepAliveTimeSeconds: 3},
			},
		},
		Talos: Talos{
			Version:        "v1.14.7",
			Schematic:      QEMUGuestAgentSchematic,
			InstallerImage: FactoryInstaller,
			InstallDisk:    "/dev/sda",
		},
		Kubernetes: Kubernetes{Minors: 3},
		Charts: Charts{
			Cilium:               Chart{Repo: kerwoodCharts, Name: "capi-cilium", Version: "1.1.1"},
			CertManager:          Chart{Repo: "https://charts.jetstack.io", Name: "cert-manager", Version: "v1.21.3"},
			Gateway:              Chart{Repo: kerwoodCharts, Name: "capi-gateway", Version: "1.1.0"},
			OIDCDiscovery:        Chart{Repo: kerwoodCharts, Name: "capi-oidc-discovery", Version: "1.1.0"},
			NetBirdProxyOperator: Chart{Repo: kerwoodCharts, Name: "netbird-proxy-operator", Version: "0.1.2"},
		},
		DNS: DNS{Server: true},
		ACME: ACME{
			Server: "https://acme-v02.api.letsencrypt.org/directory",
		},
		// 4 GB, the size Talos recommends. With 2 GB the node runs out of memory
		// while a new cluster comes up, since everything is scheduled on it until
		// the cloud controller manager has initialized the workers.
		ControlPlane: MachineSize{Cores: 2, MemoryMiB: 4096, DiskGB: 10},
		Workers: WorkerLimits{
			Default:      MachineSize{Cores: 2, MemoryMiB: 4096, DiskGB: 10},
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
	cfg.ACME.Credentials = acmeCredentials(os.Environ())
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
	// The template is on the first node VMs may be placed on.
	if p := &c.Proxmox; p.SourceNode == "" && len(p.AllowedNodes) > 0 {
		c.Proxmox.SourceNode = c.Proxmox.AllowedNodes[0]
	}
	// The gateway is the network's first address, like 192.168.1.1.
	if p, err := c.NodePrefix(); err == nil && c.Nodes.Gateway == "" {
		c.Nodes.Gateway = p.Addr().Next().String()
	}
	// With BGP, the nodes peer with the gateway by default.
	if b := &c.LoadBalancers.BGP; c.LoadBalancers.Announce == AnnounceBGP && len(b.Peers) == 0 && c.Nodes.Gateway != "" {
		b.Peers = []Peer{{Name: "router", Address: c.Nodes.Gateway, ASN: DefaultPeerASN}}
	}
}

// The default ASNs of the nodes and of the router they peer with: the first
// two private ASNs.
const (
	DefaultPeerASN  = 64512
	DefaultLocalASN = 64513
)

var schematicRe = regexp.MustCompile(`^[0-9a-f]{64}$`)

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
	if f := c.Proxmox.Format; !slices.Contains([]string{"raw", "qcow2", "vmdk"}, f) {
		add("proxmox.format: %q must be raw, qcow2 or vmdk", f)
	}
	errs = append(errs, c.validateNetworks()...)
	errs = append(errs, c.validateMachines()...)

	required("talos.installerImage", c.Talos.InstallerImage)
	if c.Talos.Schematic == "" && c.Talos.InstallerImage == FactoryInstaller {
		add("talos.schematic is required with the Image Factory's installer, the schematic ID from factory.talos.dev")
	} else if c.Talos.Schematic != "" && !schematicRe.MatchString(c.Talos.Schematic) {
		add("talos.schematic: %q is not a schematic ID, 64 hex characters", c.Talos.Schematic)
	}
	if strings.Contains(c.Talos.InstallerImage, "@") || strings.Contains(path.Base(c.Talos.InstallerImage), ":") {
		add("talos.installerImage: %q must be without a tag, which is the Talos version", c.Talos.InstallerImage)
	}
	required("talos.installDisk", c.Talos.InstallDisk)
	httpURL("talos.ccmManifest", c.Talos.CCMManifest)

	if c.Kubernetes.Minors < 1 || c.Kubernetes.Minors > 10 {
		add("kubernetes.minors must be between 1 and 10")
	}
	if err := checkKubernetesVersions(c.Talos.Version, c.Kubernetes.Versions); err != nil {
		errs = append(errs, err)
	}
	if d := c.Kubernetes.Default; d != "" {
		if !defaultRe.MatchString(d) {
			add("kubernetes.default: %q isn't a version like v1.36 or v1.36.7", d)
		} else if len(c.Kubernetes.Versions) > 0 && !slices.ContainsFunc(c.Kubernetes.Versions, func(v string) bool { return versionMatches(v, d) }) {
			add("kubernetes.default: %s isn't one of kubernetes.versions", d)
		}
	}

	// Only used with BGP.
	if c.LoadBalancers.Announce == AnnounceBGP {
		errs = append(errs, c.LoadBalancers.BGP.validate()...)
	}
	errs = append(errs, c.Charts.validate()...)

	httpURL("netbird.managementURL", c.NetBird.ManagementURL)
	errs = append(errs, c.NetBird.OIDCDiscovery.validate("netbird.oidcDiscovery")...)
	if c.NetBird.Enabled && c.NetBird.APIKey == "" {
		add("netbird.enabled needs a NetBird service user's token in NETBIRD_API_KEY")
	}
	httpURL("acme.server", c.ACME.Server)
	if len(c.ACME.Credentials) > 0 && len(c.ACME.DNS01) == 0 {
		add("%s variables are set, but acme.dns01 is empty, so nothing uses them", ACMECredentialsPrefix+"*")
	}
	if len(c.ACME.DNS01) > 0 {
		if c.DNS.Zone == "" {
			add("acme.dns01 is set, but there is no domain or dns.zone to get a certificate for")
		}
		required("acme.server", c.ACME.Server)
		if c.ACME.DNS01Provider() == "" {
			add("acme.dns01 has no DNS provider, like cloudflare or route53")
		}
		errs = append(errs, c.ACME.checkSecretRefs()...)
	}
	return errs
}

// The smallest VMs Talos runs on, from its system requirements. The create
// form takes worker memory in whole GB, so worker memory must be whole GB too.
const (
	minControlPlaneMemoryMiB = 2048
	minWorkerMemoryMiB       = 1024
	minDiskGB                = 10
)

// validateMachines checks the control plane's size, and the workers' default
// size and limits in the create form.
func (c Config) validateMachines() []error {
	var errs []error
	add := func(format string, args ...any) { errs = append(errs, fmt.Errorf(format, args...)) }
	atLeast := func(field string, value, min int, unit string) bool {
		if value < min {
			add("%s: %d is too small, the least is %d%s", field, value, min, unit)
			return false
		}
		return true
	}
	wholeGB := func(field string, value int) {
		if value%1024 != 0 {
			add("%s: %d must be whole GB, a multiple of 1024, since the create form takes GB", field, value)
		}
	}
	atMost := func(field string, value int, maxField string, max int) {
		if value > max {
			add("%s: %d is more than %s, %d", field, value, maxField, max)
		}
	}

	cp := c.ControlPlane
	atLeast("controlPlane.cores", cp.Cores, 1, "")
	atLeast("controlPlane.memoryMiB", cp.MemoryMiB, minControlPlaneMemoryMiB, " MiB, Talos' minimum for a control plane node")
	atLeast("controlPlane.diskGB", cp.DiskGB, minDiskGB, " GB, Talos' minimum")

	w := c.Workers
	maxCores := atLeast("workers.maxCores", w.MaxCores, 1, "")
	maxMemory := atLeast("workers.maxMemoryMiB", w.MaxMemoryMiB, minWorkerMemoryMiB, " MiB, Talos' minimum for a worker")
	if maxMemory {
		wholeGB("workers.maxMemoryMiB", w.MaxMemoryMiB)
	}
	maxDisk := atLeast("workers.maxDiskGB", w.MaxDiskGB, minDiskGB, " GB, Talos' minimum")

	d := w.Default
	if atLeast("workers.default.cores", d.Cores, 1, "") && maxCores {
		atMost("workers.default.cores", d.Cores, "workers.maxCores", w.MaxCores)
	}
	if atLeast("workers.default.memoryMiB", d.MemoryMiB, minWorkerMemoryMiB, " MiB, Talos' minimum for a worker") {
		wholeGB("workers.default.memoryMiB", d.MemoryMiB)
		if maxMemory {
			atMost("workers.default.memoryMiB", d.MemoryMiB, "workers.maxMemoryMiB", w.MaxMemoryMiB)
		}
	}
	if atLeast("workers.default.diskGB", d.DiskGB, minDiskGB, " GB, Talos' minimum") && maxDisk {
		atMost("workers.default.diskGB", d.DiskGB, "workers.maxDiskGB", w.MaxDiskGB)
	}
	return errs
}

// clusterRanges are the networks inside every cluster, Talos' defaults, which
// Forge doesn't change. An address in both one of them and Forge's networks
// could belong to two things at once in a cluster.
var clusterRanges = []struct {
	name   string
	prefix netip.Prefix
}{
	{"Service range", netip.MustParsePrefix("10.96.0.0/12")},
	{"pod range", netip.MustParsePrefix("10.244.0.0/16")},
}

// validateNetworks checks the node network, its slots and the LoadBalancer
// network.
func (c Config) validateNetworks() []error {
	var errs []error
	add := func(format string, args ...any) { errs = append(errs, fmt.Errorf(format, args...)) }
	n := c.Nodes
	if n.VLAN < 0 || n.VLAN > 4094 {
		add("nodes.vlan must be between 0 (untagged) and 4094")
	}
	if strings.TrimSpace(n.Interface) == "" {
		add("nodes.interface is required")
	}
	if len(n.DNSServers) == 0 {
		add("nodes.dnsServers needs at least one server")
	}
	for i, d := range n.DNSServers {
		if a, err := netip.ParseAddr(d); err != nil || !a.Is4() {
			add("nodes.dnsServers[%d]: %q is not an IPv4 address", i, d)
		}
	}

	nodes, err := c.NodePrefix()
	if n.Network == "" {
		add("nodes.network is required, like 10.5.30.0/24")
	} else if err != nil {
		errs = append(errs, err)
	}
	if n.SlotSize < 22 || n.SlotSize > 29 {
		add("nodes.slotSize must be between 22 and 29, a /29 has room for 3 nodes")
	} else if err == nil && c.Slots() < 2 {
		add("nodes.slotSize: a /%d node network has no room for /%d slots besides slot 0", nodes.Bits(), n.SlotSize)
	}

	gw, gwErr := netip.ParseAddr(n.Gateway)
	switch {
	case n.Gateway == "":
		// Only without a valid node network, which is reported above: the
		// gateway defaults to its first address.
	case gwErr != nil || !gw.Is4():
		add("nodes.gateway: %q is not an IPv4 address", n.Gateway)
	case err == nil && !nodes.Contains(gw):
		add("nodes.gateway: %s is outside the node network %s", gw, nodes)
	case err == nil && n.SlotSize >= 22 && n.SlotSize <= 29 && !netip.PrefixFrom(nodes.Addr(), n.SlotSize).Contains(gw):
		add("nodes.gateway: %s must be in slot 0, %s, since the other slots are for clusters", gw, netip.PrefixFrom(nodes.Addr(), n.SlotSize))
	}

	lb, lbErr := c.LoadBalancerPrefix()
	switch {
	case c.LoadBalancers.Network == "":
		add("loadBalancers.network is required, like 10.0.96.0/20")
	case lbErr != nil:
		errs = append(errs, lbErr)
	case err == nil && lb.Overlaps(nodes):
		add("loadBalancers.network: %s overlaps the node network %s", lb, nodes)
	case c.Slots() > 0 && c.PoolBits() > minPoolBits:
		add("loadBalancers.network: %s split into %d slots, slot 0 included, gives /%d pools, smaller than a /%d. Use a /%d or larger, or bigger slots.",
			lb, c.Slots(), c.PoolBits(), minPoolBits, minPoolBits-bitsFor(c.Slots()))
	}
	for _, r := range clusterRanges {
		if err == nil && nodes.Overlaps(r.prefix) {
			add("nodes.network: %s overlaps the clusters' %s %s", nodes, r.name, r.prefix)
		}
		if lbErr == nil && lb.Overlaps(r.prefix) {
			add("loadBalancers.network: %s overlaps the clusters' %s %s", lb, r.name, r.prefix)
		}
	}
	if a := c.LoadBalancers.Announce; a != AnnounceBGP && a != AnnounceL2 {
		add("loadBalancers.announce: %q must be bgp or l2", a)
	}
	return errs
}

// bitsFor is the number of bits that count to n.
func bitsFor(n int) int {
	b := 0
	for 1<<b < n {
		b++
	}
	return b
}

// maxASN is the largest ASN a peer can have: 4294967295 is reserved.
const maxASN = 4294967294

func validASN(field string, asn int64) error {
	switch {
	case asn == 0:
		return fmt.Errorf("%s is required", field)
	case asn < 1 || asn > maxASN:
		return fmt.Errorf("%s: %d is not an ASN, 1 to %d", field, asn, int64(maxASN))
	}
	return nil
}

// validate checks the BGP settings: an ASN, and peers with unique names and
// addresses.
func (b BGP) validate() []error {
	var errs []error
	if err := validASN("loadBalancers.bgp.localASN", b.LocalASN); err != nil {
		errs = append(errs, err)
	}
	if len(b.Peers) == 0 {
		errs = append(errs, fmt.Errorf("loadBalancers.bgp.peers needs at least one BGP peer"))
	}
	names, addrs := map[string]int{}, map[string]int{}
	for i, p := range b.Peers {
		field := fmt.Sprintf("loadBalancers.bgp.peers[%d]", i)
		if strings.TrimSpace(p.Name) == "" {
			errs = append(errs, fmt.Errorf("%s.name is required", field))
		} else if j, ok := names[p.Name]; ok {
			errs = append(errs, fmt.Errorf("%s.name: %q is also loadBalancers.bgp.peers[%d]'s name", field, p.Name, j))
		} else {
			names[p.Name] = i
		}
		if a, err := netip.ParseAddr(p.Address); err != nil || !a.Is4() {
			errs = append(errs, fmt.Errorf("%s.address: %q is not an IPv4 address", field, p.Address))
		} else if j, ok := addrs[a.String()]; ok {
			errs = append(errs, fmt.Errorf("%s.address: %s is also loadBalancers.bgp.peers[%d]'s address", field, a, j))
		} else {
			addrs[a.String()] = i
		}
		if err := validASN(field+".asn", p.ASN); err != nil {
			errs = append(errs, err)
		}
	}
	return errs
}

// validate checks that every chart has a repository, a name and a version.
func (c Charts) validate() []error {
	var errs []error
	for field, ch := range map[string]Chart{
		"cilium": c.Cilium, "certManager": c.CertManager, "gateway": c.Gateway,
		"oidcDiscovery": c.OIDCDiscovery, "netbirdProxyOperator": c.NetBirdProxyOperator,
	} {
		if u, err := url.Parse(ch.Repo); err != nil || (u.Scheme != "http" && u.Scheme != "https" && u.Scheme != "oci") || u.Host == "" {
			errs = append(errs, fmt.Errorf("charts.%s.repo: %q is not a chart repository URL", field, ch.Repo))
		}
		if strings.TrimSpace(ch.Name) == "" {
			errs = append(errs, fmt.Errorf("charts.%s.name is required", field))
		}
		if strings.TrimSpace(ch.Version) == "" {
			errs = append(errs, fmt.Errorf("charts.%s.version is required", field))
		}
	}
	slices.SortFunc(errs, func(a, b error) int { return strings.Compare(a.Error(), b.Error()) })
	return errs
}

// ACMESecret is the Secret Forge puts in each cluster with the DNS provider's
// credentials. The solver's secret references must use it.
const ACMESecret = "acme-dns01"

// checkSecretRefs checks the solver's secret references, the fields ending in
// SecretRef, like cloudflare.apiTokenSecretRef: they must name ACMESecret,
// with a key that an ACME_DNS01_<KEY> variable sets.
func (a ACME) checkSecretRefs() []error {
	var errs []error
	var walk func(path string, v any)
	walk = func(path string, v any) {
		m, ok := v.(map[string]any)
		if !ok {
			return
		}
		for k, child := range m {
			p := path + "." + k
			ref, isRef := child.(map[string]any)
			if !isRef || !strings.HasSuffix(k, "SecretRef") {
				walk(p, child)
				continue
			}
			if name, _ := ref["name"].(string); name != ACMESecret {
				errs = append(errs, fmt.Errorf("%s.name: %q must be %s, the Secret Forge puts in each cluster", p, name, ACMESecret))
				continue
			}
			key, _ := ref["key"].(string)
			if _, ok := a.Credentials[key]; !ok {
				env := ACMECredentialsPrefix + strings.ToUpper(strings.ReplaceAll(key, "-", "_"))
				errs = append(errs, fmt.Errorf("%s.key: %q isn't set, it comes from the variable %s", p, key, env))
			}
		}
	}
	walk("acme.dns01", a.DNS01)
	slices.SortFunc(errs, func(x, y error) int { return strings.Compare(x.Error(), y.Error()) })
	return errs
}
