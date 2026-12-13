package kube

import (
	"context"
	"net/netip"
	"sort"

	corev1 "k8s.io/api/core/v1"
	"k8s.io/apimachinery/pkg/apis/meta/v1/unstructured"
	"sigs.k8s.io/controller-runtime/pkg/client"
)

// IPLayout is how the node network and the LoadBalancer network are split
// into slots and pools with the current settings, and which slots the
// clusters have, for the Settings page.
type IPLayout struct {
	NodeNetwork, LoadBalancerNetwork netip.Prefix
	Announce                         string
	// Slots are every slot, slot 0 included, in order.
	Slots []SlotUse
	// Elsewhere are the clusters whose addresses don't match a slot of the
	// current settings, since they were made with others. They keep them.
	Elsewhere []ClusterAddresses
}

// Slot states.
const (
	SlotReserved = "reserved" // slot 0, the gateway's
	SlotUsed     = "used"     // a cluster has it
	SlotFree     = "free"
	SlotBlocked  = "blocked" // overlaps a cluster made with other settings
)

// SlotUse is one slot, and who has it.
type SlotUse struct {
	Slot
	State string
	// Cluster has the slot, or, when blocked, overlaps it.
	Cluster string
}

// ClusterAddresses are a cluster's node block and pool.
type ClusterAddresses struct {
	Cluster      string
	Block        netip.Prefix
	LoadBalancer netip.Prefix
}

// IPLayout reads the layout from the slot claims and Clusters in the cache.
func (k *Kube) IPLayout(ctx context.Context) (IPLayout, error) {
	var l IPLayout
	var err error
	if l.NodeNetwork, err = k.config.NodePrefix(); err != nil {
		return l, err
	}
	if l.LoadBalancerNetwork, err = k.config.LoadBalancerPrefix(); err != nil {
		return l, err
	}
	l.Announce = k.config.LoadBalancers.Announce
	slots, err := AllSlots(k.config)
	if err != nil {
		return l, err
	}
	var claims corev1.ConfigMapList
	if err := k.cache.List(ctx, &claims, client.InNamespace(k.config.Namespace), client.MatchingLabels{SlotClaimLabel: "true"}); err != nil {
		return l, err
	}
	clusters := newList(ClusterGVK)
	if err := k.cache.List(ctx, clusters, client.InNamespace(k.config.Namespace)); err != nil {
		return l, err
	}
	slot0, err := SlotFor(k.config, 0)
	if err != nil {
		return l, err
	}
	l.Slots, l.Elsewhere = layout(append([]Slot{slot0}, slots...), clusterAddresses(claims.Items, clusters.Items))
	return l, nil
}

// clusterAddresses are the clusters' blocks and pools, from their claims,
// or, for a claim without them, from the Cluster.
func clusterAddresses(claims []corev1.ConfigMap, clusters []unstructured.Unstructured) []ClusterAddresses {
	byName := map[string]*unstructured.Unstructured{}
	for i := range clusters {
		byName[clusters[i].GetName()] = &clusters[i]
	}
	var out []ClusterAddresses
	for _, cm := range claims {
		a := ClusterAddresses{Cluster: cm.Data["cluster"]}
		a.Block, _ = netip.ParsePrefix(cm.Data["block"])
		a.LoadBalancer, _ = netip.ParsePrefix(cm.Data["loadBalancer"])
		if c := byName[a.Cluster]; c != nil && !a.LoadBalancer.IsValid() {
			a.LoadBalancer, _ = netip.ParsePrefix(c.GetAnnotations()[LoadBalancerAnnotation])
		}
		out = append(out, a)
	}
	sort.Slice(out, func(i, j int) bool { return out[i].Cluster < out[j].Cluster })
	return out
}

// layout marks each slot: slot 0 reserved, a slot whose block and pool are a
// cluster's used, one that overlaps a cluster's blocked, the rest free.
// Clusters that don't have a slot of these settings are elsewhere.
func layout(slots []Slot, clusters []ClusterAddresses) ([]SlotUse, []ClusterAddresses) {
	placed := map[string]bool{}
	out := make([]SlotUse, len(slots))
	for i, s := range slots {
		out[i] = SlotUse{Slot: s, State: SlotFree}
		if s.N == 0 {
			out[i].State = SlotReserved
			continue
		}
		for _, c := range clusters {
			if c.Block == s.Block && c.LoadBalancer == s.LoadBalancer {
				out[i].State, out[i].Cluster = SlotUsed, c.Cluster
				placed[c.Cluster] = true
				break
			}
		}
		if out[i].State == SlotUsed {
			continue
		}
		for _, c := range clusters {
			if overlaps(c.Block, s.Block, s.LoadBalancer) || overlaps(c.LoadBalancer, s.Block, s.LoadBalancer) {
				out[i].State, out[i].Cluster = SlotBlocked, c.Cluster
				break
			}
		}
	}
	var elsewhere []ClusterAddresses
	for _, c := range clusters {
		if !placed[c.Cluster] {
			elsewhere = append(elsewhere, c)
		}
	}
	return out, elsewhere
}

func overlaps(p netip.Prefix, with ...netip.Prefix) bool {
	if !p.IsValid() {
		return false
	}
	for _, w := range with {
		if w.IsValid() && p.Overlaps(w) {
			return true
		}
	}
	return false
}
