---
description: "Set up a MikroTik router to take the clusters' LoadBalancer IPs over BGP, with ECMP."
---

# Set up BGP on a MikroTik

With [`loadBalancers.announce: bgp`](../getting-started/values.md#loadbalancersannounce), the
workers in every cluster announce their LoadBalancer IPs to your router over BGP. This page sets up
a MikroTik router to take those announcements, and spread the traffic over the workers with ECMP.

Forge sets up the cluster side itself, with Cilium's BGP control plane, so only the router needs
configuring.

## How it works

Every LoadBalancer IP, like a cluster's default Gateway, is announced by each of the cluster's
workers as a `/32` route, with the worker as the next hop. The router gets one equal route per
worker, and installs them together as one ECMP route. A client's connection goes to the router, which
hashes it to one of the workers, and Cilium on that worker delivers it to a pod.

```mermaid
flowchart LR
  client[Client<br>192.168.1.0/24] --> router[MikroTik<br>AS 64512]
  router -- ECMP --> w1[Worker]
  router -- ECMP --> w2[Worker]
  w1 -. "10.100.1.1/32" .-> router
  w2 -. "10.100.1.1/32" .-> router
```

Only the workers speak BGP. The control plane nodes never announce anything, so they never get
LoadBalancer traffic.

## The networks

The examples use three networks, and the router connects them.

| Network | Range | Notes |
| --- | --- | --- |
| Clients | `192.168.1.0/24` | Your existing network, with laptops and phones |
| Nodes | VLAN 30, `192.168.30.0/24` | Forge's [`nodes.network`](../getting-started/values.md#nodes), router at `192.168.30.1` |
| LoadBalancer IPs | `10.100.0.0/20` | Forge's [`loadBalancers.network`](../getting-started/values.md#loadbalancers), only exists as routes |

The router uses ASN `64512`, and the nodes `64513`, see
[`loadBalancers.bgp`](../getting-started/values.md#bgp).

### The nodes need their own network

Keep the nodes off the client network. A client's request to a LoadBalancer IP goes through the
router, since only the router has the route. If the client and the worker share a network, the
worker's reply goes straight to the client, past the router. The router then only sees half of the
connection, marks it as invalid and drops it.

On a network of their own, both directions go through the router. A VLAN gives the nodes their own
network without extra cables or switches. Any routed network separate from the clients works, like
another VLAN ID or a port of its own on the router.

### The LoadBalancer IPs need their own range

The LoadBalancer subnet can't overlap the client or node networks either. A client would see an IP
in its own network as a neighbour, and ask for it with ARP instead of sending it to the router.
Nobody answers ARP for a LoadBalancer IP with BGP, so the connection never gets anywhere.

Any unused private range works, as long as it doesn't overlap the clusters' pod CIDR
`10.244.0.0/16` or Service CIDR `10.96.0.0/12`.

## Before you start

- RouterOS 7.22 or newer, since BGP multipath came in 7.22.
- The node VLAN on the router, as an interface called `vlan30` with the address `192.168.30.1/24`.
  Creating the VLAN on the router, the switch and the Proxmox bridge isn't covered here.
- No DHCP server on the VLAN. Forge gives every node a static address, and hands out all of the
  node subnet except the first `/28`, see [Plan the networks and slots](networking.md). If you need DHCP
  there anyway, like for the management cluster's static lease, keep its pool inside
  that block, like `192.168.30.2` to `192.168.30.14`.

## The BGP instance

`multipath` is the most equal routes the router installs for one IP. Set it to the most workers a
cluster has. With `8`, the traffic is spread over up to 8 workers, and a cluster's extra workers
still announce the routes, but only take over when one of the first 8 goes away.

```
/routing bgp instance
add name=talos as=64512 router-id=192.168.30.1 multipath=8
```

## The filters

The input filter only accepts `/32` routes inside the LoadBalancer subnet. That keeps a
misconfigured cluster from announcing a default route or the client network. The output filter
rejects everything, since the nodes use the router as their default gateway and need no routes from
it.

```
/routing filter rule
add chain=talos-in rule="if (dst in 10.100.0.0/20 && dst-len == 32) { accept }"
add chain=talos-in rule="reject"
add chain=talos-out rule="reject"
```

## The connection

Forge gives each cluster its own block of the node subnet, so the router listens for peers from the
whole node subnet rather than one connection per node. New clusters and workers then peer without
touching the router.

```
/routing bgp connection
add name=talos instance=talos local.role=ebgp local.address=192.168.30.1 \
    remote.address=192.168.30.0/24 remote.as=64513 \
    connect=no listen=yes hold-time=9s keepalive-time=3s \
    input.filter=talos-in \
    output.filter-chain=talos-out
```

With `connect=no` and `listen=yes`, the router never opens a session itself, and each worker that
connects from the subnet gets a session of its own.

The timers must match
[`loadBalancers.bgp.timers`](../getting-started/values.md#loadbalancersbgptimers). A keepalive goes
out every 3 seconds, and a worker that is silent for 9 seconds loses its routes. With RouterOS'
own timers, a dead worker could stay in the ECMP route for minutes. A drain or a reboot closes the session right
away, so the timers only matter when a node dies.

If the firewall's input chain drops by default, allow BGP, TCP port 179, from the nodes.

```
/ip firewall filter
add chain=input action=accept protocol=tcp dst-port=179 src-address=192.168.30.0/24 \
    in-interface=vlan30 place-before=0 comment="BGP from Forge's clusters"
```

## Spreading per connection (optional)

Everything works without this step, but it spreads the traffic more evenly when there are only a few
clients.

With several equal routes for one IP, the router hashes some fields of each packet to pick the
route. The same fields always give the same route, which keeps a TCP connection on one worker.

| Policy | Hashes on | Spreads traffic |
| --- | --- | --- |
| `l3` (default) | Source and destination IP | Per client |
| `l4` | Source and destination IP, protocol, source and destination port | Per connection |

With `l3`, everything from one client to an IP takes the same route, so one busy client always loads
one worker. With `l4`, each new connection gets a new source port, so it can land on another worker.

```
/ip settings set ipv4-multipath-hash-policy=l4
```

The setting is global, so it applies to every ECMP route on the router.

With `l4`, keep the LoadBalancer traffic off FastTrack. The default firewall FastTracks established
connections, and FastPath
[caches routes by destination address only](https://manual.mikrotik.com/docs/cli-reference/ip/settings/),
so it can send a connection to another worker than its handshake went to. That worker has never seen
the connection and resets it, so clients randomly get `Connection reset by peer`. Two accept rules
before the FastTrack rule fix it.

```
/ip firewall filter
add chain=forward action=accept connection-state=established,related \
    dst-address=10.100.0.0/20 place-before=[find action=fasttrack-connection] \
    comment="no fasttrack for Forge's LoadBalancer IPs"
add chain=forward action=accept connection-state=established,related \
    src-address=10.100.0.0/20 place-before=[find action=fasttrack-connection] \
    comment="no fasttrack for Forge's LoadBalancer IPs"
```

The rest of the traffic keeps FastTrack. The cost is a bit more CPU for the LoadBalancer traffic,
which is nothing at homelab scale.

## Forge's values

Tell Forge where the nodes are, and that the router at `192.168.30.1` is its BGP peer. The
LoadBalancer subnet, the ASNs and the timers must match the router.

```yaml title="values.yaml"
nodes:
  network: 192.168.30.0/24
  gateway: 192.168.30.1  # (1)!
  vlan: 30

loadBalancers:
  network: 10.100.0.0/20  # (2)!
  announce: bgp
  bgp:
    localASN: 64513
    peers:  # (3)!
      - name: mikrotik
        address: 192.168.30.1
        asn: 64512
    timers:
      holdTimeSeconds: 9
      keepAliveTimeSeconds: 3
```

1.  The router's address on the node network.
2.  The same range as the `talos-in` filter and the FastTrack rules.
3.  The router, with the ASN from its BGP instance.

See [`nodes`](../getting-started/values.md#nodes) and
[`loadBalancers`](../getting-started/values.md#loadbalancers) for the rest of the settings.

## Checking it

Create a cluster with Forge. Once its workers are up, each of them has a session with the router.

```
/routing bgp session print
```

Every cluster's default Gateway has the first usable address of its pool, like `10.100.1.1` for slot 1, so
its route shows up as soon as the Gateway is ready. There is one route per worker, all marked with
`+` for ECMP.

```
/ip route print where dst-address in 10.100.0.0/20
```

```
Flags: D - DYNAMIC; A - ACTIVE; b - BGP; + - ECMP
Columns: DST-ADDRESS, GATEWAY, DISTANCE
     DST-ADDRESS    GATEWAY       DISTANCE
DAb+ 10.100.1.1/32  192.168.30.19        20
DAb+ 10.100.1.1/32  192.168.30.20        20
```

`/routing route print` shows every route the router has heard, also the ones a filter rejected,
while `/ip route print` only shows the ones it uses. A route with an `F` flag in
`/routing route print` was rejected by `talos-in`, so check that the filter's range matches
`loadBalancers.network`.

In Forge, the machines table on a cluster's page shows each worker's BGP sessions, and the cluster
list counts the nodes with established ones.

The **Gateway & Proxy test** on the cluster's page checks the whole way from your browser to a pod.
