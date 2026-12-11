package config

import (
	"context"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

func fakeCCM(t *testing.T, tags ...string) {
	t.Helper()
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		for _, tag := range tags {
			if r.URL.Path == "/"+tag+"/docs/deploy/cloud-controller-manager.yml" {
				return
			}
		}
		http.NotFound(w, r)
	}))
	t.Cleanup(srv.Close)
	old := ccmBase
	ccmBase = srv.URL
	t.Cleanup(func() { ccmBase = old })
}

func TestResolveCCMManifest(t *testing.T) {
	fakeCCM(t, "v1.13.0", "v1.14.0", "v1.14.1")
	cfg := Config{Talos: Talos{Version: "v1.14.7"}}
	if err := cfg.ResolveCCMManifest(context.Background(), http.DefaultClient); err != nil {
		t.Fatal(err)
	}
	if !strings.HasSuffix(cfg.Talos.CCMManifest, "/v1.14.1/docs/deploy/cloud-controller-manager.yml") {
		t.Errorf("want the newest 1.14 release, got %s", cfg.Talos.CCMManifest)
	}

	cfg = Config{Talos: Talos{Version: "v1.15.0"}}
	err := cfg.ResolveCCMManifest(context.Background(), http.DefaultClient)
	if err == nil || !strings.Contains(err.Error(), "no v1.15 release") {
		t.Errorf("a Talos without a CCM release should say so, got %v", err)
	}

	cfg = Config{Talos: Talos{Version: "v1.15.0", CCMManifest: ccmBase + "/v1.13.0/docs/deploy/cloud-controller-manager.yml"}}
	if err := cfg.ResolveCCMManifest(context.Background(), http.DefaultClient); err != nil {
		t.Errorf("a set manifest that exists is used: %v", err)
	}
	cfg.Talos.CCMManifest = ccmBase + "/v9.9.9/docs/deploy/cloud-controller-manager.yml"
	if err := cfg.ResolveCCMManifest(context.Background(), http.DefaultClient); err == nil {
		t.Error("a set manifest that doesn't exist should be refused")
	}
}
