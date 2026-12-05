// Package config holds the site settings that are the same for every cluster
// the console creates, such as the Proxmox template, the node network and the
// BGP peers. Settings that differ per cluster come from the create form.
package config

import (
	"fmt"
	"os"

	"sigs.k8s.io/yaml"
)

type Config struct {
	// The namespace in the management cluster that holds every cluster.
	Namespace    string       `json:"namespace"`
	Proxmox      Proxmox      `json:"proxmox"`
	Network      Network      `json:"network"`
	Talos        Talos        `json:"talos"`
	Kubernetes   Kubernetes   `json:"kubernetes"`
	Cilium       Cilium       `json:"cilium"`
	ControlPlane MachineSize  `json:"controlPlane"`
	Workers      WorkerLimits `json:"workers"`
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
	Versions []string `json:"versions"`
}

type Cilium struct {
	ChartRepo    string `json:"chartRepo"`
	ChartName    string `json:"chartName"`
	ChartVersion string `json:"chartVersion"`
	LocalASN     int    `json:"localASN"`
	Peers        []Peer `json:"peers"`
	Timers       Timers `json:"timers"`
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

// Default returns the settings of the homelab-1 setup.
func Default() Config {
	return Config{
		Namespace: "clusters",
		Proxmox: Proxmox{
			AllowedNodes:     []string{"proxmox"},
			SourceNode:       "proxmox",
			TemplateID:       112,
			Storage:          "local-zfs",
			Format:           "raw",
			Bridge:           "vmbr0",
			VLAN:             30,
			MemoryAdjustment: 85,
		},
		Network: Network{
			Prefix:           24,
			Gateway:          "10.5.30.1",
			DNSServers:       []string{"10.5.10.53"},
			Link:             "eth0",
			LoadBalancerBase: "10.0.100.0",
		},
		Talos: Talos{
			Version:        "v1.14.7",
			InstallerImage: "factory.talos.dev/nocloud-installer/ce4c980550dd2ab1b17bbf2b08801c7eb59418eafe8f279833297925d67c7515",
			InstallDisk:    "/dev/sda",
			CCMManifest:    "https://raw.githubusercontent.com/siderolabs/talos-cloud-controller-manager/v1.14.0/docs/deploy/cloud-controller-manager.yml",
		},
		Kubernetes: Kubernetes{
			Versions: []string{"v1.36.7"},
		},
		Cilium: Cilium{
			ChartRepo:    "https://kerwood.github.io/helm-charts",
			ChartName:    "capi-cilium",
			ChartVersion: "1.0.1",
			LocalASN:     64513,
			Peers:        []Peer{{Name: "router", Address: "10.5.30.1", ASN: 64512}},
			Timers:       Timers{ConnectRetryTimeSeconds: 5, HoldTimeSeconds: 9, KeepAliveTimeSeconds: 3},
		},
		ControlPlane: MachineSize{Cores: 2, MemoryMiB: 2048, DiskGB: 10},
		Workers: WorkerLimits{
			Default:      MachineSize{Cores: 2, MemoryMiB: 4096, DiskGB: 10},
			MaxReplicas:  10, // A slot has room for 11 nodes, including the control plane.
			MaxCores:     16,
			MaxMemoryMiB: 65536,
			MaxDiskGB:    500,
		},
	}
}

// Load reads the config file on top of the defaults. An empty path returns the defaults.
func Load(path string) (Config, error) {
	cfg := Default()
	if path == "" {
		return cfg, nil
	}
	data, err := os.ReadFile(path)
	if err != nil {
		return cfg, fmt.Errorf("reading config: %w", err)
	}
	if err := yaml.UnmarshalStrict(data, &cfg); err != nil {
		return cfg, fmt.Errorf("parsing config %s: %w", path, err)
	}
	if len(cfg.Kubernetes.Versions) == 0 {
		return cfg, fmt.Errorf("config: kubernetes.versions must have at least one version")
	}
	return cfg, nil
}
