# Security and operational behavior

## Secrets

Credential-like environment values and Compose secrets are represented as
Kubernetes Secrets. The CLI does not print their values in diagnostics, apply
errors, status events, or verbose logs. A manifest containing a Secret is
written with mode `0600`; `--redact` additionally replaces data values for demos
and review. Kubernetes Secrets are not encrypted merely because their kind is
`Secret`; configure K3s encryption at rest and restrict RBAC and filesystem
access independently.

Do not commit generated manifests containing real Secret data. Treat `.env`,
`env_file`, Compose secret files, kubeconfigs, and rendered output as sensitive.

## Storage and pod identity

Named volumes become ReadWriteOnce PVCs suitable for K3s's usual local-path
provisioner. Local-path volumes commonly begin with root ownership. The tool
does not guess a group ID: when a non-root workload has persistent storage but
no `fsGroup`, it warns. Supply an image-appropriate `kubernetes-cli.io/fs-group`
or fix ownership through a separately reviewed mechanism.

Bind mounts are not translated to `hostPath`. This avoids pinning workloads to
one node and exposing arbitrary host files. Multi-node scheduling and volume
topology still require operator review.

## Deployment safety

Before mutation, the deployer validates all resources locally and performs a
full Server-Side Apply dry-run. A real apply is deterministic and fail-fast.
Kubernetes has no transaction spanning these objects, so completed resources
are intentionally left in place after a later failure; no automatic deletion or
rollback occurs. Reruns are idempotent and resume convergence.

Server-Side Apply field conflicts are surfaced. Use `--force-conflicts` only
after confirming that `kubernetes-cli` should take ownership from another field
manager. Status output includes resource identity and sanitized reasons, not
raw pod or admission messages that could contain user-controlled secrets.

The CLI does not install K3s, configure credentials, create DNS records, issue
TLS certificates, or configure storage. Review generated manifests and the
documented warnings before production deployment.

