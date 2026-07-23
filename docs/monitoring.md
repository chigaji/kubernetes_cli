# Monitoring add-on

The monitoring add-on installs the Prometheus community
`kube-prometheus-stack` chart using Helm's Go SDK. It is intentionally separate
from Compose conversion/deployment and assumes a reachable, healthy K3s
cluster. It never installs K3s or changes host configuration.

## Sequencing and idempotency

Before installation, every Kubernetes Node must report `Ready`. When Grafana
ingress is requested, the selected IngressClass must exist and a Traefik
Deployment must report an available replica. Namespace creation reuses the
core deployer's bounded `EnsureNamespace` behavior.

The release uses atomic install/upgrade with waits for workloads and jobs.
Re-running `addons install monitoring` upgrades the existing `monitoring`
release in place. The default namespace and release name are both
`monitoring`; the namespace is configurable with `--namespace`.

The chart is pinned to `86.0.1` for reproducibility and can be deliberately
changed with `--chart-version`. The source repository is
`https://prometheus-community.github.io/helm-charts`.

## Values strategy

The embedded baseline is intentionally small:

- Prometheus: one replica, 3-day/8 GB retention, 10 Gi PVC, 200m CPU and 512 Mi
  memory request.
- Grafana: one replica, 2 Gi PVC, 100m CPU and 128 Mi memory request.
- Alertmanager and Prometheus Operator: one low-resource replica each.
- K3s-inapplicable etcd, scheduler, and controller-manager scraping is disabled.

`--values FILE` is recursively merged over these settings. Dynamic safety
settings are then applied: the external Grafana Secret, optional StorageClass,
and optional ingress configuration. Use a non-local StorageClass such as
Longhorn, NFS, or a cloud CSI implementation on multi-node clusters. K3s
`local-path` volumes are tied to the node on which they were provisioned.

## Credentials

If `--grafana-admin-password` is omitted, the CLI generates a random password
with `crypto/rand`. It creates
`kubernetes-cli-monitoring-grafana-admin` in the monitoring namespace and tells
the chart to consume that Secret. Existing credentials are preserved on
subsequent upgrades. Password values are not logged or printed.

After installation, retrieve the password explicitly:

```console
kubectl -n monitoring get secret kubernetes-cli-monitoring-grafana-admin \
  -o jsonpath='{.data.admin-password}' | base64 -d
```

Supplying a password on a process command line may expose it through local
process inspection or shell history. Prefer random generation unless an
external secret-management workflow requires a chosen value.

## Uninstall behavior

`addons uninstall monitoring` performs Helm uninstall and removes the
separately managed Grafana credential Secret. It lists retained monitoring PVCs
as a warning and deliberately does not delete them. Delete those claims only
after separately confirming that the metrics and Grafana data are no longer
needed.
