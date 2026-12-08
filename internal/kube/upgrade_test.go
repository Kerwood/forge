package kube

import (
	"testing"

	"github.com/kerwood/forge/internal/config"
)

func versions(vs ...string) []config.KubernetesVersion {
	var out []config.KubernetesVersion
	for _, v := range vs {
		out = append(out, config.KubernetesVersion{Version: v})
	}
	return out
}

func names(vs []config.KubernetesVersion) []string {
	var out []string
	for _, v := range vs {
		out = append(out, v.Version)
	}
	return out
}

func TestUpgradeTargets(t *testing.T) {
	offered := versions("v1.36.7", "v1.35.11", "v1.37.3", "v1.35.9", "v1.36.2")
	cases := map[string][]string{
		// The next minor, but not 1.37: a minor can't be skipped.
		"v1.35.11": {"v1.36.2", "v1.36.7"},
		// A newer patch of the same minor, and the next minor.
		"v1.36.2": {"v1.36.7", "v1.37.3"},
		"v1.36.7": {"v1.37.3"},
		// Nothing newer.
		"v1.37.3": nil,
		// Never back to an older patch.
		"v1.35.10": {"v1.35.11", "v1.36.2", "v1.36.7"},
		"nonsense": nil,
	}
	for current, want := range cases {
		got := names(UpgradeTargets(offered, current))
		if len(got) != len(want) {
			t.Errorf("%s: got %v, want %v", current, got, want)
			continue
		}
		for i := range got {
			if got[i] != want[i] {
				t.Errorf("%s: got %v, want %v", current, got, want)
				break
			}
		}
	}
}

func TestUpgradeStep(t *testing.T) {
	const old, target = "v1.35.11", "v1.36.7"
	m := func(role, version string) MachineView {
		return MachineView{Role: role, Version: version, Phase: "Running", Ready: true}
	}
	cases := map[string]struct {
		view           ClusterView
		workersVersion string
		want           upgradeAction
	}{
		"control plane rolling out": {
			ClusterView{UpgradingTo: target, ControlPlaneChanging: true, Scaling: true,
				Machines: []MachineView{m("control plane", old), m("control plane", target), m("worker", old)}},
			old, upgradeWait,
		},
		// Settled, but an old control plane machine is still there.
		"old control plane machine left": {
			ClusterView{UpgradingTo: target, Machines: []MachineView{m("control plane", old), m("worker", old)}},
			old, upgradeWait,
		},
		"control plane done, workers next": {
			ClusterView{UpgradingTo: target, Machines: []MachineView{m("control plane", target), m("worker", old)}},
			old, upgradeWorkers,
		},
		"workers rolling out": {
			ClusterView{UpgradingTo: target, Scaling: true,
				Machines: []MachineView{m("control plane", target), m("worker", target), m("worker", old)}},
			target, upgradeWait,
		},
		"all done": {
			ClusterView{UpgradingTo: target, Machines: []MachineView{m("control plane", target), m("worker", target), m("worker", target)}},
			target, upgradeDone,
		},
	}
	for name, tc := range cases {
		if got := upgradeStep(&tc.view, tc.workersVersion); got != tc.want {
			t.Errorf("%s: got %v, want %v", name, got, tc.want)
		}
	}
}
