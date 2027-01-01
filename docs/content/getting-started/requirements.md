---
description: "What Forge needs before you install it, from Cluster API and the networks to a domain and DNS."
---

# Requirements

This page lists what Forge needs before you install it. It doesn't show how to set each part up, but
links to guides where there are some.

Forge creates the clusters' VMs on [Proxmox VE](https://www.proxmox.com/en/products/proxmox-virtual-environment/overview),
by cloning a Talos VM template. [Set up a management cluster](../how-to/management-cluster.md) shows how to set up
the Proxmox API token and the template, along with the management cluster below.

## A Cluster API management cluster

Forge runs in a Kubernetes cluster with Cluster API installed, and writes the Cluster API resources
that the providers turn into clusters. Any Kubernetes cluster works, and a single Talos node is
enough.

Cluster API must be installed with these providers:

| Provider | For |
| --- | --- |
| [Cluster API](https://cluster-api.sigs.k8s.io) | The core, with `Cluster`, `Machine` and `MachineDeployment` |
| [Proxmox](https://github.com/ionos-cloud/cluster-api-provider-proxmox) (CAPMOX) | The VMs |
| [In-cluster IPAM](https://github.com/kubernetes-sigs/cluster-api-ipam-provider-in-cluster) | The nodes' static addresses |
| [Talos bootstrap](https://github.com/siderolabs/cluster-api-bootstrap-provider-talos) (CABPT) | The nodes' Talos machine config |
| [Talos control plane](https://github.com/siderolabs/cluster-api-control-plane-provider-talos) (CACPPT) | The control plane nodes and etcd |
| [Helm add-on provider](https://github.com/kubernetes-sigs/cluster-api-addon-provider-helm) (CAAPH) | The add-ons in every cluster |

[Set up a management cluster](../how-to/management-cluster.md) shows how to set up a one-node
management cluster with Talos, and Cluster API with these providers.

### A namespace for the clusters

Forge creates every cluster in one namespace, `clusters` by default, and is only allowed to work inside it.
Neither Forge nor its Helm chart creates the namespace, so it must exist before you install Forge:

```sh
kubectl create namespace clusters
```

## A network

Forge plans every cluster's IP addresses itself, so you don't pick addresses when you create a
cluster. Instead you give Forge two subnets once, and it gives each cluster its own share of both.

- **The node subnet,** like `192.168.30.0/24`, is where the VMs get their addresses. It is the
  network the VMs are connected to, with your router as its gateway. Forge cuts it into small blocks,
  one per cluster, so a `/24` gives room for 15 clusters of up to 11 nodes each.
- **The LoadBalancer subnet,** like `10.200.0.0/20`, is for the services you expose from the
  clusters, like each cluster's default Gateway. Forge cuts it into one pool per cluster, so a `/20`
  gives each of the 15 clusters a `/24`.

Forge must be the only one handing out addresses in the node subnet, so keep your DHCP range out of
it, or in its first block, which Forge keeps for your router and other hosts. The management cluster
must be able to reach the node subnet, to talk to the new clusters' Kubernetes API.

See [Plan the networks and slots](../how-to/networking.md) for how the subnets are cut.

### Announcing the LoadBalancer IPs

The LoadBalancer IPs aren't on any VM's network card, so the rest of your network has to learn
where they are. Forge does that in one of two ways, for all clusters:

=== "BGP (recommended)"

    The workers tell your router about the LoadBalancer IPs over BGP. Every worker in a cluster
    announces them, so the router can spread the traffic over all of them, and a node that goes away is dropped
    within seconds. The LoadBalancer subnet can be any private range, since the router learns the
    routes to it.

    You need a router that speaks BGP, like a MikroTik, OPNsense or pfSense with FRR, or a Linux box
    with FRR or BIRD. It must:

    - accept BGP connections from every address in the node subnet,
    - use ASN `64512`, and expect `64513` from the nodes, or the ASNs you set in Forge,
    - accept only `/32` routes in the LoadBalancer subnet from the nodes.

    The nodes need a network of their own, apart from your clients, like a VLAN. On the client
    network, a worker's replies would go straight to the client, past the router, which then only
    sees half of each connection and drops it. The LoadBalancer subnet must also be a range of its
    own, outside both networks.

    [Set up BGP on a MikroTik](../how-to/mikrotik-bgp.md) shows how to set up the router.

=== "L2 (simplest)"

    A node answers ARP for each LoadBalancer IP, like a VIP, so no BGP router is needed. But an IP
    lives on one node at a time, so all its traffic goes through that node, and it takes up to 15
    seconds to move when the node crashes.

    The LoadBalancer subnet must be part of the network the nodes share with your router, so that
    network must be big enough for both. Make it bigger to fit the LoadBalancer subnet next to the
    node subnet. A `/23` on the router, like `192.168.30.0/23`, holds `192.168.30.0/24` for the
    nodes and `192.168.31.0/24` for the LoadBalancer IPs. See
    [Set up L2 announcements](../how-to/l2-announcements.md).

### Internet access

The nodes pull Talos, the Kubernetes images and the add-on charts from the internet, and Forge looks
up new Kubernetes versions and chart versions there. Both need outbound internet access.

## A domain and a DNS server

Every cluster gets a default Gateway, with names like `*.<cluster-name>.k8s.example.org` and a Let's
Encrypt wildcard certificate. For that, you need:

- **A domain,** like `example.org`, where the clusters get a subdomain, `k8s.example.org` by
  default. Forge answers DNS for that subdomain itself.
- **A local DNS server that forwards the subdomain to Forge.** This is typically the DNS server on your
  own network that your machines already use, like CoreDNS, Unbound, dnsmasq, Pi-hole or your router.
  It must be able to forward a zone to Forge, on port `30053` by default, or on port 53 with a
  [LoadBalancer IP](../how-to/dns.md#forges-dns-server).
- **A DNS provider cert-manager supports** for the domain, like Cloudflare or Route53, and an API
  token for it. cert-manager proves to Let's Encrypt that you own the domain by creating a TXT
  record there, the DNS-01 challenge, so the clusters don't have to be reachable from the internet.

!!! tip "Without forwarding"

    If you can't forward the subdomain, you can turn Forge's DNS server off and make a wildcard record
    for each cluster yourself, in any DNS, like at your DNS provider. The records point at
    private IPs, which some routers and resolvers drop as DNS rebinding protection.

See [Set up DNS](../how-to/dns.md).

## A NetBird setup (optional)

With NetBird, you can publish services from the clusters through NetBird's reverse proxy, and make
each cluster's OIDC issuer public. Forge doesn't set NetBird up, so it needs:

- **A working [NetBird](https://netbird.io) setup** with its reverse proxy.
- **A NetBird token,** see [Create a NetBird token](#create-a-netbird-token).
- **A NetBird peer with routes to the LoadBalancer subnet,** so the reverse proxy can reach the
  services it publishes.

!!! tip "Reaching the clusters through NetBird"

    To use `kubectl` and `talosctl` on the clusters from your NetBird client, the peer also needs a
    route to the node subnet. The Kubernetes API is on each cluster's VIP, port `6443`, and the Talos
    API on the nodes, port `50000`, both in the node subnet.

See [Use the NetBird ProxyService](../how-to/proxyservice.md) and
[Set up workload identity federation](../how-to/workload-identity.md).

### Create a NetBird token

Forge and the NetBird proxy operator use NetBird's API with the token of a service user. The service
user needs the **Admin** role, since NetBird's smaller roles can't change reverse proxy services.

1. In NetBird's dashboard, open **Users**, then the **Service Users** tab.
2. Click **Create Service User**, give it a name like `forge`, and pick the **Admin** role.
3. Open the new service user, and click **Create Access Token**.
4. Copy the token right away, since NetBird only shows it once.

[Create the secrets](installation.md#3-create-the-secrets) shows how to give Forge the token.

!!! warning "The token is in every cluster"

    Forge copies the token into the `netbird` namespace of every cluster, for the operator. Anyone who
    can read Secrets there gets admin access to your NetBird account.

!!! note "Replace it before it expires"

    A NetBird token lasts 365 days at most. Once it expires, the operator can't publish or update
    services, and Forge can't remove a deleted cluster's services from NetBird. To replace it, update
    `netbird.apiKey` or your Secret, and restart Forge, which copies the new token to every cluster.

See NetBird's docs on [service users and tokens](https://docs.netbird.io/manage/public-api) and
[user roles](https://docs.netbird.io/manage/team/user-roles).

## For the console (optional)

To reach the console on HTTPS, you need an Ingress controller or a Gateway in the management cluster.
Forge has no login of its own, so put one in front of it, see
[Securing the console](overview.md#securing-the-console).
