---
description: "Publish an app on a cluster's default Gateway with an HTTPRoute."
---

# Create an HTTPRoute

Every cluster Forge creates has a default Gateway, so an app only needs an `HTTPRoute` to be
reachable. There is no Gateway, LoadBalancer Service or certificate to set up.

This page puts a small app on the default Gateway of a cluster called `bender`, with the zone `k8s.example.org`.

## The default Gateway

The **Default Gateway** card on the cluster's page shows its address, hostname and certificate.

What it listens on depends on Forge's settings, see
[`acme`](../getting-started/values.md#acme).

- **Without a certificate,** it serves HTTP on port 80, to routes from any namespace.
- **With a certificate,** it serves HTTPS on port 443, to routes from any namespace, and redirects
  everything on port 80 to HTTPS.

## Before you start

You need the cluster's kubeconfig, from the cluster's page in Forge.

```sh
export KUBECONFIG=./bender.kubeconfig
```

## An app to route to

[whoami](https://github.com/traefik/whoami) answers every request with what it got, which makes it
easy to see that the route works.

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
  selector:
    app: whoami
  ports:
    - port: 80
      targetPort: 8080
```

The pod runs as a non-root user, on port `8080`. The Service is a plain `ClusterIP`.
The Gateway already has the cluster's address, so the app needs no LoadBalancer of its own.

## The HTTPRoute

The route goes in the app's namespace, and points at the default Gateway in the `gateway` namespace.

=== "With a DNS zone"

    ```yaml title="whoami-route.yaml"
    apiVersion: gateway.networking.k8s.io/v1
    kind: HTTPRoute
    metadata:
      name: whoami
      namespace: demo
    spec:
      parentRefs:
        - name: default # (1)!
          namespace: gateway
      hostnames:
        - whoami.bender.k8s.example.org # (2)!
      rules:
        - backendRefs:
            - name: whoami # (3)!
              port: 80
    ```

    1. The default Gateway. Leave out `sectionName`, so the same route works with and without a
       certificate.
    2. Any name directly under `*.bender.k8s.example.org`. Forge's DNS server already resolves it to
       the Gateway, so there's no record to make.
    3. The Service, in the route's own namespace.

=== "Without a DNS zone"

    ```yaml title="whoami-route.yaml"
    apiVersion: gateway.networking.k8s.io/v1
    kind: HTTPRoute
    metadata:
      name: whoami
      namespace: demo
    spec:
      parentRefs:
        - name: default
          namespace: gateway
      rules:
        - matches:
            - path:
                type: PathPrefix
                value: /whoami # (1)!
          backendRefs:
            - name: whoami
              port: 80
    ```

    1. The Gateway has no hostname, so every app shares its address. Give each app a path of its own,
       or leave `matches` out if this is the only one.

With a DNS zone, keep the hostname one level under the cluster's name. The certificate is a
wildcard, `*.bender.k8s.example.org`, which covers `whoami.bender.k8s.example.org`, but not
`a.whoami.bender.k8s.example.org`.

Apply both files.

```sh
kubectl apply -f whoami.yaml -f whoami-route.yaml
```

## Checking it

The Gateway accepts the route when its parent and backend are right.

```sh
kubectl get httproute whoami -n demo \
  -o jsonpath='{range .status.parents[*].conditions[*]}{.type}={.status} {.reason}{"\n"}{end}'
```

```
Accepted=True Accepted
ResolvedRefs=True ResolvedRefs
```

`Accepted=False` most often means a hostname outside the Gateway's, and `ResolvedRefs=False` a
Service name or port that doesn't exist.

Then call it.

=== "With a DNS zone"

    ```sh
    curl https://whoami.bender.k8s.example.org
    ```

    Use `http://` if the Gateway has no certificate.

=== "Without a DNS zone"

    ```sh
    curl http://10.100.1.1/whoami
    ```

whoami answers with its own hostname, which changes between the two pods.
