# deploy

Kubernetes manifests for the relay, shipped in the **same commit** as the image tag or
digest they pin. Nothing here is applied by hand: the cluster reconciles this
repository, so a rollback is a digest/commit change.

## Files

| File | Purpose |
| ---- | ------- |
| `deployment.yaml` | one replica (`Recreate` strategy: the SQLite file is single-writer), non-root, read-only root filesystem, probes on `/healthz` and `/readyz`, state on a PVC |
| `pvc.yaml` | the state volume (`RELAY_DB_PATH=/data/relay.db`) |
| `kustomization.yaml` | ties them together and carries the image pin |

## Secrets (created outside this repo)

- `chat-relay-env` — the runtime environment: `CHAT_APP_ID`, `CHAT_APP_SECRET`,
  `UPSTREAM_BASE_URL`, `UPSTREAM_ORG_ID`, `UPSTREAM_PROJECT_ID`, `UPSTREAM_API_TOKEN`,
  `UPSTREAM_PROFILE_ID`, `RELAY_OPERATOR_IDS`.
- `chat-relay-image-pull` — only needed if the SWR repository is not public; the
  publish workflow flips it to public so the cluster pulls anonymously.

## Releasing

1. Merge the code change; the `publish` workflow builds and pushes
   `swr.cn-north-9.myhuaweicloud.com/link-seek/chat-relay:sha-<commit>` (SWR is the
   only registry the cluster pulls from) and prints the image digest in the run
   summary. The `artifact` workflow pushes these manifests as a Flux OCI artifact
   (`…/link-seek/chat-relay-manifests:latest`) for the cluster to pull.
2. Replace `newTag: unreleased` with `digest: sha256:…` in `kustomization.yaml`
   (one line, same commit as the code when practical).
3. Let the cluster reconcile; `/readyz` turns green when the database is open.

Rollback: change the digest back to the previous one and reconcile. The database file is
untouched by a rollback.
