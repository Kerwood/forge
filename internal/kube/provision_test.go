package kube

import (
	"os"
	"path/filepath"
	"reflect"
	"regexp"
	"strings"
	"testing"

	"k8s.io/apimachinery/pkg/apis/meta/v1/unstructured"
	"sigs.k8s.io/yaml"

	"github.com/kerwood/forge/internal/config"
)

func homelab1Form(field string) string {
	return map[string]string{
		"name":                 "homelab-1",
		"kubernetesVersion":    "v1.36.7",
		"controlPlaneReplicas": "1",
		"workers":              "2",
		"workerCores":          "2",
		"workerMemoryGB":       "4",
		"workerDiskGB":         "10",
	}[field]
}

// TestRenderMatchesHomelab1 renders the homelab-1 cluster in slot 1 with the
// default config, and compares it with the hand-written files in testdata,
// which are known to work. Strategic patches are compared without comments.
func TestRenderMatchesHomelab1(t *testing.T) {
	cfg := config.Default()
	p, errs := ParseForm(cfg, homelab1Form)
	if len(errs) > 0 {
		t.Fatalf("form errors: %v", errs)
	}
	var err error
	if p.Slot, err = SlotFor(cfg, 1); err != nil {
		t.Fatal(err)
	}
	objs, err := Render(p)
	if err != nil {
		t.Fatal(err)
	}
	compare(t, objs, "testdata/homelab-1/*.yaml")
}

func TestRenderAddons(t *testing.T) {
	objs, err := RenderAddons(config.Default())
	if err != nil {
		t.Fatal(err)
	}
	compare(t, objs, "testdata/addons/*.yaml")
}

// With a Cloudflare token, the Gateway serves HTTPS, and the token is copied
// into every cluster.
func TestRenderAddonsGatewayTLS(t *testing.T) {
	cfg := config.Default()
	cfg.Gateway.CloudflareAPIToken = `cf_token"with: yaml`
	objs, err := RenderAddons(cfg)
	if err != nil {
		t.Fatal(err)
	}
	var gateway []*unstructured.Unstructured
	for _, u := range objs {
		if u.GetName() == "gateway" || u.GetName() == "cloudflare" || u.GetName() == "cloudflare-api-token" {
			gateway = append(gateway, u)
		}
	}
	compare(t, gateway, "testdata/addons-gateway-tls/*.yaml")

	// Without a DNS zone there is no hostname, so no certificate either.
	cfg.DNS.Zone = ""
	objs, err = RenderAddons(cfg)
	if err != nil {
		t.Fatal(err)
	}
	for _, u := range objs {
		if u.GetName() == "cloudflare" || strings.Contains(str(u, "spec", "valuesTemplate"), "tls:") || strings.Contains(str(u, "spec", "valuesTemplate"), "hostname") {
			t.Errorf("%s %s: want no TLS or hostname without a zone", u.GetKind(), u.GetName())
		}
	}
}

// NetBird's own operator is off by default: only the proxy operator and the
// key it reads are installed.
func TestRenderAddonsNetBirdWithoutOperator(t *testing.T) {
	cfg := config.Default()
	cfg.NetBird.APIKey = "nbp_key"
	objs, err := RenderAddons(cfg)
	if err != nil {
		t.Fatal(err)
	}
	got := map[string]bool{}
	for _, u := range objs {
		got[u.GetKind()+"/"+u.GetName()] = true
	}
	for _, want := range []string{"Secret/netbird-api-key", "ClusterResourceSet/netbird", "HelmChartProxy/netbird-proxy-operator"} {
		if !got[want] {
			t.Errorf("want %s", want)
		}
	}
	if got["HelmChartProxy/netbird"] {
		t.Error("want no HelmChartProxy for NetBird's operator")
	}
}

func TestRenderAddonsNetBird(t *testing.T) {
	cfg := config.Default()
	cfg.NetBird.APIKey = `nbp_key"with: yaml`
	cfg.NetBird.Operator.Enabled = true
	cfg.NetBird.DNSZone = "k8s.example.internal"
	objs, err := RenderAddons(cfg)
	if err != nil {
		t.Fatal(err)
	}
	var netbird []*unstructured.Unstructured
	for _, u := range objs {
		if strings.HasPrefix(u.GetName(), "netbird") {
			netbird = append(netbird, u)
		}
	}
	compare(t, netbird, "testdata/addons-netbird/*.yaml")

	// The key survives the two rounds of YAML: the template, and the
	// manifests the ClusterResourceSet applies.
	envelope, _, _ := unstructured.NestedString(netbird[0].Object, "stringData", "netbird.yaml")
	docs := strings.Split(envelope, "\n---\n")
	var secret map[string]any
	if err := yaml.Unmarshal([]byte(docs[len(docs)-1]), &secret); err != nil {
		t.Fatal(err)
	}
	if got := secret["stringData"].(map[string]any)["NB_API_KEY"]; got != cfg.NetBird.APIKey {
		t.Errorf("NB_API_KEY = %q, want %q", got, cfg.NetBird.APIKey)
	}
}

func compare(t *testing.T, objs []*unstructured.Unstructured, glob string) {
	t.Helper()
	want := map[string]map[string]any{}
	files, _ := filepath.Glob(glob)
	for _, f := range files {
		data, err := os.ReadFile(f)
		if err != nil {
			t.Fatal(err)
		}
		var m map[string]any
		if err := yaml.Unmarshal(data, &m); err != nil {
			t.Fatalf("%s: %v", f, err)
		}
		normalize(m)
		want[key(m)] = m
	}

	if len(objs) != len(want) {
		t.Errorf("rendered %d objects, want %d", len(objs), len(want))
	}
	for _, u := range objs {
		got := u.Object
		normalize(got)
		k := key(got)
		w, ok := want[k]
		if !ok {
			t.Errorf("unexpected object %s", k)
			continue
		}
		if !reflect.DeepEqual(got, w) {
			gy, _ := yaml.Marshal(got)
			wy, _ := yaml.Marshal(w)
			t.Errorf("%s differs\n--- got\n%s\n--- want\n%s", k, gy, wy)
		}
	}
}

func key(m map[string]any) string {
	md, _ := m["metadata"].(map[string]any)
	return m["kind"].(string) + "/" + md["name"].(string)
}

var commentRe = regexp.MustCompile(`(?m)^\s*#.*\n|\s+#.*$`)

// normalize strips comments from multi-line strings (patches and values).
func normalize(v any) {
	switch t := v.(type) {
	case map[string]any:
		for k, x := range t {
			if s, ok := x.(string); ok && strings.Contains(s, "\n") {
				s = commentRe.ReplaceAllString(s, "")
				s = regexp.MustCompile(`\n\s*\n`).ReplaceAllString(s, "\n")
				t[k] = s
			} else {
				normalize(x)
			}
		}
	case []any:
		for i, x := range t {
			if s, ok := x.(string); ok && strings.Contains(s, "\n") {
				s = commentRe.ReplaceAllString(s, "")
				s = regexp.MustCompile(`\n\s*\n`).ReplaceAllString(s, "\n")
				t[i] = s
			} else {
				normalize(x)
			}
		}
	}
}

func TestParseFormErrors(t *testing.T) {
	cases := map[string]struct {
		field, value, wantErr string
	}{
		"bad name":         {"name", "Homelab_1", "name"},
		"two cp nodes":     {"controlPlaneReplicas", "2", "controlPlaneReplicas"},
		"unknown version":  {"kubernetesVersion", "v1.30.0", "kubernetesVersion"},
		"too many workers": {"workers", "99", "workers"},
		// 1 control plane node + 10 workers fits the 11 nodes of a slot, 3 + 10 doesn't.
		"slot too small": {"controlPlaneReplicas", "3", "workers"},
	}
	for name, tc := range cases {
		t.Run(name, func(t *testing.T) {
			get := func(f string) string {
				if f == tc.field {
					return tc.value
				}
				if f == "workers" && tc.field == "controlPlaneReplicas" && tc.wantErr == "workers" {
					return "10"
				}
				return homelab1Form(f)
			}
			_, errs := ParseForm(config.Default(), get)
			if errs[tc.wantErr] == "" {
				t.Errorf("want an error on %s, got %v", tc.wantErr, errs)
			}
		})
	}
}

func TestSlots(t *testing.T) {
	slots, err := AllSlots(config.Default())
	if err != nil {
		t.Fatal(err)
	}
	if len(slots) != 15 {
		t.Fatalf("got %d slots, want 15", len(slots))
	}
	cases := []struct {
		slot                                 Slot
		block, vip, start, end, loadBalancer string
	}{
		{slots[0], "10.5.30.16/28", "10.5.30.17", "10.5.30.18", "10.5.30.30", "10.0.100.0/24"},
		{slots[1], "10.5.30.32/28", "10.5.30.33", "10.5.30.34", "10.5.30.46", "10.0.101.0/24"},
		{slots[14], "10.5.30.240/28", "10.5.30.241", "10.5.30.242", "10.5.30.254", "10.0.114.0/24"},
	}
	for _, c := range cases {
		got := []string{c.slot.Block.String(), c.slot.VIP.String(), c.slot.NodeIPStart.String(), c.slot.NodeIPEnd.String(), c.slot.LoadBalancer.String()}
		want := []string{c.block, c.vip, c.start, c.end, c.loadBalancer}
		if !reflect.DeepEqual(got, want) {
			t.Errorf("slot %d: got %v, want %v", c.slot.N, got, want)
		}
	}
}
