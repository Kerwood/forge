---
description: "Make the clusters' LoadBalancer IPs reachable with ARP, without a BGP router."
---

# Set up L2 announcements

With [`loadBalancers.announce: l2`](../getting-started/values.md#loadbalancersannounce), a node
answers ARP for each LoadBalancer IP, like a VIP, so no BGP router is needed. This page sets up the
networks and the router for it.

Forge sets up the cluster side itself, with Cilium's L2 announcements, so only the router's network
needs changing.

!!! info "BGP or L2"

    L2 is simpler to set up, but an IP lives on one node at a time, so all its traffic goes through
    that node. If the node crashes, the IP takes up to 15 seconds to move. With BGP, every worker
    takes traffic, and a dead one is dropped within seconds. See
    [Set up BGP on a MikroTik](mikrotik-bgp.md).

## How it works

For every LoadBalancer IP, like a cluster's default Gateway, the nodes of the cluster hold an
election through a Kubernetes lease. The winner answers ARP for the IP on the node network, so the
router and the hosts on that network send the IP's traffic to it. Cilium on that node delivers it to
a pod, which can run on any node.

```mermaid
flowchart LR
  client[Client<br>192.168.1.0/24] --> router[Router<br>192.168.30.1/23]
  subgraph cluster[Cluster]
    n1[Node, holds the IP]
    n2[Node]
    n3[Node]
  end
  router -- "who has 192.168.31.17?" --> n1
  n1 -. "I do" .-> router
```

When the node goes away, its lease runs out, another node of the cluster takes over the IP and
answers ARP for it instead. Any node can hold an IP, control plane included.

## The networks

The examples use three ranges.

| Network | Range | Notes |
| --- | --- | --- |
| Clients | `192.168.1.0/24` | Your existing network, with laptops and phones |
| Nodes | VLAN 30, `192.168.30.0/24` | Forge's [`nodes.network`](../getting-started/values.md#nodes), router at `192.168.30.1` |
| LoadBalancer IPs | `192.168.31.0/24` | Forge's [`loadBalancers.network`](../getting-started/values.md#loadbalancers), on the same VLAN |

### The LoadBalancer IPs share the node network

ARP only works inside one network, so the router must see the LoadBalancer IPs as part of the
network the nodes are on. Forge uses all of the node subnet for the clusters' nodes, so the
LoadBalancer subnet goes next to it, and the router's network on the VLAN grows to hold both. A
`/23`, `192.168.30.0/23`, holds `192.168.30.0/24` for the nodes and `192.168.31.0/24` for the
LoadBalancer IPs.

The nodes themselves keep the `/24` from `nodes.network`. They reach the LoadBalancer IPs through
Cilium, and everything else through the router.

### The nodes on a network of their own

L2 also works with the nodes on the client network, but then that network's DHCP range has to fit
in the first `/28`, which Forge keeps for your router and other hosts. A VLAN for the nodes keeps
Forge's addresses apart from your clients', and the router routes between them.

### Pool sizes

Forge cuts the LoadBalancer subnet into one pool per slot. With the node subnet in 16 slots, a
`/24` gives each cluster a `/28`, like `192.168.31.16/28` for slot 1. Its first and last address
aren't used, the next goes to the cluster's default Gateway, and the 13 after it to the cluster's
other LoadBalancer Services. Use a bigger LoadBalancer subnet, and a bigger router network to hold it, for bigger pools.
See [Plan the networks and slots](networking.md).

## Before you start

- The node VLAN on the router, with the router at `192.168.30.1`. Creating the VLAN on the router,
  the switch and the Proxmox bridge isn't covered here.
- No DHCP server on the VLAN. Forge gives every node a static address, and hands out all of the
  node subnet except the first `/28`. If you need DHCP there anyway, keep its pool inside that
  block, like `192.168.30.2` to `192.168.30.14`.
- No other device using an address in `192.168.31.0/24`.

## The router

Give the router's address on the VLAN the `/23`, so it holds the LoadBalancer subnet too. Nothing
else is needed on the router. It ARPs for a LoadBalancer IP like for any other host on the VLAN,
and routes the clients' traffic to it.

Change the VLAN interface's address from `192.168.30.1/24` to `192.168.30.1/23`.

## Forge's values

Tell Forge where the nodes are, and that the LoadBalancer IPs are announced with L2.

```yaml title="values.yaml"
nodes:
  network: 192.168.30.0/24
  gateway: 192.168.30.1  # (1)!
  vlan: 30
  interface: eth0  # (2)!

loadBalancers:
  network: 192.168.31.0/24  # (3)!
  announce: l2
```

1.  The router's address on the node network.
2.  The interface the nodes answer ARP on. Proxmox VMs get `eth0`.
3.  Inside the router's `/23`, next to the node subnet.

`loadBalancers.bgp` isn't used with L2, so leave it out. See
[`loadBalancers`](../getting-started/values.md#loadbalancers) for the rest of the settings.

!!! warning "Pick it before creating clusters"

    A cluster's pools only work the way they were made for. Forge won't start while clusters exist
    that were created with BGP. Delete them, or set `announce` back.

## Checking it

Create a cluster with Forge. Its default Gateway gets the first usable address of its pool, like
`192.168.31.17` for slot 1. From a client, check that it answers.

```sh
curl -I http://192.168.31.17
```

On the router, the IP shows up in the ARP table with the MAC address of the node holding it.

The **Gateway & Proxy test** on the cluster's page checks the whole way from your browser to a pod.
