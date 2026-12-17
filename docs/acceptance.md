# Acceptance matrix

Each row is a testable claim. A row is only "done" when it has evidence: a passing test
name, a CI job link, a log excerpt with a correlation id, a chat message id, or a
screenshot. "The main path works" is not evidence.

Legend: **T** = covered by an automated test, **E** = end-to-end check in a real tenant
(needs a human), **M** = manual step with recorded artifacts.

## L0 — environment baseline

| ID | Claim | How | Evidence | State |
| -- | ----- | --- | -------- | ----- |
| L0.1 | Chat tenant reachable, app credentials mint tokens | CLI probe of the token endpoint | HTTP 200 + expiry | done |
| L0.2 | Long connection subscribed and published | Console shows subscription mode + published version | release id | done |
| L0.3 | Upstream reachable, org/project readable with token | GET project agents | JSON body | done |
| L0.4 | Upstream accepts input and produces model output | POST input then GET events | sequence + text | done |
| L0.5 | Upstream SSE resumes with a cursor | GET stream with `Last-Event-ID` | frames after cursor | done |
| L0.6 | Upstream launches an agent with an idempotency key | POST agents twice with same key | 201 then 200, same agent id | done |

## L1 — conversation loop

| ID | Claim | How | Evidence | State |
| -- | ----- | --- | -------- | ----- |
| L1.1 | Mention in a group launches exactly one agent | `bridge.TestFirstMentionLaunchesAndSecondInputs` **+ live run**: user message `om_x100b7d03ba9604b4b1d0a36ba7e6f12` → agent `agt_bcdv3rpa65gsbfw7uk2nfaogke` | agent id bound to key | **done (T + live)** |
| L1.2 | Second message in a plain group feeds the same agent (one agent per group) | `bridge.TestFirstMentionLaunchesAndSecondInputs` **+ live run**: second mention produced `agent_input` on the same agent, no new launch | input idempotency key | **done (T + live)** |
| L1.3 | A different thread in the same group gets its own agent | `TestDifferentThreadsGetDifferentAgents` | two distinct bindings | **done** |
| L1.4 | Direct message starts and continues one agent | `TestDirectMessageStartsWithoutMention` | binding `dm:` | **T done**, E pending |
| L1.5 | Duplicate delivery of the same event is a no-op | `TestDuplicateEventIsNoOp` + `store.TestMarkEventIsIdempotent` | single row | **done** |
| L1.6 | Long output is split at platform limits and keeps code blocks intact | T | chunk boundaries + reassembled text equal | pending |
| L1.7 | Empty or error output does not spam the chat | T | no outbox row | pending |
| L1.8 | Bot removed from a group does not crash the relay | T | error logged, worker continues | pending |

## L2 — interactions

| ID | Claim | How | Evidence | State |
| -- | ----- | --- | -------- | ----- |
| L2.1 | Permission card renders title, context and Allow/Deny | `card.TestBuildCardUsesJSON2AndCallbackButtons` **+ live**: card `om_x100b7d0e3d16b4acb171407a92a5845` clicked in Feishu | card payload | **done (T + live)** |
| L2.2 | Allow resolves with option 0 and the agent continues | `TestCardActionResolvesAndRefusesNonOperator` **+ live**: resolve logged with `operator=ou_9bb4…`; agent ran `hostname` and replied | resolved state | **done (T + live)** |
| L2.3 | Deny forwards the decision upstream (reason text not collected from the card yet) | `TestCardActionResolvesAndRefusesNonOperator` **+ live**: `option_indices [1]`, agent saw `tool_result denied` | resolved state | **partial (no free-text)** |
| L2.4 | Question cards render single, multi and free-text forms | buttons render; **free-text input not collected** | card JSON variants | **partial** |
| L2.5 | Answering in the upstream dashboard first leaves the card read-only | M + T | card refreshed, no overwrite | pending |
| L2.6 | Canceled interaction closes the card | T | card replaced with canceled state | pending |
| L2.7 | Double click resolves once; the second attempt gets 409 and a refresh | `TestCardActionConflictTreatedAsResolved` (409 absorbed); card refresh not implemented | one effective resolve | **partial** |
| L2.8 | Non-operator clicks are rejected | `TestCardActionResolvesAndRefusesNonOperator` | `ErrNotOperator`, no upstream call | **done** |

## L3 — profiles and files

| ID | Claim | How | Evidence | State |
| -- | ----- | --- | -------- | ----- |
| L3.1 | Multiple profiles produce a selection card, launch waits for the choice | `bridge.TestProfileSelectionCardThenLaunch`, `bridge.TestProfileSelectionDefersAttachmentDownload`, `config.TestParseProfiles` | launch happens after selection; enable in cluster with `UPSTREAM_PROFILES` secret | **T done**, E pending |
| L3.2 | Selection expires and a late click is rejected | `bridge.TestProfileSelectionExpires` | `ErrSelectionExpired`, no launch | **done** |
| L3.3 | Agent artifacts are sent as file messages | `bridge.TestReplyArtifactQueuesAndSendsFile`, `bridge.TestStreamArtifactRepliesWithFile`, `chat.TestSendFileUploadsAndPostsFileMessage`, `upstream.TestDownloadArtifactFetchesMetadataAndContent` **+ live**: overflow artifact `art_agriixgznn7mvenfca6wv6ilii` → file message `om_x100b7d0aa3c0acb8b1b81375f759597` (`file_v3_0018f_c12d…`); input artifact `art_betdkljfafa7lousci2qtbt2lu` → `om_x100b7d0af14ba8a0b4b03a9c279caf4` | file key + message id | **done (T + live)** |
| L3.4 | User-sent files and images reach the agent | `chat.TestParseMessageEventFileAndImage`, `chat.TestDownloadMessageResource`, `bridge.TestInboundAttachmentsReachLaunchAndInput`, `upstream.TestLaunchWithFilesSendsMediaBlocks` **+ live**: image `om_x100b7d0af01f54a0b130362916ab9b1` → `agent_input` seq 20 `media_ref art_betdkljfafa7lousci2qtbt2lu`; txt file `om_x100b7d0a96ce0ca4b3ec585fb553264` → seq 30 `media_ref art_thpqnwfakjdf7ca7ns7ojhefam`, agent read contents in seq 33 | upload + input blocks | **done (T + live)** |
| L3.5 | Subagent interactions are routed to the parent conversation | `bridge.TestReconcileUsesInteractionAgentForSubagentCard` | card carries the subagent's own `agent_id`; `upstream.TestOpenInteractionsParsesForm` asserts `include_subagents=true` | **T done**, E pending |

## L4 — reliability

| ID | Claim | How | Evidence | State |
| -- | ----- | --- | -------- | ----- |
| L4.1 | SSE reconnect resumes from the stored cursor (three drops) | `TestRunStreamReconnectsAndResumes`, `TestNextBackoffCaps` | resume via stored cursor | **T done**, M pending |
| L4.2 | Restart replays cursors and does not resend delivered messages | startup reconcile sweep added (`TestReconcileOnceSweepsRunningAgents`); cursor replay covered by L4.1 | sweep touches every running agent | **partial** |
| L4.3 | Missed `tool_call_update` is caught by the reconcile sweep | `TestReconcileSendsCardOncePerInteraction` | card posted from the durable list | **done** |
| L4.4 | Chat rate limiting is retried with backoff and `Retry-After` honored | `chat.TestSendTextParsesRetryAfter`, `bridge.TestFlushOutboxHonorsRetryAfter` | 30s not retried, 91s due | **done** |
| L4.5 | Outbox failure is bounded and marked `failed`, never silently dropped | `TestFlushOutboxRetriesThenGivesUp`, `TestOutboxBackoffCaps` | attempts + failed state | **done** |

## L5 — security and operations

| ID | Claim | How | Evidence | State |
| -- | ----- | --- | -------- | ----- |
| L5.1 | Logs never contain tokens or secrets | `redact.TestHandlerRedactsMessageAndAttrs`, `cmd/relay.TestNewLoggerRedactsSecrets` | scan of log output | **done** |
| L5.2 | Only allowlisted users can resolve interactions | T | rejection path covered | pending |
| L5.3 | Resolution actor records the clicking user | T + E | upstream actor id | pending |
| L5.4 | `/healthz` and `/readyz` behave; every other path 404s | `cmd/relay.TestProbeEndpoints` | status codes | **done** |
| L5.5 | Container runs non-root with a read-only root filesystem | manifest sets `runAsNonRoot`, read-only rootfs, dropped caps; image job confirms `nonroot:nonroot`; live pod `securityContext` shows `runAsNonRoot:true, runAsUser:65532, allowPrivilegeEscalation:false, readOnlyRootFilesystem:true, capabilities.drop:[ALL]` | pod spec | **done (manifest + image + cluster)** |

## L6 — delivery

| ID | Claim | How | Evidence | State |
| -- | ----- | --- | -------- | ----- |
| L6.1 | CI builds a static binary (`CGO_ENABLED=0`) | CI job `test` | `static binary confirmed` | **done** |
| L6.1b | Shipped image is distroless, shell-less and non-root, and its binary fails closed on missing configuration | CI job `image` | `no shell in image`, `image user: nonroot:nonroot`, expected config error | **done** |
| L6.2 | Image and manifest are shipped in one commit, digest pinned | image digest `sha256:a4a2efd8…` pinned in `deploy/kustomization.yaml`; manifests published as an Flux OCI artifact | digest + artifact digest | **done** |
| L6.3 | Deployment reaches Ready and stays up 24h without intervention | M | uptime + restart count | pending |
| L6.4 | Rollback by digest succeeds and the probe turns green | Drill succeeded: pinned sha-tagged artifact `05cb6ae1` (image `e4637f6f`) -> Flux `ReconciliationSucceeded`, pod running the old image `e4637f6f`; restored to `d8b982ac` (image `777ad0c0`) afterwards | digest swap + probe | **done** |

## Real-tenant acceptance (human)

| ID | Script | State |
| -- | ------ | ----- |
| U1 | Mention the bot in the test group, get an answer | pending |
| U2 | Reply in the same thread, confirm it is the same conversation | pending |
| U3 | Trigger an approval, deny it with a reason, confirm the agent acknowledges | pending |

Sign-off: a row moves to done only with the evidence column filled in the same PR or the
release record.


## Live run evidence (2026-12-17)

| Time (UTC) | What | Evidence |
| 03:12:09 | first user message in the test group | `om_x100b7d017e5160a4b14ddb8243a94cb`, reply at 03:12:32 |
| 06:26:16 | user message carrying a real mention | `om_x100b7d03ba9604b4b1d0a36ba7e6f12`, `sender_type=user` |
| 06:26:17 | bridge launched the agent | pod log `agent launched … agent_id=agt_bcdv3rpa65gsbfw7uk2nfaogke` |
| 06:26:25 | agent output pushed back to the chat | group message from the bot (`sender_type=app`) |
| 06:20:54 | machine pool exhausted on the first attempt | pod log `409 state_transition_conflict: machine pool capacity exceeded`; freed by archiving a test agent |

That transcript proves the long connection receives, a mention launches an agent, and SSE output is delivered back
to the originating chat in the real tenant. Content quality depends on the upstream profile (the current one is a
leftover test profile instructing `WEB_AGENT_OK`), which is a configuration item, not a relay defect.


## Live run 2 — plain-group reuse (2026-12-17 07:09 UTC)

| Step | Evidence |
| first mention | `om_x100b7d0ce420acbcb06b6c00fa69129` → pod log `agent launched conversation="chat:oc_…" agent_id=agt_mavczkwcjnboxlxaqa44fvn5ca` |
| reply | bot message in the group at 07:09:43 |
| second mention | agent timeline event 4 `agent_input 第二句：请回复 PLAIN_TWO` on the **same** agent; event 5 is its model output |
| no second launch | pod log shows exactly one `agent launched` |

This is the fix for the defect found earlier: a plain group previously keyed by message id and launched a fresh agent per message (which exhausted the upstream machine pool). Live confirmation: two mentions, one agent.


## Live run 3 — approval cards (2026-12-17 09:11–09:19 UTC)

| Step | Evidence |
| allow card sent | `om_x100b7d0e3d16b4acb171407a92a5845`, log `interaction card sent` |
| allow clicked | log `interaction resolved from chat … operator=ou_9bb4c8d42868e79251badc3b2f654757`; interaction `resolved`, answers `option_indices [0]` |
| agent continued | timeline: `tool_result` for `run_command`, `model_output` with the hostname |
| deny card sent | `om_x100b7d0ec840c8acb181bf38dff1cb7` |
| deny clicked | answers `option_indices [1]`; agent saw `tool_result` denied and switched to a safer command |


## Rollback drill finding (2026-12-17 ~10:00 UTC)

Attempting to pin the previous manifest artifact surfaced:

```
GET …/chat-relay-manifests/manifests/sha256:02e74bca…: MANIFEST_UNKNOWN: Not Found
```

Root cause: the artifact workflow only pushed the moving `latest` tag; once a newer build replaced it, the old manifest was garbage-collected, so a digest pin (the documented rollback mechanism) pointed at nothing. The app repo now also pushes `sha-<commit>` per build, keeping the manifest referenced. The live pin was restored to `3933f004` and the OCIRepository reports `stored artifact` again.

Consequence for the runbook: roll back to a **tagged** artifact digest, never to an untagged historical one.


## Multi-profile selection + subagent routing (2026-12-17, unit only)

- `UPSTREAM_PROFILES=name=id,...`: >1 entry turns the first message of an unknown conversation into a selection card (1h TTL, pending launch row). Choice launches with the selected profile and binds; expired/stranger/unknown choices are rejected.
- `OpenInteractions` now asks for `include_subagents=true` and the card carries the interaction's own agent id, so a subagent's approval resolves against the subagent while the message stays in the parent chat.


## Rollback drill round 2 (2026-12-17 ~13:20 UTC)

| Step | Evidence |
| pin old artifact | k8s-platform PR #124 -> `OCIRepository` digest `05cb6ae1` (`sha-9dd7feec`) |
| Flux applied | `prod-app-chat-relay` attempted revision `sha256:05cb6ae1…`, `ReconciliationSucceeded` |
| pod rolled back | `…/chat-relay@sha256:e4637f6f…` Running |
| restore | k8s-platform PR #125 -> digest `d8b982ac` (L3 build, image `777ad0c0`); pod returns and stays Ready |

Only sha-tagged artifact digests are valid rollback targets (`latest`-only digests are garbage-collected).


## Live run 4 — bidirectional files (2026-12-17 14:00–14:25 UTC)

Deployment: image `sha256:cc652861…`, Flux artifact digest `b5d17fb8…` (k8s-platform PR #126), pod Running restarts=0.

| Step | Evidence |
| inbound image (user) | message `om_x100b7d0af01f54a0b130362916ab9b1` (`msg_type=image`) -> Omnara event 20 `agent_input` with `media_ref art_betdkljfafa7lousci2qtbt2lu` |
| inbound image artifact outbound | Omnara event 22 `tool_result` `media_ref` -> relay posted file message `om_x100b7d0af14ba8a0b4b03a9c279caf4` (`file_key file_v3_0018f_a72b…`, name `img_v3_0218f_fa64…png`) |
| inbound text file (user) | file message `om_x100b7d0a96ce0ca4b3ec585fb553264` -> Omnara event 30 `agent_input` `media_ref art_thpqnwfakjdf7ca7ns7ojhefam`; agent read contents in event 33 (`hello from chat relay file test`) |
| agent-generated artifact | `web_fetch https://docs.omnara.com/llms.txt` (66,614 bytes) -> event 44 `tool_result` `media_ref art_agriixgznn7mvenfca6wv6ilii`; relay posted file message `om_x100b7d0aa3c0acb8b1b81375f759597` (`file_key file_v3_0018f_c12d…`, name `tool-result`) |
| agent text reply | event 45 model output delivered as `om_x100b7d0aa390e4a4b310c88926c0d7c` |

Evidence query used: Feishu `GET /open-apis/im/v1/messages?container_id_type=chat&container_id=oc_14bbd8ab6cb93d0b9ad6b2a5790b6dec` and Omnara `GET /agents/{id}/events?after_sequence=N`. Limits enforced in code: inbound 20 files / 10 MiB each / 24 MiB combined; outbound artifacts 30 MiB, `file_type=stream`.
