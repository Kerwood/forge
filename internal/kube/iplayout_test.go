package kube

import (
	"net/netip"
	"testing"
)

func TestLayout(t *testing.T) {
	cfg := testConfig(t)
	slot0, _ := SlotFor(cfg, 0)
	slots, _ := AllSlots(cfg)
	all := append([]Slot{slot0}, slots...)
	mp := netip.MustParsePrefix
	clusters := []ClusterAddresses{
		{Cluster: "kiwi", Block: mp("10.5.30.32/28"), LoadBalancer: mp("10.0.98.0/24")},    // slot 2, as now
		{Cluster: "banana", Block: mp("10.5.30.16/28"), LoadBalancer: mp("10.0.100.0/24")}, // old pool layout
	}
	got, elsewhere := layout(all, clusters)
	want := map[int]string{0: SlotReserved, 1: SlotBlocked, 2: SlotUsed, 3: SlotFree, 4: SlotBlocked}
	for n, state := range want {
		if got[n].State != state {
			t.Errorf("slot %d: %s (%s), want %s", n, got[n].State, got[n].Cluster, state)
		}
	}
	if got[2].Cluster != "kiwi" || got[1].Cluster != "banana" || got[4].Cluster != "banana" {
		t.Errorf("clusters: %q %q %q", got[1].Cluster, got[2].Cluster, got[4].Cluster)
	}
	if len(elsewhere) != 1 || elsewhere[0].Cluster != "banana" {
		t.Errorf("banana has no slot of these settings: %v", elsewhere)
	}
}
