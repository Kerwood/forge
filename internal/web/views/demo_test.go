package views

import "testing"

func TestProxyStarting(t *testing.T) {
	for reason, want := range map[string]bool{
		"":                 true, // not synced yet
		"NoLoadBalancerIP": true,
		"ServiceNotFound":  true, // the Gateway's Service comes a moment after the Gateway
		"DomainInUse":      false,
		"UnknownGroup":     false,
		"NetBirdError":     false,
	} {
		if got := proxyStarting(reason); got != want {
			t.Errorf("proxyStarting(%q) = %v, want %v", reason, got, want)
		}
	}
}
