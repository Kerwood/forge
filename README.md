# Forge

A small web console for creating Talos Kubernetes clusters on Proxmox with Cluster API. It runs in the
CAPI management cluster, creates the CAPI resources of a cluster from a form, and updates the pages live
as the clusters come up.

- **Backend:** Go, with controller-runtime informers on `Cluster`, `Machine` and `HelmReleaseProxy`.
- **Frontend:** server-rendered HTML with [templ](https://templ.guide) and [htmx](https://htmx.org),
  styled with [shadcn-templ](https://shadcn-templ.com) components (formerly templUI) and Tailwind CSS,
  in a dark theme with purple accents. The static files are embedded in the binary.
- **Live updates:** server-sent events. Every change to a watched resource re-renders the affected
  fragment, which htmx swaps into the page.

## How it works

```
Kubernetes API ──watch──► informers ──► broker ──► GET /events (SSE, one per tab)
                                                     event: clusters  → cluster list rows
                                                     event: cluster   → cluster detail
```

- **All clusters live in one namespace,** `clusters`. The console only has a Role there.
- **Creating a cluster** claims a slot (see below), and applies the resources from
  `internal/kube/templates/cluster.yaml.tmpl` with server-side apply: `Cluster`, `ProxmoxCluster`,
  `TalosControlPlane`, two `ProxmoxMachineTemplate`s, `TalosConfigTemplate` and `MachineDeployment`.
- **Add-ons** (Cilium, cert-manager, the default Gateway, OIDC discovery and the NetBird proxy operator)
  are shared `HelmChartProxies`, which the console applies at startup from
  `internal/kube/templates/addons.yaml.tmpl`, with the charts in the config's `charts` section. They read
  each cluster's own values, like its LoadBalancer pool, from annotations on the `Cluster`.
- **Deleting a cluster** deletes the `Cluster`. CAPI deletes the machines and VMs, and Kubernetes deletes
  the slot claim once the `Cluster` is gone.
- **Downloads** of the kubeconfig and talosconfig come from the `<cluster>-kubeconfig` and
  `<cluster>-talosconfig` Secrets.

The site settings that are the same for every cluster (domain, Proxmox template, node network, Talos
version, BGP peers) are in a config file, given with `-config`. See `config.example.yaml`. The built-in
defaults in `internal/config/config.go` only hold what fits any site, so the file must set the rest, and
Forge lists every missing or invalid setting at startup. Secrets are only read from the environment:
`NETBIRD_API_KEY`, and the DNS provider's credentials for the Gateways' certificates as
`ACME_DNS01_<KEY>` variables, for the solver in `acme.dns01`. The Settings page (the cog in the header) shows the
settings Forge runs with. The form only asks for the name, Kubernetes version and sizes.

The Kubernetes versions the form offers are looked up in Talos' kubelet images
(`ghcr.io/siderolabs/kubelet`) at startup and every hour: the newest patch of the newest few minor
versions the Talos version supports. `kubernetes.versions` in the config is a fixed list instead.

## Slots

The node network (`nodes.network`, `10.5.30.0/24` here) is split into slots of `nodes.slotSize`, one per
cluster. Slot 0 is kept for the gateway and other hosts. With /28 slots in a /24 that leaves 15 slots.
`loadBalancers.network` is split into as many LoadBalancer pools, and slot n gets the nth: `10.0.96.0/20`
in 16 slots gives /24 pools.

| Slot | Block          | API VIP     | Node IPs           | LoadBalancer pool |
|------|----------------|-------------|--------------------|-------------------|
| 1    | 10.5.30.16/28  | 10.5.30.17  | 10.5.30.18 - .30   | 10.0.97.0/24      |
| 2    | 10.5.30.32/28  | 10.5.30.33  | 10.5.30.34 - .46   | 10.0.98.0/24      |
| ...  |                |             |                    |                   |
| 15   | 10.5.30.240/28 | 10.5.30.241 | 10.5.30.242 - .254 | 10.0.111.0/24     |

Two node IPs of a slot are kept free for rolling updates, so a /28 slot holds a cluster of at most 11
nodes, control plane included, and a /27 at most 27.

A slot is claimed with a ConfigMap called `slot-<n>` in the `clusters` namespace, which records the
slot's block and pool. Creating it fails if it exists, so two clusters never get the same slot. The
`Cluster` owns the claim, so Kubernetes frees the slot when the `Cluster` is deleted. The `Cluster` also
has the slot in the `forge/slot` label. A cluster keeps its addresses when the settings change: a slot
that overlaps an existing cluster's block or pool is skipped.

With `loadBalancers.announce: bgp`, the router must accept routes in the LoadBalancer network from the
cluster nodes, for example on RouterOS:

```
/routing/filter/rule
add chain=talos-in rule="if (dst in 10.0.96.0/20 && dst-len == 32) { accept }"
```

With `loadBalancers.announce: l2`, there is no BGP: a node answers ARP for each LoadBalancer IP, so the
LoadBalancer network must be in the subnet the nodes share with the router, like the other half of it.
It applies to every cluster, so pick it before creating any: Forge won't start while clusters exist
that were created with the other.

## Development

Needs Go and [just](https://github.com/casey/just). templ is a Go tool dependency, so it needs no install.

```sh
export KUBECONFIG=~/talos/management.kubeconfig
cp config.example.yaml config.yaml   # once, then edit it; git ignores it
just run    # http://127.0.0.1:8080
just dev    # live reload on .templ and .go changes
just test
```

The generated `*_templ.go` files and `internal/web/static/app.css` are committed, so `go build` works
without templ or Tailwind.

### UI components

The components in `components/` come from [shadcn-templ](https://shadcn-templ.com) and are plain templ
code owned by this project, like shadcn/ui. The theme (mauve base, purple accent, preset `b4NKJX1Iu`)
is in `assets/css/globals.css`, and the page is always in dark mode (`class="dark"` on `<html>`).

```sh
just tools      # download the Tailwind CSS standalone CLI into bin/, once
just css        # rebuild internal/web/static/app.css after changing classes
just add tabs   # add more components
```

`just dev` rebuilds the CSS on changes too. Small behaviors the components don't cover, like the typed
confirmation in the delete dialog, are in `internal/web/static/console.js`.

`internal/kube/provision_test.go` renders the `homelab-1` cluster and compares it with the known working
files in `internal/kube/testdata/homelab-1`.

## Deploying

With the Helm chart in `chart/`, in the Cluster API management cluster. The values are Forge's
settings, so `config.example.yaml` works as a values file; see `chart/README.md`:

```sh
helm install forge ./chart -n forge --create-namespace -f values.yaml
kubectl -n forge port-forward svc/forge 8080:80
```

The console has no login. Keep it off the internet, or put an authenticating proxy in front of it.
Its ServiceAccount can read every Secret in the `clusters` namespace, which holds each cluster's
kubeconfig, talosconfig and CAs, since Kubernetes RBAC can't limit access to Secrets by name pattern.

If an ingress or proxy sits in front of it, it must not buffer responses, or the event stream stalls.

## Releasing

Forge and its chart have separate versions: the chart's `appVersion` is the Forge release it
installs, and its `version` is the chart's own.

1. Push a tag like `v0.2.0`. The Release workflow tests, pushes `ghcr.io/kerwood/forge:0.2.0` and
   `latest`, and creates the GitHub release.
2. Set `appVersion: "0.2.0"` in `chart/Chart.yaml`, bump the chart's `version`, and push to main. The
   Chart Releaser workflow releases the chart from [helm-charts](https://github.com/kerwood/helm-charts).

Every chart change needs a new chart `version`, since a version that is released already is skipped.
Bump it by what `helm upgrade` means for someone running the chart:

| Change | Chart version |
| --- | --- |
| A Forge patch release, without new or changed settings | patch |
| A Forge release with new settings or features, all optional | minor |
| A fix in the chart only | patch |
| A setting removed or renamed, or anything else that needs changed values | major |

The values are Forge's settings, and Forge refuses unknown ones, so a Forge release that adds, renames
or removes a setting changes the chart too: bump the chart by that, not by the Forge version.
