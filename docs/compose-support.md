# Compose support

The parser targets the current Compose Specification, not the legacy v1/v2
schema. It reads one Compose file plus its adjacent `.env`, referenced
`env_file`, config files, and secret files. Compose override/merge files are not
supported in v1.

## Translation behavior

| Compose input | Generated behavior |
|---|---|
| `services`, `image`, `deploy.replicas` | Deployment with one replica by default |
| Database-like image plus persistent mount | StatefulSet and volume claim template |
| `ports` or `expose` | Service; ClusterIP by default |
| `environment`, `env_file` | ConfigMap or Secret references |
| named volume | ReadWriteOnce PVC, 1Gi by default, using the default StorageClass |
| `tmpfs` | memory-backed `emptyDir` |
| `configs`, `secrets` | mounted ConfigMap or Secret |
| `depends_on` | bounded init-container DNS/TCP wait where representable |
| Compose healthcheck | readiness probe |
| explicit exposure label | standard `networking.k8s.io/v1` Ingress with class `traefik` |

Within one namespace, Compose service references continue to work through the
generated Service short name. Published host ports are not application ports:
applications must connect to the declared container/Service port.

## Directive labels

`kubernetes-cli.io/expose: "true"` creates an Ingress. Set
`kubernetes-cli.io/host`, or provide `--domain` to derive `<service>.<domain>`.
Use `kubernetes-cli.io/ingress-port` when multiple ports are ambiguous, and
`kubernetes-cli.io/tls-secret` for an existing TLS Secret.

`kubernetes-cli.io/service-type` accepts `ClusterIP`, `NodePort`, or
`LoadBalancer`. `expose` alone remains internal. Ingress is opt-in; merely
publishing a Compose port does not create an external HTTP route.

Sensitive environment names ending in or containing common credential markers
such as `PASSWORD`, `SECRET`, `KEY`, and `TOKEN` go to a Secret. Override the
heuristic per service with comma-separated `kubernetes-cli.io/secret-keys` or
`kubernetes-cli.io/config-keys` labels.

Use `kubernetes-cli.io/workload: stateful|stateless` to override classification.
Database image inference covers common PostgreSQL, MySQL/MariaDB, MongoDB,
Redis, Elasticsearch/OpenSearch, Cassandra, InfluxDB, and RabbitMQ images when
persistent storage is mounted. Stateful replicas above one require
`kubernetes-cli.io/allow-stateful-scale: "true"`; this acknowledges rather than
solves application-level clustering.

Storage/security directives are `kubernetes-cli.io/run-as-user`,
`kubernetes-cli.io/run-as-group`, `kubernetes-cli.io/fs-group`, and
`kubernetes-cli.io/fs-group-change-policy` (`OnRootMismatch` or `Always`).

## Unsupported and partial fields

Unsupported or unknown fields always produce diagnostics; they are never
silently fabricated. A build-only service without an image is skipped with a
warning. Important unsupported fields include `build`, `cgroup_parent`, host
`pid`/`ipc`/`uts`, privileged mode, devices/capabilities/sysctls/ulimits,
`network_mode`, DNS/host overrides, `links`, profiles, logging, platform, and
pull policy.

Bind mounts are skipped because host paths are unsafe and non-portable across
K3s nodes. External volumes are also skipped for manual provisioning. Shell-form
commands, restart policy, healthchecks, `depends_on`, mount options, and some
runtime settings are partial and produce actionable warnings when semantics
cannot be preserved.

