package config

import (
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
)

func TestDefaultsAreValid(t *testing.T) {
	cfg, err := Load("")
	if err != nil {
		t.Fatalf("the defaults: %v", err)
	}
	v, ok := cfg.Kubernetes.Version("v1.37.3")
	if !ok || !strings.Contains(v.Warning, "Cilium") {
		t.Errorf("v1.37.3 should be offered with a Cilium warning, got %+v", v)
	}
	if cfg.Kubernetes.Versions[0].Version != "v1.36.7" {
		t.Errorf("the default should be v1.36.7, got %s", cfg.Kubernetes.Versions[0].Version)
	}
}

func load(t *testing.T, yaml string) (Config, error) {
	t.Helper()
	path := filepath.Join(t.TempDir(), "config.yaml")
	if err := os.WriteFile(path, []byte(yaml), 0o600); err != nil {
		t.Fatal(err)
	}
	return Load(path)
}

func TestKubernetesVersionsInConfigFile(t *testing.T) {
	// Plain versions, as before, and versions with a warning.
	cfg, err := load(t, `
kubernetes:
  versions:
    - v1.35.11
    - version: v1.37.3
      warning: Not officially supported.
`)
	if err != nil {
		t.Fatal(err)
	}
	want := []KubernetesVersion{{Version: "v1.35.11"}, {Version: "v1.37.3", Warning: "Not officially supported."}}
	if len(cfg.Kubernetes.Versions) != 2 || cfg.Kubernetes.Versions[0] != want[0] || cfg.Kubernetes.Versions[1] != want[1] {
		t.Errorf("got %+v, want %+v", cfg.Kubernetes.Versions, want)
	}

	if _, err := load(t, "kubernetes:\n  versions:\n    - version: v1.36.7\n      warnin: typo\n"); err == nil {
		t.Error("an unknown field should be refused")
	}
}

func TestKubernetesVersionsMustFitTalos(t *testing.T) {
	cases := map[string]struct {
		yaml string
		ok   bool
	}{
		"oldest for Talos 1.14":   {"kubernetes:\n  versions: [v1.32.13]\n", true},
		"newest for Talos 1.14":   {"kubernetes:\n  versions: [v1.37.3]\n", true},
		"too old for Talos 1.14":  {"kubernetes:\n  versions: [v1.31.14]\n", false},
		"too new for Talos 1.14":  {"kubernetes:\n  versions: [v1.38.0]\n", false},
		"fits an older Talos":     {"talos:\n  version: v1.13.5\nkubernetes:\n  versions: [v1.31.14]\n", true},
		"too new for older Talos": {"talos:\n  version: v1.13.5\nkubernetes:\n  versions: [v1.37.3]\n", false},
		"Talos without a range":   {"talos:\n  version: v1.15.0\nkubernetes:\n  versions: [v1.38.0]\n", true},
		"not a version":           {"kubernetes:\n  versions: [latest]\n", false},
	}
	for name, tc := range cases {
		_, err := load(t, tc.yaml)
		if (err == nil) != tc.ok {
			t.Errorf("%s: err = %v", name, err)
		}
	}
	_, err := load(t, "kubernetes:\n  versions: [v1.38.0]\n")
	if err == nil || !strings.Contains(err.Error(), "supports Kubernetes 1.32 to 1.37") {
		t.Errorf("the error should say what Talos supports, got %v", err)
	}
}

func TestSortedVersions(t *testing.T) {
	k := Kubernetes{Versions: []KubernetesVersion{{Version: "v1.36.7"}, {Version: "v1.35.11"}, {Version: "v1.37.3"}, {Version: "v1.35.9"}}}
	var got []string
	for _, v := range k.Sorted() {
		got = append(got, v.Version)
	}
	want := []string{"v1.35.9", "v1.35.11", "v1.36.7", "v1.37.3"}
	if !slices.Equal(got, want) {
		t.Errorf("got %v, want %v", got, want)
	}
	if k.Versions[0].Version != "v1.36.7" {
		t.Error("Sorted must not reorder the config, whose first version is the default")
	}
}
