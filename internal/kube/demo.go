package kube

import (
	"context"
	"fmt"
	"regexp"
	"strings"

	apierrors "k8s.io/apimachinery/pkg/api/errors"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/apis/meta/v1/unstructured"
	"k8s.io/apimachinery/pkg/runtime/schema"
	"k8s.io/client-go/dynamic"
)

// The whoami demo, the "Gateway & Proxy test" on the cluster page: a small web
// app (traefik/whoami) a cluster can be tested with. It can be exposed through
// the Cilium Gateway, the NetBird reverse proxy, or both.
//
// It goes in the default namespace, which is never created or deleted:
// removing it deletes its objects, which is much faster than deleting a
// namespace. Since default is shared, Forge only touches objects with its
// managed-by label, and refuses a whoami that someone else made.

const (
	DemoNamespace = "default"
	demoName      = "whoami"
	demoImage     = "docker.io/traefik/whoami:v1.11"
	// Cilium creates the LoadBalancer Service of a Gateway as cilium-gateway-<name>.
	demoGatewayService = "cilium-gateway-" + demoName
	// demoDefaultRoute attaches it to the cluster's default Gateway.
	demoDefaultRoute = demoName + "-default"
)

var (
	serviceGVR      = schema.GroupVersionResource{Version: "v1", Resource: "services"}
	deploymentGVR   = schema.GroupVersionResource{Group: "apps", Version: "v1", Resource: "deployments"}
	gatewayGVR      = schema.GroupVersionResource{Group: "gateway.networking.k8s.io", Version: "v1", Resource: "gateways"}
	httpRouteGVR    = schema.GroupVersionResource{Group: "gateway.networking.k8s.io", Version: "v1", Resource: "httproutes"}
	proxyServiceGVR = schema.GroupVersionResource{Group: "netbird.kerwood.dk", Version: "v1alpha1", Resource: "proxyservices"}
)

// DemoOptions are how the demo is exposed.
type DemoOptions struct {
	// Gateway exposes it through a Cilium Gateway, on the Gateway's LoadBalancer IP.
	Gateway bool
	// DefaultGateway exposes it through the cluster's default Gateway, on
	// whoami.<cluster>.<zone>.
	DefaultGateway bool
	// NetBird exposes it through the NetBird reverse proxy, on Domain, with SSO.
	NetBird bool
	Domain  string
}

var domainRe = regexp.MustCompile(`^([a-z0-9]([-a-z0-9]*[a-z0-9])?\.)+[a-z]{2,}$`)

// Validate checks the options, and returns a message for the form.
func (o *DemoOptions) Validate() string {
	o.Domain = strings.ToLower(strings.TrimSpace(o.Domain))
	if o.NetBird && !domainRe.MatchString(o.Domain) {
		return "Enter a domain the NetBird Proxy serves, like whoami.example.com."
	}
	return ""
}

// DemoView is the state of the demo in a workload cluster.
type DemoView struct {
	// Deployed is true when the whoami Deployment exists.
	Deployed bool
	Ready    bool
	// Removing is true while any of its objects is being deleted: the
	// Deployment until its pod is gone, the ProxyService until its NetBird
	// service is gone.
	Removing bool

	Gateway bool
	// The Gateway's LoadBalancer IP, once Cilium has given it one.
	GatewayAddress string

	// DefaultGateway is true when it has a route on the default Gateway, for
	// DefaultGatewayHost. Ready once the Gateway accepted the route. TLS is
	// set by the cluster view, from the config.
	DefaultGateway      bool
	DefaultGatewayHost  string
	DefaultGatewayReady bool
	DefaultGatewayTLS   bool

	NetBird bool
	Domain  string
	// From the ProxyService status.
	ProxyReady   bool
	ProxyReason  string
	ProxyMessage string
}

// ours reports whether an object is the demo's, made by Forge.
func ours(u *unstructured.Unstructured) bool {
	name := u.GetName()
	return (name == demoName || name == demoDefaultRoute) && u.GetLabels()["app.kubernetes.io/managed-by"] == "forge"
}

// demoView reads the demo's state from the watched objects in its namespace.
func demoView(deployments, gateways, proxies, routes []*unstructured.Unstructured) DemoView {
	var v DemoView
	for _, list := range [][]*unstructured.Unstructured{deployments, gateways, proxies, routes} {
		for _, u := range list {
			if ours(u) && u.GetDeletionTimestamp() != nil {
				v.Removing = true
			}
		}
	}
	for _, d := range deployments {
		if ours(d) && d.GetDeletionTimestamp() == nil {
			v.Deployed = true
			v.Ready = num(d, "status", "availableReplicas") > 0
		}
	}
	// A Gateway or ProxyService that is being deleted is on its way out: the
	// ProxyService waits for its NetBird service to go first.
	for _, g := range gateways {
		if ours(g) && g.GetDeletionTimestamp() == nil {
			v.Gateway = true
			if addrs, _, _ := unstructured.NestedSlice(g.Object, "status", "addresses"); len(addrs) > 0 {
				if a, ok := addrs[0].(map[string]any); ok {
					v.GatewayAddress, _ = a["value"].(string)
				}
			}
		}
	}
	for _, r := range routes {
		if r.GetName() != demoDefaultRoute || !ours(r) || r.GetDeletionTimestamp() != nil {
			continue
		}
		v.DefaultGateway = true
		if hosts, _, _ := unstructured.NestedStringSlice(r.Object, "spec", "hostnames"); len(hosts) > 0 {
			v.DefaultGatewayHost = hosts[0]
		}
		parents, _, _ := unstructured.NestedSlice(r.Object, "status", "parents")
		for _, p := range parents {
			pm, _ := p.(map[string]any)
			conds, _ := pm["conditions"].([]any)
			for _, c := range conds {
				if cm, ok := c.(map[string]any); ok && cm["type"] == "Accepted" && cm["status"] == "True" {
					v.DefaultGatewayReady = true
				}
			}
		}
	}
	for _, p := range proxies {
		if ours(p) && p.GetDeletionTimestamp() == nil {
			v.NetBird = true
			v.Domain = str(p, "spec", "domain")
			// A status for an older version, like before the domain changed,
			// says nothing about this one yet.
			if num(p, "status", "observedGeneration") != p.GetGeneration() {
				continue
			}
			if conds, _, _ := unstructured.NestedSlice(p.Object, "status", "conditions"); len(conds) > 0 {
				if c, ok := conds[0].(map[string]any); ok {
					v.ProxyReady = c["status"] == "True"
					v.ProxyReason, _ = c["reason"].(string)
					v.ProxyMessage, _ = c["message"].(string)
				}
			}
		}
	}
	return v
}

// demoKinds are the demo's objects, in the order they are removed. Cilium
// removes the Gateway's Service with the Gateway.
var demoKinds = []schema.GroupVersionResource{proxyServiceGVR, httpRouteGVR, gatewayGVR, serviceGVR, deploymentGVR}

// DeployDemo deploys or changes the demo in a workload cluster. Exposures
// that are no longer chosen are removed.
func (k *Kube) DeployDemo(ctx context.Context, cluster string, o DemoOptions) error {
	c := k.remotes.client(cluster)
	if c == nil {
		return fmt.Errorf("the cluster's API can't be reached")
	}

	// A whoami someone else made is left alone, and an earlier test that is
	// still being removed would be in the way.
	for _, gvr := range demoKinds {
		u, err := c.Resource(gvr).Namespace(DemoNamespace).Get(ctx, demoName, metav1.GetOptions{})
		if err != nil {
			continue
		}
		if !ours(u) {
			return fmt.Errorf("there is a %s called %s in the %s namespace that Forge didn't create", u.GetKind(), demoName, DemoNamespace)
		}
		if u.GetDeletionTimestamp() != nil {
			return fmt.Errorf("the previous test is still being removed, try again in a moment")
		}
	}

	apply := func(gvr schema.GroupVersionResource, u map[string]any) error {
		obj := &unstructured.Unstructured{Object: u}
		_, err := c.Resource(gvr).Namespace(DemoNamespace).Apply(ctx, obj.GetName(), obj, metav1.ApplyOptions{FieldManager: FieldOwner, Force: true})
		if err != nil {
			return fmt.Errorf("applying %s %s: %w", obj.GetKind(), obj.GetName(), err)
		}
		return nil
	}
	remove := func(gvr schema.GroupVersionResource) error {
		return removeDemoObject(ctx, c, gvr, demoName)
	}

	// The NetBird proxy reaches a LoadBalancer IP: the Gateway's, or else the
	// app's own Service, which is a LoadBalancer only then.
	serviceType := "ClusterIP"
	if o.NetBird && !o.Gateway {
		serviceType = "LoadBalancer"
	}
	// The type can't always be changed in place, since a LoadBalancer keeps
	// its node port, so the Service is recreated when it changes.
	if svc, err := c.Resource(serviceGVR).Namespace(DemoNamespace).Get(ctx, demoName, metav1.GetOptions{}); err == nil && str(svc, "spec", "type") != serviceType {
		if err := remove(serviceGVR); err != nil {
			return err
		}
	}

	if err := apply(deploymentGVR, demoDeployment()); err != nil {
		return err
	}
	if err := apply(serviceGVR, demoService(serviceType)); err != nil {
		return err
	}

	if o.Gateway {
		if err := apply(gatewayGVR, demoGateway()); err != nil {
			return err
		}
		if err := apply(httpRouteGVR, demoHTTPRoute()); err != nil {
			return err
		}
	} else {
		if err := remove(httpRouteGVR); err != nil {
			return err
		}
		if err := remove(gatewayGVR); err != nil {
			return err
		}
	}

	if o.DefaultGateway {
		if k.config.DNS.Zone == "" {
			return fmt.Errorf("the default Gateway has no hostname, since Forge has no DNS zone")
		}
		if err := apply(httpRouteGVR, demoDefaultHTTPRoute(DemoHost(cluster, k.config.DNS.Zone))); err != nil {
			return err
		}
	} else if err := removeDemoObject(ctx, c, httpRouteGVR, demoDefaultRoute); err != nil {
		return err
	}

	if o.NetBird {
		target := demoName
		if o.Gateway {
			target = demoGatewayService
		}
		if err := apply(proxyServiceGVR, demoProxyService(o.Domain, target)); err != nil {
			return err
		}
	} else if err := remove(proxyServiceGVR); err != nil {
		return err
	}
	return nil
}

// RemoveDemo deletes the demo's objects. The NetBird proxy operator deletes
// the proxy service before the ProxyService goes.
func (k *Kube) RemoveDemo(ctx context.Context, cluster string) error {
	c := k.remotes.client(cluster)
	if c == nil {
		return fmt.Errorf("the cluster's API can't be reached")
	}
	if err := removeDemoObject(ctx, c, httpRouteGVR, demoDefaultRoute); err != nil {
		return err
	}
	for _, gvr := range demoKinds {
		if err := removeDemoObject(ctx, c, gvr, demoName); err != nil {
			return err
		}
	}
	return nil
}

// removeDemoObject deletes the demo's object of a kind, if it is Forge's. A
// kind that doesn't exist, like ProxyService without the NetBird proxy
// operator, is not found too, and fine. The Deployment is deleted in the
// foreground, so it stays until its pod is gone, which keeps the test
// "Removing" until then.
func removeDemoObject(ctx context.Context, c dynamic.Interface, gvr schema.GroupVersionResource, name string) error {
	res := c.Resource(gvr).Namespace(DemoNamespace)
	u, err := res.Get(ctx, name, metav1.GetOptions{})
	if apierrors.IsNotFound(err) {
		return nil
	}
	if err != nil {
		return fmt.Errorf("reading %s %s: %w", gvr.Resource, name, err)
	}
	if !ours(u) {
		return nil
	}
	opts := metav1.DeleteOptions{}
	if gvr == deploymentGVR {
		foreground := metav1.DeletePropagationForeground
		opts.PropagationPolicy = &foreground
	}
	if err := res.Delete(ctx, name, opts); err != nil && !apierrors.IsNotFound(err) {
		return fmt.Errorf("removing %s %s: %w", gvr.Resource, name, err)
	}
	return nil
}

func demoLabels() map[string]any {
	return map[string]any{"app.kubernetes.io/name": demoName, "app.kubernetes.io/managed-by": "forge"}
}

func demoDeployment() map[string]any {
	return map[string]any{
		"apiVersion": "apps/v1",
		"kind":       "Deployment",
		"metadata":   map[string]any{"name": demoName, "namespace": DemoNamespace, "labels": demoLabels()},
		"spec": map[string]any{
			"replicas": int64(1),
			"selector": map[string]any{"matchLabels": map[string]any{"app.kubernetes.io/name": demoName}},
			"template": map[string]any{
				"metadata": map[string]any{"labels": demoLabels()},
				"spec": map[string]any{
					"containers": []any{map[string]any{
						"name":  demoName,
						"image": demoImage,
						// Not port 80, so it runs as non-root.
						"args":  []any{"--port", "8080"},
						"ports": []any{map[string]any{"name": "http", "containerPort": int64(8080)}},
						"resources": map[string]any{
							"requests": map[string]any{"cpu": "5m", "memory": "16Mi"},
							"limits":   map[string]any{"memory": "32Mi"},
						},
						"securityContext": map[string]any{
							"allowPrivilegeEscalation": false,
							"capabilities":             map[string]any{"drop": []any{"ALL"}},
							"runAsNonRoot":             true,
							"runAsUser":                int64(65534),
							"readOnlyRootFilesystem":   true,
							"seccompProfile":           map[string]any{"type": "RuntimeDefault"},
						},
					}},
				},
			},
		},
	}
}

func demoService(serviceType string) map[string]any {
	return map[string]any{
		"apiVersion": "v1",
		"kind":       "Service",
		"metadata":   map[string]any{"name": demoName, "namespace": DemoNamespace, "labels": demoLabels()},
		"spec": map[string]any{
			"type":     serviceType,
			"selector": map[string]any{"app.kubernetes.io/name": demoName},
			"ports":    []any{map[string]any{"name": "http", "port": int64(80), "targetPort": "http"}},
		},
	}
}

func demoGateway() map[string]any {
	return map[string]any{
		"apiVersion": "gateway.networking.k8s.io/v1",
		"kind":       "Gateway",
		"metadata":   map[string]any{"name": demoName, "namespace": DemoNamespace, "labels": demoLabels()},
		"spec": map[string]any{
			"gatewayClassName": "cilium",
			"listeners": []any{map[string]any{
				"name": "http", "protocol": "HTTP", "port": int64(80),
			}},
		},
	}
}

func demoHTTPRoute() map[string]any {
	return map[string]any{
		"apiVersion": "gateway.networking.k8s.io/v1",
		"kind":       "HTTPRoute",
		"metadata":   map[string]any{"name": demoName, "namespace": DemoNamespace, "labels": demoLabels()},
		"spec": map[string]any{
			"parentRefs": []any{map[string]any{"name": demoName}},
			"rules": []any{map[string]any{
				"backendRefs": []any{map[string]any{"name": demoName, "port": int64(80)}},
			}},
		},
	}
}

func demoProxyService(domain, service string) map[string]any {
	return map[string]any{
		"apiVersion": "netbird.kerwood.dk/v1alpha1",
		"kind":       "ProxyService",
		"metadata":   map[string]any{"name": demoName, "namespace": DemoNamespace, "labels": demoLabels()},
		"spec": map[string]any{
			"serviceRef": map[string]any{"name": service, "port": int64(80)},
			"domain":     domain,
		},
	}
}

// DemoHost is the demo's hostname on the default Gateway.
func DemoHost(cluster, zone string) string {
	return demoName + "." + cluster + "." + zone
}

// demoDefaultHTTPRoute attaches the demo to the cluster's default Gateway.
func demoDefaultHTTPRoute(host string) map[string]any {
	return map[string]any{
		"apiVersion": "gateway.networking.k8s.io/v1",
		"kind":       "HTTPRoute",
		"metadata":   map[string]any{"name": demoDefaultRoute, "namespace": DemoNamespace, "labels": demoLabels()},
		"spec": map[string]any{
			"parentRefs": []any{map[string]any{"name": GatewayName, "namespace": GatewayNamespace}},
			"hostnames":  []any{host},
			"rules": []any{map[string]any{
				"backendRefs": []any{map[string]any{"name": demoName, "port": int64(80)}},
			}},
		},
	}
}
