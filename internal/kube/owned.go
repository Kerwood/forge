package kube

import (
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
)

// Everything Forge creates has ManagedByLabel set to "forge", so
//
//	kubectl get <kinds> -l app.kubernetes.io/managed-by=forge
//
// lists it, in the management cluster and in the workload clusters. Forge
// only removes objects that are its own, see ownedByForge.

const (
	ManagedByLabel = "app.kubernetes.io/managed-by"
	managedByForge = "forge"
)

// markOwned adds ManagedByLabel to an object.
func markOwned(o metav1.Object) {
	labels := o.GetLabels()
	if labels == nil {
		labels = map[string]string{}
	}
	labels[ManagedByLabel] = managedByForge
	o.SetLabels(labels)
}

// ownedByForge reports whether Forge made an object: it has ManagedByLabel,
// or, for objects made before the label, Forge is one of its server-side
// apply field managers.
func ownedByForge(o metav1.Object) bool {
	if o.GetLabels()[ManagedByLabel] == managedByForge {
		return true
	}
	for _, f := range o.GetManagedFields() {
		if f.Manager == FieldOwner {
			return true
		}
	}
	return false
}
