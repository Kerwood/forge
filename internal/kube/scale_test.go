package kube

import (
	"testing"
	"time"
)

func TestScaling(t *testing.T) {
	now := time.Date(2026, 12, 8, 8, 0, 0, 0, time.UTC)
	old := now.Add(-10 * time.Hour)
	ok := func(phase string, ready bool, created time.Time) MachineView {
		return MachineView{Phase: phase, Ready: ready, Created: created}
	}
	settled := []MachineView{ok("Running", true, old), ok("Running", true, old), ok("Running", true, old)}
	cases := map[string]struct {
		cpDesired, cpCurrent, wDesired, wCurrent int64
		machines                                 []MachineView
		changing, want                           bool
	}{
		"settled":                    {1, 1, 2, 2, settled, false, false},
		"scaling up workers":         {1, 1, 4, 2, settled, false, true},
		"new workers provisioning":   {1, 1, 2, 2, append(settled[:2:2], ok("Provisioned", false, now.Add(-time.Minute))), false, true},
		"control plane joining":      {3, 2, 2, 2, settled, false, true},
		"scaling down control plane": {1, 3, 2, 2, settled, false, true},
		"machine being deleted":      {1, 1, 2, 2, append(settled[:3:3], ok("Deleting", true, old)), false, true},
		"rollout":                    {1, 1, 2, 2, settled, true, true},
		// Running, but Cilium isn't up on the new node yet.
		"new node not ready yet": {1, 1, 2, 2, append(settled[:2:2], ok("Running", false, now.Add(-2*time.Minute))), false, true},
		// An old node that went down: a problem, not a change.
		"old node not ready": {1, 1, 2, 2, append(settled[:2:2], ok("Running", false, old)), false, false},
		// A new node that never came up counts as a problem after a while.
		"new node stuck": {1, 1, 2, 2, append(settled[:2:2], ok("Running", false, now.Add(-20*time.Minute))), false, false},
	}
	for name, tc := range cases {
		if got := scaling(tc.cpDesired, tc.cpCurrent, tc.wDesired, tc.wCurrent, tc.machines, now, tc.changing); got != tc.want {
			t.Errorf("%s: scaling = %v, want %v", name, got, tc.want)
		}
	}
}

func TestCheckSettled(t *testing.T) {
	ok := replicas{spec: 2, current: 2, ready: 2}
	if err := checkSettled(ok, ok); err != nil {
		t.Errorf("settled: %v", err)
	}
	// Just requested: the spec is ahead of the status.
	if err := checkSettled(replicas{spec: 3, current: 1, ready: 1}, ok); err == nil {
		t.Error("control plane scaling: want a refusal")
	}
	if err := checkSettled(ok, replicas{spec: 2, current: 3, ready: 3}); err == nil {
		t.Error("workers scaling down: want a refusal")
	}
}

func TestWorkerLimits(t *testing.T) {
	cfg := testConfig(t)
	// A /28 slot has room for 11 nodes, control plane included.
	if got := MaxWorkers(cfg, 1); got != 10 {
		t.Errorf("MaxWorkers with 1 control plane node = %d, want 10", got)
	}
	if got := MaxWorkers(cfg, HAControlPlaneReplicas); got != 8 {
		t.Errorf("MaxWorkers with HA = %d, want 8", got)
	}
	// Bigger slots hold more workers: a /27 has room for 27 nodes.
	cfg.Nodes.SlotSize = 27
	if got := MaxWorkers(cfg, 1); got != 26 {
		t.Errorf("MaxWorkers in a /27 = %d, want 26", got)
	}
}
