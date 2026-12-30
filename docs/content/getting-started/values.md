# Helm values

Everything about Forge is set in the Helm chart's values, one `values.yaml`. This page goes through
it, one top-level block at a time. Get the chart's own values file, with a comment for every value:

```sh
helm show values kerwood/forge > values.yaml
```

Forge reads its settings in three steps:

1. **The defaults first,** then the settings on top. A block only needs the settings that differ,
   like `charts.cilium.version` alone.
2. **Settings that follow from others** are filled in when they are empty. The source node is the
   first allowed node, the gateway the node subnet's first address, the BGP peer the gateway, the DNS
   zone `k8s.<domain>`, and the NetBird proxy domain the `domain`.
3. **Everything is checked.** Forge lists every problem, then stops. An unknown setting, like a
   misspelled one, stops it too.

<!-- Makes the blocks in "On this page" collapsible, see javascripts/forge.js. -->
<div class="forge-toc-collapse" hidden></div>

## `namespace`

The namespace in the management cluster that holds every cluster Forge creates.

```yaml title="values.yaml: default"
namespace: clusters
```


Default: `clusters`

Everything Forge makes for a cluster lives in this namespace, like its Cluster API resources, the Secrets
with its kubeconfig, talosconfig and CAs, its slot claim, and the add-ons shared by all clusters.

The chart gives Forge a Role in this namespace, and no rights anywhere else. Neither the chart nor
Forge creates it, so it must exist before you install Forge:

```sh
kubectl create namespace clusters
```

!!! warning "Pick it once"

    Forge only sees the clusters in this namespace. Changing it later hides the existing clusters
    from Forge, and leaves their slots free for new clusters.

## `proxmox`

Where the clusters' VMs run. That's the Proxmox nodes, the Talos template every VM is cloned from,
and the storage and bridge the VMs use. The Proxmox provider in the management cluster creates the VMs, with
the API token you gave it when you installed Cluster API.

```yaml title="values.yaml: defaults"
proxmox:
  allowedNodes:
    - proxmox
  sourceNode: proxmox
  templateID: 0           # required
  storage: local-zfs
  format: raw
  bridge: vmbr0
  memoryAdjustment: 85
```

### `proxmox.allowedNodes`

Default: `[proxmox]`

The Proxmox nodes the VMs may be placed on, by their names in Proxmox. With a single Proxmox server,
it is that server's name. The Proxmox provider places each VM on the node with the most free memory.

### `proxmox.sourceNode`

Default: the first of `allowedNodes`

The Proxmox node the Talos template lives on. The VMs are cloned from it, onto the node they are
placed on.

### `proxmox.templateID`

**Required.**

The VM ID of the Talos template, which every VM is cloned from. It is the only setting Forge can't
guess. See
[The Talos template](../how-to/management-cluster.md#the-talos-template).

### `proxmox.storage`

Default: `local-zfs`

The Proxmox storage the VM disks go on, like `local-zfs`, `local-lvm` or an NFS share.

### `proxmox.format`

Default: `raw`

The VM disks' format, `raw` for ZFS and LVM, `qcow2` for file storage like NFS or a directory, or
`vmdk`.

### `proxmox.bridge`

Default: `vmbr0`

The Linux bridge on the Proxmox nodes the VMs are attached to. The VLAN tag is
[`nodes.vlan`](#nodesvlan).

### `proxmox.memoryAdjustment`

Default: `85`

How much of a Proxmox node's memory the Proxmox provider may hand out to VMs, in percent. The
provider won't place a VM on a node without room for it under this limit. Above 100 overcommits
memory, and 0 turns the check off.

## `nodes`

The node subnet, the network the VMs are connected to, where the nodes and each cluster's Kubernetes
API get their addresses. Forge cuts it into equal blocks, one per cluster, called slots, so you never
pick addresses for a cluster yourself.

```yaml title="values.yaml: defaults"
nodes:
  network: 192.168.1.0/24
  gateway: 192.168.1.1    # the network's first address
  vlan: 0
  dnsServers:
    - 1.1.1.1
    - 8.8.8.8
  interface: eth0
  slotSize: 28
```

### How the node subnet is cut

With a `/24`, like `192.168.30.0/24`, and the default `/28` slots, the subnet is cut into 16 blocks of
`/28`, 16 addresses each. Block 0 is kept for
your router and other hosts, so 15 clusters fit. In each cluster's block, the first address is the
Kubernetes API's VIP, and the nodes get the rest:

| Slot | Block | API VIP | Nodes |
| --- | --- | --- | --- |
| 0 | `192.168.30.0/28` | | your router and other hosts |
| 1 | `192.168.30.16/28` | `.17` | `.18` to `.30` |
| 2 | `192.168.30.32/28` | `.33` | `.34` to `.46` |
| ... | | | |
| 15 | `192.168.30.240/28` | `.241` | `.242` to `.254` |

The number of blocks also sets how the [LoadBalancer subnet](#loadbalancers) is cut, since
slot *n* gets the *n*th pool of it. See [Plan the networks and slots](../how-to/networking.md).

!!! note "Keep DHCP out of the slots"

    Forge hands out the addresses itself, so they must be free. Keep your router's DHCP range in
    slot 0, or outside the node subnet.

### `nodes.network`

Default: `192.168.1.0/24`

The node subnet, like `192.168.30.0/24`. The management cluster must be able to reach it, to talk to
the clusters' Kubernetes API.

### `nodes.gateway`

Default: the network's first address, like `192.168.1.1`

The node subnet's gateway, your router. It must be in slot 0, since the other slots are for clusters.
With BGP, the nodes also peer with it by default, see
[`loadBalancers.bgp.peers`](#loadbalancersbgppeers).

### `nodes.vlan`

Default: `0`, untagged

The VLAN tag of the node subnet, set on the VMs' network card on
[`proxmox.bridge`](#proxmoxbridge).

### `nodes.dnsServers`

Default: `[1.1.1.1, 8.8.8.8]`

The DNS servers the nodes use, and so the pods in the clusters. To resolve the clusters' names from
inside the clusters, use a DNS server that forwards the [DNS zone](#dns) to Forge.

### `nodes.interface`

Default: `eth0`

The nodes' network interface in Talos. The Kubernetes API's VIP and L2 announcements run on it.
Proxmox VMs get `eth0`, so it rarely needs changing.

### `nodes.slotSize`

Default: `28`

The size of each slot's block, as a prefix length, from 22 to 29. It trades the number of clusters
for their size:

| Node subnet | Slot size | Clusters | Nodes per cluster |
| --- | --- | --- | --- |
| `/24` | `/28` | 15 | 11 |
| `/24` | `/27` | 7 | 27 |
| `/23` | `/28` | 31 | 11 |

A `/28` has 13 node addresses, of which 2 are kept free for rolling updates, so clusters of up to 11
nodes, control plane included.

Existing clusters keep their addresses when it changes. A new cluster skips any slot that overlaps an
existing cluster, until that cluster is deleted.

## `loadBalancers`

The LoadBalancer subnet, for the Services you expose from the clusters, like each cluster's default
Gateway, and how the rest of your network learns where those IPs are.

```yaml title="values.yaml: defaults"
loadBalancers:
  network: 10.100.0.0/20
  announce: bgp
  bgp:
    localASN: 64513
    peers: []             # the gateway, in ASN 64512
    timers:
      connectRetryTimeSeconds: 5
      holdTimeSeconds: 9
      keepAliveTimeSeconds: 3
```

### How the LoadBalancer subnet is cut

The LoadBalancer subnet is cut into as many pools as the [node subnet](#nodes) has slots, and each
cluster gets the pool with its slot's number. With the defaults, 16 slots cut the `/20` into 16
`/24` pools. Slot 1 gets `10.100.1.0/24`, slot 2 `10.100.2.0/24`, and so on.

The first address of a pool is the cluster's default Gateway, like `10.100.1.1`. Other LoadBalancer
Services in the cluster get the rest of the pool.

### `loadBalancers.network`

Default: `10.100.0.0/20`

The LoadBalancer subnet. Each pool must be a `/29` or larger, so a small subnet needs fewer, bigger
slots. It must not overlap the node subnet.

With BGP it can be any private range, since the router learns the routes to it. With L2 it must be
part of the network the nodes share with your router, next to the node subnet.

### `loadBalancers.announce`

Default: `bgp`

How the LoadBalancer IPs are made reachable, for every cluster:

`bgp` (recommended)
:   The workers announce the IPs to your router over BGP, with the settings below. Every worker
    announces them, so the router spreads the traffic over all of them, and drops a worker that goes
    away within seconds. See [Set up BGP on a MikroTik](../how-to/mikrotik-bgp.md).

`l2`
:   A node answers ARP for each IP, like a VIP, so no BGP router is needed. An IP lives on one node
    at a time, and moves when that node goes away.

!!! warning "Pick it before creating clusters"

    A cluster's pool only works the way it was made for. Forge won't start while clusters exist that
    were created with the other mode. Delete them, or set the mode back.

### BGP

Only used with `announce: bgp`. The router must accept BGP connections from every address in the
node subnet, in the nodes' ASN, and should only accept `/32` routes in the LoadBalancer subnet. See
[Set up BGP on a MikroTik](../how-to/mikrotik-bgp.md) for a router setup.

#### `loadBalancers.bgp.localASN`

Default: `64513`

The nodes' ASN, the same for every node in every cluster. Private ASNs are `64512` to `65534`.

#### `loadBalancers.bgp.peers`

Default: the [gateway](#nodesgateway), in ASN `64512`

The routers the nodes peer with, with unique names and addresses:

```yaml title="values.yaml"
loadBalancers:
  bgp:
    peers:
      - name: router
        address: 192.168.30.1
        asn: 64512
```

#### `loadBalancers.bgp.timers`

Default: `5`, `9` and `3` seconds

How fast a dead node's routes are withdrawn. The nodes send a keepalive every
`keepAliveTimeSeconds`, and the router drops a node after `holdTimeSeconds` without one.
`connectRetryTimeSeconds` is how long a node waits before connecting again.

```yaml title="values.yaml"
loadBalancers:
  bgp:
    timers:
      connectRetryTimeSeconds: 5
      holdTimeSeconds: 9
      keepAliveTimeSeconds: 3
```

## `talos`

The Talos Linux the nodes run, with its version, the image the nodes install it from, and the disk
it installs to.

```yaml title="values.yaml: defaults"
talos:
  version: v1.14.7
  installerImage: factory.talos.dev/nocloud-installer
  schematic: ce4c980550dd2ab1b17bbf2b08801c7eb59418eafe8f279833297925d67c7515
  installDisk: /dev/sda
  ccmManifest: ""         # the newest for the Talos minor version
```

The VMs boot from the [Talos template](#proxmoxtemplateid), then install Talos from the
installer image to their disk on first boot. So the template only has to boot into Talos, since
the version and extensions come from these settings.

### `talos.version`

Default: the version this Forge release ships with, `v1.14.7`

The Talos version new clusters install. It also sets which Kubernetes versions are offered, and the
cloud controller manager's release. Existing clusters keep the version they were created with.

### `talos.schematic`

Default: `ce4c98...7515`, with only `qemu-guest-agent`

The [Image Factory](https://factory.talos.dev) schematic ID, which sets the system extensions in the
installer. The default has only `qemu-guest-agent`, which Proxmox needs to see a VM's addresses. Make
your own on the Image Factory to add extensions, and keep `qemu-guest-agent`.

### `talos.installerImage`

Default: `factory.talos.dev/nocloud-installer`

The image the nodes install Talos from, without the schematic and the tag, which Forge adds:

```
<installerImage>/<schematic>:<version>
factory.talos.dev/nocloud-installer/ce4c98...7515:v1.14.7
```

Point it at a mirror of the Image Factory, or at an image of your own, with `schematic: ""`:

```yaml title="values.yaml"
talos:
  installerImage: registry.example.org/siderolabs/installer
  schematic: ""   # (1)!
```

1.  The installer is then `registry.example.org/siderolabs/installer:v1.14.7`.

### `talos.installDisk`

Default: `/dev/sda`

The disk Talos installs to, on every node. `/dev/sda` is the first SCSI disk, which is what Proxmox
VMs get by default.

### `talos.ccmManifest`

Default: the newest release for the Talos minor version

The URL of the [Talos cloud controller manager](https://github.com/siderolabs/talos-cloud-controller-manager)
manifest, which every cluster installs. Left empty, Forge finds the newest release for the Talos
minor version when it starts, so it follows `talos.version`. Forge won't start if there is no release
for it yet. Set it to pin a release:

```yaml title="values.yaml"
talos:
  ccmManifest: https://raw.githubusercontent.com/siderolabs/talos-cloud-controller-manager/v1.14.0/docs/deploy/cloud-controller-manager.yml
```

## `kubernetes`

The Kubernetes versions the create form offers, and the one it picks. By default, Forge looks them
up itself, so new versions show up without changing anything.

```yaml title="values.yaml: defaults"
kubernetes:
  minors: 3
  default: ""             # the newest offered
  versions: []            # looked up
```

Forge reads which versions Talos supports from Talos' kubelet images (`ghcr.io/siderolabs/kubelet`),
when it starts and every hour. A new version shows up as an option in the create form, and as an
upgrade for existing clusters.

### `kubernetes.minors`

Default: `3`

How many Kubernetes minor versions are offered. They're the newest ones the [Talos version](#talos)
supports, each at its newest patch. With `3`, that could be `v1.36.7`, `v1.35.11` and `v1.34.14`.

### `kubernetes.default`

Default: the newest offered

The version the create form picks, either a minor version at its newest patch, like `v1.36`, or an exact
version, like `v1.36.7`. A minor version keeps the form on the newest patch as new ones come out.

### `kubernetes.versions`

Default: none, looked up

A fixed list of versions, instead of looking them up. Use it when the management cluster can't reach
`ghcr.io`, or to hold the versions back:

```yaml title="values.yaml"
kubernetes:
  versions:
    - v1.36.7
    - v1.35.11
```

They must be versions the Talos version supports, and should be ones the Cilium in
[Cilium](addons.md#cilium) supports too, see Cilium's Kubernetes compatibility table.

## `controlPlane`

The size of the control plane nodes' VMs, the same in every cluster. The create form doesn't ask for
it, since a control plane node only runs Kubernetes itself.

```yaml title="values.yaml: defaults"
controlPlane:
  cores: 2
  memoryMiB: 4096
  diskGB: 10
```

### `controlPlane.cores`

Default: `2`

The number of CPU cores, at least 1.

### `controlPlane.memoryMiB`

Default: `4096`

The memory, in MiB, at least `2048`, Talos' minimum for a control plane node. 4 GB is what Talos
recommends. With less, the node runs out of memory while a new cluster comes up, since everything is
scheduled on it until the workers are ready.

### `controlPlane.diskGB`

Default: `10`

The disk size, in GB, at least `10`, Talos' minimum.

A cluster has one control plane node, or three when it is highly available.

## `workers`

The worker nodes, sized in the create form for each cluster. These settings give the size the form
starts with, and the largest worker it allows.

How many workers a cluster can have is set by its slot, not here. Its nodes, control plane included,
must fit in the slot. See [`nodes.slotSize`](#nodesslotsize). With the default `/28` slots, that is
10 workers with one control plane node, or 8 with a highly available control plane.

```yaml title="values.yaml: defaults"
workers:
  default:
    cores: 2
    memoryMiB: 4096
    diskGB: 10
  maxCores: 16
  maxMemoryMiB: 65536
  maxDiskGB: 500
```

### `workers.default`

Default: 2 cores, 4096 MiB, 10 GB

The size of a worker the create form starts with, in `cores`, `memoryMiB` and `diskGB`. Each must be
within the limits below. The memory must be whole GB, a multiple of 1024, since the form takes GB.
The disk is also the smallest the form allows.

### `workers.maxCores`, `workers.maxMemoryMiB`, `workers.maxDiskGB`

Default: `16` cores, `65536` MiB, `500` GB

The largest worker the form allows. Talos' minimums apply here too, with at least 1 core, `1024` MiB, in
whole GB, and `10` GB of disk.

## `domain`

The main domain the clusters' names are under, like `example.org`. Most of the names follow from it,
so it is often the only name setting you need.

```yaml title="values.yaml: default"
domain: example.org
```


Default: none, the chart's values have the example `example.org`

Two settings follow from the domain, when they are empty:

| Setting | Becomes | Example |
| --- | --- | --- |
| [`dns.zone`](#dnszone) | `k8s.<domain>` | `k8s.example.org` |
| [`netbird.proxyDomain`](#netbirdproxydomain) | `<domain>` | `example.org` |

Each cluster's default Gateway then gets the names `*.<cluster-name>.k8s.example.org`, and a
certificate for them with [`acme`](#acme).

!!! warning "Set the zone with the domain"

    The chart's values write out `dns.zone: k8s.example.org` as an example, and the zone only follows
    the domain when it is empty. Change both, or set `dns.zone: ""`. Otherwise every cluster's
    Gateway moves to `k8s.example.org` when Forge starts.

Set both `domain` and `dns.zone` to `""` to run without names. The Gateways then get no hostname, the
clusters are reached by IP, and Forge's DNS server is off. New clusters get no OIDC issuer URL, and
the OIDC discovery add-on is removed from every cluster. Leave `acme.dns01` empty too, since there are no
names to get a certificate for, and Forge won't start with it set.

## `dns`

The DNS zone the clusters' names are under, and Forge's own DNS server, which answers for it.

```yaml title="values.yaml: defaults"
dns:
  zone: k8s.example.org   # k8s.<domain>
  server: true
```

Every name in a cluster's part of the zone, `<anything>.<cluster-name>.<zone>` like
`whoami.bender.k8s.example.org`, resolves to that cluster's default Gateway. Forge knows each Gateway's
IP, so it answers for the zone itself. New clusters resolve as soon as they are created, and deleted
ones stop resolving, with nothing to update. See [Set up DNS](../how-to/dns.md) for
how to forward the zone to Forge.

### `dns.zone`

Default: `k8s.<domain>`

The DNS zone, like `k8s.example.org`. With a zone, new clusters also get the service account issuer
`https://oidc.<cluster-name>.<zone>`, for workload identity federation, see
[Set up workload identity federation](../how-to/workload-identity.md).

### `dns.server`

Default: `true`

Whether Forge answers DNS for the zone. The chart then makes the Service `forge-dns`, see
[`dnsService`](#dnsservice), and your DNS server forwards the zone to it.

Set it to `false` to make the records in your own DNS instead, with a wildcard
`*.<cluster-name>.<zone>` per cluster, to the Gateway IP its page shows. The Gateways keep their names and certificates.

## `acme`

The certificates for the clusters' default Gateways. With a DNS-01 solver, each cluster's
cert-manager gets a wildcard certificate for `*.<cluster-name>.<zone>` from Let's Encrypt, and the
Gateway serves HTTPS, redirecting HTTP to it. Without one, the Gateways serve HTTP only.

```yaml title="values.yaml: defaults"
acme:
  server: https://acme-v02.api.letsencrypt.org/directory
  email: ""
  credentials: {}
  existingSecret: ""
  dns01: {}
```

With DNS-01, cert-manager proves to Let's Encrypt that you own the domain by creating a TXT record
through your DNS provider's API. Nothing has to be reachable from the internet, which suits clusters
on a private network.

### `acme.server`

Default: `https://acme-v02.api.letsencrypt.org/directory`

The ACME server. Let's Encrypt's staging server, for trying things out without hitting its rate
limits, is `https://acme-staging-v02.api.letsencrypt.org/directory`.

### `acme.email`

Default: none

An email for the ACME account. Optional.

### `acme.credentials`

Default: none

The secrets the [DNS-01 solver](#acmedns01) needs, like a Cloudflare API token. The chart puts them
in a Secret. You pick their names, like `API_TOKEN`. cert-manager fixes the solver's fields, like
`apiTokenSecretRef`, but not the key they point at. Each credential becomes a key in the clusters'
Secret `acme-dns01`, lowercased with dashes, and the solver's secret references below must use those
keys:

| Credential | Key in `acme-dns01` |
| --- | --- |
| `API_TOKEN` | `api-token` |
| `SECRET_ACCESS_KEY` | `secret-access-key` |

Forge refuses a solver that refers to a key it has no credential for.

### `acme.existingSecret`

Default: none

The name of a Secret you made in Forge's namespace, instead of `credentials`, with the same keys:

```sh
kubectl -n forge create secret generic forge-acme-dns01 --from-literal=API_TOKEN=<token>
```

```yaml title="values.yaml"
acme:
  existingSecret: forge-acme-dns01
```

Set `credentials` or `existingSecret`, not both. Forge doesn't see changes to the Secret until it
restarts.

### `acme.dns01`

Default: none, HTTP only

The DNS-01 solver, written as cert-manager's Issuer takes it, for any DNS provider
[cert-manager supports](https://cert-manager.io/docs/configuration/acme/dns01/).

!!! info "Why the secret shows up twice"

    The examples below name the secret twice, in `dns01` and in `credentials`, but it isn't
    repeated. Each part has its own job.

    - **`credentials`, or `existingSecret`, holds the secret itself,** like the Cloudflare token. It
      stays in the management cluster, and Forge copies it into every cluster as the Secret
      `acme-dns01`, with each credential as a key, lowercased with dashes, so `API_TOKEN`
      becomes `api-token`.
    - **`dns01` only says where to find it.** It is the solver cert-manager runs in each cluster,
      and it doesn't hold the token, only a reference to the Secret `acme-dns01` and its key
      `api-token`.

    So the reference in `dns01` must use the Secret name `acme-dns01`, and a key name that matches
    one of the credentials.

=== "Cloudflare"

    A Cloudflare API token that may edit DNS in the domain's zone.

    === "Secrets in the values"

        ```yaml title="values.yaml"
        acme:
          credentials:
            API_TOKEN: <token>
          dns01:
            cloudflare:
              apiTokenSecretRef:
                name: acme-dns01
                key: api-token
        ```

    === "Secrets you make"

        ```sh
        kubectl -n forge create secret generic forge-acme-dns01 \
          --from-literal=API_TOKEN=<token>
        ```

        ```yaml title="values.yaml"
        acme:
          existingSecret: forge-acme-dns01
          dns01:
            cloudflare:
              apiTokenSecretRef:
                name: acme-dns01
                key: api-token
        ```

=== "Route53"

    An AWS access key that may change records in the domain's hosted zone.

    === "Secrets in the values"

        ```yaml title="values.yaml"
        acme:
          credentials:
            ACCESS_KEY_ID: <access key ID>
            SECRET_ACCESS_KEY: <secret access key>
          dns01:
            route53:
              region: eu-west-1
              accessKeyIDSecretRef:
                name: acme-dns01
                key: access-key-id
              secretAccessKeySecretRef:
                name: acme-dns01
                key: secret-access-key
        ```

    === "Secrets you make"

        ```sh
        kubectl -n forge create secret generic forge-acme-dns01 \
          --from-literal=ACCESS_KEY_ID=<access key ID> \
          --from-literal=SECRET_ACCESS_KEY=<secret access key>
        ```

        ```yaml title="values.yaml"
        acme:
          existingSecret: forge-acme-dns01
          dns01:
            route53:
              region: eu-west-1
              accessKeyIDSecretRef:
                name: acme-dns01
                key: access-key-id
              secretAccessKeySecretRef:
                name: acme-dns01
                key: secret-access-key
        ```

## `netbird`

The [NetBird](https://netbird.io) proxy operator, installed in every cluster. It publishes Services
through NetBird's reverse proxy, with NetBird's login in front and no ports opened, and makes OIDC
discovery public. See [Set up workload identity federation](../how-to/workload-identity.md).

```yaml title="values.yaml: defaults"
netbird:
  enabled: false
  apiKey: ""
  existingSecret: ""
  managementURL: ""       # NetBird Cloud
  proxyDomain: ""         # the domain
  oidcDiscovery: {}       # anyone may connect
```

Forge doesn't set NetBird up. It needs a working NetBird setup with its reverse proxy, and a NetBird
peer with routes to the LoadBalancer subnet, see [Requirements](requirements.md#a-netbird-setup-optional).

### `netbird.enabled`

Default: `false`

Installs the NetBird proxy operator in every cluster. It needs a NetBird service user's token, in
`apiKey` or `existingSecret`.

Turning it off uninstalls the operator, once no cluster publishes anything through it. When a cluster
is deleted, Forge removes its services from the reverse proxy, which the operator can't do once the
cluster is gone.

### `netbird.apiKey`

Default: none

A NetBird service user's token. Forge copies it into each cluster for the operator.

### `netbird.existingSecret`

Default: none

The name of a Secret you made in Forge's namespace, instead of `apiKey`, with the token in the key
`api-key`:

```sh
kubectl -n forge create secret generic forge-netbird --from-literal=api-key=<token>
```

```yaml title="values.yaml"
netbird:
  enabled: true
  existingSecret: forge-netbird
```

Set `apiKey` or `existingSecret`, not both. Forge doesn't see changes to the Secret until it
restarts.

### `netbird.managementURL`

Default: NetBird Cloud

The NetBird management URL, like `https://netbird.example.org`, for a self-hosted NetBird.

### `netbird.proxyDomain`

Default: the [`domain`](#domain)

The domain the NetBird reverse proxy publishes services under, like `example.org`. For public OIDC
discovery, it must cover the DNS zone, like the zone `k8s.example.org` under the proxy domain
`example.org`.

### `netbird.oidcDiscovery`

Default: anyone may connect

Who may reach the public OIDC discovery endpoints on the reverse proxy. Cloud providers fetch the
keys from their own networks, often in another country than yours, so allow what they fetch from.

```yaml title="values.yaml"
netbird:
  oidcDiscovery:
    crowdsec: enforce
    rules:
      - action: allow
        country: DK
      - action: block
        cidr: 198.51.100.0/24
```

`crowdsec`
:   CrowdSec's IP reputation, `off`, `observe` or `enforce`. Empty is off. It needs a proxy domain
    with CrowdSec.

`rules`
:   Rules that allow or block a `country` (an ISO code like `DK`), an `ip` address or a `cidr` block.
    Once there is an allow rule for countries, or for addresses, only what the allow rules of that
    kind cover may connect. No rules allow everyone.

## `charts`

The Helm charts of the add-ons Forge installs in the clusters. See
[Addons](addons.md) for what each one does.

Forge manages the add-ons. Each Forge release ships with the versions it was made with, and every
cluster follows them, so upgrading Forge upgrades the add-ons. That's why the block is commented out
in the chart's values. Leave it out to follow Forge.

```yaml title="values.yaml: defaults in this release"
charts:
  cilium:
    repo: https://kerwood.github.io/helm-charts
    name: capi-cilium
    version: 1.1.1
  certManager:
    repo: https://charts.jetstack.io
    name: cert-manager
    version: v1.21.3
  gateway:
    repo: https://kerwood.github.io/helm-charts
    name: capi-gateway
    version: 1.1.0
  oidcDiscovery:
    repo: https://kerwood.github.io/helm-charts
    name: capi-oidc-discovery
    version: 1.1.0
  netbirdProxyOperator:
    repo: https://kerwood.github.io/helm-charts
    name: netbird-proxy-operator
    version: 0.1.2
```

### Pin or upgrade one

Set only what differs, and the rest keeps Forge's. A version alone works:

```yaml title="values.yaml"
charts:
  cilium:
    version: 1.1.2
```

The new version reaches every cluster when Forge restarts. Forge first checks that the version is in
the chart's repository. One that isn't is skipped, and the add-on stays as it is.

## `service`

The Service in front of the web console, `forge`.

```yaml title="values.yaml: defaults"
service:
  type: ClusterIP
  port: 80
```

### `service.type`

Default: `ClusterIP`

The Service's type. Keep `ClusterIP`, and reach the console through an [Ingress](#ingress) or an
[HTTPRoute](#httproute), which can put TLS and a login in front of it. A `NodePort` or
`LoadBalancer` exposes the console without either.

### `service.port`

Default: `80`

The Service's port. The Ingress and HTTPRoute point at it.

## `dnsService`

The Service for Forge's DNS server, `forge-dns`, which your DNS server forwards the
[DNS zone](#dns) to. It is only made when Forge answers DNS, with a zone and `dns.server` on.

```yaml title="values.yaml: defaults"
dnsService:
  type: NodePort
  port: 53
  nodePort: 30053
  loadBalancerIP: ""
  annotations: {}
```

### `dnsService.type`

Default: `NodePort`

`NodePort`
:   Forge's DNS server is on port `nodePort` of every node in the management cluster, like
    `192.168.30.5:30053`. Your DNS server must be able to forward to another port than 53.

`LoadBalancer`
:   Forge's DNS server gets an IP of its own, on port `port`, if the management cluster can hand out
    LoadBalancer IPs.

### `dnsService.port`

Default: `53`

The Service's port, and so the port on its LoadBalancer IP.

### `dnsService.nodePort`

Default: `30053`

The node port, with type `NodePort`. Empty picks a free one, but a fixed one keeps the address your
DNS server forwards to.

### `dnsService.loadBalancerIP`

Default: none

The IP to ask for, with type `LoadBalancer`, so it stays the same when the Service is made again.

```yaml title="values.yaml"
dnsService:
  type: LoadBalancer
  loadBalancerIP: 192.168.30.10
```

### `dnsService.annotations`

Default: none

Annotations on the Service, like the ones a LoadBalancer implementation reads.

## `ingress`

An Ingress for the console, through an Ingress controller in the management cluster.

```yaml title="values.yaml: defaults"
ingress:
  enabled: false
  className: ""
  annotations: {}
  host: forge.example.org
  tlsSecret: ""
```

```yaml title="values.yaml: with Contour and cert-manager"
ingress:
  enabled: true
  className: contour
  host: forge.example.org
  tlsSecret: forge-tls
  annotations:
    cert-manager.io/cluster-issuer: letsencrypt
    projectcontour.io/response-timeout: infinity
```

!!! warning "No buffering, no timeouts"

    The console updates live, over a stream that stays open. A proxy in front of Forge must not
    buffer responses, or end them after a timeout, or the live updates stall. Contour's Envoy ends
    every response after 15 seconds by default. Turn it off with the annotation
    `projectcontour.io/response-timeout: infinity`.

### `ingress.enabled`

Default: `false`

Makes the Ingress.

### `ingress.className`

Default: the cluster's default Ingress class

The Ingress class, like `contour`, `traefik` or `nginx`.

### `ingress.annotations`

Default: none

Annotations on the Ingress, like cert-manager's issuer, or settings for the Ingress controller.

### `ingress.host`

Default: `forge.example.org`

The console's hostname.

### `ingress.tlsSecret`

Default: none, HTTP only

The Secret with the console's TLS certificate. With cert-manager's `cert-manager.io/cluster-issuer`
annotation, cert-manager makes it.

## `httpRoute`

A Gateway API HTTPRoute for the console, instead of an [Ingress](#ingress), through a Gateway in
the management cluster.

```yaml title="values.yaml: defaults"
httpRoute:
  enabled: false
  annotations: {}
  hostnames:
    - forge.example.org
  parentRefs: []
```

```yaml title="values.yaml: example"
httpRoute:
  enabled: true
  hostnames:
    - forge.example.org
  parentRefs:
    - name: gateway
      namespace: gateway
```

As with an Ingress, the Gateway must not buffer responses, or end them after a timeout, or the live
updates stall.

### `httpRoute.enabled`

Default: `false`

Makes the HTTPRoute.

### `httpRoute.annotations`

Default: none

Annotations on the HTTPRoute.

### `httpRoute.hostnames`

Default: `[forge.example.org]`

The console's hostnames.

### `httpRoute.parentRefs`

**Required** with `enabled`.

The Gateways the route attaches to, by `name` and `namespace`. TLS is set up on the Gateway's
listener.

## Image and pod

How the chart runs Forge's pod, with its image, resources and scheduling.

```yaml title="values.yaml: defaults"
image:
  repository: ghcr.io/kerwood/forge
  tag: ""                 # the chart's appVersion
  pullPolicy: IfNotPresent

imagePullSecrets: []

resources:
  requests:
    cpu: 10m
    memory: 64Mi
  limits:
    memory: 256Mi

podAnnotations: {}
podLabels: {}
nodeSelector: {}
tolerations: []
affinity: {}
```

Forge runs as one replica, and is replaced, not rolled, on upgrades, so two never run at once. It
runs as a non-root user with a read-only root filesystem.

### `image`

Default: `ghcr.io/kerwood/forge`, at the chart's appVersion

The image's `repository`, `tag` and `pullPolicy`. Leave `tag` empty to run the version the chart was
released with.

### `imagePullSecrets`

Default: none

Secrets for pulling the image from a private registry, like a mirror:

```yaml title="values.yaml"
imagePullSecrets:
  - name: registry-credentials
```

### `resources`

Default: 10m CPU and 64Mi requested, 256Mi limit

The pod's resource requests and limits.

### `podAnnotations`, `podLabels`

Default: none

Extra annotations and labels on the pod.

### `nodeSelector`, `tolerations`, `affinity`

Default: none

Where the pod is scheduled, as in any pod spec.
