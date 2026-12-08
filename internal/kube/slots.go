package kube

import (
	"context"
	"fmt"
	"net/netip"
	"strconv"
	"time"

	corev1 "k8s.io/api/core/v1"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"sigs.k8s.io/controller-runtime/pkg/client"

	"github.com/kerwood/forge/internal/config"
)

// The node network is split into /28 blocks, one slot per cluster. In each block:
//
//	+0       unused
//	+1       Kubernetes API VIP
//	+2..+14  node IPs (13)
//	+15      unused
//
// Slot 0 is always reserved, since it holds the network address and usually
// the gateway. Slot n gets the LoadBalancer pool loadBalancerBase + (n-1)*256 /24.
const (
	slotPrefix = 28
	slotSize   = 1 << (32 - slotPrefix)
	// NodeIPsPerSlot is the number of node IPs in a slot.
	NodeIPsPerSlot = slotSize - 3
	// SpareNodeIPs are kept free for rolling updates. A Kubernetes upgrade can
	// roll out the control plane and the workers at the same time, and each
	// creates a new node before deleting an old one.
	SpareNodeIPs = 2
	// MaxNodesPerSlot is the most nodes, control plane included, a cluster can have.
	MaxNodesPerSlot = NodeIPsPerSlot - SpareNodeIPs

	// SlotClaimLabel marks the ConfigMaps that claim a slot.
	SlotClaimLabel = "forge/slot-claim"
	// SlotLabel and LoadBalancerAnnotation are set on each Cluster. The shared
	// HelmChartProxy reads the annotation for the cluster's LoadBalancer pool.
	SlotLabel              = "forge/slot"
	LoadBalancerAnnotation = "forge/lb-cidr"
	// The pool's first address is kept for the cluster's default Gateway, and
	// the rest goes to other Services: the shared HelmChartProxy reads these
	// annotations to make Cilium's two pools, see gateway.go.
	GatewayIPAnnotation     = "forge/gateway-ip"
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

// AllSlots returns every usable slot of the node network.
func AllSlots(cfg config.Config) ([]Slot, error) {
	if cfg.Network.Prefix < 16 || cfg.Network.Prefix > slotPrefix-1 {
		return nil, fmt.Errorf("config: network.prefix must be between 16 and %d to hold more than one /%d slot", slotPrefix-1, slotPrefix)
	}
	count := 1 << (slotPrefix - cfg.Network.Prefix)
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
	gw, err := netip.ParseAddr(cfg.Network.Gateway)
	if err != nil || !gw.Is4() {
		return Slot{}, fmt.Errorf("config: network.gateway %q is not an IPv4 address", cfg.Network.Gateway)
	}
	lbBase, err := netip.ParseAddr(cfg.Network.LoadBalancerBase)
	if err != nil || !lbBase.Is4() {
		return Slot{}, fmt.Errorf("config: network.loadBalancerBase %q is not an IPv4 address", cfg.Network.LoadBalancerBase)
	}
	network := netip.PrefixFrom(gw, cfg.Network.Prefix).Masked()
	base := toUint(network.Addr()) + uint32(n*slotSize)
	lb := netip.PrefixFrom(fromUint(toUint(lbBase)+uint32((n-1)*256)), 24).Masked()
	gateway, start, stop, err := LoadBalancerAddresses(lb)
	if err != nil {
		return Slot{}, err
	}
	return Slot{
		N:             n,
		Block:         netip.PrefixFrom(fromUint(base), slotPrefix),
		VIP:           fromUint(base + 1),
		NodeIPStart:   fromUint(base + 2),
		NodeIPEnd:     fromUint(base + slotSize - 2),
		LoadBalancer:  lb,
		GatewayIP:     gateway,
		ServicesStart: start,
		ServicesStop:  stop,
	}, nil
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
	return SlotUsage{Used: len(list.Items), Total: len(slots)}, nil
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
	for _, s := range slots {
		cm := &corev1.ConfigMap{
			ObjectMeta: metav1.ObjectMeta{
				Name:      claimName(s.N),
				Namespace: k.config.Namespace,
				Labels:    map[string]string{SlotClaimLabel: "true"},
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
