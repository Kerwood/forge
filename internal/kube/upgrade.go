package kube

import (
	"context"
	"fmt"
	"regexp"
	"sort"
	"strconv"

	"github.com/kerwood/forge/internal/config"
	"k8s.io/apimachinery/pkg/runtime/schema"
	"k8s.io/apimachinery/pkg/types"
	"sigs.k8s.io/controller-runtime/pkg/client"
)

// Upgrading a cluster's Kubernetes version. CAPI replaces the nodes one at a
// time: the Talos control plane provider rolls the control plane out when
// TalosControlPlane.spec.version changes, and the MachineDeployment rolls the
// workers out when its template's version changes. Each new node gets the new
// kubelet, from the Machine's version.
//
// Kubernetes needs the control plane upgraded before the workers, one minor
// version at a time. CAPI only orders this itself with ClusterClass, so Forge
// does: it marks the Cluster with UpgradeAnnotation, upgrades the control
// plane, upgrades the workers once the control plane is done, and removes the
// mark once they are too. The mark keeps an upgrade going across a Forge
// restart.

const UpgradeAnnotation = "forge/upgrade-to"

var k8sVersionRe = regexp.MustCompile(`^v?1\.(\d+)\.(\d+)$`)

// minorPatch returns the minor and patch of a version like v1.36.7.
func minorPatch(v string) (minor, patch int, ok bool) {
	m := k8sVersionRe.FindStringSubmatch(v)
	if m == nil {
		return 0, 0, false
	}
	minor, _ = strconv.Atoi(m[1])
	patch, _ = strconv.Atoi(m[2])
	return minor, patch, true
}

// UpgradeTargets are the offered versions a cluster on current can be
// upgraded to: a newer patch of its minor version, or the next minor
// version. Kubernetes can't skip a minor version, or go back.
func UpgradeTargets(versions []config.KubernetesVersion, current string) []config.KubernetesVersion {
	curMinor, curPatch, ok := minorPatch(current)
	if !ok {
		return nil
	}
	var out []config.KubernetesVersion
	for _, v := range versions {
		minor, patch, ok := minorPatch(v.Version)
		if !ok {
			continue
		}
		if (minor == curMinor && patch > curPatch) || minor == curMinor+1 {
			out = append(out, v)
		}
	}
	// Oldest first.
	sort.Slice(out, func(i, j int) bool {
		mi, pi, _ := minorPatch(out[i].Version)
		mj, pj, _ := minorPatch(out[j].Version)
		return mi < mj || (mi == mj && pi < pj)
	})
	return out
}

// StartUpgrade upgrades a cluster to the target version: the control plane
// now, the workers once it is done, see upgradeAfterControlPlane.
func (k *Kube) StartUpgrade(ctx context.Context, cluster, target string) error {
	c := newObject(ClusterGVK)
	if err := k.client.Get(ctx, client.ObjectKey{Namespace: k.config.Namespace, Name: cluster}, c); err != nil {
		return fmt.Errorf("reading the cluster: %w", err)
	}
	if to := c.GetAnnotations()[UpgradeAnnotation]; to != "" {
		return &ScaleError{fmt.Sprintf("The cluster is already being upgraded to %s.", to)}
	}
	cp, workers, err := k.scaleState(ctx, cluster)
	if err != nil {
		return err
	}
	if err := checkSettled(cp, workers); err != nil {
		return err
	}
	current, err := k.controlPlaneVersion(ctx, cluster)
	if err != nil {
		return err
	}
	valid := false
	for _, v := range UpgradeTargets(k.config.Kubernetes.Versions, current) {
		valid = valid || v.Version == target
	}
	if !valid {
		return &ScaleError{fmt.Sprintf("%s can't be upgraded to %s.", current, target)}
	}

	if err := k.patchMerge(ctx, ClusterGVK, cluster, fmt.Sprintf(`{"metadata":{"annotations":{%q:%q}}}`, UpgradeAnnotation, target)); err != nil {
		return err
	}
	return k.patchMerge(ctx, TalosControlPlaneGVK, cluster+"-cp", fmt.Sprintf(`{"spec":{"version":%q}}`, target))
}

// upgradeAfterControlPlane moves an upgrade on: it upgrades the workers once
// every control plane node runs the target version and the control plane is
// settled, and removes the mark once the workers are done too. It runs on
// every change to the cluster or its machines.
func (k *Kube) upgradeAfterControlPlane(ctx context.Context, name string) {
	v, err := k.Cluster(ctx, name)
	if err != nil || v == nil || v.UpgradingTo == "" || v.Status == StatusDeleting {
		return
	}
	md := newObject(MachineDeploymentGVK)
	if err := k.client.Get(ctx, client.ObjectKey{Namespace: k.config.Namespace, Name: name + "-w"}, md); err != nil {
		k.log.Error(err, "reading the workers for the upgrade", "cluster", name)
		return
	}
	switch upgradeStep(v, str(md, "spec", "template", "spec", "version")) {
	case upgradeWorkers:
		if err := k.patchMerge(ctx, MachineDeploymentGVK, name+"-w", fmt.Sprintf(`{"spec":{"template":{"spec":{"version":%q}}}}`, v.UpgradingTo)); err != nil {
			k.log.Error(err, "upgrading the workers", "cluster", name)
			return
		}
		k.log.Info("control plane upgraded, upgrading the workers", "cluster", name, "version", v.UpgradingTo)
	case upgradeDone:
		if err := k.patchMerge(ctx, ClusterGVK, name, fmt.Sprintf(`{"metadata":{"annotations":{%q:null}}}`, UpgradeAnnotation)); err != nil {
			k.log.Error(err, "finishing the upgrade", "cluster", name)
			return
		}
		k.log.Info("upgrade done", "cluster", name, "version", v.UpgradingTo)
	}
}

type upgradeAction int

const (
	upgradeWait upgradeAction = iota
	upgradeWorkers
	upgradeDone
)

// upgradeStep decides what an upgrade needs next, from the cluster and the
// version the workers' MachineDeployment is set to. The control plane is done
// when it is settled and every control plane machine has the target version;
// the workers when nothing is changing and every worker has it.
func upgradeStep(v *ClusterView, workersVersion string) upgradeAction {
	target := v.UpgradingTo
	cpDone := !v.ControlPlaneChanging
	workersDone := !v.Scaling
	for _, m := range v.Machines {
		if m.Role == "control plane" {
			cpDone = cpDone && m.Version == target
		} else {
			workersDone = workersDone && m.Version == target
		}
	}
	workersStarted := workersVersion == target
	switch {
	case !cpDone:
		return upgradeWait
	case !workersStarted:
		return upgradeWorkers
	case workersDone:
		return upgradeDone
	default:
		return upgradeWait
	}
}

// controlPlaneVersion is the version the control plane is set to.
func (k *Kube) controlPlaneVersion(ctx context.Context, cluster string) (string, error) {
	u := newObject(TalosControlPlaneGVK)
	if err := k.client.Get(ctx, client.ObjectKey{Namespace: k.config.Namespace, Name: cluster + "-cp"}, u); err != nil {
		return "", fmt.Errorf("reading the control plane: %w", err)
	}
	return str(u, "spec", "version"), nil
}

func (k *Kube) patchMerge(ctx context.Context, gvk schema.GroupVersionKind, name, patch string) error {
	u := newObject(gvk)
	u.SetNamespace(k.config.Namespace)
	u.SetName(name)
	if err := k.client.Patch(ctx, u, client.RawPatch(types.MergePatchType, []byte(patch)), client.FieldOwner(FieldOwner)); err != nil {
		return fmt.Errorf("patching %s %s: %w", gvk.Kind, name, err)
	}
	return nil
}
