package kube

import (
	"testing"

	"k8s.io/apimachinery/pkg/apis/meta/v1/unstructured"
)

func deployment(name string, available int64, deleting bool) map[string]any {
	meta := map[string]any{"name": name}
	if deleting {
		meta["deletionTimestamp"] = "2026-12-08T20:00:00Z"
	}
	return map[string]any{"metadata": meta, "status": map[string]any{"availableReplicas": available}}
}

func TestHubbleState(t *testing.T) {
	cases := map[string]struct {
		deployments    []map[string]any
		running, ready bool
	}{
		"off":      {nil, false, false},
		"starting": {[]map[string]any{deployment("hubble-relay", 0, false), deployment("hubble-ui", 1, false)}, true, false},
		"running":  {[]map[string]any{deployment("hubble-relay", 1, false), deployment("hubble-ui", 1, false)}, true, true},
		"stopping": {[]map[string]any{deployment("hubble-relay", 1, true)}, false, false},
	}
	for name, tc := range cases {
		var us []*unstructured.Unstructured
		for _, d := range tc.deployments {
			us = append(us, obj(d))
		}
		running, ready := hubbleState(us)
		if running != tc.running || ready != tc.ready {
			t.Errorf("%s: got running=%v ready=%v, want %v %v", name, running, ready, tc.running, tc.ready)
		}
	}
}

func TestHubbleBusy(t *testing.T) {
	cases := []struct {
		v    HubbleView
		busy bool
	}{
		{HubbleView{}, false},
		{HubbleView{Enabled: true}, true},                              // asked for, not there yet
		{HubbleView{Enabled: true, Running: true}, true},               // starting
		{HubbleView{Enabled: true, Running: true, Ready: true}, false}, // on
		{HubbleView{Running: true, Ready: true}, true},                 // being removed
	}
	for _, tc := range cases {
		if tc.v.Busy() != tc.busy {
			t.Errorf("%+v: busy %v, want %v", tc.v, tc.v.Busy(), tc.busy)
		}
	}
}
