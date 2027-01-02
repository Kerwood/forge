# Contributing

How Forge is built, and how to develop and release it. How to install and use it is in the
[documentation](https://kerwood.github.io/forge/getting-started/overview/).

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
- **Creating a cluster** claims a slot with a ConfigMap called `slot-<n>`, and applies the resources from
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

## Releasing

Forge and its chart have separate versions: the chart's `appVersion` is the Forge release it
installs, and its `version` is the chart's own.

1. Push a tag like `v0.2.0`. The Release workflow tests, pushes `ghcr.io/kerwood/forge:0.2.0` and
   `latest`, and creates the GitHub release. The build gets the version from the tag, and shows it in the
   footer and the startup log. Other builds say `development`.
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
