package kube

import (
	"context"
	"fmt"
	"time"

	corev1 "k8s.io/api/core/v1"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/runtime/schema"
	"k8s.io/client-go/dynamic"
	"sigs.k8s.io/controller-runtime/pkg/client"
)

// With netbird.enabled off, the NetBird proxy operator is uninstalled from
// every cluster, and the NetBird API key Forge copied into them is deleted.
// Not at once: the operator's finalizer deletes a ProxyService's NetBird service, so
// while a cluster still has a ProxyService, like the OIDC discovery add-on's
// on its way out, or the Gateway & Proxy test's, the operator stays. Forge
// looks again every minute until none is left.

const netbirdRemovalRetry = time.Minute

// removeNetBird uninstalls the NetBird proxy operator once no cluster has a
// ProxyService, trying again until then.
func (k *Kube) removeNetBird(ctx context.Context) {
	for {
		busy, err := k.clustersWithProxyServices(ctx)
		switch {
		case err != nil:
			k.log.Info("can't tell yet whether the NetBird proxy operator is still needed, trying again", "error", err.Error())
		case len(busy) > 0:
			k.log.Info("netbird.enabled is off, the NetBird proxy operator is removed once these clusters have no ProxyService left",
				"clusters", busy)
		default:
			if err := k.uninstallNetBird(ctx); err != nil {
				k.log.Error(err, "removing the NetBird proxy operator, trying again")
			} else {
				return
			}
		}
		select {
		case <-ctx.Done():
			return
		case <-time.After(netbirdRemovalRetry):
		}
	}
}

// clustersWithProxyServices are the clusters that still have a ProxyService.
// A cluster that can't be reached is an error, since it may have one.
func (k *Kube) clustersWithProxyServices(ctx context.Context) ([]string, error) {
	list := newList(ClusterGVK)
	if err := k.cache.List(ctx, list, client.InNamespace(k.config.Namespace)); err != nil {
		return nil, err
	}
	var busy []string
	for _, c := range list.Items {
		if c.GetDeletionTimestamp() != nil {
			continue
		}
		rc := k.remotes.client(c.GetName())
		if rc == nil {
			return nil, fmt.Errorf("the cluster %s can't be reached", c.GetName())
		}
		ps, err := rc.Resource(proxyServiceGVR).List(ctx, metav1.ListOptions{})
		if apierrors.IsNotFound(err) {
			// The operator's CRD isn't there.
			continue
		}
		if err != nil {
			return nil, fmt.Errorf("listing the ProxyServices of %s: %w", c.GetName(), err)
		}
		if len(ps.Items) > 0 {
			busy = append(busy, c.GetName())
		}
	}
	return busy, nil
}

// uninstallNetBird deletes the operator's HelmChartProxy, which uninstalls it
// from every cluster, the ClusterResourceSet and Secret with the API key, and
// then the key's copies in the clusters. In that order: the
// ClusterResourceSet puts a deleted copy back while it exists. It can run
// again after a failure, every step is skipped when already done.
func (k *Kube) uninstallNetBird(ctx context.Context) error {
	if err := k.removeAddon(ctx, "netbird-proxy-operator", k.config.Charts.NetBirdProxyOperator.Name); err != nil {
		return err
	}
	crs := newObject(ClusterResourceSetGVK)
	err := k.client.Get(ctx, client.ObjectKey{Namespace: k.config.Namespace, Name: "netbird"}, crs)
	if err == nil && ownedByForge(crs) {
		if err := k.client.Delete(ctx, crs); client.IgnoreNotFound(err) != nil {
			return fmt.Errorf("removing the ClusterResourceSet netbird: %w", err)
		}
	} else if client.IgnoreNotFound(err) != nil {
		return err
	}
	secret := &corev1.Secret{}
	err = k.client.Get(ctx, client.ObjectKey{Namespace: k.config.Namespace, Name: "netbird-api-key"}, secret)
	if err == nil && ownedByForge(secret) && secret.Type == "addons.cluster.x-k8s.io/resource-set" {
		if err := k.client.Delete(ctx, secret); client.IgnoreNotFound(err) != nil {
			return fmt.Errorf("removing the Secret netbird-api-key: %w", err)
		}
	} else if client.IgnoreNotFound(err) != nil {
		return err
	}
	return k.removeNetBirdKeyCopies(ctx)
}

// The key's copy in each cluster, and the namespace it is in.
const (
	netbirdNamespace = "netbird"
	netbirdKeyCopy   = "netbird-mgmt-api-key"
)

var (
	namespaceGVR = schema.GroupVersionResource{Version: "v1", Resource: "namespaces"}
	configMapGVR = schema.GroupVersionResource{Version: "v1", Resource: "configmaps"}
	podGVR       = schema.GroupVersionResource{Version: "v1", Resource: "pods"}
)

// removeNetBirdKeyCopies deletes the API key's copy in every cluster, and the
// netbird namespace when nothing else is left in it.
func (k *Kube) removeNetBirdKeyCopies(ctx context.Context) error {
	list := newList(ClusterGVK)
	if err := k.cache.List(ctx, list, client.InNamespace(k.config.Namespace)); err != nil {
		return err
	}
	for _, c := range list.Items {
		if c.GetDeletionTimestamp() != nil {
			continue
		}
		rc := k.remotes.client(c.GetName())
		if rc == nil {
			return fmt.Errorf("the cluster %s can't be reached to remove the NetBird key", c.GetName())
		}
		err := rc.Resource(secretGVR).Namespace(netbirdNamespace).Delete(ctx, netbirdKeyCopy, metav1.DeleteOptions{})
		if err == nil {
			k.log.Info("removed the NetBird API key from the cluster", "cluster", c.GetName())
		} else if !apierrors.IsNotFound(err) {
			return fmt.Errorf("removing the NetBird key from %s: %w", c.GetName(), err)
		}
		empty, err := namespaceEmpty(ctx, rc, netbirdNamespace)
		if err != nil {
			return fmt.Errorf("looking in the netbird namespace of %s: %w", c.GetName(), err)
		}
		if !empty {
			continue
		}
		err = rc.Resource(namespaceGVR).Delete(ctx, netbirdNamespace, metav1.DeleteOptions{})
		if err == nil {
			k.log.Info("removed the empty netbird namespace", "cluster", c.GetName())
		} else if !apierrors.IsNotFound(err) {
			return fmt.Errorf("removing the netbird namespace from %s: %w", c.GetName(), err)
		}
	}
	return nil
}

// namespaceEmpty reports whether a namespace has no pods, Deployments,
// Services, Secrets or ConfigMaps, besides the CA ConfigMap Kubernetes puts in
// every namespace. A namespace that doesn't exist is not empty: there is
// nothing to delete.
func namespaceEmpty(ctx context.Context, rc dynamic.Interface, ns string) (bool, error) {
	if _, err := rc.Resource(namespaceGVR).Get(ctx, ns, metav1.GetOptions{}); apierrors.IsNotFound(err) {
		return false, nil
	} else if err != nil {
		return false, err
	}
	for _, gvr := range []schema.GroupVersionResource{podGVR, deploymentGVR, serviceGVR, secretGVR, configMapGVR} {
		l, err := rc.Resource(gvr).Namespace(ns).List(ctx, metav1.ListOptions{})
		if err != nil {
			return false, err
		}
		for _, item := range l.Items {
			if gvr == configMapGVR && item.GetName() == "kube-root-ca.crt" {
				continue
			}
			return false, nil
		}
	}
	return true, nil
}
