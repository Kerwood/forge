package kube

import (
	"bytes"
	"testing"
	"text/template"

	"sigs.k8s.io/yaml"
)

// The Cilium values turn Hubble's relay and UI on with the annotation, and
// render to valid YAML either way, as the add-on provider renders them.
func TestCiliumValuesHubble(t *testing.T) {
	objs, err := RenderAddons(testConfig(t))
	if err != nil {
		t.Fatal(err)
	}
	var values string
	for _, u := range objs {
		if u.GetName() == "cilium" {
			values = str(u, "spec", "valuesTemplate")
		}
	}
	tpl := template.Must(template.New("values").Parse(values))
	render := func(annotations map[string]any) map[string]any {
		var buf bytes.Buffer
		cluster := map[string]any{"metadata": map[string]any{"name": "banana", "annotations": annotations}}
		if err := tpl.Execute(&buf, map[string]any{"Cluster": cluster}); err != nil {
			t.Fatal(err)
		}
		var v map[string]any
		if err := yaml.Unmarshal(buf.Bytes(), &v); err != nil {
			t.Fatalf("%v\n%s", err, buf.String())
		}
		return v
	}
	base := map[string]any{"forge/lb-start": "10.0.100.2", "forge/lb-stop": "10.0.100.254", "forge/gateway-ip": "10.0.100.1"}
	if v := render(base); v["cilium"] != nil || v["hubbleUI"] != nil {
		t.Errorf("off: got cilium=%v hubbleUI=%v", v["cilium"], v["hubbleUI"])
	}
	on := map[string]any{HubbleAnnotation: "true"}
	for k, a := range base {
		on[k] = a
	}
	v := render(on)
	ui, _, _ := unstructuredString(v, "hubbleUI", "httpRoute", "hostname")
	relay, _ := v["cilium"].(map[string]any)["hubble"].(map[string]any)["relay"].(map[string]any)["enabled"].(bool)
	if !relay || ui != "hubble.banana.k8s.example.org" {
		t.Errorf("on: relay=%v hostname=%q", relay, ui)
	}
}

func unstructuredString(m map[string]any, fields ...string) (string, bool, error) {
	var cur any = m
	for _, f := range fields {
		mm, ok := cur.(map[string]any)
		if !ok {
			return "", false, nil
		}
		cur = mm[f]
	}
	s, ok := cur.(string)
	return s, ok, nil
}
