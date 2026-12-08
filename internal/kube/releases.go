package kube

import (
	"bytes"
	"compress/gzip"
	"context"
	"encoding/base64"
	"encoding/json"
	"fmt"
	"io"
	"strings"
	"time"

	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/runtime/schema"
)

// The add-on table shows the software an add-on installs, like cilium
// 1.20.5, rather than the chart Forge installs it with, like capi-cilium
// 1.0.1. Only the Helm release in the workload cluster has that: Helm
// stores the chart's metadata in a Secret per revision. It is read once
// per revision, in the background, and kept.

var secretGVR = schema.GroupVersionResource{Version: "v1", Resource: "secrets"}

// releaseRetry is how long a failed read of a release waits before it is retried.
const releaseRetry = 30 * time.Second

// ReleaseInfo is the software a Helm release installs.
type ReleaseInfo struct {
	// Chart is the upstream chart: the only dependency of a wrapper chart
	// like capi-cilium, otherwise the chart itself.
	Chart string
	// Version is the chart's appVersion, the version of the software,
	// without a leading v, so every add-on shows it the same way.
	Version string
}

type releaseEntry struct {
	info   ReleaseInfo
	done   bool
	failed time.Time
}

// release returns the ReleaseInfo of a release revision in a workload
// cluster. Until it is read, it returns false and starts the read, and the
// cluster page is updated when it is done.
func (r *remotes) release(cluster, namespace, name string, revision int64) (ReleaseInfo, bool) {
	r.mu.Lock()
	w := r.watches[cluster]
	r.mu.Unlock()
	if w == nil || revision == 0 {
		return ReleaseInfo{}, false
	}
	key := fmt.Sprintf("%s/%s/%d", namespace, name, revision)

	w.mu.Lock()
	defer w.mu.Unlock()
	if e, ok := w.releases[key]; ok && (e.done || time.Since(e.failed) < releaseRetry) {
		return e.info, e.done
	}
	if w.client == nil {
		return ReleaseInfo{}, false
	}
	client := w.client
	w.releases[key] = &releaseEntry{failed: time.Now()} // In progress; retried if it fails.
	go func() {
		ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
		defer cancel()
		secret := fmt.Sprintf("sh.helm.release.v1.%s.v%d", name, revision)
		u, err := client.Resource(secretGVR).Namespace(namespace).Get(ctx, secret, metav1.GetOptions{})
		var info ReleaseInfo
		if err == nil {
			data, _ := u.Object["data"].(map[string]any)
			encoded, _ := data["release"].(string)
			info, err = decodeRelease(encoded)
		}
		if err != nil {
			r.k.log.V(1).Info("reading helm release", "cluster", cluster, "release", key, "error", err)
			return
		}
		w.mu.Lock()
		w.releases[key] = &releaseEntry{info: info, done: true}
		w.mu.Unlock()
		r.k.publishCluster(cluster)
	}()
	return ReleaseInfo{}, false
}

// decodeRelease reads the chart metadata from the release field of a Helm
// release Secret, as the API returns it: base64 of Helm's base64 of the
// gzipped release JSON.
func decodeRelease(field string) (ReleaseInfo, error) {
	helm, err := base64.StdEncoding.DecodeString(field)
	if err != nil {
		return ReleaseInfo{}, fmt.Errorf("decoding secret data: %w", err)
	}
	raw, err := base64.StdEncoding.DecodeString(string(helm))
	if err != nil {
		return ReleaseInfo{}, fmt.Errorf("decoding release: %w", err)
	}
	if bytes.HasPrefix(raw, []byte{0x1f, 0x8b}) {
		zr, err := gzip.NewReader(bytes.NewReader(raw))
		if err != nil {
			return ReleaseInfo{}, err
		}
		if raw, err = io.ReadAll(zr); err != nil {
			return ReleaseInfo{}, fmt.Errorf("decompressing release: %w", err)
		}
	}
	var rel struct {
		Chart struct {
			Metadata struct {
				Name         string `json:"name"`
				Version      string `json:"version"`
				AppVersion   string `json:"appVersion"`
				Dependencies []struct {
					Name string `json:"name"`
				} `json:"dependencies"`
			} `json:"metadata"`
		} `json:"chart"`
	}
	if err := json.Unmarshal(raw, &rel); err != nil {
		return ReleaseInfo{}, fmt.Errorf("parsing release: %w", err)
	}
	m := rel.Chart.Metadata
	info := ReleaseInfo{Chart: m.Name, Version: m.AppVersion}
	if len(m.Dependencies) == 1 {
		info.Chart = m.Dependencies[0].Name
	}
	if info.Version == "" {
		info.Version = m.Version
	}
	info.Version = strings.TrimPrefix(info.Version, "v")
	return info, nil
}
