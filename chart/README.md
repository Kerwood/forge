# Forge

A web console for creating Talos Kubernetes clusters on Proxmox with Cluster API. Install it in the
Cluster API management cluster, which needs the Proxmox provider, the Talos providers and the Cluster
API Add-on Provider Helm.

## Install

The values are Forge's settings, the same as its config file, next to the chart's own settings for the
Deployment, Services and routes. [values.yaml](values.yaml) holds every setting, filled in for a
typical home network. Only `proxmox.templateID`, the Talos template's VM ID, is required:

| Setting | Value |
| --- | --- |
| `proxmox.allowedNodes`, `sourceNode` | `[proxmox]`, `proxmox` |
| `nodes.network` | `192.168.1.0/24`, in 15 slots of /28 |
| `nodes.gateway` | `192.168.1.1` |
| `nodes.dnsServers` | `1.1.1.1`, `8.8.8.8` |
| `loadBalancers.network` | `10.100.0.0/20`, a /24 pool per slot |
| `loadBalancers.announce` | `bgp`, for every cluster: pick it before creating clusters |
| `loadBalancers.bgp` | local ASN 64513, the gateway as the peer in ASN 64512 |
| `talos.installerImage`, `schematic` | `factory.talos.dev/nocloud-installer`, with only qemu-guest-agent |
| `domain`, `dns.zone` | `example.org`, `k8s.example.org`: replace with your own domain |

Change what differs at your site, with the settings that go with it, like `nodes.gateway` with
`nodes.network`. A setting set to `""` gets Forge's default, which its comment gives. The router must
peer BGP with the nodes and accept their routes, and its DHCP range must stay out of the slots.
With `announce: l2`, set `loadBalancers.network` in the nodes' subnet, and there is no BGP to set up.

[config.example.yaml](https://github.com/kerwood/forge/blob/main/config.example.yaml) is a complete
example, and works as a values file as it is. Forge applies the shared add-ons from these settings to
every cluster at startup, so they must be the real ones.

```yaml
proxmox:
  templateID: 120
nodes:
  network: 192.168.10.0/24
domain: example.org
acme:
  dns01:
    cloudflare:
      apiTokenSecretRef:
        name: acme-dns01
        key: api-token
  existingSecret: forge-acme-dns01
netbird:
  enabled: true
  existingSecret: forge-netbird
```

```sh
helm install forge ./chart -n forge --create-namespace -f values.yaml
```

The chart writes Forge's settings to the ConfigMap `forge`, and leaves out its own values and the
secrets. Forge reads the ConfigMap at startup, and checks it then: the pod restarts when the settings
or secrets change.

The namespace in `namespace` (`clusters` by default) holds the clusters, and must exist. Forge gets a
Role there and has no rights anywhere else. That Role can read every Secret in the namespace, which
holds each cluster's kubeconfig, talosconfig and CAs, since Kubernetes RBAC can't limit access to
Secrets by name pattern.

## Secrets

The secrets sit next to the settings that use them, but the chart puts them in Secrets, never in the
ConfigMap:

| Value | For | Secret keys |
| --- | --- | --- |
| `netbird.apiKey` or `netbird.existingSecret` | `netbird.enabled`: a NetBird service user's token | `api-key` |
| `acme.credentials` or `acme.existingSecret` | `acme.dns01`: the DNS provider's credentials | one per credential, like `API_TOKEN` |

Each ACME key becomes the environment variable `ACME_DNS01_<KEY>`, and the key Forge puts in each
cluster's Secret `acme-dns01` lowercased with dashes: `API_TOKEN` is `api-token` there, which the
solver's secret references in `acme.dns01` must use.

## Access

The console has no login. Keep it off the internet, or put an authenticating proxy in front of it. The
Service `forge` is ClusterIP by default; `ingress` or `httpRoute` expose it. A proxy in front of Forge
must not buffer responses, or the live updates stall.

## DNS

With a DNS zone, `dns.zone` or `k8s.<domain>` (`k8s.example.org` in the values), and unless `dns.server` is `false`, Forge answers DNS
for it through the Service `forge-dns`: a NodePort on 30053 by default, or a LoadBalancer with `dnsService.type`. Point
your DNS server's forwarding for the zone at it.

## Values

Forge's settings are documented in [values.yaml](values.yaml). The chart's own:

| Value | Default | |
| --- | --- | --- |
| `image.repository` | `ghcr.io/kerwood/forge` | |
| `image.tag` | the chart's appVersion | |
| `imagePullSecrets` | `[]` | |
| `netbird.apiKey`, `netbird.existingSecret` | `""` | see Secrets |
| `acme.credentials`, `acme.existingSecret` | `{}`, `""` | see Secrets |
| `service.type`, `service.port` | `ClusterIP`, `80` | the console |
| `dnsService.type` | `NodePort` | or `LoadBalancer` |
| `dnsService.port`, `dnsService.nodePort` | `53`, `30053` | |
| `dnsService.loadBalancerIP`, `dnsService.annotations` | | |
| `ingress.enabled`, `className`, `annotations`, `host`, `tlsSecret` | off | |
| `httpRoute.enabled`, `annotations`, `hostnames`, `parentRefs` | off | |
| `resources` | 10m CPU, 64Mi; 256Mi limit | |
| `podAnnotations`, `podLabels`, `nodeSelector`, `tolerations`, `affinity` | | |
