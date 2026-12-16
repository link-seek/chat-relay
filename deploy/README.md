# deploy

Kubernetes manifests for the relay ship here, in the **same commit** as the image
digest they pin. Nothing in this directory is applied by hand: the cluster reconciles
this repository's `main` branch, so a rollback is a digest or commit change.

Planned contents (added in M5/M6):

- `deployment.yaml` — single replica, non-root, read-only root filesystem, `RELAY_DB_PATH`
  on a `PersistentVolumeClaim`, probes on `/healthz` and `/readyz`.
- `pvc.yaml` — state volume. One replica owns the SQLite file; scaling out is out of scope.
- `secret-ref.yaml` — reference to the externally managed Secret holding chat credentials
  and the upstream token. No secret values live in this repository.
- `kustomization.yaml` — ties the above together and pins the image digest.
