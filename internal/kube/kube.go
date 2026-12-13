// Package kube talks to the management cluster. It watches the CAPI resources
// in the clusters namespace through informers, publishes changes to the
// broker, and creates and deletes clusters.
package kube

import (
	"context"
	"fmt"
	"time"

	"github.com/go-logr/logr"
	corev1 "k8s.io/api/core/v1"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	"k8s.io/apimachinery/pkg/apis/meta/v1/unstructured"
	"k8s.io/apimachinery/pkg/labels"
	"k8s.io/apimachinery/pkg/runtime"
	"k8s.io/apimachinery/pkg/runtime/schema"
	"k8s.io/apimachinery/pkg/types"
	"k8s.io/client-go/rest"
	toolscache "k8s.io/client-go/tools/cache"
	"sigs.k8s.io/controller-runtime/pkg/cache"
	"sigs.k8s.io/controller-runtime/pkg/client"

	"github.com/kerwood/forge/internal/broker"
	"github.com/kerwood/forge/internal/config"
)

var (
	ClusterGVK            = schema.GroupVersionKind{Group: "cluster.x-k8s.io", Version: "v1beta2", Kind: "Cluster"}
	MachineGVK            = schema.GroupVersionKind{Group: "cluster.x-k8s.io", Version: "v1beta2", Kind: "Machine"}
	HelmReleaseProxyGVK   = schema.GroupVersionKind{Group: "addons.cluster.x-k8s.io", Version: "v1alpha1", Kind: "HelmReleaseProxy"}
	HelmChartProxyGVK     = schema.GroupVersionKind{Group: "addons.cluster.x-k8s.io", Version: "v1alpha1", Kind: "HelmChartProxy"}
	ClusterResourceSetGVK = schema.GroupVersionKind{Group: "addons.cluster.x-k8s.io", Version: "v1beta2", Kind: "ClusterResourceSet"}
	ProxmoxMachineGVK     = schema.GroupVersionKind{Group: "infrastructure.cluster.x-k8s.io", Version: "v1alpha2", Kind: "ProxmoxMachine"}

	watched = []schema.GroupVersionKind{ClusterGVK, MachineGVK, HelmReleaseProxyGVK, ProxmoxMachineGVK}
)

// SlotsKey is published when a slot is claimed or freed.
const SlotsKey = "slots"

// ClusterNameLabel is set by CAPI on every Machine and HelmReleaseProxy.
const ClusterNameLabel = "cluster.x-k8s.io/cluster-name"

type Kube struct {
	// client talks to the API server directly, for writes and Secrets.
	client client.Client
	// cache holds the watched CAPI resources, the pages are rendered from it.
	cache  cache.Cache
	broker *broker.Broker
	config config.Config
	log    logr.Logger
	// remotes watches the BGP sessions in the workload clusters.
	remotes *remotes
	// ciliumRestarts guards the Cilium operator restarts, see ciliumrestart.go.
	ciliumRestarts ciliumRestarts
	// addonReadiness notices add-ons becoming Ready, see nudge.go.
	addonReadiness addonReadiness
	// versions are the Kubernetes versions offered, see k8sversions.go.
	versions k8sVersions
}

func New(cfg *rest.Config, conf config.Config, b *broker.Broker, log logr.Logger) (*Kube, error) {
	if _, err := AllSlots(conf); err != nil {
		return nil, err
	}
	scheme := runtime.NewScheme()
	if err := corev1.AddToScheme(scheme); err != nil {
		return nil, err
	}
	c, err := client.New(cfg, client.Options{Scheme: scheme})
	if err != nil {
		return nil, fmt.Errorf("creating client: %w", err)
	}
	// Only the clusters namespace is watched, which is all the RBAC allows.
	ca, err := cache.New(cfg, cache.Options{
		Scheme:            scheme,
		DefaultNamespaces: map[string]cache.Config{conf.Namespace: {}},
		// Of the ConfigMaps, only the slot claims are watched.
		ByObject: map[client.Object]cache.ByObject{
			&corev1.ConfigMap{}: {Label: labels.SelectorFromSet(labels.Set{SlotClaimLabel: "true"})},
		},
	})
	if err != nil {
		return nil, fmt.Errorf("creating cache: %w", err)
	}
	k := &Kube{client: c, cache: ca, broker: b, config: conf, log: log}
	k.remotes = newRemotes(k)
	return k, nil
}

// Start registers the informers and runs the cache until ctx is done. It
// returns once the cache is synced, so the pages never render half a state.
func (k *Kube) Start(ctx context.Context) error {
	if err := k.checkNamespace(ctx); err != nil {
		return err
	}
	k.startVersions(ctx)
	// Before anything reads the labels and annotations, see migrate.go.
	if err := k.migrateLegacyKeys(ctx); err != nil {
		return fmt.Errorf("migrating capi-console keys: %w", err)
	}
	if err := k.checkBGPClusters(ctx); err != nil {
		return err
	}
	if err := k.markPublicOIDC(ctx); err != nil {
		return err
	}
	if err := k.addGatewayAnnotations(ctx); err != nil {
		return fmt.Errorf("adding the gateway annotations: %w", err)
	}
	for _, gvk := range watched {
		inf, err := k.cache.GetInformer(ctx, newObject(gvk))
		if err != nil {
			return fmt.Errorf("informer for %s: %w", gvk.Kind, err)
		}
		isCluster := gvk == ClusterGVK
		if _, err := inf.AddEventHandler(toolscache.ResourceEventHandlerFuncs{
			AddFunc:    func(obj any) { k.changed(ctx, obj, isCluster) },
			UpdateFunc: func(_, obj any) { k.changed(ctx, obj, isCluster) },
			DeleteFunc: func(obj any) {
				k.publish(obj, isCluster)
				if u := asUnstructured(obj); u != nil && u.GetKind() == HelmReleaseProxyGVK.Kind {
					k.addonReadiness.forget(u.GetNamespace() + "/" + u.GetName())
				}
				if isCluster {
					if u := asUnstructured(obj); u != nil {
						k.remotes.sync(ctx, u, true)
						go k.cleanupProxyServices(u.GetName())
					}
					go k.cleanup(ctx)
				}
			},
		}); err != nil {
			return err
		}
	}

	// Slot claims, for the free slot count on the cluster list. A slot is
	// freed when Kubernetes deletes the claim, a moment after the Cluster.
	claims, err := k.cache.GetInformer(ctx, &corev1.ConfigMap{})
	if err != nil {
		return fmt.Errorf("informer for slot claims: %w", err)
	}
	slotsChanged := func(any) { k.broker.Publish(SlotsKey) }
	if _, err := claims.AddEventHandler(toolscache.ResourceEventHandlerFuncs{
		AddFunc:    slotsChanged,
		UpdateFunc: func(_, o any) { slotsChanged(o) },
		DeleteFunc: slotsChanged,
	}); err != nil {
		return err
	}

	errc := make(chan error, 1)
	go func() { errc <- k.cache.Start(ctx) }()

	syncCtx, cancel := context.WithTimeout(ctx, 2*time.Minute)
	defer cancel()
	if !k.cache.WaitForCacheSync(syncCtx) {
		select {
		case err := <-errc:
			return fmt.Errorf("cache stopped: %w", err)
		default:
			return fmt.Errorf("cache did not sync, are the CAPI CRDs installed and the RBAC in place?")
		}
	}
	if err := k.EnsureAddons(ctx); err != nil {
		return fmt.Errorf("applying the add-ons: %w", err)
	}
	// Claims left behind if the console stopped while creating a cluster.
	k.cleanup(ctx)
	return nil
}

func (k *Kube) cleanup(ctx context.Context) {
	if err := k.cleanupClaims(ctx); err != nil {
		k.log.Error(err, "cleaning up slot claims")
	}
}

// changed publishes the change, records the first time a cluster is Ready,
// and starts or stops the watch of the workload cluster.
func (k *Kube) changed(ctx context.Context, obj any, isCluster bool) {
	name := k.publish(obj, isCluster)
	if name != "" {
		go k.markReady(ctx, name)
		go k.ciliumAfterControlPlaneChange(ctx, name)
		go k.upgradeAfterControlPlane(ctx, name)
	}
	if isCluster {
		if u := asUnstructured(obj); u != nil {
			k.remotes.sync(ctx, u, false)
		}
	} else if u := asUnstructured(obj); u != nil && u.GetKind() == HelmReleaseProxyGVK.Kind {
		go k.addonChanged(ctx, u)
	}
}

func asUnstructured(obj any) *unstructured.Unstructured {
	if d, ok := obj.(toolscache.DeletedFinalStateUnknown); ok {
		obj = d.Obj
	}
	u, _ := obj.(*unstructured.Unstructured)
	return u
}

func (k *Kube) publishCluster(name string) {
	k.broker.Publish(k.config.Namespace + "/" + name)
}

// markReady sets ReadyAtAnnotation on a cluster the first time it is Ready.
// The time is when it became Ready, not when the console noticed, so it is
// right even if the console wasn't running then. The annotation change itself
// triggers one more event, which is harmless.
func (k *Kube) markReady(ctx context.Context, name string) {
	v, err := k.Cluster(ctx, name)
	if err != nil || v == nil || v.WasReady || v.Status != StatusReady {
		return
	}
	readyAt := readyTime(v.Timeline)
	if readyAt.IsZero() {
		readyAt = time.Now()
	}
	c := newObject(ClusterGVK)
	c.SetNamespace(k.config.Namespace)
	c.SetName(name)
	patch := fmt.Appendf(nil, `{"metadata":{"annotations":{%q:%q}}}`, ReadyAtAnnotation, readyAt.UTC().Format(time.RFC3339))
	if err := k.client.Patch(ctx, c, client.RawPatch(types.MergePatchType, patch)); err != nil {
		k.log.Error(err, "marking cluster ready", "cluster", name)
	}
}

// publish sends the key (namespace/cluster name) of the cluster an object
// belongs to, and returns the cluster name.
func (k *Kube) publish(obj any, isCluster bool) string {
	if d, ok := obj.(toolscache.DeletedFinalStateUnknown); ok {
		obj = d.Obj
	}
	o, ok := obj.(client.Object)
	if !ok {
		return ""
	}
	name := o.GetLabels()[ClusterNameLabel]
	if isCluster {
		name = o.GetName()
	}
	if name == "" {
		return ""
	}
	k.broker.Publish(o.GetNamespace() + "/" + name)
	return name
}

func newObject(gvk schema.GroupVersionKind) *unstructured.Unstructured {
	u := &unstructured.Unstructured{}
	u.SetGroupVersionKind(gvk)
	return u
}

func newList(gvk schema.GroupVersionKind) *unstructured.UnstructuredList {
	l := &unstructured.UnstructuredList{}
	l.SetGroupVersionKind(gvk.GroupVersion().WithKind(gvk.Kind + "List"))
	return l
}

// checkNamespace makes sure the clusters namespace exists, since Forge can't
// create it: its Role only gives it rights inside it. In a cluster that Role
// can't read the Namespace either, so a refusal is taken as "can't tell".
func (k *Kube) checkNamespace(ctx context.Context) error {
	err := k.client.Get(ctx, client.ObjectKey{Name: k.config.Namespace}, &corev1.Namespace{})
	switch {
	case apierrors.IsNotFound(err):
		return fmt.Errorf("the namespace %q doesn't exist: create it first, Forge only has rights inside it (namespace in the config)", k.config.Namespace)
	case err != nil && !apierrors.IsForbidden(err):
		return fmt.Errorf("checking the namespace %q: %w", k.config.Namespace, err)
	}
	return nil
}
