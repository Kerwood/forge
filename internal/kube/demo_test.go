package kube

import (
	"testing"

	"k8s.io/apimachinery/pkg/apis/meta/v1/unstructured"
)

func obj(m map[string]any) *unstructured.Unstructured {
	return &unstructured.Unstructured{Object: m}
}

// forgeMeta is the metadata of a demo object Forge made, with extra fields.
func forgeMeta(extra map[string]any) map[string]any {
	m := map[string]any{
		"name":   "whoami",
		"labels": map[string]any{"app.kubernetes.io/managed-by": "forge"},
	}
	for k, v := range extra {
		m[k] = v
	}
	return m
}

func list(objs ...*unstructured.Unstructured) []*unstructured.Unstructured { return objs }

func TestDemoView(t *testing.T) {
	if v := demoView(nil, nil, nil, nil); v.Deployed || v.Gateway || v.NetBird || v.Removing {
		t.Errorf("nothing deployed: got %+v", v)
	}

	v := demoView(
		list(obj(map[string]any{
			"metadata": forgeMeta(nil),
			"status":   map[string]any{"availableReplicas": int64(1)},
		})),
		list(obj(map[string]any{
			"metadata": forgeMeta(nil),
			"status":   map[string]any{"addresses": []any{map[string]any{"type": "IPAddress", "value": "10.0.101.1"}}},
		})),
		list(obj(map[string]any{
			"metadata": forgeMeta(map[string]any{"generation": int64(2)}),
			"spec":     map[string]any{"domain": "whoami.example.com"},
			"status": map[string]any{"observedGeneration": int64(2), "conditions": []any{map[string]any{
				"type": "Ready", "status": "False", "reason": "NoLoadBalancerIP", "message": "No IP yet.",
			}}},
		})),
		nil,
	)
	want := DemoView{
		Deployed: true, Ready: true,
		Gateway: true, GatewayAddress: "10.0.101.1",
		NetBird: true, Domain: "whoami.example.com",
		ProxyReady: false, ProxyReason: "NoLoadBalancerIP", ProxyMessage: "No IP yet.",
	}
	if v != want {
		t.Errorf("got %+v\nwant %+v", v, want)
	}
}

func TestDemoViewIgnoresObjectsForgeDidntMake(t *testing.T) {
	// A whoami in the default namespace that someone else made.
	theirs := obj(map[string]any{
		"metadata": map[string]any{"name": "whoami"},
		"status":   map[string]any{"availableReplicas": int64(1)},
	})
	if v := demoView(list(theirs), list(theirs), list(theirs), list(theirs)); v.Deployed || v.Gateway || v.NetBird {
		t.Errorf("got %+v, want nothing", v)
	}
}

func TestDemoViewRemoving(t *testing.T) {
	deleting := forgeMeta(map[string]any{"deletionTimestamp": "2026-12-07T20:00:00Z"})
	// The Deployment is deleted in the foreground, and stays until its pod is
	// gone: removing, not starting.
	v := demoView(list(obj(map[string]any{"metadata": deleting})), nil, nil, nil)
	if !v.Removing || v.Deployed {
		t.Errorf("deployment: got %+v, want removing", v)
	}
	// The ProxyService waits for its NetBird service: removing, and off.
	v = demoView(nil, nil, list(obj(map[string]any{"metadata": deleting, "spec": map[string]any{"domain": "x.example.com"}})), nil)
	if !v.Removing || v.NetBird {
		t.Errorf("proxy: got %+v, want removing and off", v)
	}
	// A Gateway being deleted counts as off.
	v = demoView(nil, list(obj(map[string]any{"metadata": deleting})), nil, nil)
	if !v.Removing || v.Gateway {
		t.Errorf("gateway: got %+v, want removing and off", v)
	}
}

func TestDemoViewStaleProxyStatus(t *testing.T) {
	// Ready for the old domain, but the operator hasn't seen the change yet.
	proxy := obj(map[string]any{
		"metadata": forgeMeta(map[string]any{"generation": int64(3)}),
		"spec":     map[string]any{"domain": "new.example.com"},
		"status": map[string]any{"observedGeneration": int64(2), "conditions": []any{map[string]any{
			"type": "Ready", "status": "True", "reason": "Synced",
		}}},
	})
	v := demoView(nil, nil, list(proxy), nil)
	if v.ProxyReady || v.ProxyReason != "" || v.Domain != "new.example.com" {
		t.Errorf("got %+v, want not ready yet, without a reason", v)
	}
}

func TestDemoOptionsValidate(t *testing.T) {
	cases := map[string]struct {
		o     DemoOptions
		valid bool
	}{
		"gateway only, no domain needed": {DemoOptions{Gateway: true}, true},
		"netbird with a domain":          {DemoOptions{NetBird: true, Domain: " Whoami-Apple.tunnelr.net "}, true},
		"netbird without a domain":       {DemoOptions{NetBird: true}, false},
		"netbird with a bad domain":      {DemoOptions{NetBird: true, Domain: "http://x"}, false},
	}
	for name, tc := range cases {
		msg := tc.o.Validate()
		if (msg == "") != tc.valid {
			t.Errorf("%s: Validate() = %q", name, msg)
		}
	}
	o := DemoOptions{NetBird: true, Domain: " Whoami-Apple.tunnelr.net "}
	o.Validate()
	if o.Domain != "whoami-apple.tunnelr.net" {
		t.Errorf("domain not normalized: %q", o.Domain)
	}
}

func TestDemoViewDefaultGateway(t *testing.T) {
	route := func(name string, accepted string) *unstructured.Unstructured {
		m := forgeMeta(nil)
		m["name"] = name
		return obj(map[string]any{
			"metadata": m,
			"spec":     map[string]any{"hostnames": []any{"whoami.kiwi.k8s.tunnelr.net"}},
			"status": map[string]any{"parents": []any{map[string]any{
				"parentRef":  map[string]any{"name": "default", "namespace": "gateway"},
				"conditions": []any{map[string]any{"type": "Accepted", "status": accepted}},
			}}},
		})
	}
	v := demoView(nil, nil, nil, list(route("whoami-default", "True")))
	if !v.DefaultGateway || !v.DefaultGatewayReady || v.DefaultGatewayHost != "whoami.kiwi.k8s.tunnelr.net" {
		t.Errorf("accepted: got %+v", v)
	}
	if v := demoView(nil, nil, nil, list(route("whoami-default", "False"))); !v.DefaultGateway || v.DefaultGatewayReady {
		t.Errorf("not accepted yet: got %+v", v)
	}
	// The route on the demo's own Gateway isn't this one.
	if v := demoView(nil, nil, nil, list(route("whoami", "True"))); v.DefaultGateway {
		t.Errorf("own route: got %+v", v)
	}
}
