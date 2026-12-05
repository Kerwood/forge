package kube

import (
	"context"
	"fmt"
	"sort"
	"strings"
	"time"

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
const ReadyAtAnnotation = "capi-console/ready-at"

type ClusterView struct {
	Namespace string
	Name      string
	// Slot and LoadBalancer are set on clusters the console created.
	Slot         string
	LoadBalancer string
	Phase        string
	Status       Status
	// Message explains a status that isn't Ready.
	Message  string
	Endpoint string
	Version  string
	Created  time.Time

	ControlPlaneReady   int64
	ControlPlaneDesired int64
	WorkersReady        int64
	WorkersDesired      int64

	// CiliumStatus is the Helm release status, like "deployed", or empty before the install.
	CiliumStatus string
	CiliumReady  bool
	// WasReady is true once the cluster has been Ready, see ReadyAtAnnotation.
	WasReady bool

	Machines []MachineView

	// BGPPeers are the sessions in the workload cluster. BGPState is the
	// state of the connection to it, and BGPError why it failed.
	BGPPeers []BGPPeerView
	BGPState RemoteState
	BGPError string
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
	Address  string
	NodeName string
	Version  string
	Message  string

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
	return &v, nil
}

func (k *Kube) view(ctx context.Context, c *unstructured.Unstructured) (ClusterView, error) {
	v := ClusterView{
		Namespace:    c.GetNamespace(),
		Name:         c.GetName(),
		Slot:         c.GetLabels()[SlotLabel],
		LoadBalancer: c.GetAnnotations()[LoadBalancerAnnotation],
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
	for i := range machines.Items {
		m := &machines.Items[i]
		mv := MachineView{
			Name:     m.GetName(),
			Role:     "worker",
			Phase:    str(m, "status", "phase"),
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
	for i := range hrps.Items {
		h := &hrps.Items[i]
		if str(h, "spec", "releaseName") == "cilium" {
			v.CiliumStatus = str(h, "status", "status")
			v.CiliumReady, _ = condition(h, "Ready")
		}
	}

	v.BGPPeers, v.BGPState, v.BGPError = k.remotes.peers(v.Name)
	if v.BGPState != RemoteUnavailable {
		for i := range v.Machines {
			setMachineBGP(&v.Machines[i], v.BGPPeers)
		}
	}
	_, v.WasReady = c.GetAnnotations()[ReadyAtAnnotation]
	available, msg := condition(c, "Available")
	changing := isTrue(c, "ScalingUp") || isTrue(c, "ScalingDown") || isTrue(c, "RollingOut")
	v.Status = clusterStatus(c.GetDeletionTimestamp() != nil, available, v.CiliumReady, v.WasReady, changing)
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
	case available && ciliumReady:
		return StatusReady
	case !wasReady:
		// Still being created, including the Cilium install.
		return StatusProvisioning
	case changing:
		return StatusUpdating
	default:
		return StatusDegraded
	}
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

func num(u *unstructured.Unstructured, fields ...string) int64 {
	n, _, _ := unstructured.NestedInt64(u.Object, fields...)
	return n
}
