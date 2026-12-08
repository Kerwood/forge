package kube

import (
	"context"
	"fmt"
	"sync"
	"time"

	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/types"
	"sigs.k8s.io/controller-runtime/pkg/client"
)

// Cilium's operator checks for the Gateway API CRDs only when it starts. If
// it restarts while the API is briefly unreachable, like while control plane
// nodes are added or removed, the check fails, and its Gateway controller
// stays off without any sign: Gateways are never programmed. So once a
// control plane change is done, Forge restarts the operator.
//
// The cluster is marked with CiliumRestartAnnotation while its control plane
// changes, so a Forge restart in between doesn't lose it.

const (
	CiliumRestartAnnotation = "forge/restart-cilium-operator"
	// ciliumRestartRetry is how long to wait before trying again, when the
	// workload cluster can't be reached.
	ciliumRestartRetry = 30 * time.Second
	// ciliumRestartQuiet keeps one control plane change from restarting the
	// operator twice, while the removed mark reaches the cache.
	ciliumRestartQuiet = 2 * time.Minute
)

// ciliumRestarts are the clusters whose operator is being restarted or was
// just restarted, by cluster name.
type ciliumRestarts struct {
	mu   sync.Mutex
	busy map[string]bool
	last map[string]time.Time
}

func (c *ciliumRestarts) start(name string) bool {
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.busy == nil {
		c.busy, c.last = map[string]bool{}, map[string]time.Time{}
	}
	if c.busy[name] || time.Since(c.last[name]) < ciliumRestartQuiet {
		return false
	}
	c.busy[name] = true
	return true
}

func (c *ciliumRestarts) done(name string, restarted bool) {
	c.mu.Lock()
	defer c.mu.Unlock()
	delete(c.busy, name)
	if restarted {
		c.last[name] = time.Now()
	}
}

// ciliumAfterControlPlaneChange marks a cluster while its control plane
// changes, and restarts the Cilium operator once the change is done. It runs
// on every change to the cluster or its machines.
func (k *Kube) ciliumAfterControlPlaneChange(ctx context.Context, name string) {
	v, err := k.Cluster(ctx, name)
	if err != nil || v == nil || !v.WasReady || v.Status == StatusDeleting {
		return
	}
	switch {
	case v.ControlPlaneChanging && !v.CiliumRestartPending:
		if err := k.setCiliumRestartMark(ctx, name, true); err != nil {
			k.log.Error(err, "marking the cluster for a Cilium operator restart", "cluster", name)
		}
	case !v.ControlPlaneChanging && v.CiliumRestartPending:
		if !k.ciliumRestarts.start(name) {
			return
		}
		restarted := false
		defer func() { k.ciliumRestarts.done(name, restarted) }()
		if err := k.restartCiliumOperator(ctx, name); err != nil {
			k.log.Info("can't restart the Cilium operator yet, trying again", "cluster", name, "error", err.Error())
			time.AfterFunc(ciliumRestartRetry, func() {
				if ctx.Err() == nil {
					k.ciliumAfterControlPlaneChange(ctx, name)
				}
			})
			return
		}
		restarted = true
		k.log.Info("restarted the Cilium operator after a control plane change", "cluster", name)
		if err := k.setCiliumRestartMark(ctx, name, false); err != nil {
			k.log.Error(err, "removing the Cilium operator restart mark", "cluster", name)
		}
	}
}

func (k *Kube) setCiliumRestartMark(ctx context.Context, name string, pending bool) error {
	c := newObject(ClusterGVK)
	c.SetNamespace(k.config.Namespace)
	c.SetName(name)
	value := `"pending"`
	if !pending {
		value = "null"
	}
	patch := fmt.Appendf(nil, `{"metadata":{"annotations":{%q:%s}}}`, CiliumRestartAnnotation, value)
	return k.client.Patch(ctx, c, client.RawPatch(types.MergePatchType, patch))
}

// restartCiliumOperator restarts the Cilium operator in a workload cluster,
// the way kubectl rollout restart does.
func (k *Kube) restartCiliumOperator(ctx context.Context, name string) error {
	c := k.remotes.client(name)
	if c == nil {
		return fmt.Errorf("the cluster's API can't be reached")
	}
	patch := fmt.Appendf(nil, `{"spec":{"template":{"metadata":{"annotations":{"kubectl.kubernetes.io/restartedAt":%q}}}}}`,
		time.Now().UTC().Format(time.RFC3339))
	_, err := c.Resource(deploymentGVR).Namespace("kube-system").Patch(ctx, "cilium-operator", types.MergePatchType, patch,
		metav1.PatchOptions{FieldManager: FieldOwner})
	return err
}

// controlPlaneChanging reports whether control plane nodes are being added
// or removed, or aren't all running and ready yet.
func controlPlaneChanging(desired, current, ready int64, machines []MachineView) bool {
	if current != desired || ready != desired {
		return true
	}
	for _, m := range machines {
		if m.Role == "control plane" && (m.Phase != "Running" || !m.Ready) {
			return true
		}
	}
	return false
}
