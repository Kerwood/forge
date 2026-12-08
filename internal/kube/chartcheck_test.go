package kube

import (
	"context"
	"net/http"
	"net/http/httptest"
	"testing"

	"k8s.io/apimachinery/pkg/apis/meta/v1/unstructured"
)

func TestHasChart(t *testing.T) {
	requests := 0
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		requests++
		if r.URL.Path != "/charts/index.yaml" {
			http.NotFound(w, r)
			return
		}
		w.Write([]byte("apiVersion: v1\nentries:\n  capi-cilium:\n    - version: 1.0.3\n    - version: 1.0.2\n"))
	}))
	defer srv.Close()

	hcp := func(repo, chart, version string) *unstructured.Unstructured {
		u := &unstructured.Unstructured{}
		u.SetKind("HelmChartProxy")
		_ = unstructured.SetNestedField(u.Object, repo, "spec", "repoURL")
		_ = unstructured.SetNestedField(u.Object, chart, "spec", "chartName")
		_ = unstructured.SetNestedField(u.Object, version, "spec", "version")
		return u
	}
	c := newChartIndexes()
	ctx := context.Background()
	repo := srv.URL + "/charts/"
	cases := []struct {
		u    *unstructured.Unstructured
		want bool
	}{
		{hcp(repo, "capi-cilium", "1.0.3"), true},
		{hcp(repo, "capi-cilium", "v1.0.3"), true},
		{hcp(repo, "capi-cilium", "1.0.4"), false},
		{hcp(repo, "capi-netbird", "1.0.1"), false},
		// OCI registries aren't checked.
		{hcp("oci://ghcr.io/x", "y", "1.0.0"), true},
	}
	for _, tc := range cases {
		got, err := c.hasChart(ctx, tc.u)
		if err != nil {
			t.Fatal(err)
		}
		if got != tc.want {
			t.Errorf("%s %s: got %v, want %v", str(tc.u, "spec", "chartName"), str(tc.u, "spec", "version"), got, tc.want)
		}
	}
	if requests != 1 {
		t.Errorf("read the index %d times, want once", requests)
	}

	// Not a HelmChartProxy.
	cm := &unstructured.Unstructured{}
	cm.SetKind("ConfigMap")
	if ok, err := c.hasChart(ctx, cm); !ok || err != nil {
		t.Errorf("ConfigMap: %v %v", ok, err)
	}
	// A repository that can't be read is an error, not a missing version.
	if _, err := c.hasChart(ctx, hcp(srv.URL+"/missing", "capi-cilium", "1.0.3")); err == nil {
		t.Error("want an error for an unreadable index")
	}
}
