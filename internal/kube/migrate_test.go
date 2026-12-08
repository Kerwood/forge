package kube

import (
	"reflect"
	"testing"
)

func TestRenamed(t *testing.T) {
	got := renamed(map[string]string{
		"capi-console/slot":    "1",
		"capi-console/lb-cidr": "10.0.100.0/24",
		"forge/ready-at":       "2026-12-04T21:00:44Z",
		"cni":                  "cilium",
	})
	want := map[string]any{
		"capi-console/slot":    nil,
		"forge/slot":           "1",
		"capi-console/lb-cidr": nil,
		"forge/lb-cidr":        "10.0.100.0/24",
	}
	if !reflect.DeepEqual(got, want) {
		t.Errorf("got %v, want %v", got, want)
	}
	if len(renamed(map[string]string{"cni": "cilium"})) != 0 {
		t.Error("an object without legacy keys should need no patch")
	}
}
