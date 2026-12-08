package kube

import (
	"testing"
	"time"

	"k8s.io/apimachinery/pkg/apis/meta/v1/unstructured"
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
		{name: "removing nodes, still available", available: true, ciliumReady: true, wasReady: true, changing: true, want: StatusUpdating},
		{name: "scaling up while created", available: true, ciliumReady: true, changing: true, want: StatusReady},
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

func TestTalosVersion(t *testing.T) {
	for in, want := range map[string]string{
		"Talos (v1.14.7)": "v1.14.7",
		"Something else":  "Something else",
		"":                "",
	} {
		if got := talosVersion(in); got != want {
			t.Errorf("talosVersion(%q) = %q, want %q", in, got, want)
		}
	}
}

func TestTimeline(t *testing.T) {
	created := time.Date(2026, 12, 5, 7, 30, 0, 0, time.UTC)
	cond := func(typ, status string, after time.Duration) map[string]any {
		return map[string]any{"type": typ, "status": status, "lastTransitionTime": created.Add(after).Format(time.RFC3339)}
	}
	c := &unstructured.Unstructured{Object: map[string]any{
		"metadata": map[string]any{"name": "test", "creationTimestamp": created.Format(time.RFC3339)},
		"status": map[string]any{"conditions": []any{
			cond("InfrastructureReady", "True", 10*time.Second),
			cond("ControlPlaneInitialized", "True", 2*time.Minute),
			cond("WorkersAvailable", "False", 3*time.Minute),
		}},
	}}
	steps := timeline(c, created.Add(150*time.Second), time.Time{})
	want := []struct {
		name string
		at   time.Duration // -1: not done
	}{
		{"Created", 0},
		{"Infrastructure", 10 * time.Second},
		{"Control plane", 2 * time.Minute},
		{"Cilium", 150 * time.Second},
		{"Workers", -1}, // False, so not done yet.
		{"Ready", -1},
	}
	if len(steps) != len(want) {
		t.Fatalf("got %d steps, want %d", len(steps), len(want))
	}
	for i, w := range want {
		s := steps[i]
		if s.Name != w.name {
			t.Errorf("step %d: name %q, want %q", i, s.Name, w.name)
		}
		if w.at < 0 {
			if s.Done() {
				t.Errorf("step %s: done at %v, want not done", s.Name, s.At)
			}
		} else if !s.At.Equal(created.Add(w.at)) {
			t.Errorf("step %s: at %v, want %v", s.Name, s.At, created.Add(w.at))
		}
	}
}

func TestWarningsSince(t *testing.T) {
	ready := time.Date(2026, 12, 6, 18, 0, 19, 0, time.UTC)
	events := []EventView{
		{Reason: "FailedScheduling", Time: ready.Add(-3 * time.Minute)},
		{Reason: "Unhealthy", Time: ready.Add(-time.Second)},
		// Started during startup, still repeating after it.
		{Reason: "BackOff", Time: ready.Add(5 * time.Minute)},
	}
	got := warningsSince(events, ready)
	if len(got) != 1 || got[0].Reason != "BackOff" {
		t.Errorf("warningsSince = %+v, want only BackOff", got)
	}
}
