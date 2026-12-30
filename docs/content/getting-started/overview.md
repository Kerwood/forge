---
description: "What Forge does, and how it plans networks, DNS, certificates and add-ons for Talos clusters on Proxmox."
---

# Overview

Forge is a web console that runs in a Cluster API management cluster and provisions Talos clusters
on Proxmox for you. If you have read my Talos posts on [linuxblog.xyz](https://linuxblog.xyz/tags/#tag:talos), you
will recognize it. Forge is more or less built on, and supports, the Talos setup described there.

Forge doesn't create VMs or configure Kubernetes itself. It writes the Cluster API resources for a
cluster, and the Cluster API providers do the work. The Proxmox provider clones the VMs, the Talos
providers configure them, and the Helm add-on provider installs the add-ons.

Forge keeps nothing of its own. A cluster is its Cluster API resources, with a few `forge/` labels and
annotations, and a cluster slot is a ConfigMap. Forge can be restarted, upgraded or reinstalled without losing
anything, and `kubectl` shows the same as the console.

## Networking

Clusters are provisioned with Cilium as the CNI. Cilium also announces the LoadBalancer IPs, over BGP
or with L2 announcements, and runs the clusters' Gateways. You can read more about Cilium and BGP in
[Talos and Cilium with BGP Load Balancing on MikroTik](https://linuxblog.xyz/posts/talos-cilium-bgp-mikrotik/).

When configuring Forge, you set a domain and a DNS-01 solver for cert-manager, which the clusters use
for their certificates. Each cluster comes with a default Cilium Gateway, which serves
`*.<cluster-name>.<zone>`, like `*.bender.k8s.example.org`, with a Let's Encrypt wildcard
certificate. The zone defaults to `k8s.<domain>`.

See [`domain`](values.md#domain) and [`acme`](values.md#acme).

## Cluster slots

Forge plans every cluster's addresses itself, from two networks in its settings, so you never pick
IPs for a cluster. Each cluster gets a **slot**, a share of both networks that nothing else uses.

- **The node network,** like `192.168.30.0/24`, is cut into blocks of a fixed size, `/28` by default.
  Each block holds a cluster's Kubernetes API VIP and its nodes.
- **The LoadBalancer network,** like `10.100.0.0/20`, is cut into one pool for each `/28` block
  of the node network, so a `/20` gives 16 `/24` pools. A cluster gets the pool with the same number
  as its block, for its LoadBalancer IPs, and the pool's first usable address is its default Gateway.

![The slots on the Settings page](../assets/screenshots/ip-layout.webp){ .forge-shot width=2560 height=679 loading=lazy }

Slot 0 is kept for your router and other hosts, so a `/24` in `/28` slots gives 15 clusters of up to
11 nodes each. A slot is claimed when the cluster is created, and freed when it is deleted.

See [Plan the networks and slots](../how-to/networking.md) for how the networks are cut, and how to get more
or bigger slots.

## DNS

Forge knows the IP of each cluster's default Gateway, and answers DNS for the zone itself, so
`<anything>.<cluster-name>.<zone>` resolves to that cluster's Gateway. New clusters resolve as soon as
they are created, and deleted ones stop resolving, with nothing to update.

Forward your zone, like `k8s.example.org`, to Forge's DNS server in your own DNS server, and every
name under it resolves to the right Gateway, in every cluster. See
[Set up DNS](../how-to/dns.md) for examples.

## NetBird

With NetBird enabled, clusters are provisioned with the NetBird proxy operator. It lets you expose
your Kubernetes services through NetBird's reverse proxy, with NetBird authentication in front, without opening
any ports. See [Use the NetBird ProxyService](../how-to/proxyservice.md).

NetBird's own Kubernetes operator doesn't have proper support for proxy services yet, so I built my own, which you can
find at [kerwood/netbird-proxy-operator](https://github.com/Kerwood/netbird-proxy-operator).

!!! note "Requires a working NetBird setup"

    Forge doesn't set NetBird up. It needs a working NetBird setup, with a NetBird peer already
    configured with routes to the clusters' LoadBalancer network, so the reverse proxy can reach the
    services it publishes.

## Kubernetes version discovery

Forge looks up which Kubernetes versions Talos supports, when it starts and every hour.
A new version shows up by itself, as an option in the create form, and as an upgrade for your
existing clusters. You set how many minor versions Forge offers, and each is offered at its newest
patch.

## Kubernetes OIDC issuer URL

With a DNS zone, every new cluster gets its service account issuer URL set to
`https://oidc.<cluster-name>.<zone>`, which can be used for workload identity federation. The
OIDC discovery add-on serves the issuer's discovery document and signing keys on the cluster's default Gateway. A cloud provider has to fetch those from
the internet, so the add-on can also make the issuer URL public through NetBird's reverse proxy.
You can read more about how that works in
[Workload Identity Federation Between a Talos Cluster and Keycloak](https://linuxblog.xyz/posts/talos-keycloak-workload-identity-federation/).

See [Set up workload identity federation](../how-to/workload-identity.md).

## Testing a cluster

Every cluster's page has a **Gateway & Proxy test**. One click deploys a small `whoami` app, and
exposes it through a Cilium Gateway of its own, the cluster's default Gateway and the NetBird reverse
proxy. Each address shows up as a link once it works, so you can check BGP or L2, DNS, the
certificate and NetBird end to end, on a new cluster or after changing the settings. Another click
removes it again.

![The Gateway & Proxy test on a cluster's page](../assets/screenshots/gateway-test.webp){ .forge-shot width=2368 height=412 loading=lazy }

## Taken care of

A few things Forge does by itself, so you don't have to:

- **Chart versions are checked.** Before rolling out an add-on, Forge checks that its version is in
  its chart repository. A version that isn't is skipped, rather than breaking every cluster.
- **NetBird is cleaned up.** When a cluster is deleted, Forge removes its services from the NetBird
  reverse proxy, which the operator can't do once the cluster is gone.
- **The cloud controller manager follows Talos.** Forge finds the newest Talos cloud controller
  manager release for the Talos version, when it starts.
- **Settings are checked.** Forge checks all its settings when it starts, and lists every problem at
  once. It also refuses to start when the settings would break existing clusters, like a different
  way of announcing the LoadBalancer IPs.

## Securing the console

Forge doesn't come with built-in users or a login, so anyone who reaches the console can create and
delete clusters, and download their kubeconfigs. Keep it off the internet, and put a login in front
of it:

- **NetBird's reverse proxy,** with NetBird authentication in front.
- **An authenticating proxy,** like OAuth2 Proxy. See
  [Single Sign-On with OAuth2 Proxy and Traefik Using Azure Entra ID](https://linuxblog.xyz/posts/oauth2-proxy-docker-compose/).

In the management cluster, Forge only has rights in the `clusters` namespace. There it can read every
Secret, which holds each cluster's kubeconfig, talosconfig and CAs.
