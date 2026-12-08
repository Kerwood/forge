package kube

import "testing"

func TestBecameReady(t *testing.T) {
	var a addonReadiness
	steps := []struct {
		ready bool
		want  bool
	}{
		{true, false},  // first seen Ready, like after a restart: no nudge
		{false, false}, // failing
		{false, false},
		{true, true},  // became Ready
		{true, false}, // still Ready
	}
	for i, s := range steps {
		if got := a.becameReady("clusters/gateway-x", s.ready); got != s.want {
			t.Errorf("step %d: got %v, want %v", i, got, s.want)
		}
	}
	a.forget("clusters/gateway-x")
	if a.becameReady("clusters/gateway-x", true) {
		t.Error("after forget, the first sighting must not count")
	}
}
