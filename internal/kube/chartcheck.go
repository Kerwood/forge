package kube

import (
	"context"
	"fmt"
	"io"
	"net/http"
	"strings"
	"time"

	"k8s.io/apimachinery/pkg/apis/meta/v1/unstructured"
	"sigs.k8s.io/yaml"
)

// A HelmChartProxy that names a chart version its repository doesn't have
// makes the add-on provider fail on every cluster. So before Forge applies
// one, it checks the repository's index, and keeps the HelmChartProxy as it
// is when the version is missing: a config that is ahead of a chart release
// changes nothing until the release is out.

// chartIndex is the part of a Helm repository's index.yaml Forge reads.
type chartIndex struct {
	Entries map[string][]struct {
		Version string `json:"version"`
	} `json:"entries"`
}

// chartIndexes reads the index of each Helm repository once.
type chartIndexes struct {
	client *http.Client
	read   map[string]*chartIndex
}

func newChartIndexes() *chartIndexes {
	return &chartIndexes{client: &http.Client{Timeout: 15 * time.Second}, read: map[string]*chartIndex{}}
}

func (c *chartIndexes) get(ctx context.Context, repo string) (*chartIndex, error) {
	if idx, ok := c.read[repo]; ok {
		return idx, nil
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, strings.TrimSuffix(repo, "/")+"/index.yaml", nil)
	if err != nil {
		return nil, err
	}
	resp, err := c.client.Do(req)
	if err != nil {
		return nil, err
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return nil, fmt.Errorf("%s/index.yaml: %s", repo, resp.Status)
	}
	body, err := io.ReadAll(io.LimitReader(resp.Body, 64<<20))
	if err != nil {
		return nil, err
	}
	idx := &chartIndex{}
	if err := yaml.Unmarshal(body, idx); err != nil {
		return nil, fmt.Errorf("%s/index.yaml: %w", repo, err)
	}
	c.read[repo] = idx
	return idx, nil
}

// hasChart reports whether a HelmChartProxy's chart version is released. An
// object that isn't a HelmChartProxy, or a repository that isn't a plain
// HTTP Helm repository, like an OCI registry, is taken as released.
func (c *chartIndexes) hasChart(ctx context.Context, u *unstructured.Unstructured) (bool, error) {
	if u.GetKind() != "HelmChartProxy" {
		return true, nil
	}
	repo, name, version := str(u, "spec", "repoURL"), str(u, "spec", "chartName"), str(u, "spec", "version")
	if !strings.HasPrefix(repo, "http://") && !strings.HasPrefix(repo, "https://") || version == "" {
		return true, nil
	}
	idx, err := c.get(ctx, repo)
	if err != nil {
		return false, err
	}
	for _, e := range idx.Entries[name] {
		if strings.TrimPrefix(e.Version, "v") == strings.TrimPrefix(version, "v") {
			return true, nil
		}
	}
	return false, nil
}
