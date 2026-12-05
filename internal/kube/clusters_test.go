package kube

import (
	"testing"
	"time"
)

func TestClusterStatus(t *testing.T) {
	cases := []struct {
		name                                                 string
		deleting, available, ciliumReady, wasReady, changing bool
		want                                                 Status
	}{
		{name: "new cluster", want: StatusProvisioning},
		{name: "available, cilium installing", available: true, want: StatusProvisioning},
		{name: "cilium done, workers not ready yet", ciliumReady: true, want: StatusProvisioning},
		{name: "ready", available: true, ciliumReady: true, want: StatusReady},
		{name: "scaling after ready", ciliumReady: true, wasReady: true, changing: true, want: StatusUpdating},
		{name: "broken after ready", ciliumReady: true, wasReady: true, want: StatusDegraded},
		{name: "deleting", deleting: true, available: true, ciliumReady: true, want: StatusDeleting},
	}
	for _, c := range cases {
		got := clusterStatus(c.deleting, c.available, c.ciliumReady, c.wasReady, c.changing)
		if got != c.want {
			t.Errorf("%s: got %s, want %s", c.name, got, c.want)
		}
	}
}

func TestSetMachineBGP(t *testing.T) {
	t0 := time.Date(2026, 12, 4, 19, 30, 0, 0, time.UTC)
	peers := []BGPPeerView{
		{Node: "w1", Peer: "router", PeerAddress: "10.5.30.1", LocalASN: 64513, PeerASN: 64512, State: "established", Established: t0},
		{Node: "w2", Peer: "router", PeerAddress: "10.5.30.1", State: "active"},
		{Node: "w3", Peer: "router", PeerAddress: "10.5.30.1"},
	}
	cases := []struct {
		node, wantState string
		wantSince       time.Time
	}{
		{"w1", "established", t0},
		{"w2", "active", time.Time{}},
		{"w3", "unknown", time.Time{}},
		{"cp", "", time.Time{}}, // The control plane has no BGP.
		{"", "", time.Time{}},   // Not a node yet.
	}
	for _, c := range cases {
		m := MachineView{NodeName: c.node}
		setMachineBGP(&m, peers)
		if m.BGP != c.wantState || !m.BGPSince.Equal(c.wantSince) {
			t.Errorf("node %q: got %q since %v, want %q since %v", c.node, m.BGP, m.BGPSince, c.wantState, c.wantSince)
		}
	}
}
