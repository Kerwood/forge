package kube

import "testing"

func TestControlPlaneChanging(t *testing.T) {
	cp := func(phase string, ready bool) MachineView {
		return MachineView{Role: "control plane", Phase: phase, Ready: ready}
	}
	worker := MachineView{Role: "worker", Phase: "Provisioning"}
	cases := map[string]struct {
		desired, current, ready int64
		machines                []MachineView
		want                    bool
	}{
		"settled":                   {1, 1, 1, []MachineView{cp("Running", true)}, false},
		"settled with HA":           {3, 3, 3, []MachineView{cp("Running", true), cp("Running", true), cp("Running", true)}, false},
		"adding nodes":              {3, 1, 1, []MachineView{cp("Running", true)}, true},
		"new node not ready":        {3, 3, 2, []MachineView{cp("Running", true), cp("Running", true), cp("Running", false)}, true},
		"removing nodes":            {1, 3, 3, []MachineView{cp("Running", true), cp("Deleting", true), cp("Deleting", true)}, true},
		"a worker changing is fine": {1, 1, 1, []MachineView{cp("Running", true), worker}, false},
	}
	for name, tc := range cases {
		if got := controlPlaneChanging(tc.desired, tc.current, tc.ready, tc.machines); got != tc.want {
			t.Errorf("%s: got %v, want %v", name, got, tc.want)
		}
	}
}

func TestCiliumRestartsGuard(t *testing.T) {
	var r ciliumRestarts
	if !r.start("apple") {
		t.Fatal("the first restart should start")
	}
	if r.start("apple") {
		t.Error("a second restart of the same cluster shouldn't start while one runs")
	}
	if !r.start("orange") {
		t.Error("another cluster should start")
	}
	r.done("apple", true)
	if r.start("apple") {
		t.Error("a restart right after one shouldn't start")
	}
	// A failed attempt is retried.
	r.done("orange", false)
	if !r.start("orange") {
		t.Error("a retry after a failed restart should start")
	}
}
