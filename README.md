<div align="center">

<img src="docs/content/assets/logo.svg" alt="Forge logo" width="120">

# Forge

**A cloud-style console for Talos clusters in your homelab.**

[Website](https://kerwood.github.io/forge/) · [Get started](https://kerwood.github.io/forge/getting-started/overview/) · [Helm values](https://kerwood.github.io/forge/getting-started/values/) · [Releases](https://github.com/kerwood/forge/releases)

![Image Tags](https://img.shields.io/badge/dynamic/regex?url=https%3A%2F%2Fghcr-badge.linuxnet.io%2Fkerwood%2Fforge%2Flatest_tag%3Fignore%3Dsha-%2A%2Clatest&search=%3E%28%5Cd%2B%5C.%5Cd%2B%5C.%5Cd%2B%29%3C&replace=latest%20%7C%20%241&label=image%20tags&color=4c1)
![Image Size](https://ghcr-badge.linuxnet.io/kerwood/forge/size?tag=latest)
[![Release](https://github.com/kerwood/forge/actions/workflows/release.yaml/badge.svg)](https://github.com/kerwood/forge/actions/workflows/release.yaml)

</div>

Forge is a small, opinionated web console for creating Talos Kubernetes clusters on Proxmox with Cluster
API, made for homelabs. Pick a name, a version and a size, and Forge takes care of the rest.

![A cluster in Forge, with its control plane, workers, API, Cilium and default Gateway, its machines and its add-ons](assets/screenshot.webp)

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
> Forge has no login of its own. Keep it off the internet, and [put authentication in front of it.](https://linuxblog.xyz/tags/#tag:sso)

## Documentation

The documentation is at [kerwood.github.io/forge](https://kerwood.github.io/forge/).

- [Overview](https://kerwood.github.io/forge/getting-started/overview/)
- [Requirements](https://kerwood.github.io/forge/getting-started/requirements/)
- [Installation](https://kerwood.github.io/forge/getting-started/installation/)
- [Helm values](https://kerwood.github.io/forge/getting-started/values/)
- [Add-ons](https://kerwood.github.io/forge/getting-started/addons/)
- [How-to guides](https://kerwood.github.io/forge/how-to/management-cluster/)

To develop or release Forge, see [CONTRIBUTING.md](CONTRIBUTING.md).
