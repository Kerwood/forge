---
description: "Publish an app through NetBird's reverse proxy with a ProxyService."
---

# Use the NetBird ProxyService

A `ProxyService` publishes an app through [NetBird](https://netbird.io)'s reverse proxy, on a domain
of yours, with NetBird's login in front and no ports opened. The NetBird proxy operator, which Forge
installs in every cluster, turns each `ProxyService` into a service in NetBird, and removes it again
when the `ProxyService` is deleted.

This page publishes a small app from the cluster `bender` on `whoami.example.org`.

## Before you start

- **NetBird in Forge's settings,** with [`netbird.enabled`](../getting-started/values.md#netbirdenabled).
  The cluster then has the operator. Check it with `kubectl get crd proxyservices.netbird.kerwood.dk`.
- **A NetBird routing peer with a route to the LoadBalancer subnet,** so the reverse proxy can reach
  the app, see [Requirements](../getting-started/requirements.md#a-netbird-setup-optional).
- **A domain the reverse proxy serves,** under the
  [proxy domain](../getting-started/values.md#netbirdproxydomain), like `whoami.example.org` under
  `example.org`.
- **The cluster's kubeconfig,** from the cluster's page in Forge.

## How it works

The reverse proxy reaches the app on a LoadBalancer IP, through NetBird. So the `ProxyService` points
at a Service of type `LoadBalancer`, in its own namespace, and the operator sends the proxy to that
Service's IP and port. The IP comes from the cluster's LoadBalancer pool, like the default Gateway's.

```mermaid
flowchart LR
  user[Browser] --> proxy[NetBird reverse proxy]
  proxy -- NetBird --> peer[Routing peer]
  peer --> svc["Service whoami<br/>10.200.1.2:80"]
  svc --> pods[whoami pods]
```

## An app to publish

[whoami](https://github.com/traefik/whoami) answers every request with what it got. Its Service is a
`LoadBalancer`, so it gets an IP of its own.

```yaml title="whoami.yaml"
apiVersion: v1
kind: Namespace
metadata:
  name: demo
---
apiVersion: apps/v1
kind: Deployment
metadata:
  name: whoami
  namespace: demo
spec:
  replicas: 2
  selector:
    matchLabels:
      app: whoami
  template:
    metadata:
      labels:
        app: whoami
    spec:
      securityContext:
        runAsNonRoot: true
        runAsUser: 65532
        seccompProfile:
          type: RuntimeDefault
      containers:
        - name: whoami
          image: traefik/whoami
          env:
            - name: WHOAMI_PORT_NUMBER
              value: "8080"
          ports:
            - containerPort: 8080
          securityContext:
            allowPrivilegeEscalation: false
            capabilities:
              drop: [ALL]
---
apiVersion: v1
kind: Service
metadata:
  name: whoami
  namespace: demo
spec:
  type: LoadBalancer
  selector:
    app: whoami
  ports:
    - port: 80
      targetPort: 8080
```

## The ProxyService

```yaml title="whoami-proxy.yaml"
apiVersion: netbird.kerwood.dk/v1alpha1
kind: ProxyService
metadata:
  name: whoami
  namespace: demo
spec:
  serviceRef:
    name: whoami # (1)!
    port: 80
  domain: whoami.example.org # (2)!
  sso:
    groups: [Admins] # (3)!
```

1. The `LoadBalancer` Service, in the same namespace, and the Service port the proxy sends requests
   to.
2. The public name. It must be under a domain the reverse proxy serves, and not used by another
   service in NetBird.
3. The NetBird groups, by name, whose users may log in. Leave `groups` out to let every user log in.

Apply both files.

```sh
kubectl apply -f whoami.yaml -f whoami-proxy.yaml
```

## Checking it

```sh
kubectl get proxyservices -n demo
```

```
NAME     DOMAIN               TARGET          READY   REASON   AGE
whoami   whoami.example.org   10.200.1.2:80   True    Synced   1m
```

`TARGET` is the Service's LoadBalancer IP. When `READY` isn't `True`, `REASON` says why.

| Reason | Means |
| --- | --- |
| `NoLoadBalancerIP` | The Service is waiting for its IP, or isn't a `LoadBalancer` |
| `NoNetworkResource` | No NetBird network resource covers the IP. Add a route to the LoadBalancer subnet |
| `UnknownGroup` | A group in `sso.groups` doesn't exist in NetBird |
| `DomainInUse` | Another service in NetBird already has the domain |

Then open `https://whoami.example.org`. NetBird asks you to log in, and whoami answers.

## Who may connect

**Login.** By default, every user in your NetBird account can log in, with NetBird's SSO. `sso.groups`
limits it to the users in those groups. Don't use the built-in `All` group, since NetBird doesn't let
you add users to it, so no one can log in through it.

**Peers.** A NetBird peer that reaches the proxy through the tunnel can get in without logging in. With
`sso.groups`, the peer must be in one of the groups. Without it, any peer in your account gets in.

**Public.** Set `sso.enabled: false` to publish the app without login, to anyone.

**Restrictions.** `accessRestrictions` limits who may connect at all, before the login, by country,
address range and CrowdSec's IP reputation.

```yaml
spec:
  accessRestrictions:
    allowedCountries: [DK]
    blockedCidrs: [203.0.113.0/24]
    crowdsec: enforce
```

## An app that speaks HTTPS

Some apps only serve HTTPS, often with a certificate they made themselves, like Argo CD. Set
`protocol: https`, so the proxy speaks HTTPS to the app too, and `skipTlsVerify: true` if its
certificate isn't trusted.

```yaml title="argocd-proxy.yaml"
apiVersion: netbird.kerwood.dk/v1alpha1
kind: ProxyService
metadata:
  name: argocd
  namespace: argocd
spec:
  serviceRef:
    name: argocd-server # (1)!
    port: 443
  domain: argocd.example.org
  protocol: https
  skipTlsVerify: true # (2)!
  sso:
    groups: [Admins]
```

1. The Service must be a `LoadBalancer`, like for any other app.
2. Argo CD's own certificate is self-signed. Leave this out if the proxy trusts the app's certificate.

Visitors still get the proxy's own, trusted certificate on `https://argocd.example.org`.

## Apps that need more

- **An app that redirects to its own address,** like `http://10.200.1.2/login`, sets
  `rewriteRedirects: true`, so the redirects go to the public domain.
- **Turning it off for a while,** set `enabled: false`. The service stays in NetBird, switched off.

See the [operator's README](https://github.com/kerwood/netbird-proxy-operator) for every field.

## Good to know

- **The ProxyService is the source of truth.** The operator writes the whole service in NetBird on
  every change, and every 5 minutes, so changes made in NetBird's dashboard are undone.
- **Deleting the ProxyService** deletes the service in NetBird. The `ProxyService` waits until that
  worked, also while NetBird's API is down.
- **Deleting the cluster in Forge** removes its services from NetBird too. Forge does that itself, since
  the operator is gone with the cluster.
