# Forge

![Image Tags](https://ghcr-badge.linuxnet.io/kerwood/forge/tags?ignore=sha-*&n=2&label=image+tags)
![Image Size](https://ghcr-badge.linuxnet.io/kerwood/forge/size?tag=latest)
[![Release](https://github.com/kerwood/forge/actions/workflows/release.yaml/badge.svg)](https://github.com/kerwood/forge/actions/workflows/release.yaml)

Forge is a small, opinionated web console for creating Talos Kubernetes clusters on Proxmox with Cluster
API, made for homelabs. Pick a name, a version and a size, and Forge takes care of the rest.

![A cluster in Forge, with its control plane, workers, API, Cilium and default Gateway, and its machines](docs/content/assets/screenshots/cluster.webp)

## Install

Forge runs in a Cluster API management cluster, and is installed with Helm.

```sh
helm repo add kerwood https://kerwood.github.io/helm-charts
helm show values kerwood/forge > values.yaml   # then edit it
helm install forge kerwood/forge -n forge --create-namespace -f values.yaml
```

Start with the [requirements](https://kerwood.github.io/forge/getting-started/requirements/), and follow the
[installation guide](https://kerwood.github.io/forge/getting-started/installation/) for the values and secrets you need.

> [!WARNING]
> Forge has no login of its own. Keep it off the internet, and
> [put a login in front of it](https://kerwood.github.io/forge/getting-started/overview/#securing-the-console).

## Documentation

The documentation is at [kerwood.github.io/forge](https://kerwood.github.io/forge/).

- [Overview](https://kerwood.github.io/forge/getting-started/overview/)
- [Requirements](https://kerwood.github.io/forge/getting-started/requirements/)
- [Installation](https://kerwood.github.io/forge/getting-started/installation/)
- [Helm values](https://kerwood.github.io/forge/getting-started/values/)
- [Add-ons](https://kerwood.github.io/forge/getting-started/addons/)
- [How-to guides](https://kerwood.github.io/forge/how-to/management-cluster/)

To develop or release Forge, see [CONTRIBUTING.md](CONTRIBUTING.md).
