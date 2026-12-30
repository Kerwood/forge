---
description: "How Forge cuts the node and LoadBalancer networks into slots, and how to size them."
---

# Plan the networks and slots

Forge plans every cluster's addresses itself, from two networks in its settings. Each cluster gets a
**slot**, a share of both networks that nothing else uses.

![The IP layout on the Settings page](../assets/screenshots/ip-layout.webp){ .forge-shot width=2560 height=679 loading=lazy }

## Slots

1.  **The node network** (`nodes.network`) is cut into blocks of `nodes.slotSize`. Each block is a
    slot, and holds a cluster's API VIP and its nodes. Their number is the number of slots, so a
    `/24` in `/28` blocks is 2^(28-24) = 16 slots.
2.  **The LoadBalancer network** (`loadBalancers.network`) is cut into the same number of pools, and
    slot *n* gets the *n*th. A `/20` in 16 pools is 16 `/24` pools, since 16 = 2^4 and 20 + 4 = 24.

Slot 0, at the start of both networks, is never used for a cluster, since it is where your router and other
hosts live. So 16 slots are 15 clusters. With the node network `192.168.30.0/24`, the
LoadBalancer network `10.100.0.0/20` and the default `/28` slots:

| Slot | Node block | API VIP | Nodes | LoadBalancer pool |
| --- | --- | --- | --- | --- |
| 0 | `192.168.30.0/28` | | your router and other hosts | `10.100.0.0/24` |
| 1 | `192.168.30.16/28` | `.17` | `.18` to `.30` | `10.100.1.0/24` |
| 2 | `192.168.30.32/28` | `.33` | `.34` to `.46` | `10.100.2.0/24` |
| ... | | | | |
| 15 | `192.168.30.240/28` | `.241` | `.242` to `.254` | `10.100.15.0/24` |

In a block, the first usable address is the API VIP, and the nodes get the rest. Two node addresses are kept
free for rolling updates, so a `/28` holds a cluster of up to 11 nodes, control plane included, and a
`/27` up to 27.

The first usable address of a pool is the cluster's default Gateway, like `10.100.1.1`. Other LoadBalancer
Services in the cluster get the rest of the pool.

!!! note "Keep DHCP out of the slots"

    Forge's addresses must be free. Keep your router's DHCP range in slot 0, or outside the node
    network.

### Bigger or more slots

`nodes.slotSize` trades the number of clusters for their size:

| Node network | Slot size | Clusters | Nodes per cluster | Pools from a `/20` |
| --- | --- | --- | --- | --- |
| `/24` | `/28` | 15 | 11 | `/24` |
| `/24` | `/27` | 7 | 27 | `/23` |
| `/23` | `/28` | 31 | 11 | `/25` |

Each pool must be a `/29` or larger.

### Claims

A slot is claimed with a ConfigMap `slot-<n>` in the `clusters` namespace, which records the slot's
block and pool. Creating it fails if it exists, so two clusters never get the same slot, even when
they are created at the same time. The claim is tied to the `Cluster`
resource. When the cluster is deleted and its VMs are gone, Kubernetes deletes the claim too, and the
slot is free for a new cluster.

A cluster keeps its addresses when the settings change. A new cluster skips any slot that overlaps an
existing cluster's block or pool, until that cluster is deleted. The IP layout on the Settings page
shows such slots as skipped.

## Pick how the LoadBalancer IPs are announced

The LoadBalancer IPs must be reachable from your network. `loadBalancers.announce` picks how, for
every cluster, and that decides where the LoadBalancer subnet can be.

- **BGP.** The workers announce the IPs to your router, so the LoadBalancer subnet can be any range
  of its own, like `10.100.0.0/20`. See [Set up BGP on a MikroTik](mikrotik-bgp.md).
- **L2.** A node answers ARP for each IP, so the LoadBalancer subnet must be on the same network as
  the nodes and the router, like `192.168.31.0/24` next to `192.168.30.0/24` behind a `/23` on the
  router. See [Set up L2 announcements](l2-announcements.md).

!!! warning "Pick it before creating clusters"

    A cluster's pools only work the way they were made for. Forge won't start while clusters exist
    that were created with the other mode. Delete them, or set the mode back.
