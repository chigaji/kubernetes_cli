# kubernetes-cli

`kubernetes-cli` converts one Compose Specification file into deterministic,
K3s-oriented Kubernetes manifests. It can optionally validate and apply those
objects with Server-Side Apply, then report workload readiness.

The v1 scope is deliberately narrow: one Compose file, an existing single-node
or multi-node K3s cluster, and standard Kubernetes objects. It does not merge
multiple `-f` files, bootstrap K3s, build images, prune resources, or provide an
automatic rollback.

## Build and test

Go 1.21 or newer is required.

```console
make build
make test
make lint
```

The binary is written to `bin/kubernetes-cli`. No test contacts a live cluster.

## Convert a Compose project

```console
bin/kubernetes-cli convert compose \
  --file compose.yaml \
  --output manifests \
  --namespace demo \
  --dry-run=client \
  --redact
```

This executes Parser → IR → Translator → Renderer and writes a deterministic
`manifests/manifests.yaml`. If any Secret is present, the file mode is `0600`.
`--redact` replaces Secret data with review-only placeholders; do not deploy the
redacted file as real credentials.

Useful conversion options include:

- `--replicas web=3` (repeatable) overrides a service replica count.
- `--domain example.com` supplies hosts for services labeled for ingress.
- `--verbose` emits structured stage logs to stderr.
- `--namespace` selects the namespace encoded into generated objects.

## Validate or deploy to K3s

Server validation contacts the cluster but persists no generated resource:

```console
bin/kubernetes-cli convert compose -f compose.yaml -n demo --dry-run=server
```

A real deployment first renders locally, ensures the namespace is Active,
preflights every object with server dry-run, applies objects with Server-Side
Apply, and watches Deployments, StatefulSets, and Pods until ready or timed out:

```console
bin/kubernetes-cli convert compose -f compose.yaml -n demo --deploy --timeout 5m
```

Kubeconfig discovery order is `--kubeconfig`, `KUBECONFIG`,
`~/.kube/config`, then `/etc/rancher/k3s/k3s.yaml`. The K3s default is commonly
root-owned (`0600`); non-root operators should point `--kubeconfig` at a
protected, readable copy. Cluster access must already be configured.

Apply is idempotent through the `kubernetes-cli` field manager. Ownership
conflicts fail by default; `--force-conflicts` deliberately takes conflicting
fields from another manager. If a real apply fails partway through, successful
objects remain and the CLI reports where it stopped. Correct the cause and rerun.

See [Compose support](docs/compose-support.md), [security notes](docs/security.md),
and [minimum deployment RBAC](docs/rbac.md).

## Optional monitoring add-on

Monitoring is a separate day-2 operation for an already healthy K3s cluster;
it is never run by `convert` or `--deploy`. The command uses the Helm Go SDK
(no local `helm` executable) to atomically install or upgrade the pinned
community `kube-prometheus-stack` chart in `monitoring`:

```console
bin/kubernetes-cli addons install monitoring
```

The embedded values reduce retention and resource allocations for a
single-node/homelab cluster. Merge site-specific settings over that baseline
with `--values production-monitoring.yaml`; select non-local persistent storage
with `--storage-class longhorn`. On multi-node clusters, the command warns when
the default or `local-path` StorageClass makes monitoring volumes node-pinned.

Grafana credentials are stored in a generated Secret and are never printed.
The successful command prints a `kubectl get secret ...` retrieval command.
To expose Grafana through Traefik, both explicitly confirm the intent and supply
a hostname; the command verifies the IngressClass and a ready Traefik
Deployment before Helm runs:

```console
bin/kubernetes-cli addons install monitoring \
  --grafana-host grafana.example.com \
  --confirm-ingress-working
```

Inspect or remove the release independently of Compose deployments:

```console
bin/kubernetes-cli addons status monitoring
bin/kubernetes-cli addons uninstall monitoring
```

Uninstall removes the release and its separately managed Grafana credential
Secret. Helm-retained PVCs are not deleted; their names are reported so data is
never silently destroyed. See [Monitoring add-on](docs/monitoring.md) and the
[monitoring RBAC notes](docs/rbac.md#monitoring-add-on-rbac).

## Optional logging add-on

Loki logging is another independent day-2 operation. It installs the current
community Loki chart in low-footprint monolithic mode plus Grafana Alloy for
Kubernetes Pod logs and Events:

```console
bin/kubernetes-cli addons install logging --timeout 15m
```

The default is one Loki replica, a 10 Gi PVC, 72-hour retention, and one
API-based Alloy collector. When the monitoring add-on's Grafana is present, the
CLI registers Loki as a datasource automatically. Query it from Grafana Explore
with a selector such as `{namespace="default"}`.

On multi-node K3s, choose non-local storage if Loki must move between nodes:

```console
bin/kubernetes-cli addons install logging \
  --storage-class longhorn \
  --retention 168h \
  --cluster-name home-lab
```

See [Logging add-on](docs/logging.md) for values overrides, architecture,
Grafana integration, storage limitations, and uninstall behavior.
