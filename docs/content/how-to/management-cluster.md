---
description: "Set up a Cluster API management cluster on a single Talos node, with a Proxmox API token and a Talos template."
---

# Set up a management cluster

Forge runs in a Cluster API management cluster, and needs a Proxmox API token and a Talos VM
template to clone. This page sets up all three, with a single Talos node as the management cluster.
Forge creates the clusters themselves, so nothing here creates one by hand.

If you already have a management cluster, skip to [A Proxmox user for Cluster API](#a-proxmox-user-for-cluster-api).

## What you end up with

The management cluster runs Cluster API with these providers, and later Forge.

- **The core,** [cluster-api](https://github.com/kubernetes-sigs/cluster-api), with the `Cluster`,
  `Machine` and `MachineDeployment` resources.
- **The Talos bootstrap provider,**
  [cluster-api-bootstrap-provider-talos](https://github.com/siderolabs/cluster-api-bootstrap-provider-talos),
  which generates each node's Talos machine config.
- **The Talos control plane provider,**
  [cluster-api-control-plane-provider-talos](https://github.com/siderolabs/cluster-api-control-plane-provider-talos),
  which creates the control plane nodes and bootstraps etcd.
- **The Proxmox provider,** [cluster-api-provider-proxmox](https://github.com/ionos-cloud/cluster-api-provider-proxmox),
  which clones the VMs in Proxmox.
- **The IPAM provider,**
  [cluster-api-ipam-provider-in-cluster](https://github.com/kubernetes-sigs/cluster-api-ipam-provider-in-cluster),
  which hands out the nodes' addresses.
- **The Helm add-on provider,**
  [cluster-api-addon-provider-helm](https://github.com/kubernetes-sigs/cluster-api-addon-provider-helm),
  which installs Forge's [add-ons](../getting-started/addons.md) in every cluster.

## Before you start

You need three tools on your workstation.

- **`talosctl`** creates the management cluster. Install it from the
  [Talos docs](https://docs.siderolabs.com/omni/getting-started/how-to-install-talosctl).
- **`kubectl`** talks to the management cluster. Install it from the
  [Kubernetes docs](https://kubernetes.io/docs/tasks/tools/#kubectl).
- **`clusterctl`** installs Cluster API and the providers. Install it from the
  [Cluster API quick start](https://cluster-api.sigs.k8s.io/user/quick-start#install-clusterctl).

You also need a root shell on the Proxmox host, to create the API user and its role.

The examples put the nodes on VLAN 30, `192.168.30.0/24`, with the router at `192.168.30.1`, and the
Proxmox host on your client network, `192.168.1.0/24`. Replace the addresses with your own.

| What | Address |
| --- | --- |
| Proxmox API | `https://192.168.1.2:8006` |
| Management cluster | `192.168.30.5` |

Keep the management cluster in the first `/28` of the node subnet, `192.168.30.0` to
`192.168.30.15`. Forge never gives that block to a cluster, see [Plan the networks and slots](networking.md).

## The Talos image

The management cluster and the template boot from the same Talos ISO, built by the
[Image Factory](https://factory.talos.dev) with the `siderolabs/qemu-guest-agent` extension and the
**nocloud** platform. The Proxmox provider uses the guest agent to check that a VM is running. The
schematic and version below are Forge's defaults, see [`talos`](../getting-started/values.md#talos).

```sh
SCHEMATIC=ce4c980550dd2ab1b17bbf2b08801c7eb59418eafe8f279833297925d67c7515
TALOS=v1.14.7

curl -Lo talos-$TALOS-nocloud-amd64.iso \
  https://factory.talos.dev/image/$SCHEMATIC/$TALOS/nocloud-amd64.iso
```

Upload the ISO to the ISO storage in Proxmox.

## The management cluster

Create a VM with 2 vCPU, 4 GB of memory and a 10 GB disk, on the node network with VLAN tag `30`,
the **QEMU Guest Agent** enabled and **Ballooning Device** unticked. Boot it from the ISO, and wait for Talos' maintenance mode.

The cluster has a single node, and Talos keeps normal workloads off control plane nodes with a
taint. Cluster API and Forge would have nowhere to run, so make a patch,
`controlplane-patch.yaml`, that removes the taint.

```yaml title="controlplane-patch.yaml"
apiVersion: v1alpha1
kind: KubeNodeConfig
taints:
  node-role.kubernetes.io/control-plane:
    $patch: delete
```

The node needs a fixed address. The simplest way is a static lease on your DHCP server, reserving
`192.168.30.5` for the VM's MAC address.

??? info "A static address in the Talos config instead"

    In maintenance mode, the node has an address from DHCP. The VM's **Summary** page in Proxmox
    shows it, since the guest agent is in the ISO. Find the network interface's name with it.

    ```sh
    talosctl get links --insecure -n <dhcp-ip>
    ```

    Then add a `LinkConfig` and a `ResolverConfig` to `controlplane-patch.yaml`, with your
    interface's name instead of `eth0`.

    ```yaml title="controlplane-patch.yaml"
    ---
    apiVersion: v1alpha1
    kind: LinkConfig
    name: eth0
    up: true
    addresses:
      - address: 192.168.30.5/24
    routes:
      - gateway: 192.168.30.1
    ---
    apiVersion: v1alpha1
    kind: ResolverConfig
    nameservers:
      - address: 192.168.30.1
    ```

    Apply the config below to the DHCP address instead of `192.168.30.5`. After the reboot, the node
    answers on `192.168.30.5`.

Generate the secrets, and keep `secrets.yaml` somewhere safe.

```sh
talosctl gen secrets -o secrets.yaml
```

Generate the config, with the installer image and the patch. Rename the client config to tell it
apart from the clusters' talosconfigs later.

```sh
SCHEMATIC=ce4c980550dd2ab1b17bbf2b08801c7eb59418eafe8f279833297925d67c7515
TALOS=v1.14.7

talosctl gen config management https://192.168.30.5:6443 \
  --with-secrets secrets.yaml \
  --install-image factory.talos.dev/nocloud-installer/$SCHEMATIC:$TALOS \
  --config-patch-control-plane @controlplane-patch.yaml

mv talosconfig management.talosconfig
```

Apply the config. Talos installs itself to the disk and reboots.

```sh
talosctl apply-config --insecure -n 192.168.30.5 -f controlplane.yaml
```

When the node is back, bootstrap etcd and wait for the cluster to become healthy.

```sh
export TALOSCONFIG=./management.talosconfig
talosctl config endpoint 192.168.30.5
talosctl config node 192.168.30.5
talosctl bootstrap
talosctl health
```

Fetch the kubeconfig, and check the node.

```sh
talosctl kubeconfig ./management.kubeconfig
export KUBECONFIG=./management.kubeconfig
kubectl get nodes
```

The management cluster doesn't need a VIP. If it goes down, the clusters keep running, and only
Cluster API and Forge can't change them until it is back.

## A Proxmox user for Cluster API

The Proxmox provider talks to the Proxmox API with an API token, which belongs to a user. Run the
commands in this section on the Proxmox host.

```sh
pveum user add capi@pve
```

Give the user a role with only the privileges the Proxmox provider uses. The predefined roles, like
`PVEVMAdmin`, give it a lot more, like console, snapshot and backup access on every VM.

```sh
pveum role add CAPI --privs "\
  VM.Audit VM.Clone VM.Allocate VM.PowerMgmt \
  VM.Config.CPU VM.Config.Memory VM.Config.Disk \
  VM.Config.Network VM.Config.Options VM.Config.CDROM \
  VM.GuestAgent.Audit \
  Datastore.Audit Datastore.AllocateSpace Datastore.AllocateTemplate Datastore.Allocate \
  Sys.Audit SDN.Use"
```

??? info "What each privilege is for"

    | Privilege | Needed for |
    | --- | --- |
    | `VM.*` | Cloning the template, creating and deleting the VM, setting CPU, memory, disk, network and tags, attaching the ISO, powering on and pinging the guest agent |
    | `Datastore.Audit` | Listing storages, to find the template disk and the ISO storage |
    | `Datastore.AllocateSpace` | Allocating the clone's disk |
    | `Datastore.AllocateTemplate` | Uploading the ISO with the machine config |
    | `Datastore.Allocate` | Deleting that ISO again when the VM is deleted |
    | `Sys.Audit` | Reading the node status, to decide where to place the VM |
    | `SDN.Use` | Attaching the network device to the bridge and VLAN |

Grant the role on `/`, so it covers every VM, storage and bridge, and create the token.

```sh
pveum acl modify / --users capi@pve --roles CAPI
pveum user token add capi@pve capmox --privsep 0
```

The token's secret is only shown once, so copy it now.

`--privsep 0` gives the token exactly the user's permissions. With the default `--privsep 1`, the
token only gets what is granted to both the user and the token itself, and a new token has no grants
of its own, so it could do nothing.

Check what the token ends up with.

```sh
pveum user token list capi@pve  # privsep should be 0
pveum user permissions 'capi@pve!capmox' --path /
```

## The Talos template

Forge clones every VM from a template. Create a VM with these settings, but don't start it.

- **The Talos ISO** in the CD-ROM drive.
- **QEMU Guest Agent** enabled.
- **Ballooning Device** unticked under **Memory**, with **Advanced** ticked to see it.
- **CPU type** left at `x86-64-v2-AES`.
- **A 10 GB disk** on VirtIO SCSI.

CPU, memory and disk are set on each clone, so the template needn't match the nodes. Mind the disk,
though. The Proxmox provider grows the clone's disk to the size Forge asks for, and Proxmox can't
shrink a disk. With the default 32 GB disk, a 10 GB node gets stuck with
`resize: shrinking disks is not supported`. Forge's smallest disk is 10 GB, so a 10 GB template
disk always works.

Right-click the VM, choose **Convert to template**, and note its VM ID. It is Forge's
[`proxmox.templateID`](../getting-started/values.md#proxmoxtemplateid).

!!! tip "One template per Talos version"

    A template can't be changed once it is converted, and its Talos version is the one on its ISO.
    Keep a normal VM with the settings above, like `talos-template-raw`, and never start it. For a
    new Talos version, swap the ISO on it, clone it to `talos-v1.14.7-template` and convert the
    clone. Then set the new ID in `proxmox.templateID` together with
    [`talos.version`](../getting-started/values.md#talosversion).

## Installing Cluster API

The Proxmox provider reads its credentials from environment variables when it is installed. Export
them in the shell you run `clusterctl` from. Forge's clusters use these credentials, so Forge needs
no Proxmox token of its own.

```sh
export PROXMOX_URL='https://192.168.1.2:8006'
export PROXMOX_TOKEN='capi@pve!capmox'
export PROXMOX_SECRET='<the token secret>'
```

!!! warning "Missing credentials fail silently"

    If `clusterctl` can't see the variables, it installs the Proxmox provider with empty
    credentials, without a warning. Every cluster then fails with
    `No credentials found, ProxmoxCluster missing credentialsRef`.

Install the providers, with pinned versions. Each provider is built for a range of Cluster API
versions, and the Proxmox provider v0.9 only supports Cluster API v1.12, so the latest of each
doesn't work together.

```sh
clusterctl init \
  --core cluster-api:v1.12.11 \
  --bootstrap talos:v0.6.13 \
  --control-plane talos:v0.5.14 \
  --infrastructure proxmox:v0.9.2 \
  --ipam in-cluster:v1.1.1 \
  --addon helm:v0.6.2
```

`clusterctl` also installs cert-manager in the management cluster, for the providers' webhook
certificates.

Check that every provider is installed, and that the credentials reached the Proxmox provider.

```sh
kubectl get providers -A
kubectl -n capmox-system get secret capmox-manager-credentials \
  -o jsonpath='{.data.url}' | base64 -d; echo
```

```
NAMESPACE                           NAME                     TYPE                     PROVIDER      VERSION
caaph-system                        addon-helm               AddonProvider            helm          v0.6.2
cabpt-system                        bootstrap-talos          BootstrapProvider        talos         v0.6.13
cacppt-system                       control-plane-talos      ControlPlaneProvider     talos         v0.5.14
capi-ipam-in-cluster-system         ipam-in-cluster          IPAMProvider             in-cluster    v1.1.1
capi-system                         cluster-api              CoreProvider             cluster-api   v1.12.11
capmox-system                       infrastructure-proxmox   InfrastructureProvider   proxmox       v0.9.2
https://192.168.1.2:8006
```

`clusterctl upgrade plan` shows newer versions later, next to the installed ones.

## Next

The management cluster is ready for Forge. Create the `clusters` namespace and go through the rest
of the [Requirements](../getting-started/requirements.md), then [install Forge](../getting-started/installation.md).
