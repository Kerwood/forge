---
description: "Install Forge with its Helm chart, step by step, and upgrade or uninstall it."
---

# Installation

Forge is installed with its Helm chart, in the management cluster, and everything about it is set in
the chart's values.

This page goes through the installation. [Helm values](values.md) goes through every value.

## Before you start

- Everything in [Requirements](requirements.md) is in place, including the `clusters` namespace.
- `helm` and `kubectl` work against the management cluster.

## 1. Add the chart repository

```sh
helm repo add kerwood https://kerwood.github.io/helm-charts
helm repo update
```

## 2. Write the values

Start from the chart's own values file. It holds every setting, with a comment for each:

```sh
helm show values kerwood/forge > values.yaml
```

A values file for a site could look like this:

```yaml title="values.yaml"
proxmox:
  allowedNodes:
    - pve1
    - pve2
  sourceNode: pve1
  templateID: 9000

nodes:
  network: 192.168.30.0/24
  gateway: 192.168.30.1
  vlan: 30
  dnsServers:
    - 192.168.1.53

loadBalancers:
  network: 10.200.0.0/20
  announce: bgp

domain: example.org
dns:
  zone: k8s.example.org  # (1)!

ingress:
  enabled: true
  className: contour
  host: forge.example.org
```

1.  Set the zone together with the domain. The chart's values write out the zone `k8s.example.org`,
    and it only follows the domain when it is empty, so with a domain of your own, change both.

## 3. Create the secrets

NetBird and the Gateways' certificates each need a secret. Skip this step if you use neither.

- **A NetBird token,** if you turn NetBird on with [`netbird.enabled`](values.md#netbirdenabled).
  See [Create a NetBird token](requirements.md#create-a-netbird-token).
- **Your DNS provider's credentials,** if you set [`acme.dns01`](values.md#acmedns01) to give the
  Gateways certificates.

Either put them in the values, and the chart makes the Secrets, or make the Secrets yourself and
give their names:

=== "Secrets you make"

    ```sh
    kubectl create namespace forge

    kubectl -n forge create secret generic forge-netbird \
      --from-literal=api-key=<a NetBird service user's token>

    kubectl -n forge create secret generic forge-acme-dns01 \
      --from-literal=API_TOKEN=<a Cloudflare API token>
    ```

    ```yaml title="values.yaml"
    netbird:
      enabled: true
      existingSecret: forge-netbird
    acme:
      existingSecret: forge-acme-dns01
      dns01:
        cloudflare:
          apiTokenSecretRef:
            name: acme-dns01
            key: api-token
    ```

=== "Secrets in the values"

    ```yaml title="values.yaml"
    netbird:
      enabled: true
      apiKey: <a NetBird service user's token>
    acme:
      credentials:
        API_TOKEN: <a Cloudflare API token>
      dns01:
        cloudflare:
          apiTokenSecretRef:
            name: acme-dns01
            key: api-token
    ```

## 4. Check the settings

!!! danger "Settings reach every cluster"

    Forge applies the shared add-ons to **every** cluster when it starts, from these settings. A
    wrong DNS zone or BGP peer reaches all clusters at once. Render Forge's config file first, and
    read it.

```sh
helm template forge kerwood/forge -f values.yaml --show-only templates/configmap.yaml
```

## 5. Install

```sh
helm install forge kerwood/forge -n forge --create-namespace -f values.yaml
```

The chart refuses to install without `proxmox.templateID`, with `netbird.enabled` but no token, or
with a secret given both in the values and as `existingSecret`. Forge checks the rest of its
settings when it starts, like a missing DNS provider credential, and lists every problem at once:

```sh
kubectl -n forge logs deploy/forge
```

```
config /etc/forge/config.yaml has 2 problem(s):
  - nodes.gateway: 10.0.1.1 is outside the node network 10.0.0.0/24
  - talos.version "1.14.7" isn't a version like v1.14.7
```

## 6. Open the console

The console is on the Service `forge`. Try it with a port-forward, then open
`http://localhost:8080`:

```sh
kubectl -n forge port-forward svc/forge 8080:80
```

To reach it for real, turn on an [Ingress](values.md#ingress) or an [HTTPRoute](values.md#httproute) in the
values. Forge has no login, so put one in front of it, see
[Securing the console](overview.md#securing-the-console).

## 7. Point your DNS at Forge

With a DNS zone, Forge answers DNS for it on the Service `forge-dns`, a NodePort on port `30053` by
default. Your own DNS server must forward the zone to it. [Set up DNS](../how-to/dns.md) shows how.

## Changing the settings

Change the values, and upgrade the release:

```sh
helm upgrade forge kerwood/forge -n forge -f values.yaml
```

Forge reads its settings only when it starts, so the pod restarts when the settings change, or the
secrets in the values. A Secret you made yourself isn't watched, so restart Forge after changing it.

```sh
kubectl -n forge rollout restart deploy/forge
```

Existing clusters keep their addresses when the networks change, since a slot is only planned when
a cluster is created.

### The Settings page

The cog in the console's header opens **Settings**. It shows the settings Forge runs with, after the
defaults and the settings that follow from others, the IP layout of the slots, and whether each
secret is set.

![The Settings page](../assets/screenshots/settings.webp){ .forge-shot width=2560 height=2400 loading=lazy }

## Upgrading Forge

```sh
helm repo update
helm upgrade forge kerwood/forge -n forge -f values.yaml
```

Each Forge release ships with the add-on versions it was made with, so upgrading Forge upgrades the
add-ons in every cluster too. See [`charts`](values.md#charts) to pin one.

## Uninstalling

```sh
helm uninstall forge -n forge
```

Forge keeps nothing of its own. The clusters are Cluster API resources in the `clusters` namespace,
and keep running without it. Install Forge again, and it picks them up.

The add-ons' HelmChartProxies and ClusterResourceSets stay in the `clusters` namespace too, so the
add-ons keep running in every cluster. Leave them, since deleting them removes the add-ons from
every cluster.
