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
- **Cilium** is installed by one shared `HelmChartProxy` with the `capi-cilium` chart, which the console
  applies at startup from `internal/kube/templates/helmchartproxy.yaml.tmpl`. It reads each cluster's
  LoadBalancer pool from the `forge/lb-cidr` annotation on the `Cluster`.
- **Deleting a cluster** deletes the `Cluster`. CAPI deletes the machines and VMs, and Kubernetes deletes
  the slot claim once the `Cluster` is gone.
- **Downloads** of the kubeconfig and talosconfig come from the `<cluster>-kubeconfig` and
  `<cluster>-talosconfig` Secrets.

The site settings that are the same for every cluster (domain, Proxmox template, node network, Talos
version, BGP peers) are in a config file, given with `-config`. See `config.example.yaml`. The built-in
defaults in `internal/config/config.go` only hold what fits any site, so the file must set the rest, and
Forge lists every missing or invalid setting at startup. Secrets are only read from the environment:
`NETBIRD_API_KEY` and `CLOUDFLARE_API_TOKEN`. The Settings page (the cog in the header) shows the
settings Forge runs with. The form only asks for the name, Kubernetes version and sizes.

## Slots

The node network (`10.5.30.0/24`) is split into /28 slots, one per cluster. Slot 0 is reserved for the
gateway and other hosts, which leaves 15 slots.

| Slot | Block          | API VIP     | Node IPs          | LoadBalancer pool |
|------|----------------|-------------|-------------------|-------------------|
| 1    | 10.5.30.16/28  | 10.5.30.17  | 10.5.30.18 - .30  | 10.0.100.0/24     |
| 2    | 10.5.30.32/28  | 10.5.30.33  | 10.5.30.34 - .46  | 10.0.101.0/24     |
| ...  |                |             |                   |                   |
| 15   | 10.5.30.240/28 | 10.5.30.241 | 10.5.30.242 - .254 | 10.0.114.0/24    |

A cluster has at most 11 nodes, control plane included, since 2 of the 13 node IPs are kept free for
rolling updates.

A slot is claimed with a ConfigMap called `slot-<n>` in the `clusters` namespace. Creating it fails if it
exists, so two clusters never get the same slot. The `Cluster` owns the claim, so Kubernetes frees the
slot when the `Cluster` is deleted. The `Cluster` also has the slot in the `forge/slot` label.

The router must accept the LoadBalancer pools of every slot from the cluster nodes, for example on
RouterOS:

```
/routing/filter/rule
add chain=talos-in rule="if (dst in 10.0.96.0/19 && dst-len == 32) { accept }"
```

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

```sh
just image && docker push ghcr.io/kerwood/forge:latest
kubectl apply -f deploy/
kubectl -n forge port-forward svc/forge 8080:80
```

The console has no login. Keep it off the internet, or put an authenticating proxy in front of it.
Its ServiceAccount can read every Secret in the management cluster, since Kubernetes RBAC can't limit
access to the kubeconfig and talosconfig Secrets by name pattern.

If an ingress or proxy sits in front of it, it must not buffer responses, or the event stream stalls.
