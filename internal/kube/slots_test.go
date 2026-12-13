package kube

import (
	"testing"

	corev1 "k8s.io/api/core/v1"
	"k8s.io/apimachinery/pkg/apis/meta/v1/unstructured"
)

func claim(block, lb string) corev1.ConfigMap {
	return corev1.ConfigMap{Data: map[string]string{"block": block, "loadBalancer": lb}}
}

// Clusters made with other settings keep their addresses, so new slots that
// overlap them are skipped.
func TestTakenSlots(t *testing.T) {
	slots, err := AllSlots(testConfig(t))
	if err != nil {
		t.Fatal(err)
	}
	// banana, made when slot 1 got 10.0.100.0/24, is slot 4's pool now.
	claims := []corev1.ConfigMap{claim("10.5.30.16/28", "10.0.100.0/24")}
	var free []int
	for _, s := range slots {
		if !taken(s, inUse(claims, nil)) {
			free = append(free, s.N)
		}
	}
	if len(free) != 13 || free[0] != 2 || free[1] != 3 || free[2] != 5 {
		t.Errorf("slot 1 is claimed and slot 4 has its pool, free: %v", free)
	}
	if u := slotUsage(slots, inUse(claims, nil)); u.Used != 2 || u.Free() != 13 {
		t.Errorf("usage %+v", u)
	}
}

func TestSlotSize(t *testing.T) {
	cfg := testConfig(t)
	// 8 slots: the /20 of pools is split into /23s.
	cfg.Nodes.SlotSize = 27
	slots, err := AllSlots(cfg)
	if err != nil {
		t.Fatal(err)
	}
	s := slots[0]
	if len(slots) != 7 || s.Block.String() != "10.5.30.32/27" || s.VIP.String() != "10.5.30.33" ||
		s.NodeIPEnd.String() != "10.5.30.62" || s.LoadBalancer.String() != "10.0.98.0/23" {
		t.Errorf("got %d slots, first %+v", len(slots), s)
	}
	if MaxNodesPerSlot(cfg) != 27 {
		t.Errorf("a /27 has 29 node IPs, 2 spare: got %d", MaxNodesPerSlot(cfg))
	}
	// /28 clusters made before keep their blocks: slot 1 of /27 overlaps
	// slot 2 and 3 of /28.
	if !taken(s, inUse([]corev1.ConfigMap{claim("10.5.30.48/28", "10.0.110.0/24")}, nil)) {
		t.Error("a /27 slot overlapping a /28 cluster should be taken")
	}
}

// A claim without its addresses still protects its cluster: the Cluster's
// own pool annotation and API VIP are in use too.
func TestTakenFromClusters(t *testing.T) {
	slots, err := AllSlots(testConfig(t))
	if err != nil {
		t.Fatal(err)
	}
	c := unstructured.Unstructured{Object: map[string]any{
		"metadata": map[string]any{"name": "banana", "annotations": map[string]any{LoadBalancerAnnotation: "10.0.100.0/24"}},
		"spec":     map[string]any{"controlPlaneEndpoint": map[string]any{"host": "10.5.30.17", "port": int64(6443)}},
	}}
	used := inUse([]corev1.ConfigMap{{Data: map[string]string{"cluster": "banana"}}}, []unstructured.Unstructured{c})
	var takenSlots []int
	for _, s := range slots {
		if taken(s, used) {
			takenSlots = append(takenSlots, s.N)
		}
	}
	// Slot 1 holds the VIP, slot 4 has the pool.
	if len(takenSlots) != 2 || takenSlots[0] != 1 || takenSlots[1] != 4 {
		t.Errorf("taken slots %v, want [1 4]", takenSlots)
	}
}
