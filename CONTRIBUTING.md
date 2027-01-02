# Contributing

How Forge is built, and how to develop and release it. How to install and use it is in the
[documentation](https://kerwood.github.io/forge/getting-started/overview/).

- **Backend:** Go, with controller-runtime informers on the Cluster API resources.
- **Frontend:** server-rendered HTML with [templ](https://templ.guide) and [htmx](https://htmx.org),
  styled with [shadcn-templ](https://shadcn-templ.com) components (formerly templUI) and Tailwind CSS,
  in a dark theme with purple accents. The static files are embedded in the binary.
- **Live updates:** server-sent events. Every change to a watched resource re-renders the affected
  fragment, which htmx swaps into the page.

Forge has the [MIT license](LICENSE), and contributions are made under the same license.

## Development

You need Go, [just](https://github.com/casey/just), and a Cluster API management cluster that is set up
like the [requirements](https://kerwood.github.io/forge/getting-started/requirements/) say. templ is a Go tool
dependency, so it needs no install.

Set up the repo once:

```sh
just tools                           # download the Tailwind CSS standalone CLI into bin/
cp config.example.yaml config.yaml   # then edit it, git ignores it
```

`just tools` downloads the Linux x64 version. On another platform, put the
[Tailwind CLI](https://github.com/tailwindlabs/tailwindcss/releases) in `bin/tailwindcss` yourself, in the version
set in the `Justfile`.

Secrets are read from the environment, and `just` loads them from a `.env` file, which git ignores too.
The NetBird token, for example, is `NETBIRD_API_KEY`. The top of `config.example.yaml` lists them all.

> [!WARNING]
> Forge applies its add-ons to the management cluster when it starts, and all clusters share them. If you run it
> locally with other settings than the installed Forge, the add-ons change in every cluster. Use a
> management cluster for testing, or the same settings.

Then run Forge against the cluster in your `KUBECONFIG`:

```sh
export KUBECONFIG=~/talos/management.kubeconfig
just run    # http://127.0.0.1:8080
just dev    # the same, with live reload on .templ and .go changes
just test   # needs no cluster
```

The generated `*_templ.go` files and `internal/web/static/app.css` are committed, so `go build` works
without templ or Tailwind.

`internal/kube/provision_test.go` renders the `homelab-1` cluster and compares it with the known working
files in `internal/kube/testdata/homelab-1`.

### UI components

The components in `components/` come from [shadcn-templ](https://shadcn-templ.com) and are plain templ
code owned by this project, like shadcn/ui. The theme (mauve base, purple accent, preset `b4NKJX1Iu`)
is in `assets/css/globals.css`, and the page is always in dark mode (`class="dark"` on `<html>`).

```sh
just css        # rebuild internal/web/static/app.css after changing classes
just add tabs   # add more components
```

`just dev` rebuilds the CSS on changes too. Small behaviors the components don't cover, like the typed
confirmation in the delete dialog, are in `internal/web/static/console.js`.

### Documentation

The documentation is in `docs/`, and is built with [Zensical](https://zensical.org) from its image, so it
needs Docker.

```sh
just docs         # live preview on http://localhost:8000
just docs-build   # the strict build, which fails on warnings
```

Changes to `docs/` on `main` are published automatically.

## Pull requests

Open pull requests against `main`. For anything big, open an issue first, so we can agree on it before
you spend time on it.

Run these before you push:

```sh
just test           # regenerates the templ code and the CSS, then vets and tests
just chart          # lints and renders the Helm chart, needs Helm
gofmt -s -l .       # lists files that aren't formatted
go mod tidy -diff   # shows what isn't tidy
```

Commit the generated files together with the change. Update the documentation too, when a change affects
how Forge is installed or used.

The pull request runs the same checks with [Dagger](https://dagger.io), and also golangci-lint, a check for
known vulnerabilities and a build of the image. With Dagger and Docker installed, you can run those
locally as well:

```sh
dagger call lint
dagger call govulncheck
dagger call image sync
```

## How it works

```
Kubernetes API ──watch──► informers ──► broker ──► GET /events (SSE, one per tab)
                                                     event: clusters  → cluster list rows
                                                     event: slots     → free slot count
                                                     event: cluster   → cluster detail
```

- **In the management cluster,** Forge watches `Cluster`, `Machine`, `ProxmoxMachine` and
  `HelmReleaseProxy`, and the ConfigMaps that claim slots.
- **In each workload cluster,** it watches what the cluster's page shows, like nodes, warning events, BGP
  sessions and the default Gateway's certificate. It connects with the cluster's kubeconfig, once the
  control plane is up.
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

## Releasing

Forge and its chart have separate versions. The chart's `appVersion` is the Forge release it installs,
and its `version` is the chart's own.

1. Push a tag like `v0.2.0`. The Release workflow tests, pushes `ghcr.io/kerwood/forge:0.2.0` and
   `latest`, and creates the GitHub release. The build gets the version from the tag, and shows it in the
   footer and the startup log. Other builds say `development`.
2. Write the changelog. The GitHub release only gets a link to the commits, so add what's new, what's
   fixed and how to upgrade, with `gh release edit v0.2.0 --notes-file <file>`.
3. Set `appVersion: "0.2.0"` in `chart/Chart.yaml`, bump the chart's `version`, and push to main. The
   Chart Releaser workflow releases the chart from [helm-charts](https://github.com/kerwood/helm-charts).

Every chart change needs a new chart `version`, or it isn't released. Pick it by what the change means
for someone who upgrades:

| Change | Chart version |
| --- | --- |
| A Forge patch release, without new or changed settings | patch |
| A Forge release with new settings or features, all optional | minor |
| A fix in the chart only | patch |
| A setting removed or renamed, or anything else that needs changed values | major |

If a Forge release adds, renames or removes a setting, update `chart/values.yaml` too. The chart's values are
Forge's settings, and Forge refuses to start with a setting it doesn't know.
