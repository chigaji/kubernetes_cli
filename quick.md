# Quick command reference

This runbook assumes a local Kubernetes/K3s cluster is already running and the
current `kubectl` context points to it.

## 1. Build and verify the CLI

```sh
kubectl config current-context
kubectl get nodes

make build
make test
make lint

./bin/kubernetes-cli version
./bin/kubernetes-cli --help
```

All nodes must show `Ready` before installing an add-on. Rebuild the binary
after pulling or changing source code so that old add-on behavior is not reused.

## 2. Convert and test a Compose application

Render manifests without contacting the cluster:

```sh
./bin/kubernetes-cli convert compose \
  --file compose.yaml \
  --output manifests \
  --namespace demo \
  --dry-run=client \
  --redact
```

Validate against the current cluster without persisting resources:

```sh
./bin/kubernetes-cli convert compose \
  --file compose.yaml \
  --namespace demo \
  --dry-run=server
```

Deploy and wait for readiness:

```sh
./bin/kubernetes-cli convert compose \
  --file compose.yaml \
  --namespace demo \
  --deploy \
  --timeout 5m

kubectl get all,pvc,ingress -n demo
kubectl get events -n demo --sort-by=.lastTimestamp
```

If the desired kubeconfig is not the default, add
`--kubeconfig /path/to/kubeconfig` to CLI commands or set `KUBECONFIG`.

## 3. Install monitoring

```sh
./bin/kubernetes-cli addons install monitoring \
  --timeout 15m \
  --verbose

./bin/kubernetes-cli addons status monitoring
kubectl get pods,pvc -n monitoring
```

For a multi-node cluster, use shared storage instead of node-local storage:

```sh
./bin/kubernetes-cli addons install monitoring \
  --storage-class longhorn \
  --timeout 15m
```

### Open Grafana

Keep this running in a separate terminal:

```sh
kubectl port-forward -n monitoring service/monitoring-grafana 3000:80
```

Open <http://127.0.0.1:3000> and sign in as `admin`. Retrieve the generated
password with:

```sh
kubectl -n monitoring get secret kubernetes-cli-monitoring-grafana-admin \
  -o jsonpath='{.data.admin-password}' | base64 -d
echo
```

## 4. Install logging

Install Loki and Grafana Alloy after monitoring so the CLI can automatically
register Loki with Grafana:

```sh
./bin/kubernetes-cli addons install logging \
  --cluster-name local-k3s \
  --timeout 15m \
  --verbose

./bin/kubernetes-cli addons status logging
kubectl get pods,pvc,svc -n logging
```

Optional retention and shared-storage settings:

```sh
./bin/kubernetes-cli addons install logging \
  --cluster-name local-k3s \
  --retention 168h \
  --storage-class longhorn \
  --timeout 15m
```

Loki is a Grafana **data source**, not a dashboard. In Grafana, open
**Connections → Data sources** to confirm `Loki`, then use **Explore** to run:

```logql
{namespace="default"}
```

Other useful LogQL queries:

```logql
{namespace="monitoring"}
{namespace="logging"}
{pod=~".*grafana.*"}
{container="alloy"} |= "error"
{namespace="kube-system"} |~ "(?i)error|warning"
```

## 5. Fast health checks

```sh
./bin/kubernetes-cli addons status monitoring
./bin/kubernetes-cli addons status logging

kubectl get nodes
kubectl get pods,pvc -n monitoring
kubectl get pods,pvc,svc -n logging
kubectl get events -n monitoring --sort-by=.lastTimestamp
kubectl get events -n logging --sort-by=.lastTimestamp
```

Inspect logs for a failing component:

```sh
kubectl logs -n monitoring deployment/monitoring-grafana -c grafana --tail=100
kubectl logs -n monitoring deployment/monitoring-grafana \
  -c grafana-sc-datasources --tail=100
kubectl logs -n logging deployment/logging-alloy -c alloy --tail=100
kubectl logs -n logging statefulset/logging-loki --tail=100
```

## 6. Troubleshooting

### Monitoring API discovery or CRD errors

Symptoms may include:

```text
couldn't get resource list for monitoring.coreos.com/v1alpha1
CustomResourceDefinition ... exists and cannot be imported into the current release
```

First ensure the latest CLI is built, inspect the APIs, and retry the idempotent
installation:

```sh
make build

kubectl api-versions | rg '^monitoring\.coreos\.com/'
kubectl get crd | rg 'monitoring\.coreos\.com'

./bin/kubernetes-cli addons install monitoring \
  --timeout 15m \
  --verbose
```

The current CLI lets the chart's CRD mechanism handle existing CRDs. Do not
manually add Helm ownership labels or delete CRDs just to bypass an ownership
error; CRD deletion can also delete all custom resources of those types.

### A PVC is not bound or a Deployment stays at 0/1

```sh
kubectl get storageclass
kubectl get pvc -A
kubectl describe pvc -n monitoring monitoring-grafana
kubectl get events -n monitoring --sort-by=.lastTimestamp
kubectl describe node
```

Confirm that a default StorageClass exists, or rerun the add-on with an
available class:

```sh
./bin/kubernetes-cli addons install monitoring \
  --storage-class local-path \
  --timeout 15m \
  --verbose
```

For logging, use the same approach with
`addons install logging --storage-class NAME`. A `local-path` volume is
appropriate for a single-node cluster but is pinned to that node.

### Loki is not visible in Grafana

Remember to look under **Connections → Data sources** or **Explore**, not the
Dashboards list. Then check datasource discovery and Loki's service:

```sh
kubectl get configmap kubernetes-cli-loki-datasource \
  -n monitoring -o yaml

kubectl logs -n monitoring deployment/monitoring-grafana \
  -c grafana-sc-datasources --tail=100

kubectl get pods,svc,endpoints -n logging
```

The sidecar log should report that it wrote `loki.yaml` and that Grafana
reloaded datasource configuration with `200 OK`. If Grafana runs in another
namespace, rerun logging with:

```sh
./bin/kubernetes-cli addons install logging \
  --grafana-namespace YOUR_GRAFANA_NAMESPACE \
  --timeout 15m
```

### General Pod diagnosis

```sh
kubectl get pods -A
kubectl describe pod -n NAMESPACE POD_NAME
kubectl logs -n NAMESPACE POD_NAME --all-containers --tail=200
kubectl get events -n NAMESPACE --sort-by=.lastTimestamp
```

## 7. Tear down

Remove logging before monitoring. These commands uninstall Helm-managed
workloads, but intentionally preserve PVCs and their data:

```sh
./bin/kubernetes-cli addons uninstall logging --timeout 15m
./bin/kubernetes-cli addons uninstall monitoring --timeout 15m

kubectl get all,pvc -n logging
kubectl get all,pvc -n monitoring
```

Remove a deployed Compose application by deleting its dedicated namespace:

```sh
kubectl delete namespace demo
```

Only after confirming that metrics, dashboards, and logs are no longer needed,
delete retained add-on PVCs and namespaces:

```sh
kubectl delete pvc --all -n logging
kubectl delete pvc --all -n monitoring
kubectl delete namespace logging monitoring
```

Removing PVCs permanently deletes the stored Loki, Prometheus, and Grafana data
when the StorageClass reclaim policy removes the backing volumes.

Finally, remove only the locally built CLI binary:

```sh
make clean
```
