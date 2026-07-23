# Logging add-on

The logging add-on installs a low-footprint Loki log store and Grafana Alloy
collector into an existing, healthy K3s cluster. It is independent of Compose
conversion/deployment and never changes host configuration.

## Components and sequencing

`addons install logging` manages two Helm releases in the `logging` namespace:

1. `logging-loki` uses the community `loki` chart in monolithic mode.
2. `logging-alloy` uses Grafana's `alloy` chart to collect Kubernetes Pod logs
   and Events through the Kubernetes API.

Loki is installed first so Alloy never starts without a destination. Both
releases use atomic Helm waits and are upgraded in place when the command is
rerun. If Alloy fails after Loki succeeds, Loki is deliberately left available;
correct the collector error and rerun the idempotent command.

The Loki chart is pinned to `18.5.2` and the Alloy chart to `1.11.0`. Loki 7.x
and later is maintained in the
[Grafana Community Helm repository](https://grafana-community.github.io/helm-charts);
Alloy remains in the
[Grafana Helm repository](https://grafana.github.io/helm-charts).

Promtail is not installed. It was removed from current Loki releases, and
Grafana Alloy is its supported successor.

## Homelab defaults

The embedded defaults are intentionally sized for a small K3s cluster:

- One monolithic Loki replica with TSDB v13 and filesystem storage.
- One 10 Gi ReadWriteOnce PVC using the cluster's default StorageClass.
- Three days (`72h`) of log retention.
- Memcached chunk/result caches, MinIO, Loki canary, and chart tests disabled.
- One unprivileged Alloy Deployment using Kubernetes API log streaming instead
  of privileged host filesystem mounts.
- Narrow Alloy read-only RBAC for Pods, Pod logs, Namespaces, and Events.

This filesystem configuration is suitable for a single node or modest homelab,
not high availability. On multi-node K3s, `local-path` pins Loki to the node
that owns its volume. Use `--storage-class longhorn` or another non-local CSI
StorageClass when Loki must reschedule freely. Production-scale deployments
should use Loki distributed mode and object storage; those settings belong in
a reviewed `--values` override rather than the embedded homelab profile.

## Install and customize

```console
bin/kubernetes-cli addons install logging --timeout 15m
```

Useful options:

```console
bin/kubernetes-cli addons install logging \
  --retention 168h \
  --storage-class longhorn \
  --cluster-name home-lab \
  --values loki-values.yaml \
  --collector-values alloy-values.yaml
```

`--values` is recursively merged over Loki defaults. `--collector-values`
performs the equivalent merge for Alloy. The CLI then enforces the selected
retention, StorageClass, and generated collector destination.

## Grafana integration

When Grafana is found in `monitoring`, the CLI creates a datasource ConfigMap
in that namespace. The existing Grafana sidecar discovers it and adds a `Loki`
datasource pointing to:

```text
http://logging-loki-gateway.logging.svc.cluster.local
```

Use `--grafana-namespace NAME` when Grafana is elsewhere, or
`--skip-grafana-datasource` when datasource provisioning is managed
independently. The CLI updates or removes only a ConfigMap explicitly labeled
as managed by `kubernetes-cli`; it refuses to overwrite user-owned objects.

Open Grafana Explore and start with:

```logql
{namespace="default"}
```

Pod streams include `cluster`, `namespace`, `pod`, `container`, `app`, and
`job` labels. Kubernetes Events use the same `cluster` label.

## Status and uninstall

```console
bin/kubernetes-cli addons status logging
bin/kubernetes-cli addons uninstall logging
```

Uninstall removes Alloy before Loki and removes the managed Grafana datasource.
It reports retained PVCs but never deletes their log data automatically.
