package kube

import (
	"context"
	"encoding/json"
	"fmt"
	"strings"

	corev1 "k8s.io/api/core/v1"
	"k8s.io/apimachinery/pkg/types"
	"sigs.k8s.io/controller-runtime/pkg/client"
)

// legacyPrefix is the label and annotation prefix from before the console
// was called Forge.
const legacyPrefix = "capi-console/"

// migrateLegacyKeys renames capi-console/* labels and annotations to forge/*
// on Clusters and slot claims. It runs before the shared HelmChartProxy is
// applied, since its values read forge/lb-cidr from each Cluster. It does
// nothing once every object is migrated.
func (k *Kube) migrateLegacyKeys(ctx context.Context) error {
	clusters := newList(ClusterGVK)
	if err := k.client.List(ctx, clusters, client.InNamespace(k.config.Namespace)); err != nil {
		return fmt.Errorf("listing clusters: %w", err)
	}
	for i := range clusters.Items {
		if err := k.migrateObject(ctx, &clusters.Items[i]); err != nil {
			return err
		}
	}

	var claims corev1.ConfigMapList
	if err := k.client.List(ctx, &claims, client.InNamespace(k.config.Namespace), client.MatchingLabels{legacyPrefix + "slot-claim": "true"}); err != nil {
		return fmt.Errorf("listing slot claims: %w", err)
	}
	for i := range claims.Items {
		if err := k.migrateObject(ctx, &claims.Items[i]); err != nil {
			return err
		}
	}
	return nil
}

// migrateObject moves the legacy keys of one object to the new prefix in a
// single merge patch.
func (k *Kube) migrateObject(ctx context.Context, o client.Object) error {
	labels := renamed(o.GetLabels())
	annotations := renamed(o.GetAnnotations())
	if len(labels) == 0 && len(annotations) == 0 {
		return nil
	}
	meta := map[string]any{}
	if len(labels) > 0 {
		meta["labels"] = labels
	}
	if len(annotations) > 0 {
		meta["annotations"] = annotations
	}
	patch, err := json.Marshal(map[string]any{"metadata": meta})
	if err != nil {
		return err
	}
	k.log.Info("renaming capi-console keys to forge", "object", fmt.Sprintf("%T", o), "name", o.GetName())
	if err := k.client.Patch(ctx, o, client.RawPatch(types.MergePatchType, patch)); err != nil {
		return fmt.Errorf("migrating %s: %w", o.GetName(), err)
	}
	return nil
}

// renamed returns a merge patch for a label or annotation map: each legacy
// key is removed (null) and its value set under the new prefix.
func renamed(m map[string]string) map[string]any {
	out := map[string]any{}
	for key, value := range m {
		if rest, ok := strings.CutPrefix(key, legacyPrefix); ok {
			out[key] = nil
			out["forge/"+rest] = value
		}
	}
	return out
}
