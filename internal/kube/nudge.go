package kube

import (
	"context"
	"fmt"
	"sync"
	"time"

	"k8s.io/apimachinery/pkg/apis/meta/v1/unstructured"
	"k8s.io/apimachinery/pkg/types"
	"sigs.k8s.io/controller-runtime/pkg/client"
)

// The add-on provider retries a failed install with a pause that doubles
// each time. An add-on whose chart needs another add-on's CRDs, like the
// Gateway needing cert-manager's, fails from the moment the cluster is
// created, so by the time it could install, the pause has grown to minutes.
// When one of a cluster's add-ons becomes Ready, Forge touches the others
// that aren't, which makes the provider try them again at once. Forge doesn't
// need to know which add-on waits for which.

// NudgeAnnotation is set on a HelmReleaseProxy to make the provider retry it.
const NudgeAnnotation = "forge/nudged-at"

// addonReadiness remembers whether each HelmReleaseProxy was Ready, to notice
// when one becomes Ready.
type addonReadiness struct {
	mu    sync.Mutex
	ready map[string]bool
}

// becameReady records an add-on's readiness, and reports whether it was seen
// not Ready before and is Ready now.
func (a *addonReadiness) becameReady(key string, ready bool) bool {
	a.mu.Lock()
	defer a.mu.Unlock()
	if a.ready == nil {
		a.ready = map[string]bool{}
	}
	was, seen := a.ready[key]
	a.ready[key] = ready
	return seen && !was && ready
}

func (a *addonReadiness) forget(key string) {
	a.mu.Lock()
	defer a.mu.Unlock()
	delete(a.ready, key)
}

// addonChanged nudges a cluster's waiting add-ons when one of them becomes Ready.
func (k *Kube) addonChanged(ctx context.Context, h *unstructured.Unstructured) {
	ready, _ := condition(h, "Ready")
	if !k.addonReadiness.becameReady(h.GetNamespace()+"/"+h.GetName(), ready) {
		return
	}
	cluster := h.GetLabels()[ClusterNameLabel]
	if cluster == "" {
		return
	}
	if err := k.nudgeAddons(ctx, cluster); err != nil {
		k.log.Error(err, "nudging the add-ons", "cluster", cluster)
	}
}

// nudgeAddons touches every add-on of a cluster that isn't Ready.
func (k *Kube) nudgeAddons(ctx context.Context, cluster string) error {
	list := newList(HelmReleaseProxyGVK)
	if err := k.cache.List(ctx, list, client.InNamespace(k.config.Namespace), client.MatchingLabels{ClusterNameLabel: cluster}); err != nil {
		return err
	}
	patch := fmt.Appendf(nil, `{"metadata":{"annotations":{%q:%q}}}`, NudgeAnnotation, time.Now().UTC().Format(time.RFC3339Nano))
	for i := range list.Items {
		h := &list.Items[i]
		if ready, _ := condition(h, "Ready"); ready || h.GetDeletionTimestamp() != nil {
			continue
		}
		if err := k.client.Patch(ctx, h, client.RawPatch(types.MergePatchType, patch)); err != nil {
			return fmt.Errorf("%s: %w", h.GetName(), err)
		}
		k.log.Info("nudged an add-on to try again", "cluster", cluster, "addon", str(h, "spec", "releaseName"))
	}
	return nil
}
