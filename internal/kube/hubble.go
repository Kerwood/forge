package kube

import (
	"context"
	"fmt"

	"k8s.io/apimachinery/pkg/apis/meta/v1/unstructured"
	"k8s.io/apimachinery/pkg/types"
	"sigs.k8s.io/controller-runtime/pkg/client"
)

// Hubble's relay and UI are turned on per cluster with HubbleAnnotation. Forge
// only sets the annotation: the Cilium HelmChartProxy reads it, see
// addons.yaml.tmpl, and the add-on provider upgrades the cluster's Cilium
// release. The UI is served on the default Gateway, at HubbleHost.

const (
	HubbleAnnotation = "forge/hubble"
	// hubbleWatch is the name of the watch of Hubble's Deployments, since
	// Deployments are watched for the demo too.
	hubbleWatch = "hubble/deployments"
)

// HubbleView is Hubble's state in a cluster.
type HubbleView struct {
	// Enabled is what Forge asked for, from the annotation.
	Enabled bool
	// Running is true while the relay or the UI exists, Ready once both run.
	Running bool
	Ready   bool
}

// Busy reports whether Hubble is being turned on or off.
func (h HubbleView) Busy() bool {
	return h.Enabled != h.Running || (h.Enabled && !h.Ready)
}

// HubbleHost is the Hubble UI's hostname on the default Gateway.
func HubbleHost(cluster, zone string) string {
	return "hubble." + cluster + "." + zone
}

// hubbleState reads Hubble's Deployments in kube-system.
func hubbleState(deployments []*unstructured.Unstructured) (running, ready bool) {
	seen := map[string]bool{}
	for _, d := range deployments {
		if d.GetDeletionTimestamp() != nil {
			continue
		}
		running = true
		seen[d.GetName()] = num(d, "status", "availableReplicas") > 0
	}
	return running, seen["hubble-relay"] && seen["hubble-ui"]
}

// SetHubble turns Hubble's relay and UI on or off in a cluster.
func (k *Kube) SetHubble(ctx context.Context, cluster string, on bool) error {
	c := newObject(ClusterGVK)
	if err := k.client.Get(ctx, client.ObjectKey{Namespace: k.config.Namespace, Name: cluster}, c); err != nil {
		return fmt.Errorf("reading the cluster: %w", err)
	}
	if c.GetDeletionTimestamp() != nil {
		return &ScaleError{"The cluster is being deleted."}
	}
	value := `"true"`
	if !on {
		value = "null"
	}
	patch := fmt.Appendf(nil, `{"metadata":{"annotations":{%q:%s}}}`, HubbleAnnotation, value)
	return k.client.Patch(ctx, c, client.RawPatch(types.MergePatchType, patch))
}
