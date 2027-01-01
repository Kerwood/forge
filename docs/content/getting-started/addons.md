---
description: "The add-ons Forge installs in every cluster, like Cilium, cert-manager and the default Gateway."
---

# Add-ons

Forge installs a few add-ons in the clusters, as Helm charts. They make a cluster usable as soon as it
is up, with a network, LoadBalancer IPs, a Gateway with a certificate, and optionally OIDC discovery
and NetBird. This page goes through what each one does, which settings it reads, and how they get into
the clusters. To pin or override their versions, see [`charts`](values.md#charts).

| Add-on | Chart | Namespace | In |
| --- | --- | --- | --- |
| [Cilium](#cilium) | [`capi-cilium`](https://github.com/kerwood/helm-charts/tree/main/charts/capi-cilium) | `kube-system` | Every cluster |
| [cert-manager](#cert-manager) | [`cert-manager`](https://artifacthub.io/packages/helm/cert-manager/cert-manager) | `cert-manager` | Every cluster |
| [Default Gateway](#default-gateway) | [`capi-gateway`](https://github.com/kerwood/helm-charts/tree/main/charts/capi-gateway) | `gateway` | Every cluster |
| [OIDC discovery](#oidc-discovery) | [`capi-oidc-discovery`](https://github.com/kerwood/helm-charts/tree/main/charts/capi-oidc-discovery) | `oidc-discovery` | Clusters with OIDC discovery turned on, with a DNS zone |
| [NetBird proxy operator](#netbird-proxy-operator) | [`netbird-proxy-operator`](https://github.com/kerwood/netbird-proxy-operator/tree/main/chart) | `netbird` | Every cluster, with `netbird.enabled` |

## How they are installed

Forge doesn't install the charts itself. Each add-on is one `HelmChartProxy` in the `clusters`
namespace, a resource of Cluster API's Helm add-on provider, shared by all clusters:

1. **Forge applies the HelmChartProxies when it starts,** from its settings. That's why a settings
   change reaches every cluster on the next restart.
2. **Each HelmChartProxy picks its clusters by a label** that Forge puts on the cluster. Most add-ons
   go to every cluster. OIDC discovery only goes to the clusters it's turned on for, in the create
   form or later on the cluster's page. Those get the label `forge/oidc-discovery: "true"`.
3. **The add-on provider installs the chart in each selected cluster,** with values filled in for that
   cluster, like its name, its LoadBalancer pool and its default Gateway's IP, which Forge records on the
   `Cluster` when it claims the slot. It upgrades the chart when the HelmChartProxy changes, and
   uninstalls it from a cluster that is no longer selected.

The add-ons depend on each other on a new cluster. The Gateway needs Cilium's Gateway API CRDs and
cert-manager's, and OIDC discovery needs the Gateway. The ones that come later fail at first, and are
retried until they install. Each install is atomic, so a failed try leaves nothing half done. When an
add-on becomes ready, Forge nudges the cluster's other add-ons that are still waiting, so they don't
wait for the provider's next retry.

A cluster's page lists its add-ons under **Add-ons**, with each one's state.

## Cilium

The Helm chart is [`capi-cilium`](https://github.com/kerwood/helm-charts/tree/main/charts/capi-cilium).

The clusters' network. `capi-cilium` is Cilium set up for Talos. It's the CNI, and adds kube-proxy
replacement, LoadBalancer IP management, Gateway API, and BGP or L2 announcements.

Forge sets, for each cluster:

- **Its LoadBalancer IPs,** from the cluster's pool. The first usable address is reserved for the
  default Gateway, and the rest are for every other LoadBalancer Service.
- **How the IPs are announced,** from [`loadBalancers.announce`](values.md#loadbalancersannounce).
  With BGP, the ASN, peers and timers from [`loadBalancers.bgp`](values.md#bgp). With L2, the
  interface from [`nodes.interface`](values.md#nodesinterface).
- **Hubble's relay and UI,** when Hubble is turned on for the cluster. With a DNS zone, the UI is served
  on the default Gateway at `hubble.<cluster-name>.<zone>`.

Cilium's version decides which Kubernetes versions the clusters can run. `capi-cilium` 1.1.1 ships
Cilium 1.20.5, which supports Kubernetes 1.33 to 1.36, at the time of writing.

!!! info "Cilium's operator is restarted after control plane changes"

    Cilium's operator only checks for the Gateway API CRDs when it starts. If it restarts while the
    Kubernetes API is briefly unreachable, like while control plane nodes are added or removed, its
    Gateway controller silently stays off. So Forge restarts the operator once a control plane change
    is done.

## cert-manager

The Helm chart is [`cert-manager`](https://artifacthub.io/packages/helm/cert-manager/cert-manager).

Certificates in the clusters, like the default Gateway's wildcard certificate. It installs with its
CRDs, in every cluster, also without [`acme`](values.md#acme) set, so you can use it for your own
certificates.

- **There is no ClusterIssuer.** The default Gateway's Issuer is an `Issuer` in the `gateway`
  namespace, so other namespaces can't use it. Make your own Issuer or ClusterIssuer for your own
  certificates.
- **DNS-01 challenges are checked in public DNS.** Forge sets cert-manager to look up the challenge
  records with Cloudflare's public DNS servers, `1.1.1.1` and `1.0.0.1`. That goes for your own
  Issuers too, so a DNS-01 Issuer only works for a zone that is visible on the internet.

## Default Gateway

The Helm chart is [`capi-gateway`](https://github.com/kerwood/helm-charts/tree/main/charts/capi-gateway).

A Gateway API Gateway, `default` in the namespace `gateway`, which every cluster gets. Your own
HTTPRoutes can use it, so a new cluster can publish a service without setting up ingress first.

Forge sets, for each cluster:

- **Its address:** the first usable address of the cluster's LoadBalancer pool, like `10.200.1.1`. Forge's DNS
  server answers with it for the cluster's names.
- **Its hostname,** `*.<cluster-name>.<zone>`, with a [DNS zone](values.md#dns).
- **TLS,** with [`acme.dns01`](values.md#acmedns01). The Gateway gets a wildcard certificate for the
  hostname from the ACME server, with an Issuer using your DNS-01 solver. The Gateway then serves HTTPS, and redirects
  HTTP to it.

See [Create an HTTPRoute](../how-to/httproute.md) to put an app on it.

## OIDC discovery

The Helm chart is [`capi-oidc-discovery`](https://github.com/kerwood/helm-charts/tree/main/charts/capi-oidc-discovery).

Serves the cluster's service account issuer, `https://oidc.<cluster-name>.<zone>`, with the
discovery document and the signing keys, so a cloud provider can check the cluster's tokens, for workload
identity federation. It is turned on per cluster, in the create form or on the cluster's page, and
only installed in those clusters.

- **On your network,** it is served on the default Gateway, with an HTTPRoute for the issuer's host.
- **Public,** when also turned on for the cluster, it is published through the NetBird reverse proxy,
  with the access rules from [`netbird.oidcDiscovery`](values.md#netbirdoidcdiscovery). That needs
  `netbird.enabled`, and a proxy domain that covers the DNS zone.

It needs a DNS zone, since the issuer is under it. Without a zone, Forge removes it from every
cluster. See [Set up workload identity federation](../how-to/workload-identity.md).

## NetBird proxy operator

The Helm chart is [`netbird-proxy-operator`](https://github.com/kerwood/netbird-proxy-operator/tree/main/chart).

Publishes Services through the NetBird reverse proxy, with NetBird's login in front and no ports
opened, from `ProxyService` resources in the cluster. It is installed in every cluster with
[`netbird.enabled`](values.md#netbirdenabled), and also publishes OIDC discovery when it is public.
See [Use the NetBird ProxyService](../how-to/proxyservice.md) to publish an app with it.

Forge sets, for each cluster:

- **The NetBird management URL,** from [`netbird.managementURL`](values.md#netbirdmanagementurl).
- **The cluster's name,** which the operator puts in the names of the services it makes in NetBird, as
  `k8s.<cluster-name>.<namespace>.<name>`. That way, Forge can tell which services belong to a cluster,
  and removes them from NetBird when the cluster is deleted.

Turning `netbird.enabled` off uninstalls the operator, once no cluster publishes anything through it.

## Secrets in the clusters

Two add-ons need a secret. The Gateway's DNS-01 solver needs your DNS provider's credentials, and
the NetBird proxy operator needs the NetBird token. They don't go in the HelmChartProxies' values,
which anyone who can read the HelmChartProxy can see. Forge copies them into every cluster with
Cluster API `ClusterResourceSets` instead:

| Secret | Namespace | From |
| --- | --- | --- |
| `acme-dns01` | `gateway` | [`acme.credentials`](values.md#acmecredentials) or `acme.existingSecret` |
| `netbird-mgmt-api-key` | `netbird` | [`netbird.apiKey`](values.md#netbirdapikey) or `netbird.existingSecret` |

They are applied again when the secret changes, and Forge restarts.

## Versions

Forge manages the add-ons' versions. Each Forge release ships with the versions it was made with, and
every cluster follows them, so upgrading Forge upgrades the add-ons in every cluster. To pin or
upgrade one, see [`charts`](values.md#charts).

Before updating an add-on, Forge checks that the new version exists in the chart repository. If it
doesn't, like after a typo, Forge leaves the add-on on the version it has.

!!! warning "Changes reach every cluster"

    The add-ons are shared, so a change to Forge's settings that reaches their values, like the DNS
    zone, the BGP peers or a chart version, changes every cluster when Forge restarts.
