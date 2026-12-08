package kube

import (
	"context"
	"encoding/json"
	"fmt"
	"net/netip"

	"k8s.io/apimachinery/pkg/apis/meta/v1/unstructured"
	"k8s.io/apimachinery/pkg/types"
	"sigs.k8s.io/controller-runtime/pkg/client"
)

// Every cluster gets a default Gateway on the first address of its
// LoadBalancer pool, from the capi-gateway chart, see addons.yaml.tmpl.
// Cilium hands that address only to the Gateway's Service, see the gateway
// pool there, so it never moves. With a DNS zone, the Gateway serves
// *.<cluster>.<zone>, which Forge's DNS server resolves to it, see
// internal/dns. Apps then only add an HTTPRoute.

// The Gateway's namespace and name, which the gateway pool selects. The
// chart's release is in the namespace, and names the Gateway.
const (
	GatewayNamespace = "gateway"
	GatewayName      = "default"
)

// GatewayHostname is the hostname the default Gateway of a cluster listens on,
// or "" without a DNS zone.
func GatewayHostname(cluster, zone string) string {
	if zone == "" {
		return ""
	}
	return "*." + cluster + "." + zone
}

// clusterGatewayIP is the address of a cluster's default Gateway, from its
// annotation.
func clusterGatewayIP(c *unstructured.Unstructured) (netip.Addr, bool) {
	a, err := netip.ParseAddr(c.GetAnnotations()[GatewayIPAnnotation])
	return a, err == nil
}

// GatewayIP returns the address of a cluster's default Gateway, from the
// cache. It is false for a cluster Forge doesn't know or didn't create.
func (k *Kube) GatewayIP(ctx context.Context, cluster string) (netip.Addr, bool) {
	c := newObject(ClusterGVK)
	if err := k.cache.Get(ctx, client.ObjectKey{Namespace: k.config.Namespace, Name: cluster}, c); err != nil {
		return netip.Addr{}, false
	}
	if c.GetDeletionTimestamp() != nil {
		return netip.Addr{}, false
	}
	return clusterGatewayIP(c)
}

// addGatewayAnnotations gives Clusters created before the default Gateway
// their gateway and Service range annotations, from their pool. It runs
// before the shared HelmChartProxy is applied, since its values read them.
func (k *Kube) addGatewayAnnotations(ctx context.Context) error {
	clusters := newList(ClusterGVK)
	if err := k.client.List(ctx, clusters, client.InNamespace(k.config.Namespace)); err != nil {
		return fmt.Errorf("listing clusters: %w", err)
	}
	for i := range clusters.Items {
		c := &clusters.Items[i]
		patch, err := gatewayAnnotationsPatch(c)
		if err != nil {
			k.log.Error(err, "can't add the gateway annotations", "cluster", c.GetName())
			continue
		}
		if patch == nil {
			continue
		}
		if err := k.client.Patch(ctx, c, client.RawPatch(types.MergePatchType, patch)); err != nil {
			return fmt.Errorf("annotating %s: %w", c.GetName(), err)
		}
		k.log.Info("added the gateway annotations", "cluster", c.GetName())
	}
	return nil
}

// gatewayAnnotationsPatch is the merge patch that adds the missing gateway
// annotations to a Cluster, or nil when it has them or isn't Forge's.
func gatewayAnnotationsPatch(c *unstructured.Unstructured) ([]byte, error) {
	have := c.GetAnnotations()
	cidr := have[LoadBalancerAnnotation]
	if cidr == "" {
		return nil, nil
	}
	pool, err := netip.ParsePrefix(cidr)
	if err != nil {
		return nil, fmt.Errorf("the %s annotation %q: %w", LoadBalancerAnnotation, cidr, err)
	}
	want, err := lbAnnotations(pool)
	if err != nil {
		return nil, err
	}
	missing := map[string]string{}
	for key, v := range want {
		if have[key] == "" {
			missing[key] = v
		}
	}
	if len(missing) == 0 {
		return nil, nil
	}
	return json.Marshal(map[string]any{"metadata": map[string]any{"annotations": missing}})
}
