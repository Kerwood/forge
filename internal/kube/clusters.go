package kube

import (
	"context"
	"fmt"
	"regexp"
	"sort"
	"strings"
	"time"

	corev1 "k8s.io/api/core/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/apis/meta/v1/unstructured"
	"sigs.k8s.io/controller-runtime/pkg/client"
)

// Status is the overall state of a cluster, as shown in the UI.
type Status string

const (
	StatusProvisioning Status = "Provisioning"
	StatusReady        Status = "Ready"
	StatusUpdating     Status = "Updating"
	StatusDegraded     Status = "Degraded"
	StatusDeleting     Status = "Deleting"
)

// ReadyAtAnnotation is set on a Cluster the first time it is Ready. Before
// that, a cluster that isn't Available is still being created, not Degraded.
const ReadyAtAnnotation = "forge/ready-at"

type ClusterView struct {
	Namespace string
	Name      string
	// Slot and LoadBalancer are set on clusters the console created.
	Slot         string
	LoadBalancer string
	// GatewayIP and GatewayHostname are the cluster's default Gateway, see
	// gateway.go. The hostname is empty without a DNS zone.
	GatewayIP       string
	GatewayHostname string
	// GatewayTLS is true when the default Gateway serves HTTPS, and
	// GatewayCert is its certificate, nil until cert-manager has one.
	GatewayTLS  bool
	GatewayCert *CertView
	// Hubble's relay and UI, and the UI's hostname on the default Gateway,
	// empty without a DNS zone.
	Hubble     HubbleView
	HubbleHost string
	// OIDC is the OIDC discovery add-on, see issuer.go.
	OIDC OIDCView
	// NetBird is whether the NetBird proxy operator is turned on in Forge.
	NetBird bool
	// Announce is how the LoadBalancer IPs are announced, bgp or l2.
	Announce string
	Phase    string
	Status   Status
	// Message explains a status that isn't Ready.
	Message  string
	Endpoint string
	Version  string
	Created  time.Time

	ControlPlaneReady   int64
	ControlPlaneDesired int64
	WorkersReady        int64
	WorkersDesired      int64

	// Scaling is true while the control plane or the workers are changing.
	// CanScale is true when they may be scaled, and ScaleHint says why not.
	Scaling   bool
	CanScale  bool
	ScaleHint string
	// ControlPlaneChanging is true while control plane nodes are added,
	// removed or not ready. CiliumRestartPending is true when the Cilium
	// operator is to be restarted once that is done, see ciliumrestart.go.
	ControlPlaneChanging bool
	CiliumRestartPending bool
	// UpgradingTo is the version an upgrade in progress goes to, see
	// upgrade.go. UpgradeTargets are the versions it can be upgraded to.
	UpgradingTo    string
	UpgradeTargets []string
	// HA is true with 3 control plane nodes. MaxWorkers is the most workers
	// with the current control plane, MaxWorkersHA with HA.
	HA           bool
	MaxWorkers   int
	MaxWorkersHA int

	// The add-ons the shared HelmChartProxies install, in addonNames order,
	// and Cilium, which has its own tile.
	Addons []Addon
	Cilium Addon

	// The whoami demo, and the domain the form suggests for the NetBird proxy.
	Demo       DemoView
	DemoDomain string
	// DemoHost is the demo's hostname on the default Gateway, or empty
	// without a DNS zone.
	DemoHost string

	// Kubeconfig and Talosconfig are true once their Secrets exist, so the
	// files can be downloaded. Only set on the cluster page.
	Kubeconfig  bool
	Talosconfig bool

	// Timeline is how far the cluster got on its way up, and when.
	Timeline []TimelineStep
	// WasReady is true once the cluster has been Ready, see ReadyAtAnnotation.
	WasReady bool

	// WarningsSince is when the cluster first became Ready. Warnings only
	// holds the events that last happened after it. Zero before that, when
	// Warnings holds all of them.
	WarningsSince time.Time

	Machines []MachineView

	// BGPPeers are the sessions in the workload cluster. BGPState is the
	// state of the connection to it, and BGPError why it failed.
	BGPPeers []BGPPeerView
	BGPState RemoteState
	BGPError string

	// Warnings are the Warning events in the workload cluster, newest first.
	Warnings []EventView
}

// BGPEstablished returns how many sessions are established.
func (c ClusterView) BGPEstablished() int {
	n := 0
	for _, p := range c.BGPPeers {
		if p.State == "established" {
			n++
		}
	}
	return n
}

type MachineView struct {
	Name     string
	Role     string
	Phase    string
	Ready    bool
	Created  time.Time
	Address  string
	NodeName string
	Version  string
	Message  string

	// From the node: the Talos version, like v1.14.7, the kernel and the
	// containerd version.
	Talos      string
	Kernel     string
	Containerd string

	// Capacity is what the node offers to pods.
	Capacity NodeCapacity

	// From the ProxmoxMachine: the VM and its size.
	VMID      int64
	Cores     int64
	MemoryMiB int64
	DiskGB    int64

	// BGP is the state of the node's BGP sessions, empty for nodes without
	// BGP, like the control plane. BGPSince is when they were established,
	// and BGPPeers describes the peers.
	BGP      string
	BGPSince time.Time
	BGPPeers string
}

func (c ClusterView) Key() string { return c.Namespace + "/" + c.Name }

// Clusters returns every Cluster in the clusters namespace, sorted by name.
func (k *Kube) Clusters(ctx context.Context) ([]ClusterView, error) {
	list := newList(ClusterGVK)
	if err := k.cache.List(ctx, list, client.InNamespace(k.config.Namespace)); err != nil {
		return nil, err
	}
	views := make([]ClusterView, 0, len(list.Items))
	for i := range list.Items {
		v, err := k.view(ctx, &list.Items[i])
		if err != nil {
			return nil, err
		}
		views = append(views, v)
	}
	sort.Slice(views, func(i, j int) bool { return views[i].Key() < views[j].Key() })
	return views, nil
}

// Cluster returns one cluster, or nil if it doesn't exist.
func (k *Kube) Cluster(ctx context.Context, name string) (*ClusterView, error) {
	u := newObject(ClusterGVK)
	if err := k.cache.Get(ctx, client.ObjectKey{Namespace: k.config.Namespace, Name: name}, u); err != nil {
		return nil, client.IgnoreNotFound(err)
	}
	v, err := k.view(ctx, u)
	if err != nil {
		return nil, err
	}
	v.Kubeconfig = k.secretExists(ctx, name+"-kubeconfig")
	v.Talosconfig = k.secretExists(ctx, name+"-talosconfig")
	return &v, nil
}

// secretExists reports whether a Secret exists in the clusters namespace. It
// reads only the metadata, not the data.
func (k *Kube) secretExists(ctx context.Context, name string) bool {
	m := &metav1.PartialObjectMetadata{}
	m.SetGroupVersionKind(corev1.SchemeGroupVersion.WithKind("Secret"))
	return k.client.Get(ctx, client.ObjectKey{Namespace: k.config.Namespace, Name: name}, m) == nil
}

func (k *Kube) view(ctx context.Context, c *unstructured.Unstructured) (ClusterView, error) {
	v := ClusterView{
		Namespace:    c.GetNamespace(),
		Name:         c.GetName(),
		Slot:         c.GetLabels()[SlotLabel],
		LoadBalancer: c.GetAnnotations()[LoadBalancerAnnotation],
		GatewayIP:    c.GetAnnotations()[GatewayIPAnnotation],
		Created:      c.GetCreationTimestamp().Time,
		Phase:        str(c, "status", "phase"),
		Endpoint:     str(c, "spec", "controlPlaneEndpoint", "host"),

		ControlPlaneReady:   num(c, "status", "controlPlane", "readyReplicas"),
		ControlPlaneDesired: num(c, "status", "controlPlane", "desiredReplicas"),
		WorkersReady:        num(c, "status", "workers", "readyReplicas"),
		WorkersDesired:      num(c, "status", "workers", "desiredReplicas"),
	}

	sel := client.MatchingLabels{ClusterNameLabel: v.Name}
	machines := newList(MachineGVK)
	if err := k.cache.List(ctx, machines, client.InNamespace(v.Namespace), sel); err != nil {
		return v, err
	}
	pms := newList(ProxmoxMachineGVK)
	if err := k.cache.List(ctx, pms, client.InNamespace(v.Namespace), sel); err != nil {
		return v, err
	}
	proxmoxMachines := map[string]*unstructured.Unstructured{}
	for i := range pms.Items {
		proxmoxMachines[pms.Items[i].GetName()] = &pms.Items[i]
	}
	for i := range machines.Items {
		m := &machines.Items[i]
		mv := MachineView{
			Name:     m.GetName(),
			Role:     "worker",
			Phase:    str(m, "status", "phase"),
			Created:  m.GetCreationTimestamp().Time,
			NodeName: str(m, "status", "nodeRef", "name"),
			Version:  str(m, "spec", "version"),
		}
		if _, ok := m.GetLabels()["cluster.x-k8s.io/control-plane"]; ok {
			mv.Role = "control plane"
			if v.Version == "" {
				v.Version = mv.Version
			}
		}
		mv.Ready, mv.Message = condition(m, "Ready")
		mv.Talos = talosVersion(str(m, "status", "nodeInfo", "osImage"))
		mv.Kernel = str(m, "status", "nodeInfo", "kernelVersion")
		mv.Containerd = strings.TrimPrefix(str(m, "status", "nodeInfo", "containerRuntimeVersion"), "containerd://")
		if pm, ok := proxmoxMachines[str(m, "spec", "infrastructureRef", "name")]; ok {
			mv.VMID = num(pm, "spec", "virtualMachineID")
			mv.Cores = num(pm, "spec", "numCores") * max(1, num(pm, "spec", "numSockets"))
			mv.MemoryMiB = num(pm, "spec", "memoryMiB")
			mv.DiskGB = num(pm, "spec", "disks", "bootVolume", "sizeGb")
		}
		addrs, _, _ := unstructured.NestedSlice(m.Object, "status", "addresses")
		for _, a := range addrs {
			if am, ok := a.(map[string]any); ok && am["type"] == "InternalIP" {
				mv.Address, _ = am["address"].(string)
			}
		}
		v.Machines = append(v.Machines, mv)
	}
	sort.Slice(v.Machines, func(i, j int) bool {
		if v.Machines[i].Role != v.Machines[j].Role {
			return v.Machines[i].Role == "control plane"
		}
		return v.Machines[i].Name < v.Machines[j].Name
	})

	hrps := newList(HelmReleaseProxyGVK)
	if err := k.cache.List(ctx, hrps, client.InNamespace(v.Namespace), sel); err != nil {
		return v, err
	}
	var ciliumReadyAt time.Time
	releases := map[string]*unstructured.Unstructured{}
	for i := range hrps.Items {
		h := &hrps.Items[i]
		releases[str(h, "spec", "releaseName")] = h
	}
	readAddon := func(name, release string) Addon {
		a := Addon{Name: name}
		if h := releases[release]; h != nil {
			a = addon(name, h)
			if info, ok := k.remotes.release(v.Name, a.Namespace, release, num(h, "status", "revision")); ok {
				a.Chart, a.Version = info.Chart, info.Version
			}
		}
		return a
	}
	v.Cilium = readAddon("Cilium", "cilium")
	if h := releases["cilium"]; h != nil && v.Cilium.Ready {
		ciliumReadyAt = conditionTime(h, "Ready")
	}
	v.OIDC = OIDCView{
		Issuer:          c.GetAnnotations()[IssuerAnnotation],
		Enabled:         c.GetLabels()[OIDCDiscoveryLabel] == "true",
		Public:          k.config.OIDCPublicAvailable() && c.GetAnnotations()[OIDCPublicAnnotation] == "true",
		PublicAvailable: k.config.OIDCPublicAvailable(),
		Unavailable:     k.oidcUnavailable(v.Name, c.GetAnnotations()),
		Addon:           readAddon("OIDC Discovery", oidcDiscoveryRelease),
	}
	for _, n := range addonNames {
		// OIDC discovery is only listed when the cluster has it, and the
		// NetBird proxy operator when it is turned on, or still installed.
		if n.release == oidcDiscoveryRelease && !v.OIDC.Enabled && !v.OIDC.Addon.Installed {
			continue
		}
		if n.release == "netbird-proxy-operator" && !k.config.NetBirdEnabled() && releases[n.release] == nil {
			continue
		}
		a := readAddon(n.name, n.release)
		a.Description = strings.NewReplacer("<cluster>", v.Name, "<zone>", k.config.DNS.Zone).Replace(n.description)
		v.Addons = append(v.Addons, a)
	}

	remote := k.remotes.data(v.Name)
	v.BGPPeers, v.BGPState, v.BGPError, v.Warnings = remote.Peers, remote.State, remote.Error, remote.Warnings
	v.Demo = remote.Demo
	v.GatewayCert = remote.GatewayCert
	v.Hubble = HubbleView{
		Enabled: c.GetAnnotations()[HubbleAnnotation] == "true",
		Running: remote.HubbleRunning,
		Ready:   remote.HubbleReady,
	}
	if z := k.config.DNS.Zone; z != "" && v.GatewayIP != "" {
		v.HubbleHost = HubbleHost(v.Name, z)
	}
	v.Demo.DefaultGatewayTLS = k.config.GatewayTLS()
	if z := k.config.DNS.Zone; z != "" {
		v.DemoHost = DemoHost(v.Name, z)
	}
	v.NetBird = k.config.NetBirdEnabled()
	v.Announce = clusterAnnounce(c)
	if d := k.config.NetBird.ProxyDomain; d != "" && v.NetBird {
		v.DemoDomain = "whoami-" + v.Name + "." + d
	}
	for i := range v.Machines {
		m := &v.Machines[i]
		m.Capacity = remote.Nodes[m.NodeName]
		if v.BGPState != RemoteUnavailable {
			setMachineBGP(m, v.BGPPeers)
		}
	}
	readyAt, _ := time.Parse(time.RFC3339, c.GetAnnotations()[ReadyAtAnnotation])
	v.Timeline = timeline(c, ciliumReadyAt, readyAt)
	// Warnings from before the cluster first became Ready are the normal
	// noise of it coming up, like pods waiting for a node or probes failing
	// while Cilium starts. Until then, all are shown.
	if !readyAt.IsZero() {
		v.WarningsSince = readyAt
		v.Warnings = warningsSince(v.Warnings, readyAt)
	}
	_, v.WasReady = c.GetAnnotations()[ReadyAtAnnotation]
	available, msg := condition(c, "Available")
	changing := isTrue(c, "ScalingUp") || isTrue(c, "ScalingDown") || isTrue(c, "RollingOut")
	v.Scaling = scaling(
		v.ControlPlaneDesired, num(c, "status", "controlPlane", "replicas"),
		v.WorkersDesired, num(c, "status", "workers", "replicas"), v.Machines, time.Now(), changing)
	// While scaling, the cluster is Updating: when nodes are added it isn't
	// Available until they are, which isn't Degraded, and when nodes are
	// removed it stays Available, which shouldn't look done.
	upgrading := c.GetAnnotations()[UpgradeAnnotation] != ""
	v.Status = clusterStatus(c.GetDeletionTimestamp() != nil, available, v.Cilium.Ready, v.WasReady, changing || v.Scaling || upgrading)
	v.ControlPlaneChanging = controlPlaneChanging(v.ControlPlaneDesired, num(c, "status", "controlPlane", "replicas"), v.ControlPlaneReady, v.Machines)
	_, v.CiliumRestartPending = c.GetAnnotations()[CiliumRestartAnnotation]
	v.UpgradingTo = c.GetAnnotations()[UpgradeAnnotation]
	v.UpgradeTargets = UpgradeTargets(k.KubernetesVersions(), v.Version)
	if v.GatewayIP != "" {
		v.GatewayHostname = GatewayHostname(v.Name, k.config.DNS.Zone)
		v.GatewayTLS = k.config.GatewayTLS()
	}
	v.HA = v.ControlPlaneDesired >= HAControlPlaneReplicas
	v.MaxWorkers = MaxWorkers(k.config, int(v.ControlPlaneDesired))
	v.MaxWorkersHA = MaxWorkers(k.config, HAControlPlaneReplicas)
	switch {
	case v.Status == StatusDeleting:
		v.ScaleHint = "The cluster is being deleted."
	case v.UpgradingTo != "":
		v.ScaleHint = "The cluster is being upgraded to " + v.UpgradingTo + "."
	case v.Scaling:
		v.ScaleHint = "The cluster is scaling. Try again when it is done."
	case v.Status != StatusReady:
		v.ScaleHint = "Available once the cluster is ready."
	default:
		v.CanScale = true
	}
	if v.Status == StatusDegraded {
		v.Message = msg
	}
	return v, nil
}

// setMachineBGP sums up the sessions of a machine's node. Every node normally
// has one session, with the router. With more, the state is established only
// when all of them are, and otherwise the state of the first one that isn't.
func setMachineBGP(m *MachineView, peers []BGPPeerView) {
	if m.NodeName == "" {
		return
	}
	var names []string
	for _, p := range peers {
		if p.Node != m.NodeName {
			continue
		}
		names = append(names, fmt.Sprintf("%s %s, AS %d → %d", p.Peer, p.PeerAddress, p.LocalASN, p.PeerASN))
		state := p.State
		if state == "" {
			state = "unknown"
		}
		switch {
		case m.BGP == "":
			m.BGP, m.BGPSince = state, p.Established
		case m.BGP == "established" && state != "established":
			m.BGP, m.BGPSince = state, time.Time{}
		case m.BGP == "established" && p.Established.After(m.BGPSince):
			m.BGPSince = p.Established
		}
	}
	m.BGPPeers = strings.Join(names, "\n")
}

// clusterStatus is the overall status shown in the UI.
func clusterStatus(deleting, available, ciliumReady, wasReady, changing bool) Status {
	switch {
	case deleting:
		return StatusDeleting
	case changing && wasReady:
		// Scaling or rolling out, also while the cluster stays available,
		// like when control plane nodes are removed.
		return StatusUpdating
	case available && ciliumReady:
		return StatusReady
	case !wasReady:
		// Still being created, including the Cilium install.
		return StatusProvisioning
	default:
		return StatusDegraded
	}
}

// TimelineStep is one step of a cluster on its way up. At is zero until the
// step is done.
type TimelineStep struct {
	Name string
	At   time.Time
}

func (s TimelineStep) Done() bool { return !s.At.IsZero() }

// timeline builds the steps from the Cluster's conditions, the Cilium
// release and the first time the cluster was Ready. A condition's time is
// its last transition, so a step that goes back to false is shown as not
// done again.
func timeline(c *unstructured.Unstructured, ciliumReadyAt, readyAt time.Time) []TimelineStep {
	at := func(cond string) time.Time {
		if !isTrue(c, cond) {
			return time.Time{}
		}
		return conditionTime(c, cond)
	}
	if readyAt.IsZero() && isTrue(c, "Available") && !ciliumReadyAt.IsZero() {
		// Ready, but not marked yet: the same time markReady will record.
		readyAt = laterOf(conditionTime(c, "Available"), ciliumReadyAt)
	}
	return []TimelineStep{
		{Name: "Created", At: c.GetCreationTimestamp().Time},
		{Name: "Infrastructure", At: at("InfrastructureReady")},
		{Name: "Control plane", At: at("ControlPlaneInitialized")},
		{Name: "Cilium", At: ciliumReadyAt},
		{Name: "Workers", At: at("WorkersAvailable")},
		{Name: "Ready", At: readyAt},
	}
}

// readyTime is when every step before Ready was done, the time a cluster
// became Ready. Zero if a step isn't done.
func readyTime(steps []TimelineStep) time.Time {
	var t time.Time
	for _, s := range steps {
		if s.Name == "Ready" {
			if s.Done() {
				return s.At
			}
			continue
		}
		if !s.Done() {
			return time.Time{}
		}
		t = laterOf(t, s.At)
	}
	return t
}

func laterOf(a, b time.Time) time.Time {
	if b.After(a) {
		return b
	}
	return a
}

// conditionTime returns when a condition last changed.
func conditionTime(u *unstructured.Unstructured, condType string) time.Time {
	conds, _, _ := unstructured.NestedSlice(u.Object, "status", "conditions")
	for _, c := range conds {
		cm, ok := c.(map[string]any)
		if !ok || cm["type"] != condType {
			continue
		}
		s, _ := cm["lastTransitionTime"].(string)
		t, _ := time.Parse(time.RFC3339, s)
		return t
	}
	return time.Time{}
}

var talosRe = regexp.MustCompile(`Talos \((v[^)]+)\)`)

// talosVersion reads the version from a node's OS image, like "Talos (v1.14.7)".
func talosVersion(osImage string) string {
	if m := talosRe.FindStringSubmatch(osImage); m != nil {
		return m[1]
	}
	return osImage
}

func isTrue(u *unstructured.Unstructured, condType string) bool {
	ok, _ := condition(u, condType)
	return ok
}

// condition returns whether a condition is True, and its message.
func condition(u *unstructured.Unstructured, condType string) (bool, string) {
	conds, _, _ := unstructured.NestedSlice(u.Object, "status", "conditions")
	for _, c := range conds {
		cm, ok := c.(map[string]any)
		if !ok || cm["type"] != condType {
			continue
		}
		msg, _ := cm["message"].(string)
		return cm["status"] == "True", msg
	}
	return false, ""
}

func str(u *unstructured.Unstructured, fields ...string) string {
	s, _, _ := unstructured.NestedString(u.Object, fields...)
	return s
}

// num reads a number, whether it was decoded as int64 (from the API server)
// or float64 (from plain JSON or YAML).
func num(u *unstructured.Unstructured, fields ...string) int64 {
	v, _, _ := unstructured.NestedFieldNoCopy(u.Object, fields...)
	switch n := v.(type) {
	case int64:
		return n
	case float64:
		return int64(n)
	}
	return 0
}

// addonNames are the add-ons in the add-on table, by the release name of
// their shared HelmChartProxy. Cilium isn't one: the cluster can't work
// without it, so it has its own tile.
var addonNames = []struct{ name, release, description string }{
	{"Cert Manager", "cert-manager",
		"Issues and renews TLS certificates, like the Default Gateway's from Let's Encrypt."},
	{"NetBird Proxy", "netbird-proxy-operator",
		"Publishes Services through the NetBird reverse proxy, from ProxyService resources."},
	{"Default Gateway", "gateway",
		"A shared Gateway on the first IP of the LoadBalancer pool, for *.<cluster>.<zone>. Apps attach with an HTTPRoute."},
	{"OIDC Discovery", oidcDiscoveryRelease,
		"Publishes the service account issuer's keys at https://oidc.<cluster>.<zone>, for workload identity federation."},
}

// Addon is a Helm release a shared HelmChartProxy installs in a cluster.
type Addon struct {
	Name string
	// Description says what it installs, shown on hover.
	Description string
	// Installed is true when the cluster has a release of the add-on.
	Installed bool
	// Chart and Version are the upstream chart and the version of the
	// software, like cilium 1.20.5. Empty until read from the workload
	// cluster, see ReleaseInfo.
	Chart     string
	Version   string
	Namespace string
	// Status is the Helm release status, like "deployed", or empty before the install.
	Status string
	Ready  bool
}

// addon reads an Addon from the cluster's HelmReleaseProxy.
func addon(name string, h *unstructured.Unstructured) Addon {
	a := Addon{
		Name:      name,
		Installed: true,
		Namespace: str(h, "spec", "namespace"),
		Status:    str(h, "status", "status"),
	}
	a.Ready, _ = condition(h, "Ready")
	return a
}

// warningsSince returns the events that last happened after t. An event that
// started earlier and still repeats is kept, since its time is the last one.
func warningsSince(events []EventView, t time.Time) []EventView {
	var out []EventView
	for _, e := range events {
		if e.Time.After(t) {
			out = append(out, e)
		}
	}
	return out
}
