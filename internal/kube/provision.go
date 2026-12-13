package kube

import (
	"bytes"
	"context"
	_ "embed"
	"encoding/json"
	"fmt"
	"k8s.io/apimachinery/pkg/runtime/schema"
	"net/netip"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"text/template"

	corev1 "k8s.io/api/core/v1"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/apis/meta/v1/unstructured"
	"sigs.k8s.io/controller-runtime/pkg/client"
	"sigs.k8s.io/yaml"

	"github.com/kerwood/forge/internal/config"
)

// FieldOwner is the server-side apply field manager of the console.
const FieldOwner = "forge"

var (
	//go:embed templates/cluster.yaml.tmpl
	clusterTemplateText string
	//go:embed templates/addons.yaml.tmpl
	addonsTemplateText string

	clusterTemplate = template.Must(template.New("cluster").Funcs(template.FuncMap{
		"dict": func(kv ...any) map[string]any {
			m := map[string]any{}
			for i := 0; i+1 < len(kv); i += 2 {
				m[kv[i].(string)] = kv[i+1]
			}
			return m
		},
	}).Parse(clusterTemplateText))

	addonsTemplate = template.Must(template.New("addons").Delims("[[", "]]").Funcs(template.FuncMap{
		"gatewayNamespace": func() string { return GatewayNamespace },
		"gatewayName":      func() string { return GatewayName },
		// quote makes a string safe to use as a YAML value.
		"quote": func(s string) (string, error) {
			b, err := json.Marshal(s)
			return string(b), err
		},
		// yaml writes a value as YAML on new lines, indented by indent spaces.
		"yaml": func(v any, indent int) (string, error) {
			b, err := yaml.Marshal(v)
			if err != nil {
				return "", err
			}
			pad := strings.Repeat(" ", indent)
			var out strings.Builder
			for _, line := range strings.Split(strings.TrimRight(string(b), "\n"), "\n") {
				out.WriteString("\n" + pad + line)
			}
			return out.String(), nil
		},
	}).Parse(addonsTemplateText))
)

// Params are the values of one cluster: the create form, and the slot that
// sets its addresses.
type Params struct {
	Name                 string
	KubernetesVersion    string
	ControlPlaneReplicas int
	Workers              int
	WorkerSize           config.MachineSize
	Slot                 Slot
	// OIDCDiscovery installs the OIDC discovery add-on, and OIDCPublic also
	// publishes it through NetBird, see issuer.go.
	OIDCDiscovery bool
	OIDCPublic    bool

	Config config.Config
}

// FormErrors maps a form field name to its error message.
type FormErrors map[string]string

var nameRe = regexp.MustCompile(`^[a-z]([-a-z0-9]*[a-z0-9])?$`)

// ParseForm builds Params from the create form, and validates them against
// the config. The slot is assigned when the cluster is created.
// ParseForm reads the create form. offered are the Kubernetes versions it offers.
func ParseForm(cfg config.Config, offered []string, get func(string) string) (Params, FormErrors) {
	errs := FormErrors{}
	atoi := func(field string, min, max int) int {
		v, err := strconv.Atoi(strings.TrimSpace(get(field)))
		if err != nil || v < min || v > max {
			errs[field] = fmt.Sprintf("Must be a number from %d to %d.", min, max)
		}
		return v
	}

	p := Params{
		Name:              strings.TrimSpace(get("name")),
		KubernetesVersion: get("kubernetesVersion"),
		Config:            cfg,
	}
	p.ControlPlaneReplicas = atoi("controlPlaneReplicas", 1, 3)
	if p.ControlPlaneReplicas == 2 {
		errs["controlPlaneReplicas"] = "Use 1 or 3, etcd needs an odd number of members."
	}
	p.Workers = atoi("workers", 0, MaxWorkers(cfg, p.ControlPlaneReplicas))
	p.WorkerSize.Cores = atoi("workerCores", 1, cfg.Workers.MaxCores)
	// The form takes GB, Proxmox wants MiB.
	p.WorkerSize.MemoryMiB = atoi("workerMemoryGB", 1, cfg.Workers.MaxMemoryMiB/1024) * 1024
	p.WorkerSize.DiskGB = atoi("workerDiskGB", cfg.Workers.Default.DiskGB, cfg.Workers.MaxDiskGB)

	// The name prefixes the other resource names, and the Secrets CAPI creates.
	if len(p.Name) > 40 || !nameRe.MatchString(p.Name) {
		errs["name"] = "Lowercase letters, digits and dashes, starting with a letter, at most 40 characters."
	}
	if get("oidcDiscovery") != "" {
		if cfg.DNS.Zone == "" {
			errs["oidcDiscovery"] = "Needs a DNS zone in Forge's settings."
		}
		p.OIDCDiscovery = true
		if get("oidcPublic") != "" {
			if !cfg.OIDCPublicAvailable() {
				errs["oidcPublic"] = "Needs NetBird in Forge's settings, with a proxy domain over the DNS zone."
			}
			p.OIDCPublic = true
		}
	}
	if !slices.Contains(offered, p.KubernetesVersion) {
		errs["kubernetesVersion"] = "Pick one of the offered versions."
	}
	return p, errs
}

// MaxWorkers is the most workers a cluster can have with the given number of
// control plane nodes: what fits in a slot, and at most the configured limit.
func MaxWorkers(cfg config.Config, controlPlaneReplicas int) int {
	if controlPlaneReplicas < 1 {
		controlPlaneReplicas = 1
	}
	return max(0, min(cfg.Workers.MaxReplicas, MaxNodesPerSlot(cfg)-controlPlaneReplicas))
}

// Render renders the CAPI resources of a cluster.
func Render(p Params) ([]*unstructured.Unstructured, error) {
	return renderObjects(clusterTemplate, p)
}

// RenderAddons renders the shared resources that install the add-ons in
// every cluster: Cilium, cert-manager and, with an API key, NetBird.
func RenderAddons(cfg config.Config) ([]*unstructured.Unstructured, error) {
	return renderObjects(addonsTemplate, cfg)
}

func renderObjects(t *template.Template, data any) ([]*unstructured.Unstructured, error) {
	var buf bytes.Buffer
	if err := t.Execute(&buf, data); err != nil {
		return nil, fmt.Errorf("rendering %s template: %w", t.Name(), err)
	}
	var objs []*unstructured.Unstructured
	for _, doc := range regexp.MustCompile(`(?m)^---\s*$`).Split(buf.String(), -1) {
		if strings.TrimSpace(doc) == "" {
			continue
		}
		u := &unstructured.Unstructured{}
		if err := yaml.Unmarshal([]byte(doc), &u.Object); err != nil {
			return nil, fmt.Errorf("parsing rendered %s template: %w\n%s", t.Name(), err, doc)
		}
		if len(u.Object) == 0 {
			continue
		}
		markOwned(u)
		objs = append(objs, u)
	}
	return objs, nil
}

func (k *Kube) apply(ctx context.Context, u *unstructured.Unstructured) error {
	u.SetNamespace(k.config.Namespace)
	if err := k.client.Apply(ctx, client.ApplyConfigurationFromUnstructured(u), client.FieldOwner(FieldOwner), client.ForceOwnership); err != nil {
		return fmt.Errorf("applying %s %s: %w", u.GetKind(), u.GetName(), err)
	}
	return nil
}

// EnsureAddons applies the shared add-on resources, so a change of a chart
// version, the BGP settings or the NetBird key is rolled out on restart.
func (k *Kube) EnsureAddons(ctx context.Context) error {
	switch {
	case !k.config.NetBird.Enabled && k.config.NetBird.APIKey != "":
		k.log.Info("netbird.enabled is off, NETBIRD_API_KEY isn't used to install anything")
	case !k.config.NetBird.Enabled:
		k.log.Info("netbird.enabled is off, the NetBird proxy operator is not installed")
	}
	switch {
	case !k.config.GatewayTLS():
		k.log.Info("acme.dns01 or dns.zone is not set, the Gateways serve HTTP only")
	case len(k.config.ACME.Credentials) == 0:
		k.log.Info("no "+config.ACMECredentialsPrefix+"* variables, the DNS-01 solver must get its credentials elsewhere",
			"provider", k.config.ACME.DNS01Provider())
	}
	objs, err := RenderAddons(k.config)
	if err != nil {
		return err
	}
	charts := newChartIndexes()
	for _, u := range objs {
		released, err := charts.hasChart(ctx, u)
		if err != nil {
			// The repository can't be read: apply it anyway, as before.
			k.log.Info("can't check the chart version, applying it anyway", "name", u.GetName(), "error", err.Error())
		} else if !released {
			k.log.Error(nil, "the chart version isn't in its repository, keeping the add-on as it is",
				"name", u.GetName(), "chart", str(u, "spec", "chartName"), "version", str(u, "spec", "version"))
			continue
		}
		if err := k.apply(ctx, u); err != nil {
			return fmt.Errorf("%s: %w", u.GetName(), err)
		}
	}
	if err := k.removeLegacyCloudflare(ctx); err != nil {
		return err
	}
	if !k.config.NetBirdEnabled() && k.netbirdInstalled(ctx) {
		go k.removeNetBird(ctx)
	}
	// The OIDC discovery add-on serves an issuer under the zone, so without
	// one it is uninstalled from every cluster: the add-on provider
	// uninstalls the releases of a deleted HelmChartProxy.
	if k.config.DNS.Zone == "" {
		if err := k.removeAddon(ctx, "oidc-discovery", k.config.Charts.OIDCDiscovery.Name); err != nil {
			return err
		}
	}
	return nil
}

// netbirdInstalled reports whether the NetBird proxy operator's
// HelmChartProxy, or the ClusterResourceSet with its key, is still there.
func (k *Kube) netbirdInstalled(ctx context.Context) bool {
	for _, o := range []struct {
		gvk  schema.GroupVersionKind
		name string
	}{{HelmChartProxyGVK, "netbird-proxy-operator"}, {ClusterResourceSetGVK, "netbird"}} {
		u := newObject(o.gvk)
		if err := k.client.Get(ctx, client.ObjectKey{Namespace: k.config.Namespace, Name: o.name}, u); !apierrors.IsNotFound(err) {
			return true
		}
	}
	return false
}

// removeLegacyCloudflare deletes what Forge made for the Cloudflare token
// before acme.dns01: the ClusterResourceSet "cloudflare" and its Secret, which
// held the token. The clusters' copies are left, the ClusterResourceSet
// acme-dns01 replaces them.
func (k *Kube) removeLegacyCloudflare(ctx context.Context) error {
	crs := newObject(ClusterResourceSetGVK)
	err := k.client.Get(ctx, client.ObjectKey{Namespace: k.config.Namespace, Name: "cloudflare"}, crs)
	if err == nil && ownedByForge(crs) && strings.Contains(fmt.Sprint(crs.Object["spec"]), "cloudflare-api-token") {
		if err := k.client.Delete(ctx, crs); client.IgnoreNotFound(err) != nil {
			return fmt.Errorf("removing the ClusterResourceSet cloudflare: %w", err)
		}
		k.log.Info("removed the ClusterResourceSet cloudflare, acme-dns01 replaces it")
	} else if client.IgnoreNotFound(err) != nil {
		return fmt.Errorf("reading the ClusterResourceSet cloudflare: %w", err)
	}
	secret := &corev1.Secret{}
	err = k.client.Get(ctx, client.ObjectKey{Namespace: k.config.Namespace, Name: "cloudflare-api-token"}, secret)
	if err == nil && ownedByForge(secret) && secret.Type == "addons.cluster.x-k8s.io/resource-set" {
		if err := k.client.Delete(ctx, secret); client.IgnoreNotFound(err) != nil {
			return fmt.Errorf("removing the Secret cloudflare-api-token: %w", err)
		}
		k.log.Info("removed the Secret cloudflare-api-token, acme-dns01 replaces it")
	} else if client.IgnoreNotFound(err) != nil {
		return fmt.Errorf("reading the Secret cloudflare-api-token: %w", err)
	}
	return nil
}

// removeAddon deletes a shared HelmChartProxy Forge made, which uninstalls
// the add-on from every cluster. One with another chart isn't Forge's, and
// is left alone.
func (k *Kube) removeAddon(ctx context.Context, name, chart string) error {
	u := newObject(HelmChartProxyGVK)
	err := k.client.Get(ctx, client.ObjectKey{Namespace: k.config.Namespace, Name: name}, u)
	if apierrors.IsNotFound(err) {
		return nil
	}
	if err != nil {
		return fmt.Errorf("reading HelmChartProxy %s: %w", name, err)
	}
	if str(u, "spec", "chartName") != chart || !ownedByForge(u) || u.GetDeletionTimestamp() != nil {
		return nil
	}
	if err := k.client.Delete(ctx, u); err != nil && !apierrors.IsNotFound(err) {
		return fmt.Errorf("removing HelmChartProxy %s: %w", name, err)
	}
	k.log.Info("removed an add-on that is turned off, it is uninstalled from every cluster", "name", name, "chart", chart)
	return nil
}

// Create claims a slot and applies the resources of a new cluster. An existing
// cluster is never changed.
func (k *Kube) Create(ctx context.Context, p Params) error {
	existing := newObject(ClusterGVK)
	err := k.client.Get(ctx, client.ObjectKey{Namespace: k.config.Namespace, Name: p.Name}, existing)
	if err == nil {
		return fmt.Errorf("a cluster called %q already exists", p.Name)
	}
	if !apierrors.IsNotFound(err) {
		return fmt.Errorf("checking for an existing cluster: %w", err)
	}

	slot, claim, err := k.claimSlot(ctx, p.Name)
	if err != nil {
		return err
	}
	p.Slot = slot
	objs, err := Render(p)
	if err == nil {
		for _, u := range objs {
			if err = k.apply(ctx, u); err != nil {
				break
			}
		}
	}
	if err != nil {
		// The resources applied so far are left for the user to delete, but
		// the slot is only released when nothing was created.
		if objs == nil || apierrors.IsNotFound(k.client.Get(ctx, client.ObjectKey{Namespace: k.config.Namespace, Name: p.Name}, newObject(ClusterGVK))) {
			_ = k.client.Delete(ctx, claim)
		}
		return err
	}
	if err := k.linkClaim(ctx, claim, p.Name); err != nil {
		// Not fatal, cleanupClaims links it later.
		k.log.Error(err, "linking slot claim to cluster", "cluster", p.Name)
	}
	return nil
}

// Delete deletes a Cluster. CAPI deletes its machines and VMs, and Kubernetes
// deletes the slot claim, which frees the slot, once the Cluster is gone.
func (k *Kube) Delete(ctx context.Context, name string) error {
	c := newObject(ClusterGVK)
	c.SetNamespace(k.config.Namespace)
	c.SetName(name)
	if err := k.client.Delete(ctx, c, client.PropagationPolicy(metav1.DeletePropagationBackground)); err != nil && !apierrors.IsNotFound(err) {
		return fmt.Errorf("deleting cluster: %w", err)
	}
	go k.cleanupProxyServices(name)
	return nil
}

// Secret returns a key of a Secret, used for the kubeconfig and talosconfig downloads.
func (k *Kube) Secret(ctx context.Context, name, key string) ([]byte, error) {
	s := &corev1.Secret{}
	if err := k.client.Get(ctx, client.ObjectKey{Namespace: k.config.Namespace, Name: name}, s); err != nil {
		return nil, err
	}
	v, ok := s.Data[key]
	if !ok {
		return nil, fmt.Errorf("secret %s has no key %q", name, key)
	}
	return v, nil
}

// NodePrefix is the node network, for the cluster template. The config is
// checked at startup, so it is valid.
func (p Params) NodePrefix() netip.Prefix {
	n, _ := p.Config.Network.NodePrefix()
	return n
}
