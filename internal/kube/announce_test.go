package kube

import (
	"strings"
	"testing"
	"text/template"

	"github.com/kerwood/forge/internal/config"
	"k8s.io/apimachinery/pkg/apis/meta/v1/unstructured"
	"sigs.k8s.io/yaml"
)

// ciliumValues renders the Cilium add-on's values for a cluster, the way the
// add-on provider does.
func ciliumValues(t *testing.T, cfg config.Config, annotations map[string]any) map[string]any {
	t.Helper()
	objs, err := RenderAddons(cfg)
	if err != nil {
		t.Fatal(err)
	}
	for _, u := range objs {
		if u.GetKind() != "HelmChartProxy" || u.GetName() != "cilium" {
			continue
		}
		tmpl, _, _ := unstructured.NestedString(u.Object, "spec", "valuesTemplate")
		var b strings.Builder
		data := map[string]any{"Cluster": map[string]any{"metadata": map[string]any{"name": "kiwi", "annotations": annotations}}}
		if err := template.Must(template.New("v").Parse(tmpl)).Execute(&b, data); err != nil {
			t.Fatal(err)
		}
		var v map[string]any
		if err := yaml.Unmarshal([]byte(b.String()), &v); err != nil {
			t.Fatalf("%v\n%s", err, b.String())
		}
		return v
	}
	t.Fatal("no cilium HelmChartProxy")
	return nil
}

func TestCiliumValuesAnnounce(t *testing.T) {
	pool := func(extra map[string]any) map[string]any {
		out := map[string]any{"forge/lb-start": "10.0.97.2", "forge/lb-stop": "10.0.97.254", "forge/gateway-ip": "10.0.97.1"}
		for k, v := range extra {
			out[k] = v
		}
		return out
	}

	// BGP, and no cilium values that would replace the chart's. A cluster's
	// own forge/announce doesn't matter: the site's setting does.
	cfg := testConfig(t)
	for _, a := range []map[string]any{pool(nil), pool(map[string]any{AnnounceAnnotation: "l2"})} {
		v := ciliumValues(t, cfg, a)
		// JSON numbers, from YAML.
		if asn, _, _ := unstructured.NestedFieldNoCopy(v, "bgp", "localASN"); asn != float64(64513) {
			t.Errorf("%v: want BGP, got %v", a, v["bgp"])
		}
		if _, ok := v["cilium"]; ok || v["announce"] != nil {
			t.Errorf("%v: want no cilium or announce, got %v", a, v)
		}
	}

	cfg.LoadBalancers.Announce = config.AnnounceL2
	l2 := ciliumValues(t, cfg, pool(nil))
	if l2["announce"] != "l2" || l2["bgp"] != nil {
		t.Errorf("l2: want announce l2 and no BGP, got %v", l2)
	}
	if on, _, _ := unstructured.NestedBool(l2, "cilium", "l2announcements", "enabled"); !on {
		t.Errorf("l2: want Cilium's L2 announcements on, got %v", l2["cilium"])
	}
	if on, _, _ := unstructured.NestedBool(l2, "cilium", "bgpControlPlane", "enabled"); on {
		t.Error("l2: want the BGP control plane off")
	}
	if ifs, _, _ := unstructured.NestedStringSlice(l2, "l2", "interfaces"); len(ifs) != 1 || ifs[0] != "^eth0$" {
		t.Errorf("l2: want the node interface, got %v", ifs)
	}

	// Both in one cilium map, YAML allows the key once.
	both := ciliumValues(t, cfg, pool(map[string]any{"forge/hubble": "true"}))
	c, _ := both["cilium"].(map[string]any)
	if c["l2announcements"] == nil || c["hubble"] == nil {
		t.Errorf("l2 and Hubble: want both, got %v", c)
	}
}

// Forge won't start when clusters were created with the other announce.
// Clusters from before L2 have no forge/announce, and use BGP.
func TestAnnounceMismatch(t *testing.T) {
	cluster := func(name, announce string) unstructured.Unstructured {
		c := unstructured.Unstructured{}
		c.SetName(name)
		if announce != "" {
			c.SetAnnotations(map[string]string{AnnounceAnnotation: announce})
		}
		return c
	}
	clusters := []unstructured.Unstructured{cluster("alan", "bgp"), cluster("banana", ""), cluster("termite", "l2")}

	err := announceMismatch(config.AnnounceBGP, clusters)
	if err == nil || !strings.Contains(err.Error(), "created with l2: termite.") {
		t.Errorf("bgp: want termite named, got %v", err)
	}
	err = announceMismatch(config.AnnounceL2, clusters)
	if err == nil || !strings.Contains(err.Error(), "created with bgp: alan, banana.") || !strings.Contains(err.Error(), "set announce back to bgp") {
		t.Errorf("l2: want alan and banana named, got %v", err)
	}
	if err := announceMismatch(config.AnnounceBGP, clusters[:2]); err != nil {
		t.Errorf("all BGP: want no error, got %v", err)
	}
}

// With L2, the pools come out of the node network's own subnet: a /25 of
// nodes in /28 slots, and the other /25 split into 8 pools.
func TestL2Slots(t *testing.T) {
	cfg := testConfig(t)
	cfg.LoadBalancers.Announce = config.AnnounceL2
	cfg.Nodes.Network = "192.168.10.0/25"
	cfg.Nodes.Gateway = "192.168.10.1"
	cfg.LoadBalancers.Network = "192.168.10.128/25"
	slots, err := AllSlots(cfg)
	if err != nil {
		t.Fatal(err)
	}
	s := slots[0]
	if len(slots) != 7 || s.Block.String() != "192.168.10.16/28" || s.LoadBalancer.String() != "192.168.10.144/28" ||
		s.GatewayIP.String() != "192.168.10.145" || s.ServicesStart.String() != "192.168.10.146" || s.ServicesStop.String() != "192.168.10.158" {
		t.Errorf("got %d slots, first %+v", len(slots), s)
	}
}
