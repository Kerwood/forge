package kube

import (
	"bytes"
	"compress/gzip"
	"encoding/base64"
	"testing"
)

// secretField encodes a release as Helm stores it, and the API returns it.
func secretField(t *testing.T, release string) string {
	t.Helper()
	var buf bytes.Buffer
	zw := gzip.NewWriter(&buf)
	if _, err := zw.Write([]byte(release)); err != nil {
		t.Fatal(err)
	}
	if err := zw.Close(); err != nil {
		t.Fatal(err)
	}
	helm := base64.StdEncoding.EncodeToString(buf.Bytes())
	return base64.StdEncoding.EncodeToString([]byte(helm))
}

func TestDecodeRelease(t *testing.T) {
	cases := map[string]struct {
		release string
		want    ReleaseInfo
	}{
		"wrapper chart": {
			`{"chart":{"metadata":{"name":"capi-cilium","version":"1.0.1","appVersion":"1.20.5","dependencies":[{"name":"cilium","version":"1.20.5"}]}}}`,
			ReleaseInfo{Chart: "cilium", Version: "1.20.5"},
		},
		"upstream chart": {
			`{"chart":{"metadata":{"name":"cert-manager","version":"v1.21.3","appVersion":"v1.21.3"}}}`,
			ReleaseInfo{Chart: "cert-manager", Version: "1.21.3"},
		},
		"no appVersion": {
			`{"chart":{"metadata":{"name":"tool","version":"2.0.0"}}}`,
			ReleaseInfo{Chart: "tool", Version: "2.0.0"},
		},
	}
	for name, tc := range cases {
		got, err := decodeRelease(secretField(t, tc.release))
		if err != nil {
			t.Fatalf("%s: %v", name, err)
		}
		if got != tc.want {
			t.Errorf("%s: got %+v, want %+v", name, got, tc.want)
		}
	}
}
