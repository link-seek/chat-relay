# Runbook — chat-relay

Operational notes for the relay: release, rollback, credentials, patrol, and the
failure modes already seen in production.

## Topology

- Source: `link-seek/chat-relay` (public; code, manifests, image pin).
- Image: `swr.cn-north-9.myhuaweicloud.com/link-seek/chat-relay@sha256:…` (digest pinned in
  `deploy/kustomization.yaml`).
- Manifests: pushed as Flux OCI artifact `…/link-seek/chat-relay-manifests` on every
  push to `main`, both `:latest` and the immutable `:sha-<commit>` tag.
- Cluster wiring: `link-seek/k8s-platform` → `clusters/prod/flux/oci-chat-relay.yaml`
  (OCIRepository pinned by artifact digest) + `apps-chat-relay.yaml` (Kustomization,
  `path: ./deploy`, `targetNamespace: omnara`, `prune/wait`).
- Runtime secret: `chat-relay-env` in `omnara` (SOPS ciphertext committed in
  `deploy/secret.enc.yaml`, decrypted by Flux with `sops-age`).

## Release

1. Merge the code PR into `main` (CI: format, vet, test `-race`, coverage ≥ 60%,
   advisory vuln scan, static build, image build + distroless checks, kustomize build,
   kubeconform).
2. `publish` prints the new image digest. Pin it in `deploy/kustomization.yaml`
   (`digest: sha256:…`), PR, merge.
3. `artifact` prints the digest of the `sha-<commit>` tagged manifest artifact.
4. Open a one-line PR in `k8s-platform` bumping `oci-chat-relay.yaml` to that artifact
   digest. It passes `policy` and enters the merge queue.
5. Flux reconciles: pod rolls to the pinned image; `/readyz` must be green.

## Automated pin (O-01)

`scripts/release_pin.py` automates the image/manifest pin cycle when run with a `gh` login
that can write both repositories:

```sh
python3 scripts/release_pin.py --dry-run   # print the detected digests and planned PRs
python3 scripts/release_pin.py --yes       # open/merge app pin PR, wait for artifact, enqueue platform PR
```

It parses the latest successful `publish` run on `chat-relay` `main`, updates
`deploy/kustomization.yaml` on a branch, waits for checks and squash-merges, waits for
`artifact` on the new main commit, parses the immutable `sha-<commit>` manifest digest,
updates `oci-chat-relay.yaml` in `k8s-platform`, waits for policy checks and enqueues the
PR in the merge queue. `--image-digest` / `--artifact-digest` allow pinning known digests;
`--app-only` stops after the app pin. Running it in GitHub Actions across both repos needs
a token with write access to `k8s-platform` (the default `GITHUB_TOKEN` is app-repo only).

## Rollback

**Only pin a digest that was pushed with an immutable `sha-<commit>` tag.** Before that
tag existed, older manifest digests were garbage-collected and returned
`MANIFEST_UNKNOWN`.

1. Change the digest in `k8s-platform/clusters/prod/flux/oci-chat-relay.yaml` to the
   previous **sha-tagged** artifact digest (find it in the old `artifact` run log).
2. Merge (policy + queue). Flux rolls the pod back. The SQLite volume is untouched.
3. Restore the newer digest the same way.

## Credentials

- All runtime values come from repository secrets, which the `secret-encrypt` workflow
  reads to produce `deploy/secret.enc.yaml` (SOPS, age recipient from the platform
  `.sops.yaml`). Plaintext never enters the repository.
- Rotate: update the repository secret(s), dispatch `secret-encrypt`, merge its PR.
  The old value is replaced by a new SOPS revision; Flux re-decrypts.
- Never rotate by hand-editing `secret.enc.yaml`.


## Relay-only tools and schedules

- Tool worker polls `GET /tool-calls?state=ready&type=custom` every 10s and executes the
  agent-bound `feishu_post_message`, `feishu_post_file` and `feishu_fetch_file` calls.
  Results are submitted with the tool-call id; first result wins.
- Profiles need the custom tools declared in their config. `relay-tools` is the trial
  profile carrying them.
- `RELAY_SCHEDULES` is an optional JSON array (`name`, `chat_id`, `profile_id`, `opening`,
  `task`, `every`). Each run sends a topic root, resolves its thread id, launches the
  profile and binds the thread. Empty means scheduler is idle. Example:
  ```json
  [{"name":"daily","chat_id":"oc_...","profile_id":"aprf_...","opening":"日报","task":"生成日报","every":"24h"}]
  ```
  Set it as a repository secret, dispatch `secret-encrypt`, and roll the pod to load it.
## Resource pools

- Project pool caps: only `relay-worker-pool` 3 (the default `relay-tools` profile uses it). Old test pools (`ui-b-pool`, `ui-self-pool`, `chat-self-pool`, `poc-*`) were deleted on 2026-12-24.
- Grants are set to `delete_after_idle_minutes: 30` (native semantics; `0` disables, minimum 5).
- A profile `machine_sources` entry creates one pool machine at launch; idle deletion waits
  until no queued/active process and releases the slot.
- Deleting a machine loses its local `/workspace` files and processes; Omara conversation
  history, events and artifacts remain. Use `storage_upload` artifacts for durable outputs.
- A profile without `machine_sources` consumes no pool slot (used by `subagent-test`).

## Files and artifacts

- Inbound `file` and `image` events are downloaded via
  `GET /open-apis/im/v1/messages/{message_id}/resources/{file_key}?type=file|image` and
  sent upstream as base64 `media` blocks. Limits: 20 files/input, 10 MiB/file, 24 MiB
  combined; larger requests are rejected before calling upstream.
- `model_output` media refs auto-queue a `kind: "file"` outbox row. `tool_result` artifacts
  (including `storage_upload`) are **explicit-only**: the agent must call
  `feishu_post_file`; they are never auto-posted. The worker fetches
  `GET /agents/{id}/artifacts/{id}` and `/content`, uploads via
  `POST /open-apis/im/v1/files` (`file_type=stream`), then posts a `file` message.
  Artifacts are capped at 30 MiB. Artifact claims by chat+artifact still protect retries.
- Feishu app permissions must include `im:resource` for upload/download (already used by
  the image/file live tests). If uploads fail with `234005`/permission errors, update the
  app version and re-check the bot scope before debugging the relay.

## Interaction cards

- Cards are JSON 2.0. Questions with an `allows_text` option use a `form` container with
  an optional `reason_<q>` input; the callback's `form_value` becomes the answer text.
- Resolving a card returns a read-only replacement (`card.type: raw`). A `409` conflict
  refreshes from all interaction states and returns read-only. Reconcile closes cached
  cards whose upstream state is resolved/canceled via
  `PATCH /open-apis/im/v1/messages/{message_id}` (`UpdateCard`).
- Startup reconcile closes stale cards left over from before the restart.

## Profiles

- Default launch profile comes from repository secret `UPSTREAM_PROFILE_ID`.
- Multi-profile selection is opt-in: set repository secret `UPSTREAM_PROFILES` to
  `name=profile_id,name=profile_id` (>1 entry), dispatch `secret-encrypt`, merge its PR,
  and roll the pod (a new image digest or restart) so the env loads. New conversations
  get a selection card (1 hour TTL); existing bindings are unchanged. The secret workflow
  passes `UPSTREAM_PROFILES` through only when non-empty.

## Patrol

Every 30 minutes an automation appends pod phase, restart count and Flux Ready state to
`/root/chat-relay-patrol.log`; a 24h summary automation reports the result.

Manual check:

```sh
kubectl -n omnara get pod -l app.kubernetes.io/name=chat-relay
kubectl -n flux-system get ks prod-app-chat-relay
kubectl -n omnara logs deploy/chat-relay --tail=50
```

## Known failure modes (all seen and fixed)

| Symptom | Cause | Fix |
| --- | --- | --- |
| `CreateContainerConfigError`, kubelet says `runAsNonRoot` and image has non-numeric user `nonroot` | distroless sets the user by name; kubelet cannot verify it | set `runAsUser: 65532` / `runAsGroup: 65532` in the manifest |
| Kyverno `require-resources` denial | missing CPU limit | declare requests **and** limits for cpu and memory |
| Pod never schedules / no storage | PVC without explicit `storageClassName` | `storageClassName: longhorn` |
| `409 state_transition_conflict: machine pool capacity exceeded` | agent launches exhausted the Omnara machine pool | archive idle test agents; avoid one-agent-per-message keying (fixed: plain groups use a chat-level key) |
| Card shows text only, not clickable | card JSON 1.0 without buttons, or 2.0 without `behaviors` | card JSON 2.0 with `button.behaviors[].type=callback` |
| Chat receives model reasoning text | `Event.Text()` concatenated all content blocks | deliver only blocks with `type=text` |
| Callback 409 after another answer | first-writer-wins on interactions | absorbed and treated as resolved |
| Flux: `MANIFEST_UNKNOWN` for a rollback digest | artifact only pushed `latest` | push immutable `sha-<commit>` tags (done); rollback only to tagged digests |
| `kustomize build panic: number of previous names …` | fully SOPS-encrypted manifest (apiVersion/kind encrypted too) | encrypt only `data`/`stringData` |
| `runAsNonRoot` container cannot write SQLite | volume owned by root | pod `fsGroup: 65532` |
| File message not delivered (`outbox message dropped`) | artifact missing/over 30 MiB or chat upload permission denied | inspect pod log; verify `im:resource`, artifact id/size, and Feishu upload error code |
| Selection card never launches | click by non-operator or TTL expired | only `RELAY_OPERATOR_IDS` may click; card TTL is 1h |

## Limits worth knowing

- `machine pool` capacity is finite; every launch consumes a slot until archived.
- Card selection pending launches expire after 1 hour; attachments defer download until
  the choice and are limited to 10 MiB/file / 24 MiB combined / 20 files.
- Agent artifacts are delivered as file messages, capped at 30 MiB; metadata + bytes are
  re-fetched from immutable artifact ids on each outbox attempt.
- Reconciler runs every 5 minutes; stream hints are not trusted as source of truth.
- Outbox retries cap at 5 attempts / 5 minute backoff.
