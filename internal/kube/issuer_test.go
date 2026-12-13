package kube

import (
	"sigs.k8s.io/yaml"
	"strings"
	"testing"
	"text/template"

	"github.com/kerwood/forge/internal/config"
	"k8s.io/apimachinery/pkg/apis/meta/v1/unstructured"
)

func TestServiceAccountIssuer(t *testing.T) {
	if got := ServiceAccountIssuer("banana", "k8s.tunnelr.net"); got != "https://oidc.banana.k8s.tunnelr.net" {
		t.Errorf("got %q", got)
	}
	if got := ServiceAccountIssuer("banana", ""); got != "" {
		t.Errorf("without a zone Talos' default stays, got %q", got)
	}
}

// Without a DNS zone, the control plane gets no issuer patch.
func TestRenderWithoutZoneKeepsDefaultIssuer(t *testing.T) {
	cfg := testConfig(t)
	cfg.DNS.Zone = ""
	p, errs := ParseForm(cfg, testVersions, homelab1Form)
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
	for _, o := range objs {
		if o.GetKind() != "TalosControlPlane" {
			continue
		}
		patches, _, _ := unstructured.NestedSlice(o.Object, "spec", "controlPlaneConfig", "controlplane", "strategicPatches")
		for _, patch := range patches {
			if strings.Contains(patch.(string), "KubeServiceAccountConfig") || strings.Contains(patch.(string), "jwks") {
				t.Errorf("the patch should keep Talos' issuer:\n%s", patch)
			}
		}
		return
	}
	t.Fatal("no TalosControlPlane")
}

// The OIDC discovery add-on is published through NetBird only with the
// NetBird add-ons and a proxy domain over the zone, and not without a zone.
func TestRenderAddonsOIDCDiscovery(t *testing.T) {
	values := func(cfg config.Config) (string, bool) {
		objs, err := RenderAddons(cfg)
		if err != nil {
			t.Fatal(err)
		}
		for _, u := range objs {
			if u.GetKind() == "HelmChartProxy" && u.GetName() == "oidc-discovery" {
				v, _, _ := unstructured.NestedString(u.Object, "spec", "valuesTemplate")
				return v, true
			}
		}
		return "", false
	}
	cfg := testConfig(t)
	if v, _ := values(cfg); strings.Contains(v, "netbird") || strings.Contains(v, "LoadBalancer") {
		t.Errorf("without NetBird, no NetBird values:\n%s", v)
	}
	cfg.NetBird.APIKey = "nbp_key"
	cfg.NetBird.Enabled = true
	if v, _ := values(cfg); !strings.Contains(v, "netbird:\n  enabled: true") || !strings.Contains(v, "type: LoadBalancer") {
		t.Errorf("with NetBird and the proxy domain over the zone, it is public:\n%s", v)
	}
	cfg.NetBird.OIDCDiscovery = config.ProxyAccess{CrowdSec: "enforce", Rules: []config.AccessRule{
		{Action: "allow", Country: "DK"}, {Action: "allow", Country: "US"}, {Action: "block", IP: "203.0.113.7"},
	}}
	want := "  accessRestrictions:\n    allowedCountries:\n    - DK\n    - US\n    blockedCidrs:\n    - 203.0.113.7/32\n    crowdsec: enforce"
	if v, _ := values(cfg); !strings.Contains(v, want) {
		t.Errorf("the rules go to the ProxyService as lists, want\n%s\nin\n%s", want, v)
	}
	cfg.NetBird.ProxyDomain = "example.com"
	if v, _ := values(cfg); strings.Contains(v, "netbird") {
		t.Errorf("a proxy domain that doesn't cover the zone can't serve the issuer:\n%s", v)
	}
	cfg.DNS.Zone = ""
	if _, ok := values(cfg); ok {
		t.Error("without a zone there is no issuer, and no add-on")
	}
}

func TestOIDCDiscoveryForm(t *testing.T) {
	cfg := testConfig(t)
	form := func(oidc string) (Params, FormErrors) {
		return ParseForm(cfg, testVersions, func(k string) string {
			if k == "oidcDiscovery" {
				return oidc
			}
			return homelab1Form(k)
		})
	}
	if p, errs := form("on"); len(errs) > 0 || !p.OIDCDiscovery {
		t.Errorf("got %v, %v", p.OIDCDiscovery, errs)
	}
	if p, _ := form(""); p.OIDCDiscovery {
		t.Error("off unless checked")
	}
	cfg.DNS.Zone = ""
	if _, errs := form("on"); errs["oidcDiscovery"] == "" {
		t.Error("needs a zone")
	}
}

// The add-on's values for each cluster, rendered the way the add-on
// provider does: public through NetBird only with the cluster's annotation.
func TestOIDCValuesPerCluster(t *testing.T) {
	cfg := testConfig(t)
	cfg.NetBird.APIKey, cfg.NetBird.Enabled = "nbp_key", true
	objs, err := RenderAddons(cfg)
	if err != nil {
		t.Fatal(err)
	}
	var tmpl string
	for _, u := range objs {
		if u.GetKind() == "HelmChartProxy" && u.GetName() == "oidc-discovery" {
			tmpl, _, _ = unstructured.NestedString(u.Object, "spec", "valuesTemplate")
		}
	}
	render := func(annotations map[string]any) map[string]any {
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
	public := render(map[string]any{OIDCPublicAnnotation: "true"})
	if nb, _ := public["netbird"].(map[string]any); nb["enabled"] != true {
		t.Errorf("public: want NetBird, got %v", public)
	}
	if svc, _, _ := unstructured.NestedString(public, "k8s-jwks-proxy", "service", "type"); svc != "LoadBalancer" {
		t.Errorf("public: want a LoadBalancer Service, got %q", svc)
	}
	for _, a := range []map[string]any{{OIDCPublicAnnotation: "false"}, {}} {
		v := render(a)
		if _, ok := v["netbird"]; ok {
			t.Errorf("%v: want no NetBird, got %v", a, v)
		}
		if _, ok, _ := unstructured.NestedMap(v, "k8s-jwks-proxy", "service"); ok {
			t.Errorf("%v: want the default Service", a)
		}
		if host, _, _ := unstructured.NestedStringSlice(v, "k8s-jwks-proxy", "httpRoute", "hostnames"); len(host) != 1 || host[0] != "oidc.kiwi.k8s.example.org" {
			t.Errorf("%v: the Gateway route stays, got %v", a, host)
		}
	}
}

func TestOIDCPublicForm(t *testing.T) {
	cfg := testConfig(t)
	form := func(fields map[string]string) (Params, FormErrors) {
		return ParseForm(cfg, testVersions, func(k string) string {
			if v, ok := fields[k]; ok {
				return v
			}
			return homelab1Form(k)
		})
	}
	if _, errs := form(map[string]string{"oidcDiscovery": "on", "oidcPublic": "on"}); errs["oidcPublic"] == "" {
		t.Error("public without NetBird should be refused")
	}
	cfg.NetBird.APIKey, cfg.NetBird.Enabled = "nbp_key", true
	p, errs := form(map[string]string{"oidcDiscovery": "on", "oidcPublic": "on"})
	if len(errs) > 0 || !p.OIDCDiscovery || !p.OIDCPublic {
		t.Errorf("got %+v, %v", p, errs)
	}
	if p, _ := form(map[string]string{"oidcPublic": "on"}); p.OIDCPublic {
		t.Error("public needs OIDC discovery")
	}
	p.Slot, _ = SlotFor(cfg, 1)
	objs, err := Render(p)
	if err != nil {
		t.Fatal(err)
	}
	if a := objs[0].GetAnnotations()[OIDCPublicAnnotation]; objs[0].GetKind() != "Cluster" || a != "true" {
		t.Errorf("the Cluster's %s: %q", OIDCPublicAnnotation, a)
	}
}
