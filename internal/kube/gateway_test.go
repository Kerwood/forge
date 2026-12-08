package kube

import (
	"encoding/json"
	"net/netip"
	"testing"

	"k8s.io/apimachinery/pkg/apis/meta/v1/unstructured"

	"github.com/kerwood/forge/internal/config"
)

func TestLoadBalancerAddresses(t *testing.T) {
	cases := map[string][3]string{
		"10.0.101.0/24": {"10.0.101.1", "10.0.101.2", "10.0.101.254"},
		"10.0.101.7/24": {"10.0.101.1", "10.0.101.2", "10.0.101.254"}, // masked
		"10.0.96.0/29":  {"10.0.96.1", "10.0.96.2", "10.0.96.6"},
	}
	for cidr, want := range cases {
		gw, start, stop, err := LoadBalancerAddresses(netip.MustParsePrefix(cidr))
		if err != nil {
			t.Fatalf("%s: %v", cidr, err)
		}
		if got := [3]string{gw.String(), start.String(), stop.String()}; got != want {
			t.Errorf("%s: got %v, want %v", cidr, got, want)
		}
	}
	for _, bad := range []string{"10.0.96.0/30", "fd00::/64"} {
		if _, _, _, err := LoadBalancerAddresses(netip.MustParsePrefix(bad)); err == nil {
			t.Errorf("%s: want an error", bad)
		}
	}
}

func TestSlotGatewayAddresses(t *testing.T) {
	s, err := SlotFor(config.Default(), 3)
	if err != nil {
		t.Fatal(err)
	}
	if s.LoadBalancer.String() != "10.0.102.0/24" || s.GatewayIP.String() != "10.0.102.1" ||
		s.ServicesStart.String() != "10.0.102.2" || s.ServicesStop.String() != "10.0.102.254" {
		t.Errorf("slot 3: %s %s %s-%s", s.LoadBalancer, s.GatewayIP, s.ServicesStart, s.ServicesStop)
	}
}

func TestGatewayAnnotationsPatch(t *testing.T) {
	cluster := func(annotations map[string]string) *unstructured.Unstructured {
		u := &unstructured.Unstructured{}
		u.SetAnnotations(annotations)
		return u
	}
	// A cluster from before the default Gateway gets all three.
	patch, err := gatewayAnnotationsPatch(cluster(map[string]string{LoadBalancerAnnotation: "10.0.101.0/24"}))
	if err != nil {
		t.Fatal(err)
	}
	var got struct {
		Metadata struct {
			Annotations map[string]string `json:"annotations"`
		} `json:"metadata"`
	}
	if err := json.Unmarshal(patch, &got); err != nil {
		t.Fatal(err)
	}
	want := map[string]string{GatewayIPAnnotation: "10.0.101.1", ServicesStartAnnotation: "10.0.101.2", ServicesStopAnnotation: "10.0.101.254"}
	if len(got.Metadata.Annotations) != len(want) {
		t.Errorf("got %v, want %v", got.Metadata.Annotations, want)
	}
	for k, v := range want {
		if got.Metadata.Annotations[k] != v {
			t.Errorf("%s: got %q, want %q", k, got.Metadata.Annotations[k], v)
		}
	}

	// Nothing for a cluster that has them, or isn't Forge's.
	full, _ := lbAnnotations(netip.MustParsePrefix("10.0.101.0/24"))
	for _, a := range []map[string]string{full, nil} {
		if p, err := gatewayAnnotationsPatch(cluster(a)); p != nil || err != nil {
			t.Errorf("%v: got %s, %v", a, p, err)
		}
	}
	if _, err := gatewayAnnotationsPatch(cluster(map[string]string{LoadBalancerAnnotation: "nonsense"})); err == nil {
		t.Error("a bad CIDR: want an error")
	}
}
