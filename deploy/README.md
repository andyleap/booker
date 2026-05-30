# Deploying booker

`deploy/base/` is a generic Kustomize base. Cluster-specific configuration —
hostnames, S3 bucket names, image tags, admin usernames, Pocket ID URLs —
should live in your **own cluster repo** as an overlay that references this base
(e.g., via `resources: [github.com/<you>/booker//deploy/base?ref=…]` or a
relative path if you vendor booker in alongside your manifests).

## What the base provides

- `namespace` (`booker`)
- `ServiceAccount`
- `ConfigMap` with a placeholder `config.yaml` (issuer, bucket, etc. all set to
  `*.example.com` / placeholder values that **must** be overridden) and a
  `litestream.yml` for replicating SQLite WAL to S3
- `Deployment` with: `replicas: 1`, `Recreate` strategy, two `emptyDir` volumes
  (`/data` and `/cache`), a Litestream restore initContainer, a Litestream
  replicate sidecar, readiness/liveness probes, and a 10s preStop drain
- `Service` (ClusterIP :80 → :8080)

The base does **not** include:
- `HTTPRoute` / `Ingress` — wire routing in your cluster repo
- `Secret` resources — create out of band (see below)
- Image registry / tag — patch in your overlay
- Real hostnames or bucket names — patch the ConfigMap in your overlay

## Secrets your overlay needs

| Secret name | Keys | Notes |
|---|---|---|
| `booker-session` | `session_secret` | 64+ random hex chars; rotate by recreating |
| `booker-content-s3` | `access_key`, `secret_key` | credentials for the S3 bucket holding book content |
| `booker-litestream` | `access_key`, `secret_key` | credentials for the S3 bucket holding the SQLite replica |
| `booker-oidc` | `client_secret` | **only** when `oidc.auth_method=secret`; omit in kube mode |

## OIDC auth modes

booker is an OIDC relying party. Two ways to authenticate to your IdP:

### `secret` mode (default in base)

Standard `client_secret_basic`. Create the `booker-oidc` Secret with your
provider's client secret. Base's `deployment.yaml` reads it as
`OIDC_CLIENT_SECRET`.

### `kube` mode (Pocket ID Federated Client Credentials)

No long-lived client secret. booker reads a projected Kubernetes service
account token from disk and sends it as a JWT bearer assertion (RFC 7523).
The kubelet rotates the token automatically.

To enable in your overlay:

```yaml
# patches/deployment-kube-auth.yaml — strategic merge patch on the booker Deployment
apiVersion: apps/v1
kind: Deployment
metadata:
  name: booker
spec:
  template:
    spec:
      volumes:
        - name: pocket-id-token
          projected:
            sources:
              - serviceAccountToken:
                  path: pocket-id
                  audience: https://<your-pocket-id-url>   # must match the Federated Identity in Pocket ID
                  expirationSeconds: 3600
      containers:
        - name: booker
          volumeMounts:
            - { name: pocket-id-token, mountPath: /var/run/secrets/tokens, readOnly: true }
          env:
            - { name: OIDC_CLIENT_SECRET, $patch: delete }   # not used in kube mode
            - { name: OIDC_AUTH_METHOD,     value: "kube" }
            - { name: OIDC_KUBE_TOKEN_PATH, value: "/var/run/secrets/tokens/pocket-id" }
```

You can drop the `booker-oidc` Secret entirely in kube mode.

## Pocket ID setup

In Pocket ID, create an OIDC client with:

- **Callback URL:** `https://<your-booker-host>/auth/oidc/callback`
- **Allowed scopes:** `openid profile email`

Copy the issued client ID into your overlay's `oidc.client_id`.

For **secret mode**: copy the client secret into the `booker-oidc` Secret.

For **kube mode**: discard the client secret and instead add a Federated
Identity on that client:

- **Issuer:** your Kubernetes API server's `--service-account-issuer` value.
  Find it with `kubectl get --raw /.well-known/openid-configuration | jq .issuer`.
- **Subject:** `system:serviceaccount:booker:booker`
- **Audience:** must exactly match the `audience:` value on the projected
  serviceAccountToken in the deployment patch above.
- **JWKS URL:** defaults to `<issuer>/.well-known/jwks.json`; Pocket ID must be
  able to reach this URL.

## Admin promotion

The first user whose `preferred_username` (or normalized email) matches an
entry in your overlay's `admin_usernames` config list is promoted to admin on
first login. You can add/remove names at any time — promotion is re-evaluated
on every request.

## Routing (Gateway API)

Example `HTTPRoute` for your cluster repo:

```yaml
apiVersion: gateway.networking.k8s.io/v1
kind: HTTPRoute
metadata:
  name: booker
  namespace: booker
spec:
  parentRefs:
    - name: <your-gateway>
      namespace: <your-gateway-namespace>
  hostnames:
    - <your-booker-host>
  rules:
    - matches:
        - path: { type: PathPrefix, value: / }
      backendRefs:
        - name: booker
          port: 80
```
