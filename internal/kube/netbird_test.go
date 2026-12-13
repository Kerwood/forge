package kube

import (
	"context"
	"testing"

	"k8s.io/apimachinery/pkg/apis/meta/v1/unstructured"
	"k8s.io/apimachinery/pkg/runtime"
	"k8s.io/apimachinery/pkg/runtime/schema"
	dynamicfake "k8s.io/client-go/dynamic/fake"
)

func newObj(apiVersion, kind, ns, name string) *unstructured.Unstructured {
	u := &unstructured.Unstructured{}
	u.SetAPIVersion(apiVersion)
	u.SetKind(kind)
	u.SetNamespace(ns)
	u.SetName(name)
	return u
}

func fakeCluster(objs ...runtime.Object) *dynamicfake.FakeDynamicClient {
	lists := map[schema.GroupVersionResource]string{
		namespaceGVR: "NamespaceList", podGVR: "PodList", deploymentGVR: "DeploymentList",
		serviceGVR: "ServiceList", secretGVR: "SecretList", configMapGVR: "ConfigMapList",
	}
	return dynamicfake.NewSimpleDynamicClientWithCustomListKinds(runtime.NewScheme(), lists, objs...)
}

func TestNamespaceEmpty(t *testing.T) {
	ctx := context.Background()
	ns := newObj("v1", "Namespace", "", "netbird")
	rootCA := newObj("v1", "ConfigMap", "netbird", "kube-root-ca.crt")

	if empty, err := namespaceEmpty(ctx, fakeCluster(ns, rootCA), "netbird"); err != nil || !empty {
		t.Errorf("only the CA ConfigMap left: empty %v, %v", empty, err)
	}
	if empty, _ := namespaceEmpty(ctx, fakeCluster(ns, rootCA, newObj("v1", "Secret", "netbird", "other")), "netbird"); empty {
		t.Error("a namespace with a Secret isn't empty")
	}
	if empty, _ := namespaceEmpty(ctx, fakeCluster(ns, newObj("apps/v1", "Deployment", "netbird", "app")), "netbird"); empty {
		t.Error("a namespace with a Deployment isn't empty")
	}
	if empty, _ := namespaceEmpty(ctx, fakeCluster(), "netbird"); empty {
		t.Error("a missing namespace has nothing to delete")
	}
}
