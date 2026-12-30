---
description: "Let a cloud provider trust a cluster's service account tokens, with a stable issuer and OIDC discovery."
---

# Set up workload identity federation

This page makes a cluster's service account tokens trusted by a cloud provider, so pods get cloud
credentials without stored keys. Forge gives the cluster a stable issuer, publishes its signing keys,
and with NetBird, makes them public for the provider to fetch.

## How it works

Azure workload identity, Google Cloud workload identity federation and AWS IAM roles for service
accounts all work the same way. They need two things from the cluster:

1. **A stable issuer,** the URL in every token the cluster signs.
2. **OIDC discovery,** a document at the issuer that tells the provider where to fetch the cluster's
   signing keys, reachable from the provider.

## The service account issuer

With a DNS zone in Forge's settings, see [Set up DNS](dns.md), every new cluster gets the issuer
`https://oidc.<cluster-name>.<zone>`, like `https://oidc.bender.k8s.example.org`, instead of Talos'
default.

The issuer is set when the cluster is created. A cluster created before Forge had a zone keeps its
default issuer and can't have OIDC discovery. Create it again to get one.

## OIDC discovery

Turn it on in the create form, or with **Enable OIDC** on the cluster's page. Forge installs the OIDC
discovery add-on in the cluster, which publishes the discovery document and the keys on the
cluster's default Gateway, at its issuer:

```
https://oidc.bender.k8s.example.org/.well-known/openid-configuration
https://oidc.bender.k8s.example.org/openid/v1/jwks
```

That is only on your network. A cloud provider fetches the keys from the internet, so they must be
public. Forge can publish them through NetBird.

## Public through NetBird

[NetBird](https://netbird.io)'s reverse proxy publishes services from your network on a domain of
yours, over its own network, without opening ports. With NetBird in Forge's settings, turn on
**Public through NetBird** for the cluster, and its OIDC discovery is published there, without login.

Besides the NetBird setup in [Requirements](../getting-started/requirements.md#a-netbird-setup-optional),
the proxy domain, `netbird.proxyDomain` or the `domain`, must cover the DNS zone, like the zone
`k8s.example.org` under the proxy domain `example.org`.

The issuer then has the same name on both sides. On your network, Forge's DNS server answers
`oidc.bender.k8s.example.org` with the cluster's Gateway. On the internet, the proxy domain's DNS
points it at NetBird's reverse proxy, which passes it on to the cluster.

### Who may connect

Public means anyone, unless you limit it. `netbird.oidcDiscovery` in the settings limits who may
reach the public endpoints, with CrowdSec's IP reputation and rules that allow or block countries,
addresses or CIDR blocks.

```yaml title="values.yaml"
netbird:
  oidcDiscovery:
    crowdsec: enforce
    rules:
      - action: block
        cidr: 198.51.100.0/24
```

Cloud providers fetch the keys from their own networks, often in another country than yours. An
allow rule for your own country would shut them out, so allow what they fetch from, or only block.
See [`netbird.oidcDiscovery`](../getting-started/values.md#netbirdoidcdiscovery) for the settings.

## Checking it

From outside your network, like a phone off Wi-Fi, fetch the discovery document.

```sh
curl https://oidc.bender.k8s.example.org/.well-known/openid-configuration
```

Its `issuer` is the cluster's issuer, and its `jwks_uri` the keys' URL, which answers too.

## The NetBird proxy operator

The public endpoints go through the NetBird proxy operator, which Forge installs in every cluster
with `netbird.enabled`. See [NetBird proxy operator](../getting-started/addons.md#netbird-proxy-operator).
