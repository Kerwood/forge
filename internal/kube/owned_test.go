package kube

import (
	"testing"

	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/apis/meta/v1/unstructured"
)

func TestOwnedByForge(t *testing.T) {
	labeled := &unstructured.Unstructured{}
	markOwned(labeled)
	if !ownedByForge(labeled) {
		t.Error("an object with the label is Forge's")
	}
	// Made before the label: Forge is a field manager.
	applied := &unstructured.Unstructured{}
	applied.SetManagedFields([]metav1.ManagedFieldsEntry{{Manager: "manager"}, {Manager: FieldOwner}})
	if !ownedByForge(applied) {
		t.Error("an object Forge applied is Forge's")
	}
	other := &unstructured.Unstructured{}
	other.SetLabels(map[string]string{ManagedByLabel: "Helm"})
	other.SetManagedFields([]metav1.ManagedFieldsEntry{{Manager: "kubectl-client-side-apply"}})
	if ownedByForge(other) {
		t.Error("someone else's object, with the same name, isn't Forge's")
	}
}

// Every object Forge renders gets the label.
func TestRenderedObjectsAreMarked(t *testing.T) {
	cfg := testConfig(t)
	p, errs := ParseForm(cfg, testVersions, homelab1Form)
	if len(errs) > 0 {
		t.Fatal(errs)
	}
	var err error
	if p.Slot, err = SlotFor(cfg, 1); err != nil {
		t.Fatal(err)
	}
	cluster, err := Render(p)
	if err != nil {
		t.Fatal(err)
	}
	addons, err := RenderAddons(cfg)
	if err != nil {
		t.Fatal(err)
	}
	for _, u := range append(cluster, addons...) {
		if u.GetLabels()[ManagedByLabel] != "forge" {
			t.Errorf("%s %s has no %s label", u.GetKind(), u.GetName(), ManagedByLabel)
		}
	}
}
