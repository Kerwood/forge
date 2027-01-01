---
description: "Forward a DNS zone to Forge, so every cluster's names resolve to its default Gateway."
---

# Set up DNS

Every cluster's default Gateway gets a name with a DNS zone in Forge's settings. Forge knows each
Gateway's IP, so it answers DNS for the zone itself. Every name under `<cluster-name>.<zone>`, like
`whoami.bender.k8s.example.org`, resolves to that cluster's default Gateway. New clusters resolve as
soon as they have a slot, and deleted ones stop resolving, with nothing to update.

Your own DNS server only has to forward the zone to Forge.

## The zone

The zone follows from [`domain`](../getting-started/values.md#domain), as `k8s.<domain>`, or is set
with [`dns.zone`](../getting-started/values.md#dnszone).

```yaml title="values.yaml"
domain: example.org
dns:
  zone: k8s.example.org
  server: true
```

The zone needs no records anywhere else, since your DNS server sends every question about it to
Forge. Keep it under a domain you own, so it doesn't clash with real names.

## Forge's DNS server

In the chart, Forge's DNS server is the Service `forge-dns`. By default it is a NodePort, on port
`30053` of every node in the management cluster, like `192.168.30.5:30053`. Your DNS server must then
be able to forward to another port than 53, which the ones below can.

Some DNS servers can't forward a zone to another port. For those, make the Service a LoadBalancer, which
gives Forge's DNS server an IP of its own, on port 53. That needs something in the management cluster
that gives LoadBalancer Services an IP, like Cilium's LB IPAM or MetalLB. Setting that up is out of
scope for this guide.

```yaml title="values.yaml"
dnsService:
  type: LoadBalancer
  loadBalancerIP: 192.168.30.10
```

See [`dnsService`](../getting-started/values.md#dnsservice) for the settings.

## Forward the zone

Forward the zone to Forge in the DNS server your machines use. With the management cluster's node at
`192.168.30.5`:

=== "CoreDNS"

    ```
    k8s.example.org {
        forward . 192.168.30.5:30053
    }
    ```

=== "dnsmasq / Pi-hole"

    ```
    server=/k8s.example.org/192.168.30.5#30053
    ```

=== "Unbound"

    ```
    server:
      domain-insecure: "k8s.example.org"

    forward-zone:
      name: "k8s.example.org"
      forward-addr: 192.168.30.5@30053
    ```

    Forge's answers aren't signed, so a zone under a domain with DNSSEC must be marked insecure.

## Checking it

Ask Forge directly first, then through your DNS server. Both should answer with the cluster's
Gateway IP, the one on the cluster's page.

```sh
dig @192.168.30.5 -p 30053 test.bender.k8s.example.org   # Forge directly
dig test.bender.k8s.example.org                          # through your DNS server
```

If Forge answers but your DNS server doesn't, check that your machine uses that DNS server, and that
the server can reach the management cluster's node.

## Without Forge's DNS server

If your DNS server can't forward a zone, or you'd rather keep every record in one place, like at your
DNS provider, turn Forge's DNS server off and make the records yourself.

```yaml title="values.yaml"
dns:
  server: false
```

The chart then makes no `forge-dns` Service, and nothing else changes. Each cluster's Gateway still has
the hostname `*.<cluster-name>.<zone>`. With `acme.dns01`, it also still gets its certificate, since
Let's Encrypt checks a record at your DNS provider and never asks Forge.

### A record for each cluster

Each cluster needs a wildcard record, `*.<cluster-name>.<zone>`, to its Gateway IP. The **Default
Gateway** card on the cluster's page shows the IP, and the Settings page reminds you of the record.

| Name | Type | Value |
| --- | --- | --- |
| `*.bender.k8s.example.org` | A | `10.200.1.1` |

The Gateway IP is fixed for the cluster's life, so the record is made once, after the cluster is
created. Delete it with the cluster. The slot goes to the next cluster, with a new name, so an old
record would point at a Gateway that no longer serves it.

Make the record in the domain's zone at your DNS provider, like Cloudflare, or in your own DNS server.
At Cloudflare, turn off proxying, the orange cloud, since the IP is private.

