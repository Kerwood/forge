package kube

import (
	"context"
	"fmt"

	"k8s.io/apimachinery/pkg/types"
	"sigs.k8s.io/controller-runtime/pkg/client"
)

// The service account issuer. Kubernetes puts it in every service account
// token, and publishes it with the token signing keys at
// /.well-known/openid-configuration. Workload identity federation, like in
// AWS, Azure or GCP, trusts a cluster's tokens by fetching those keys from the
// issuer URL. So with a DNS zone, the issuer is a stable name,
// https://oidc.<cluster>.<zone>, instead of Talos' default, the API endpoint
// with its private IP and port.
//
// Only new clusters get the issuer, and IssuerAnnotation records it. Changing
// it in a running cluster would make every token it signed so far invalid.
//
// The OIDC discovery add-on publishes the issuer: the capi-oidc-discovery
// chart, on the default Gateway for the cluster's network. A cluster has it
// while it has OIDCDiscoveryLabel, which the add-on's HelmChartProxy selects.
// With OIDCPublicAnnotation "true", it is also public, without login, on the
// NetBird reverse proxy, for cloud providers: each cluster chooses, when
// Forge's NetBird settings allow it, see Config.OIDCPublicAvailable.

const (
	IssuerAnnotation     = "forge/sa-issuer"
	OIDCDiscoveryLabel   = "forge/oidc-discovery"
	OIDCPublicAnnotation = "forge/oidc-public"
	// oidcDiscoveryRelease is the add-on's release name and namespace.
	oidcDiscoveryRelease = "oidc-discovery"
)

// ServiceAccountIssuer is the service account issuer of a cluster, or ""
// without a DNS zone, which keeps Talos' default.
func ServiceAccountIssuer(cluster, zone string) string {
	if zone == "" {
		return ""
	}
	return "https://oidc." + cluster + "." + zone
}

// ServiceAccountIssuer is the cluster's service account issuer, for the
// cluster template.
func (p Params) ServiceAccountIssuer() string {
	return ServiceAccountIssuer(p.Name, p.Config.DNS.Zone)
}

// OIDCView is the OIDC discovery add-on of a cluster.
type OIDCView struct {
	// Issuer is the cluster's service account issuer, if Forge set it.
	Issuer string
	// Enabled is what Forge asked for, from the label.
	Enabled bool
	// Public is true when it is also published through NetBird.
	Public bool
	// PublicAvailable is true when Forge's settings allow publishing it
	// through NetBird.
	PublicAvailable bool
	// Unavailable says why the add-on can't be turned on, or is "".
	Unavailable string
	// Addon is the add-on's release, see Addon.
	Addon Addon
}

// Busy reports whether the add-on is being installed or removed.
func (o OIDCView) Busy() bool {
	if o.Enabled {
		return !o.Addon.Ready
	}
	return o.Addon.Installed
}

// DiscoveryURL is the discovery document, which names the keys.
func (o OIDCView) DiscoveryURL() string {
	return o.Issuer + "/.well-known/openid-configuration"
}

// oidcUnavailable says why a cluster can't have the add-on, or "".
func (k *Kube) oidcUnavailable(name string, annotations map[string]string) string {
	want := ServiceAccountIssuer(name, k.config.DNS.Zone)
	switch {
	case want == "":
		return "Forge has no DNS zone, which the issuer needs."
	case annotations[IssuerAnnotation] != want:
		return "The cluster was created before Forge set the service account issuer, or with another one. Only new clusters get it."
	default:
		return ""
	}
}

// SetOIDCDiscovery turns the OIDC discovery add-on on or off in a cluster,
// and whether it is public through NetBird.
func (k *Kube) SetOIDCDiscovery(ctx context.Context, cluster string, on, public bool) error {
	c := newObject(ClusterGVK)
	if err := k.client.Get(ctx, client.ObjectKey{Namespace: k.config.Namespace, Name: cluster}, c); err != nil {
		return fmt.Errorf("reading the cluster: %w", err)
	}
	if c.GetDeletionTimestamp() != nil {
		return &ScaleError{"The cluster is being deleted."}
	}
	if why := k.oidcUnavailable(cluster, c.GetAnnotations()); on && why != "" {
		return &ScaleError{why}
	}
	if on && public && !k.config.OIDCPublicAvailable() {
		return &ScaleError{"Forge's NetBird settings don't allow public endpoints: it needs netbird.enabled, and a proxy domain over the DNS zone."}
	}
	label, publicValue := `"true"`, fmt.Sprintf("%q", fmt.Sprint(public))
	if !on {
		label, publicValue = "null", "null"
	}
	patch := fmt.Appendf(nil, `{"metadata":{"labels":{%q:%s},"annotations":{%q:%s}}}`,
		OIDCDiscoveryLabel, label, OIDCPublicAnnotation, publicValue)
	return k.client.Patch(ctx, c, client.RawPatch(types.MergePatchType, patch))
}

// markPublicOIDC keeps clusters that had OIDC discovery public before each
// cluster chose: they get OIDCPublicAnnotation "true", once, when Forge's
// settings publish it. A cluster that chose has the annotation already.
func (k *Kube) markPublicOIDC(ctx context.Context) error {
	if !k.config.OIDCPublicAvailable() {
		return nil
	}
	list := newList(ClusterGVK)
	if err := k.client.List(ctx, list, client.InNamespace(k.config.Namespace)); err != nil {
		return fmt.Errorf("listing clusters: %w", err)
	}
	for i := range list.Items {
		c := &list.Items[i]
		if c.GetLabels()[OIDCDiscoveryLabel] != "true" {
			continue
		}
		if _, set := c.GetAnnotations()[OIDCPublicAnnotation]; set {
			continue
		}
		patch := fmt.Appendf(nil, `{"metadata":{"annotations":{%q:"true"}}}`, OIDCPublicAnnotation)
		if err := k.client.Patch(ctx, c, client.RawPatch(types.MergePatchType, patch)); err != nil {
			return fmt.Errorf("keeping OIDC discovery public on %s: %w", c.GetName(), err)
		}
		k.log.Info("OIDC discovery stays public, as before", "cluster", c.GetName())
	}
	return nil
}
