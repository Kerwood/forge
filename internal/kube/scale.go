package kube

import (
	"context"
	"fmt"
	"time"

	"k8s.io/apimachinery/pkg/runtime/schema"
	"k8s.io/apimachinery/pkg/types"
	"sigs.k8s.io/controller-runtime/pkg/client"
)

// Scaling a cluster: the number of workers, and control plane HA, which is 3
// control plane nodes instead of 1 (etcd needs an odd number). Both are only
// allowed while the cluster isn't already changing.

var (
	MachineDeploymentGVK = schema.GroupVersionKind{Group: "cluster.x-k8s.io", Version: "v1beta2", Kind: "MachineDeployment"}
	TalosControlPlaneGVK = schema.GroupVersionKind{Group: "controlplane.cluster.x-k8s.io", Version: "v1alpha3", Kind: "TalosControlPlane"}
)

const (
	// HAControlPlaneReplicas is the number of control plane nodes with HA.
	HAControlPlaneReplicas = 3
)

// ScaleError is a scaling request that isn't allowed, with a message for the user.
type ScaleError struct{ Msg string }

func (e *ScaleError) Error() string { return e.Msg }

// replicas are the requested and current numbers of a control plane or workers.
type replicas struct {
	spec, current, ready int64
}

func (r replicas) settled() bool {
	return r.current == r.spec && r.ready == r.spec
}

// scaleState reads the control plane and workers directly, not from the
// cache, so a scale that was just requested is seen right away.
func (k *Kube) scaleState(ctx context.Context, cluster string) (cp, workers replicas, err error) {
	read := func(gvk schema.GroupVersionKind, name string) (replicas, error) {
		u := newObject(gvk)
		if err := k.client.Get(ctx, client.ObjectKey{Namespace: k.config.Namespace, Name: name}, u); err != nil {
			return replicas{}, fmt.Errorf("reading %s %s: %w", gvk.Kind, name, err)
		}
		return replicas{
			spec:    num(u, "spec", "replicas"),
			current: num(u, "status", "replicas"),
			ready:   num(u, "status", "readyReplicas"),
		}, nil
	}
	if cp, err = read(TalosControlPlaneGVK, cluster+"-cp"); err != nil {
		return
	}
	workers, err = read(MachineDeploymentGVK, cluster+"-w")
	return
}

// checkNotUpgrading refuses scaling while the cluster is being upgraded.
func (k *Kube) checkNotUpgrading(ctx context.Context, cluster string) error {
	c := newObject(ClusterGVK)
	if err := k.client.Get(ctx, client.ObjectKey{Namespace: k.config.Namespace, Name: cluster}, c); err != nil {
		return fmt.Errorf("reading the cluster: %w", err)
	}
	if to := c.GetAnnotations()[UpgradeAnnotation]; to != "" {
		return &ScaleError{"The cluster is being upgraded to " + to + ". Try again when it is done."}
	}
	return nil
}

// checkSettled refuses while the control plane or the workers are still changing.
func checkSettled(cp, workers replicas) error {
	if !cp.settled() || !workers.settled() {
		return &ScaleError{"The cluster is still scaling. Try again when it is done."}
	}
	return nil
}

// ScaleWorkers sets the number of workers.
func (k *Kube) ScaleWorkers(ctx context.Context, cluster string, n int) error {
	cp, workers, err := k.scaleState(ctx, cluster)
	if err != nil {
		return err
	}
	if err := checkSettled(cp, workers); err != nil {
		return err
	}
	if err := k.checkNotUpgrading(ctx, cluster); err != nil {
		return err
	}
	if limit := MaxWorkers(k.config, int(cp.spec)); n < 0 || n > limit {
		return &ScaleError{fmt.Sprintf("Use 0 to %d workers.", limit)}
	}
	return k.setReplicas(ctx, MachineDeploymentGVK, cluster+"-w", n)
}

// SetControlPlaneHA scales the control plane to 3 nodes, or back to 1.
func (k *Kube) SetControlPlaneHA(ctx context.Context, cluster string, ha bool) error {
	cp, workers, err := k.scaleState(ctx, cluster)
	if err != nil {
		return err
	}
	if err := checkSettled(cp, workers); err != nil {
		return err
	}
	if err := k.checkNotUpgrading(ctx, cluster); err != nil {
		return err
	}
	n := 1
	if ha {
		n = HAControlPlaneReplicas
		// The two extra control plane nodes need room in the slot.
		if limit := MaxWorkers(k.config, n); workers.spec > int64(limit) {
			return &ScaleError{fmt.Sprintf("With HA there is room for %d workers. Scale the workers down to %d first.", limit, limit)}
		}
	}
	return k.setReplicas(ctx, TalosControlPlaneGVK, cluster+"-cp", n)
}

func (k *Kube) setReplicas(ctx context.Context, gvk schema.GroupVersionKind, name string, n int) error {
	u := newObject(gvk)
	u.SetNamespace(k.config.Namespace)
	u.SetName(name)
	patch := fmt.Appendf(nil, `{"spec":{"replicas":%d}}`, n)
	if err := k.client.Patch(ctx, u, client.RawPatch(types.MergePatchType, patch), client.FieldOwner(FieldOwner)); err != nil {
		return fmt.Errorf("scaling %s %s: %w", gvk.Kind, name, err)
	}
	return nil
}

// joinTime is how long a new machine may take to become Ready, Cilium
// included, before it counts as a problem rather than a node still joining.
const joinTime = 15 * time.Minute

// scaling reports whether a cluster's control plane or workers are changing:
// a scale or rollout in progress, a different number of machines than
// requested, a machine still being created or deleted, or a new machine whose
// node isn't Ready yet. CAPI calls a machine Running once its node exists,
// before Cilium runs on it.
//
// An older machine whose node isn't Ready is a problem, not a change, so the
// cluster shows as Degraded then.
func scaling(cpDesired, cpCurrent, wDesired, wCurrent int64, machines []MachineView, now time.Time, changing bool) bool {
	if changing || cpCurrent != cpDesired || wCurrent != wDesired {
		return true
	}
	for _, m := range machines {
		if m.Phase != "Running" {
			return true
		}
		if !m.Ready && now.Sub(m.Created) < joinTime {
			return true
		}
	}
	return false
}
