package kube

import (
	"context"
	"fmt"
	"net/netip"
	"strconv"
	"strings"
	"time"

	corev1 "k8s.io/api/core/v1"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/apis/meta/v1/unstructured"
	"sigs.k8s.io/controller-runtime/pkg/client"

	"github.com/kerwood/forge/internal/config"
)

// The node network is split into blocks of nodes.slotSize, one slot per
// cluster. In each block:
//
//	+0          unused
//	+1          Kubernetes API VIP
//	+2..size-2  node IPs
//	size-1      unused
//
// Slot 0 is always reserved, since it holds the network address and the
// gateway. Slot n gets the nth pool of loadBalancers.network, which is
// split into one pool per slot, see Config.PoolBits. A slot that overlaps an
// existing cluster's block or pool, after the settings changed, is skipped,
// see claimSlot.
const (
	// SpareNodeIPs are kept free for rolling updates. A Kubernetes upgrade can
	// roll out the control plane and the workers at the same time, and each
	// creates a new node before deleting an old one.
	SpareNodeIPs = 2

	// SlotClaimLabel marks the ConfigMaps that claim a slot.
	SlotClaimLabel = "forge/slot-claim"
	// SlotLabel and LoadBalancerAnnotation are set on each Cluster. The shared
	// HelmChartProxy reads the annotation for the cluster's LoadBalancer pool.
	SlotLabel              = "forge/slot"
	LoadBalancerAnnotation = "forge/lb-cidr"
	// The pool's first address is kept for the cluster's default Gateway, and
	// the rest goes to other Services: the shared HelmChartProxy reads these
	// annotations to make Cilium's two pools, see gateway.go.
	GatewayIPAnnotation = "forge/gateway-ip"
	// AnnounceAnnotation is how the cluster announces its LoadBalancer IPs,
	// bgp or l2, set when it is created. Clusters without it use BGP.
	AnnounceAnnotation      = "forge/announce"
	ServicesStartAnnotation = "forge/lb-start"
	ServicesStopAnnotation  = "forge/lb-stop"
)

// LoadBalancerAddresses splits a LoadBalancer pool: its first usable address
// for the default Gateway, and the range after it, up to the last usable
// address, for other Services. The network and broadcast addresses are left
// out, as Cilium does by default.
func LoadBalancerAddresses(pool netip.Prefix) (gateway, start, stop netip.Addr, err error) {
	pool = pool.Masked()
	if !pool.Addr().Is4() || pool.Bits() > 29 {
		return gateway, start, stop, fmt.Errorf("the LoadBalancer pool %s is not an IPv4 network of at least 8 addresses", pool)
	}
	first := toUint(pool.Addr())
	last := first + 1<<(32-pool.Bits()) - 1
	return fromUint(first + 1), fromUint(first + 2), fromUint(last - 1), nil
}

// lbAnnotations are the annotations a Cluster gets for its LoadBalancer pool.
func lbAnnotations(pool netip.Prefix) (map[string]string, error) {
	gw, start, stop, err := LoadBalancerAddresses(pool)
	if err != nil {
		return nil, err
	}
	return map[string]string{
		LoadBalancerAnnotation:  pool.Masked().String(),
		GatewayIPAnnotation:     gw.String(),
		ServicesStartAnnotation: start.String(),
		ServicesStopAnnotation:  stop.String(),
	}, nil
}

type Slot struct {
	N            int
	Block        netip.Prefix
	VIP          netip.Addr
	NodeIPStart  netip.Addr
	NodeIPEnd    netip.Addr
	LoadBalancer netip.Prefix
	// The LoadBalancer pool split, see LoadBalancerAddresses.
	GatewayIP     netip.Addr
	ServicesStart netip.Addr
	ServicesStop  netip.Addr
}

// NodeIPsPerSlot is the number of node IPs in a slot.
func NodeIPsPerSlot(cfg config.Config) int {
	return 1<<(32-cfg.Nodes.SlotSize) - 3
}

// MaxNodesPerSlot is the most nodes, control plane included, a cluster can have.
func MaxNodesPerSlot(cfg config.Config) int {
	return NodeIPsPerSlot(cfg) - SpareNodeIPs
}

// AllSlots returns every usable slot of the node network.
func AllSlots(cfg config.Config) ([]Slot, error) {
	count := cfg.Slots()
	if count < 2 {
		return nil, fmt.Errorf("config: nodes.network %q has no room for /%d slots", cfg.Nodes.Network, cfg.Nodes.SlotSize)
	}
	slots := make([]Slot, 0, count-1)
	for n := 1; n < count; n++ {
		s, err := SlotFor(cfg, n)
		if err != nil {
			return nil, err
		}
		slots = append(slots, s)
	}
	return slots, nil
}

// SlotFor returns the addresses of slot n.
func SlotFor(cfg config.Config, n int) (Slot, error) {
	nodes, err := cfg.NodePrefix()
	if err != nil {
		return Slot{}, fmt.Errorf("config: %w", err)
	}
	lbNet, err := cfg.LoadBalancerPrefix()
	if err != nil {
		return Slot{}, fmt.Errorf("config: %w", err)
	}
	size := uint32(1) << (32 - cfg.Nodes.SlotSize)
	base := toUint(nodes.Addr()) + uint32(n)*size
	poolBits := cfg.PoolBits()
	lb := netip.PrefixFrom(fromUint(toUint(lbNet.Addr())+uint32(n)<<(32-poolBits)), poolBits)
	gateway, start, stop, err := LoadBalancerAddresses(lb)
	if err != nil {
		return Slot{}, err
	}
	return Slot{
		N:             n,
		Block:         netip.PrefixFrom(fromUint(base), cfg.Nodes.SlotSize),
		VIP:           fromUint(base + 1),
		NodeIPStart:   fromUint(base + 2),
		NodeIPEnd:     fromUint(base + size - 2),
		LoadBalancer:  lb,
		GatewayIP:     gateway,
		ServicesStart: start,
		ServicesStop:  stop,
	}, nil
}

// inUse are the addresses existing clusters have: the node block and
// LoadBalancer pool their slot claims record, and, in case a claim lacks
// them, each Cluster's own pool annotation and API VIP. Clusters made with
// other settings, like another slot size or LoadBalancer network, keep their
// addresses, so new slots must avoid them.
func inUse(claims []corev1.ConfigMap, clusters []unstructured.Unstructured) []netip.Prefix {
	var out []netip.Prefix
	add := func(s string) {
		if p, err := netip.ParsePrefix(s); err == nil {
			out = append(out, p.Masked())
		} else if a, err := netip.ParseAddr(s); err == nil {
			out = append(out, netip.PrefixFrom(a, a.BitLen()))
		}
	}
	for _, cm := range claims {
		add(cm.Data["block"])
		add(cm.Data["loadBalancer"])
	}
	for i := range clusters {
		add(clusters[i].GetAnnotations()[LoadBalancerAnnotation])
		add(str(&clusters[i], "spec", "controlPlaneEndpoint", "host"))
	}
	return out
}

// taken reports whether a slot's node block or LoadBalancer pool overlaps
// addresses in use.
func taken(s Slot, used []netip.Prefix) bool {
	for _, p := range used {
		if p.Overlaps(s.Block) || p.Overlaps(s.LoadBalancer) {
			return true
		}
	}
	return false
}

func toUint(a netip.Addr) uint32 {
	b := a.As4()
	return uint32(b[0])<<24 | uint32(b[1])<<16 | uint32(b[2])<<8 | uint32(b[3])
}

func fromUint(v uint32) netip.Addr {
	return netip.AddrFrom4([4]byte{byte(v >> 24), byte(v >> 16), byte(v >> 8), byte(v)})
}

// SlotUsage is shown in the create form.
type SlotUsage struct {
	Used, Total int
}

func (u SlotUsage) Full() bool { return u.Used >= u.Total }

func (k *Kube) SlotUsage(ctx context.Context) (SlotUsage, error) {
	slots, err := AllSlots(k.config)
	if err != nil {
		return SlotUsage{}, err
	}
	// From the cache, since this is rendered on every change. Claiming a slot
	// reads from the API server instead, see claimSlot.
	var list corev1.ConfigMapList
	if err := k.cache.List(ctx, &list, client.InNamespace(k.config.Namespace), client.MatchingLabels{SlotClaimLabel: "true"}); err != nil {
		return SlotUsage{}, err
	}
	clusters := newList(ClusterGVK)
	if err := k.cache.List(ctx, clusters, client.InNamespace(k.config.Namespace)); err != nil {
		return SlotUsage{}, err
	}
	return slotUsage(slots, inUse(list.Items, clusters.Items)), nil
}

// slotUsage counts the slots whose addresses are in use.
func slotUsage(slots []Slot, used []netip.Prefix) SlotUsage {
	u := SlotUsage{Total: len(slots)}
	for _, s := range slots {
		if taken(s, used) {
			u.Used++
		}
	}
	return u
}

func (u SlotUsage) Free() int { return max(0, u.Total-u.Used) }

func (k *Kube) claims(ctx context.Context) ([]corev1.ConfigMap, error) {
	var list corev1.ConfigMapList
	err := k.client.List(ctx, &list, client.InNamespace(k.config.Namespace), client.MatchingLabels{SlotClaimLabel: "true"})
	return list.Items, err
}

// claimSlot claims the lowest free slot for a cluster. A claim is a ConfigMap
// named after the slot. Creating it fails if it exists, so two clusters can
// never get the same slot, even when created at the same moment.
func (k *Kube) claimSlot(ctx context.Context, cluster string) (Slot, *corev1.ConfigMap, error) {
	slots, err := AllSlots(k.config)
	if err != nil {
		return Slot{}, nil, err
	}
	claims, err := k.claims(ctx)
	if err != nil {
		return Slot{}, nil, fmt.Errorf("reading the slot claims: %w", err)
	}
	clusters := newList(ClusterGVK)
	if err := k.client.List(ctx, clusters, client.InNamespace(k.config.Namespace)); err != nil {
		return Slot{}, nil, fmt.Errorf("reading the clusters: %w", err)
	}
	used := inUse(claims, clusters.Items)
	for _, s := range slots {
		if taken(s, used) {
			continue
		}
		cm := &corev1.ConfigMap{
			ObjectMeta: metav1.ObjectMeta{
				Name:      claimName(s.N),
				Namespace: k.config.Namespace,
				Labels:    map[string]string{SlotClaimLabel: "true", ManagedByLabel: managedByForge},
			},
			Data: map[string]string{
				"cluster":      cluster,
				"block":        s.Block.String(),
				"loadBalancer": s.LoadBalancer.String(),
			},
		}
		err := k.client.Create(ctx, cm)
		if apierrors.IsAlreadyExists(err) {
			continue
		}
		if err != nil {
			return Slot{}, nil, fmt.Errorf("claiming slot %d: %w", s.N, err)
		}
		return s, cm, nil
	}
	return Slot{}, nil, fmt.Errorf("all %d slots are in use, delete a cluster first", len(slots))
}

func claimName(n int) string { return "slot-" + strconv.Itoa(n) }

// linkClaim makes the Cluster the owner of its claim. Kubernetes then deletes
// the claim, and frees the slot, once the Cluster and its VMs are gone.
func (k *Kube) linkClaim(ctx context.Context, cm *corev1.ConfigMap, name string) error {
	c := newObject(ClusterGVK)
	if err := k.client.Get(ctx, client.ObjectKey{Namespace: k.config.Namespace, Name: name}, c); err != nil {
		return err
	}
	patch := client.MergeFrom(cm.DeepCopy())
	cm.OwnerReferences = []metav1.OwnerReference{{
		APIVersion: ClusterGVK.GroupVersion().String(),
		Kind:       ClusterGVK.Kind,
		Name:       c.GetName(),
		UID:        c.GetUID(),
	}}
	return k.client.Patch(ctx, cm, patch)
}

// cleanupClaims deletes claims that never got an owner, because the console
// stopped or failed between claiming the slot and creating the Cluster.
// Claims with an owner are deleted by Kubernetes.
func (k *Kube) cleanupClaims(ctx context.Context) error {
	claims, err := k.claims(ctx)
	if err != nil {
		return err
	}
	for i := range claims {
		cm := &claims[i]
		if len(cm.OwnerReferences) > 0 || time.Since(cm.CreationTimestamp.Time) < 5*time.Minute {
			continue
		}
		c := newObject(ClusterGVK)
		err := k.client.Get(ctx, client.ObjectKey{Namespace: k.config.Namespace, Name: cm.Data["cluster"]}, c)
		if err == nil {
			// The Cluster exists, link it instead.
			if err := k.linkClaim(ctx, cm, c.GetName()); err != nil {
				return err
			}
			continue
		}
		if !apierrors.IsNotFound(err) {
			return err
		}
		k.log.Info("releasing unused slot claim", "slot", cm.Name, "cluster", cm.Data["cluster"])
		if err := k.client.Delete(ctx, cm); client.IgnoreNotFound(err) != nil {
			return err
		}
	}
	return nil
}

// clusterAnnounce is how a cluster announces its LoadBalancer IPs. Clusters
// from before L2 have no annotation, and use BGP.
func clusterAnnounce(c *unstructured.Unstructured) string {
	if c.GetAnnotations()[AnnounceAnnotation] == config.AnnounceL2 {
		return config.AnnounceL2
	}
	return config.AnnounceBGP
}

// checkAnnounce refuses to start when clusters were created with another
// loadBalancers.announce than the site's. Every cluster's Cilium follows the
// setting, and a cluster's LoadBalancer pool only works with the way it was
// made for: an L2 pool is in the node network's subnet, a BGP pool usually
// isn't.
func (k *Kube) checkAnnounce(ctx context.Context) error {
	list := newList(ClusterGVK)
	if err := k.client.List(ctx, list, client.InNamespace(k.config.Namespace)); err != nil {
		return fmt.Errorf("listing clusters: %w", err)
	}
	return announceMismatch(k.config.LoadBalancers.Announce, list.Items)
}

// announceMismatch names the clusters created with another announce.
func announceMismatch(announce string, clusters []unstructured.Unstructured) error {
	var names []string
	for i := range clusters {
		if c := &clusters[i]; clusterAnnounce(c) != announce {
			names = append(names, c.GetName())
		}
	}
	if len(names) == 0 {
		return nil
	}
	other := config.AnnounceBGP
	if announce == config.AnnounceBGP {
		other = config.AnnounceL2
	}
	return fmt.Errorf("loadBalancers.announce is %s, but these clusters were created with %s: %s. "+
		"Every cluster announces its LoadBalancer IPs the same way, so delete them, or set announce back to %s",
		announce, other, strings.Join(names, ", "), other)
}
