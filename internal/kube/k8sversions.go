package kube

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/kerwood/forge/internal/config"
)

// The Kubernetes versions the create form offers. Talos runs each node's
// kubelet from ghcr.io/siderolabs/kubelet:<version>, so its tags are the
// versions a cluster can have. Forge offers the newest patch of each of the
// newest kubernetes.minors minor versions the Talos version supports, and
// looks again every hour, so new patches show up by themselves. With
// kubernetes.versions, it offers that list instead.

// kubeletRegistry and kubeletRepository are where the kubelet images are,
// variables for tests.
var (
	kubeletRegistry   = "https://ghcr.io"
	kubeletRepository = "siderolabs/kubelet"
)

const (
	versionsRefresh = time.Hour
	// versionsRetry is how soon to look again after a failed lookup.
	versionsRetry = time.Minute
)

var releaseTagRe = regexp.MustCompile(`^v1\.(\d+)\.(\d+)$`)

// k8sVersions is the offered versions, oldest first.
type k8sVersions struct {
	mu      sync.RWMutex
	offered []string
}

func (v *k8sVersions) get() []string {
	v.mu.RLock()
	defer v.mu.RUnlock()
	return slices.Clone(v.offered)
}

func (v *k8sVersions) set(vs []string) {
	v.mu.Lock()
	defer v.mu.Unlock()
	v.offered = vs
}

// KubernetesVersions are the versions the create form offers, oldest first.
func (k *Kube) KubernetesVersions() []string {
	return k.versions.get()
}

// DefaultKubernetesVersion is the version the create form picks.
func (k *Kube) DefaultKubernetesVersion() string {
	return config.PickVersion(k.versions.get(), k.config.Kubernetes.Default)
}

// startVersions finds the versions to offer, and keeps them up to date. A
// failed lookup is logged and retried: the form offers nothing until one
// succeeds, or the versions from the last one.
func (k *Kube) startVersions(ctx context.Context) {
	if fixed := k.config.Kubernetes.Versions; len(fixed) > 0 {
		vs := slices.Clone(fixed)
		config.SortVersions(vs)
		k.versions.set(vs)
		return
	}
	refresh := func() time.Duration {
		vs, err := lookupVersions(ctx, http.DefaultClient, k.config.Talos.Version, k.config.Kubernetes.Minors)
		if err != nil {
			k.log.Error(err, "looking up the Kubernetes versions, trying again", "in", versionsRetry.String())
			return versionsRetry
		}
		if old := k.versions.get(); !slices.Equal(old, vs) {
			k.log.Info("Kubernetes versions", "offered", vs)
		}
		k.versions.set(vs)
		return versionsRefresh
	}
	next := refresh()
	go func() {
		for {
			select {
			case <-ctx.Done():
				return
			case <-time.After(next):
				next = refresh()
			}
		}
	}()
}

// lookupVersions reads the kubelet image tags, and picks the versions to
// offer from them.
func lookupVersions(ctx context.Context, client *http.Client, talos string, minors int) ([]string, error) {
	ctx, cancel := context.WithTimeout(ctx, 30*time.Second)
	defer cancel()
	tags, err := kubeletTags(ctx, client)
	if err != nil {
		return nil, err
	}
	vs := pickVersions(tags, talos, minors)
	if len(vs) == 0 {
		return nil, fmt.Errorf("no kubelet release fits Talos %s", talos)
	}
	return vs, nil
}

// pickVersions picks the newest patch of each of the newest minors minor
// versions the Talos version supports, oldest first. Pre-releases, like
// v1.38.0-rc.1, and other variants, like -fat, are left out.
func pickVersions(tags []string, talos string, minors int) []string {
	lowest, highest, known := config.TalosKubernetes(talos)
	newest := map[int]int{}
	for _, tag := range tags {
		m := releaseTagRe.FindStringSubmatch(tag)
		if m == nil {
			continue
		}
		minor, _ := strconv.Atoi(m[1])
		patch, _ := strconv.Atoi(m[2])
		if known && (minor < lowest || minor > highest) {
			continue
		}
		if p, ok := newest[minor]; !ok || patch > p {
			newest[minor] = patch
		}
	}
	var ms []int
	for minor := range newest {
		ms = append(ms, minor)
	}
	slices.Sort(ms)
	if len(ms) > minors {
		ms = ms[len(ms)-minors:]
	}
	var out []string
	for _, minor := range ms {
		out = append(out, fmt.Sprintf("v1.%d.%d", minor, newest[minor]))
	}
	return out
}

// kubeletTags lists the kubelet image's tags, with an anonymous pull token,
// following the registry's pages.
func kubeletTags(ctx context.Context, client *http.Client) ([]string, error) {
	var token struct {
		Token string `json:"token"`
	}
	if err := getJSON(ctx, client, kubeletRegistry+"/token?scope=repository:"+kubeletRepository+":pull", "", &token, nil); err != nil {
		return nil, fmt.Errorf("getting a registry token: %w", err)
	}
	var tags []string
	next := kubeletRegistry + "/v2/" + kubeletRepository + "/tags/list?n=1000"
	for page := 0; next != "" && page < 50; page++ {
		var list struct {
			Tags []string `json:"tags"`
		}
		link := ""
		if err := getJSON(ctx, client, next, token.Token, &list, &link); err != nil {
			return nil, fmt.Errorf("listing the kubelet tags: %w", err)
		}
		tags = append(tags, list.Tags...)
		next = nextPage(link)
	}
	return tags, nil
}

// nextPage reads the next page from a Link header, like
// </v2/siderolabs/kubelet/tags/list?last=v1.30.1&n=1000>; rel="next".
func nextPage(link string) string {
	start, end := strings.Index(link, "<"), strings.Index(link, ">")
	if start < 0 || end < start || !strings.Contains(link, `rel="next"`) {
		return ""
	}
	return kubeletRegistry + link[start+1:end]
}

func getJSON(ctx context.Context, client *http.Client, url, token string, out any, link *string) error {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, url, nil)
	if err != nil {
		return err
	}
	if token != "" {
		req.Header.Set("Authorization", "Bearer "+token)
	}
	resp, err := client.Do(req)
	if err != nil {
		return err
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return fmt.Errorf("%s answered %s", url, resp.Status)
	}
	if link != nil {
		*link = resp.Header.Get("Link")
	}
	return json.NewDecoder(resp.Body).Decode(out)
}
