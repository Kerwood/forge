package kube

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"slices"
	"testing"
)

func TestPickVersions(t *testing.T) {
	tags := []string{
		"v1.31.14", "v1.32.13", "v1.33.9", "v1.34.13", "v1.35.11", "v1.35.12", "v1.35.12-fat",
		"v1.36.7", "v1.36.8", "v1.37.3", "v1.37.4", "v1.38.0-rc.1", "v1.38.0", "latest",
	}
	// Talos 1.14 supports Kubernetes 1.32 to 1.37: 1.38 is left out.
	got := pickVersions(tags, "v1.14.7", 3)
	if want := []string{"v1.35.12", "v1.36.8", "v1.37.4"}; !slices.Equal(got, want) {
		t.Errorf("got %v, want %v", got, want)
	}
	if got := pickVersions(tags, "v1.14.7", 10); got[0] != "v1.32.13" || len(got) != 6 {
		t.Errorf("all of Talos 1.14's minors: %v", got)
	}
	// A Talos version Forge doesn't know isn't limited.
	if got := pickVersions(tags, "v1.99.0", 1); !slices.Equal(got, []string{"v1.38.0"}) {
		t.Errorf("unknown Talos: %v", got)
	}
}

func TestKubeletTags(t *testing.T) {
	pages := map[string][]string{"": {"v1.36.7", "v1.36.8"}, "v1.36.8": {"v1.37.4", "v1.38.0-rc.1"}}
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/token":
			if err := json.NewEncoder(w).Encode(map[string]string{"token": "t0k"}); err != nil {
				t.Error(err)
			}
		case "/v2/siderolabs/kubelet/tags/list":
			if r.Header.Get("Authorization") != "Bearer t0k" {
				http.Error(w, "no token", http.StatusUnauthorized)
				return
			}
			last := r.URL.Query().Get("last")
			if last == "" {
				w.Header().Set("Link", `</v2/siderolabs/kubelet/tags/list?last=v1.36.8&n=1000>; rel="next"`)
			}
			if err := json.NewEncoder(w).Encode(map[string]any{"tags": pages[last]}); err != nil {
				t.Error(err)
			}
		default:
			http.NotFound(w, r)
		}
	}))
	defer srv.Close()
	old := kubeletRegistry
	kubeletRegistry = srv.URL
	defer func() { kubeletRegistry = old }()

	vs, err := lookupVersions(context.Background(), srv.Client(), "v1.14.7", 2)
	if err != nil {
		t.Fatal(err)
	}
	if want := []string{"v1.36.8", "v1.37.4"}; !slices.Equal(vs, want) {
		t.Errorf("both pages: got %v, want %v", vs, want)
	}
}

// A cluster on an older patch is offered the looked-up newer ones.
func TestUpgradeTargetsFromLookedUpVersions(t *testing.T) {
	offered := []string{"v1.35.12", "v1.36.8", "v1.37.4"}
	if got := UpgradeTargets(offered, "v1.36.7"); !slices.Equal(got, []string{"v1.36.8", "v1.37.4"}) {
		t.Errorf("got %v", got)
	}
}
