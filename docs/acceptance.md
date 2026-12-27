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
| L1.4 | Direct message starts and continues one agent | `TestDirectMessageStartsWithoutMention` **+ live**: DM `oc_14bbd8ab6cb93d0b9ad6b2a5790b6dec` bound to `agt_xrvsdkgiwja6roevwmex2pmrl4`; later image/file/text messages continued on the same agent (events 20/30/34) | binding `dm:` | **done (T + live)** |
| L1.5 | Duplicate delivery of the same event is a no-op | `TestDuplicateEventIsNoOp` + `store.TestMarkEventIsIdempotent` | single row | **done** |
| L1.6 | Long output is split at platform limits and keeps code blocks intact | `chat.TestSplitTextPlainLosslessAndBounded`, `TestSplitTextRespectsUTF8Boundaries`, `TestSplitTextKeepsShortCodeBlockIntact`, `TestSplitTextReopensFenceAcrossChunks`, `bridge.TestReplySplitsLongTextIntoBoundedChunks` | chunks ≤60 KiB, rune-safe, fence reopened/closed, plain reassembly equal original | **done (T)** |
| L1.7 | Empty or error output does not spam the chat | `bridge.TestEmptyErrorAndDeltaFramesDoNotQueueOutbox` | delta/error/empty/reasoning-only frames queue nothing; only real text block delivered | **done (T)** |
| L1.8 | Bot removed from a group does not crash the relay | `bridge.TestBotRemovedChatErrorDoesNotStopLaterSends` | chat error 230002 retried without panic; next message delivered after recovery | **done (T)** |

## L2 — interactions

| ID | Claim | How | Evidence | State |
| -- | ----- | --- | -------- | ----- |
| L2.1 | Permission card renders title, context and Allow/Deny | `card.TestBuildCardUsesJSON2AndCallbackButtons` **+ live**: card `om_x100b7d0e3d16b4acb171407a92a5845` clicked in Feishu | card payload | **done (T + live)** |
| L2.2 | Allow resolves with option 0 and the agent continues | `TestCardActionResolvesAndRefusesNonOperator` **+ live**: resolve logged with `operator=ou_9bb4…`; agent ran `hostname` and replied | resolved state | **done (T + live)** |
| L2.3 | Deny forwards the decision upstream (including free-text reason from the card form) | `card.TestBuildCardWrapsFreeTextOptionsInForm`, `TestParseCardActionReadsFormValue`, `bridge.TestCardActionForwardsFreeTextReasonFromForm` **+ live**: interaction `int_agriqcemwb5mjof5k4aouvxooi` resolution has `option_indices:[1], text:"测试：不要在测试环境执行"`; agent event 56 `tool_result` shows that reason and event 57 acknowledges it | `reason_0` forwarded as `answers[0].text`; read-only card shows reason | **done (T + live)** |
| L2.4 | Question cards render single, multi and free-text forms | `card.TestBuildCardUsesJSON2AndCallbackButtons`, `TestBuildCardWrapsFreeTextOptionsInForm`, `TestParseCardActionReadsFormValue` **+ live**: operator confirmed the Deny card showed the reason input and it submitted with the click | buttons + form container with `reason_<q>` input and submit buttons | **done (T + live form)** |
| L2.5 | Answering in the upstream dashboard first leaves the card read-only | `bridge.TestDashboardAnswerRefreshesCardAndOldClickIsReadOnly`, `chat.TestUpdateCardPatchesMessageContent` **+ live**: resolved `int_agrijyh4ev3jfc2vhcptx53nhe` via Omnara API; reconciler 16:46:34Z logged `interaction card closed state=resolved` for card `om_x100b7d75452a9130b2db0f053594699` | PATCH card update succeeded, stale click returns read-only card | **done (T + live)** |
| L2.6 | Canceled interaction closes the card | `bridge.TestCanceledInteractionClosesCardReadOnly` | cached card PATCHed read-only with `已取消（只读）`, store state `canceled` | **done (T)** |
| L2.7 | Double click resolves once; the second attempt gets 409 and a refresh | `TestCardActionConflictTreatedAsResolved`, `TestDashboardAnswerRefreshesCardAndOldClickIsReadOnly` | first resolve only; 409 refreshes state and returns read-only card | **done (T)** |
| L2.8 | Non-operator clicks are rejected | `TestCardActionResolvesAndRefusesNonOperator` | `ErrNotOperator`, no upstream call | **done** |

## L3 — profiles and files

| ID | Claim | How | Evidence | State |
| -- | ----- | --- | -------- | ----- |
| L3.1 | Multiple profiles produce a selection card, launch waits for the choice | `bridge.TestProfileSelectionCardThenLaunch`, `bridge.TestProfileSelectionDefersAttachmentDownload`, `config.TestParseProfiles` **+ live**: group `oc_ab3971f97a2daf37393af6be337d690a`, card clicked → pod log `agent launched from profile card profile_id=aprf_agrhea624b377pcbyltlivg6fq agent_id=agt_fb46c34wxnhnrduk6a47cbw7xq`; group received `CHAT_OK` | selection card + callback + binding; normal relay card send now has uuid normalization test (PR #67) | **done (T + live selection/launch)** |
| L3.2 | Selection expires and a late click is rejected | `bridge.TestProfileSelectionExpires` | `ErrSelectionExpired`, no launch | **done** |
| L3.3 | Agent artifacts are sent as file messages | `bridge.TestReplyArtifactQueuesAndSendsFile`, `bridge.TestStreamArtifactRepliesWithFile`, `chat.TestSendFileUploadsAndPostsFileMessage`, `upstream.TestDownloadArtifactFetchesMetadataAndContent` **+ live**: overflow artifact `art_agriixgznn7mvenfca6wv6ilii` → file message `om_x100b7d0aa3c0acb8b1b81375f759597` (`file_v3_0018f_c12d…`); input artifact `art_betdkljfafa7lousci2qtbt2lu` → `om_x100b7d0af14ba8a0b4b03a9c279caf4` | file key + message id | **done (T + live)** |
| L3.4 | User-sent files and images reach the agent | `chat.TestParseMessageEventFileAndImage`, `chat.TestDownloadMessageResource`, `bridge.TestInboundAttachmentsReachLaunchAndInput`, `upstream.TestLaunchWithFilesSendsMediaBlocks` **+ live**: image `om_x100b7d0af01f54a0b130362916ab9b1` → `agent_input` seq 20 `media_ref art_betdkljfafa7lousci2qtbt2lu`; txt file `om_x100b7d0a96ce0ca4b3ec585fb553264` → seq 30 `media_ref art_thpqnwfakjdf7ca7ns7ojhefam`, agent read contents in seq 33 | upload + input blocks | **done (T + live)** |
| L3.5 | Subagent interactions are routed to the parent conversation | `bridge.TestReconcileUsesInteractionAgentForSubagentCard` **+ live**: parent `agt_ovseuif4drbx7pgroi5a52zhyi` spawned `helper` `agt_bvyxdcrombgqhjgs7cupuoma3y`; question `int_agrjxnmqwn6z7bzh4r7orwqusq` card sent in parent thread and resolved from chat; parent replied `子代理测试完成…` | card `agent_id` is the subagent; `upstream.TestOpenInteractionsParsesForm` asserts `include_subagents=true` | **done (T + live)** |
| L3.6 | A previously uploaded Word artifact can be reopened and modified after >30 minutes, then re-delivered | live: DM agent `agt_xrvsdk…` downloaded `art_agrjzo6rbzzhxnchf47ejggfci` (created 2026-12-22T07:51Z) at 2026-12-23T11:35Z (**27h44m later**), appended a second paragraph with `python-docx`, uploaded `art_agrkfmdiijysrp5i4qmxomy5ye`, and sent exactly one file `om_x100b7d8f6bb3f4acb3e3974384298ff` (`relay-word-v2.docx`); downloaded DOCX text contains `Relay Word Test`, the original sentence, and `第二次修改测试：距离首次创建超过 30 分钟，文件仍可继续修改。` | machine had been recycled and rebuilt; artifact storage preserved the file | **done (live)** |

## L4 — reliability

| ID | Claim | How | Evidence | State |
| -- | ----- | --- | -------- | ----- |
| L4.1 | SSE reconnect resumes from the stored cursor (three drops) | `bridge.TestRunStreamReconnectsAndResumes` (3 forced open failures), `TestNextBackoffCaps` | 3 failures then 3 successful opens; each reconnect passes the last consumed sequence; 3 in-order replies, no duplicates, cursor 5 | **done (T, deterministic 3-drop)** |
| L4.2 | Restart replays cursors and does not resend delivered messages | `bridge.TestRestartReplaysFromCursorWithoutRedelivery` (second Bridge on the same SQLite store), `TestReconcileOnceSweepsRunningAgents` **+ live**: image `b002e938` rollout at 2026-12-23T12:04:31Z; startup logs `stream open agent_id=agt_xrvsdk… after_sequence=134`, all 13 bound agents opened at their stored cursors | restart opens at `after_sequence=2`, delivers only seq 3, cursor 3; startup log proves live resume point; `consumeStream` now persists the cursor with `context.WithoutCancel` so shutdown cannot rewind it | **done (T + live startup)** |
| L4.3 | Missed `tool_call_update` is caught by the reconcile sweep | `TestReconcileSendsCardOncePerInteraction` | card posted from the durable list | **done** |
| L4.4 | Chat rate limiting is retried with backoff and `Retry-After` honored | `chat.TestSendTextParsesRetryAfter`, `bridge.TestFlushOutboxHonorsRetryAfter` | 30s not retried, 91s due | **done** |
| L4.5 | Outbox failure is bounded and marked `failed`, never silently dropped | `TestFlushOutboxRetriesThenGivesUp`, `TestOutboxBackoffCaps` | attempts + failed state | **done** |

## L5 — security and operations

| ID | Claim | How | Evidence | State |
| -- | ----- | --- | -------- | ----- |
| L5.1 | Logs never contain tokens or secrets | `redact.TestHandlerRedactsMessageAndAttrs`, `cmd/relay.TestNewLoggerRedactsSecrets` | scan of log output | **done** |
| L5.2 | Only allowlisted users can resolve interactions | `bridge.TestCardActionResolvesAndRefusesNonOperator` | non-operator gets `ErrNotOperator`, no upstream resolve | **done (T)** |
| L5.3 | Resolution actor records the clicking user | `bridge.TestCardActionRecordsOperatorAsActor` **+ live**: pod log `interaction resolved from chat … operator=ou_9bb4c8d42868e79251badc3b2f654757` | upstream actor tenant=`chat-tenant` user=clicking operator | **done (T + live)** |
| L5.4 | `/healthz` and `/readyz` behave; every other path 404s | `cmd/relay.TestProbeEndpoints` | status codes | **done** |
| L5.5 | Container runs non-root with a read-only root filesystem | manifest sets `runAsNonRoot`, read-only rootfs, dropped caps; image job confirms `nonroot:nonroot`; live pod `securityContext` shows `runAsNonRoot:true, runAsUser:65532, allowPrivilegeEscalation:false, readOnlyRootFilesystem:true, capabilities.drop:[ALL]` | pod spec | **done (manifest + image + cluster)** |

## L6 — delivery

| ID | Claim | How | Evidence | State |
| -- | ----- | --- | -------- | ----- |
| L6.1 | CI builds a static binary (`CGO_ENABLED=0`) | CI job `test` | `static binary confirmed` | **done** |
| L6.1b | Shipped image is distroless, shell-less and non-root, and its binary fails closed on missing configuration | CI job `image` | `no shell in image`, `image user: nonroot:nonroot`, expected config error | **done** |
| L6.2 | Image and manifest are shipped in one commit, digest pinned | image digest `sha256:83e06216…` pinned in `deploy/kustomization.yaml`; manifests published as an Flux OCI artifact `sha256:3061f94d…` | digest + artifact digest | **done** |
| L6.3 | Deployment reaches Ready and stays up 24h without intervention | M | **done**: Pod `chat-relay-54c68d5c98-9jh5z` created 2026-12-17T16:36:32Z, `Ready=True` since 16:36:44Z, container `startedAt=16:36:33Z`, `restarts=0` through 2026-12-18T17:00Z (>24h); Deployment `availableReplicas=1` since 16:36:44Z; 42 patrol samples from 20:29Z–16:59Z all `Running restarts=0` + `flux:True ReconciliationSucceeded` (earlier patrol lines were lost to workspace cleanup; no revision/image change occurred). Repeat on image `d00c8f46`: pod `startTime=2026-12-22T08:11:18Z`, `restarts=0` at `2026-12-23T08:30Z` (24h19m), 49/49 patrol samples `restarts=0` + `flux:True ReconciliationSucceeded`. `b002e938` was superseded by `d2d84c27` after ~19h20m, so no 24h result for it; `6abd3580` was superseded by `47b4bcde` after ~14h22m; `47b4bcde` completed 24h11m with 28/28 patrol samples normal | **done** |
| L6.4 | Rollback by digest succeeds and the probe turns green | Drill succeeded: pinned sha-tagged artifact `05cb6ae1` (image `e4637f6f`) -> Flux `ReconciliationSucceeded`, pod running the old image `e4637f6f`; restored to `d8b982ac` (image `777ad0c0`) afterwards | digest swap + probe | **done** |

## Real-tenant acceptance (human)

| ID | Script | State |
| -- | ------ | ----- |
| U1 | Mention the bot in the test group, get an answer | **done** — live runs 1/2 above (user mention `om_x100b7d03ba9604b4b1d0a36ba7e6f12` -> agent launched -> bot reply) |
| U2 | Reply in the same thread, confirm it is the same conversation | **done** — live run 7: topic root `om_x100b7dbb5f8d48a0b31da946b96a4c0`, thread reply `om_x100b7daac5aa14a4c129faeb5e8fb27` (`thread_id=omt_184d79dd2a4f1c9d`), relay key `chat:oc_9f5a…:thread:omt_184d79dd…` launched `agt_ovseu…`, distinct from main group agent |
| U3 | Trigger an approval, deny it with a reason, confirm the agent acknowledges | **done** — live run 6: interaction `int_agriqcemwb5mjof5k4aouvxooi`, reason `测试：不要在测试环境执行`, agent acknowledged in event 57 |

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


## Live run 5 — card form + dashboard refresh (2026-12-17 16:25–16:50 UTC)

Deployment: image `sha256:83e06216…`, artifact `sha256:3061f94d…` (auto-pinned by `scripts/release_pin.py`: app PR #60, k8s-platform PR #128); pod started 16:36:33Z, restarts=0.

| Step | Evidence |
| prompt (user) | text message `om_x100b7d75472fcca0b325a2d367dd0ad`: ask run_command hostname |
| open interaction | `int_agrijyh4ev3jfc2vhcptx53nhe` (`run_command`, permission) |
| form card sent | 16:41:34Z pod log `interaction card sent` -> `om_x100b7d75452a9130b2db0f053594699` (card JSON 2.0 with `form` + `reason_0` input) |
| dashboard-equivalent answer | `POST /agents/…/interactions/int_agrijyh…/resolve` -> HTTP 200 `resolved` with owner actor `ou_9bb4…` |
| reconciler refreshed card | 16:46:34Z pod log `interaction card closed interaction_id=int_agrijyh4ev3jfc2vhcptx53nhe state=resolved chat_message_id=om_x100b7d75452a9130b2db0f053594699` (PATCH succeeded) |
| startup stale-card sweep | 16:36:33–37Z pod restart reconcile closed 4 previously resolved cards: `int_agrigjxaxzyllix6ey4qvgfp5a`, `int_agrigtbm3j3nfbamx7j6gnlejy`, `int_agriiupcez5b3ngvdcwnlpgbwa`, `int_agriivzrmj4o5jx5qybnge5rau` |

Note: Feishu's message-history API returns a generic preview for interactive messages, so card verification used the Omnara interaction state plus relay logs (which log only after the PATCH succeeds).


## Live run 6 — deny with reason (2026-12-18 07:23–08:25 UTC)

| Step | Evidence |
| approval requested | Omnara API input `live-denynote-2` -> open interaction `int_agriqcemwb5mjof5k4aouvxooi` (`run_command` / `hostname`) |
| card sent | pod log `2026-12-18T07:26:35Z interaction card sent` -> `om_x100b7d7a4c61b4a8b4c56c4bff6e087` |
| operator click | resolution: `answers[0] = {option_indices:[1], text:"测试：不要在测试环境执行"}`; log `interaction resolved from chat … operator=ou_9bb4…` |
| agent saw the reason | event 56 `tool_result` structured_data `{"reason":"测试：不要在测试环境执行"}` |
| agent acknowledged | event 57 model output: `命令再次被拒绝，拒绝理由是：“测试：不要在测试环境执行”…` |

This closes L2.3/L2.4 live free-text form and U3. The first attempt in the same DM (interaction `int_agrinvaavnzllkktm5o7aruxnq`) had no reason text and the agent still stopped correctly; the second attempt proves the input is forwarded verbatim.

## 24h stability result (2026-12-18 17:00 UTC)

Final image `sha256:83e06216…`, Flux artifact `sha256:3061f94d…` (applied 2026-12-17 ~16:36Z).

| Check | Evidence |
| pod continuity | `chat-relay-54c68d5c98-9jh5z` created `2026-12-17T16:36:32Z`; container `startedAt=2026-12-17T16:36:33Z`; `restartCount=0` at `2026-12-18T17:00:30Z` (24h23m) |
| pod readiness | `Ready=True` / `ContainersReady=True` since `2026-12-17T16:36:44Z`; `PodScheduled=True` |
| deployment | `readyReplicas=1`, `availableReplicas=1`, `updatedReplicas=1`, observed generation 12/12 |
| Flux | current `Ready=True ReconciliationSucceeded`, applied `sha256:3061f94d…`; 42 consecutive patrol samples `20:29Z–16:59Z` all `flux:True ReconciliationSucceeded` |
| restarts / anomalies | max restarts over samples = 0; non-green samples = 0 |
| patrol gap | `/root/chat-relay-patrol.log` was truncated by workspace cleanup; the earliest surviving sample is 2026-12-17T20:29Z. Pod `startedAt`/Ready-condition timestamps cover the full 24h and prove continuity. |

Conclusion: **L6.3 satisfied** — the deployment reached Ready and stayed up for more than 24 hours with zero container restarts and no Flux Ready fluctuation in the surviving samples.

## L3.1 live note (2026-12-21 03:25 UTC)

The live selection/launch path was verified in a fresh group (`oc_ab3971f97a2daf37393af6be337d690a`): a profile-choice callback launched `agt_fb46c34wxnhnrduk6a47cbw7xq` with `aprf_agrhea624b377pcbyltlivg6fq` (`free-chat-profile`), bound the conversation and delivered `CHAT_OK`.

The first relay-generated selection card hit Feishu `99992402 field validation failed` because the `uuid` was 85 chars (limit 50). Fixed in PR #67 by hashing overlong UUIDs to a stable 33-char key (`chat.TestLongUUIDIsShortenedDeterministically`); the same callback/launch path was exercised live with an equivalent card.


## Live run 7 — topic thread + subagent approval (2026-12-22 03:04–03:06 UTC)

Deployment: image `sha256:00951bac…` (started 2026-12-22T02:15:42Z), profile `subagent-test` (`aprf_agrjw63xc53w5lyfarljkggt7q`) has no `machine_sources`, so no pool machine was consumed.

| Step | Evidence |
| thread root | group `oc_9f5a8d9126b92ef02eab2710fde95a73`, root `om_x100b7dbb5f8d48a0b31da946b96a4c0` |
| thread reply | user reply `om_x100b7daac5aa14a4c129faeb5e8fb27`, `thread_id=omt_184d79dd2a4f1c9d`, real mention entity `ou_3788…` |
| routing | pod log `profile selection card sent conversation="chat:oc_9f5a…:thread:omt_184d79dd…"` |
| selection | card `om_x100b7daac54c54b4b3e7bcd2ae25213` clicked `subagent-test`; pod log `agent launched from profile card agent_id=agt_ovseuif4drbx7pgroi5a52zhyi profile_id=aprf_agrjw63…` |
| subagent | parent spawned `helper` `agt_bvyxdcrombgqhjgs7cupuoma3y`; question `int_agrjxnmqwn6z7bzh4r7orwqusq` |
| card routing | pod log `interaction card sent interaction_id=int_agrjxnm… agent_id=agt_bvyx… chat_message_id=om_x100b7daade5e2480b10ff4a3e04b0fd` |
| resolution | option 0 clicked from chat; log `interaction resolved from chat … operator=ou_9bb4…` |
| parent result | parent event 9: `子代理测试完成：helper 已向您提出二选一问题，您选择了「选项一」。`; thread got final text `om_x100b7daadc07588cb1f9f95c73b7f65` |

This closes U2 and the live half of L3.5. The same run also proves the simulator profile launches without a machine pool slot.

## Resource pool configuration (native semantics, 2026-12-22)

- Project grants: `ui-b-pool` max 3, `ui-self-pool` max 3, `chat-self-pool` max 1 → **project peak 7 machines**.
- All three project grants set `delete_after_idle_minutes=30` (native override; `0` disables, minimum 5).
- Each profile with `machine_sources` gets one pool machine per launch; idle deletion only after no queued/active process. Local `/workspace` files are lost on deletion; Omnara events/artifacts remain.
- No-machine profile `subagent-test` is used for interaction testing; it consumes no pool capacity.


## L7 — relay-only functional parity (no upstream changes)

| ID | Claim | How | Evidence | State |
| -- | ----- | --- | -------- | ----- |
| L7.1 | Agent can proactively send text to its bound Feishu conversation | `bridge.TestToolWorkerPostMessage`, `TestToolWorkerNoConversationFailsTool`, upstream tool-call test | live tool call `tcl_agrjx72kxn3hbbwx7lrhk7w2qu` (`feishu_post_message`) completed; Feishu message `om_x100b7dabf50088a4b1b3686fe511162` = `TOOL_WORKER_OK` | **done (T + live)** |
| L7.2 | Agent can proactively send an artifact as a file | `bridge.TestToolWorkerPostFile` | live tool call `tcl_agrjyadpgf5zljnlgwpwkn5wq4` (`feishu_post_file`, artifact `art_agriixgznn7mvenfca6wv6ilii`) completed; file message `om_x100b7dab8e19eca0b0ae137ffa2edd1` | **done (T + live)** |
| L7.3 | Agent can fetch a historical Feishu file by message/key | `bridge.TestToolWorkerFetchHistoryFile` | live tool call `tcl_agrjyakrzn3sxnc7gpl76vhtui` (`feishu_fetch_file`) completed; event 69 fetched `test-upload.txt`, event 72 read content | **done (T + live)** |
| L7.4 | Scheduled threads (opening → profile launch → thread binding) | `config.TestParseSchedules`, `bridge.TestRunScheduleOnceLaunchesAndBinds`, `chat.TestMessageThread` **+ live**: pod log `scheduled thread started schedule=schedule-smoke thread_id=omt_184f891e01cf5c86 agent_id=agt_x5tmeqg3ong5rmd6eq7lq5ir6m`; opening `om_x100b7d9453bff…`; agent event 3 `SCHEDULED_OK`; reply `om_x100b7d945363…` | live schedule via `RELAY_SCHEDULES` / profile `relay-tools` (`aprf_agrjx2…`) | **done (T + live)** |

Live run 8 (2026-12-22 04:20–04:30 UTC), image `9017e6ba…`:
- DM agent config `acfg_agrjx2n…` includes `feishu_post_message`, `feishu_post_file`, `feishu_fetch_file`.
- Worker polled ready calls and submitted results; no relay restart/intervention.
- Target image `9017e6ba` started `2026-12-22T04:16:20Z`; current-image 24h summary scheduled `2026-12-23T04:30Z`.

| L7.5 | Group request "write a document", upload artifact, return one file | `store.TestArtifactClaimIsUniqueAndReleasable`, `bridge.TestReplyArtifactDoesNotDuplicate`, `bridge.TestToolWorkerDoesNotDuplicateClaimedArtifact` **+ live**: group `oc_55575fe…` created `relay-doc2.md`, one file message `om_x100b7d95bff…`; after single-path fix DM created `relay-doc4.md`, one file `om_x100b7d96214984b4b1fff8b8d5ee6de` | claim remains retry safety; tool_result artifacts are explicit-only | **done (T + live)** |
| L7.6 | `tool_result` artifacts are never auto-sent; only `feishu_post_file` sends them | `bridge.TestToolResultArtifactIsNotAutoSent` | same live `relay-doc4.md` run: only explicit file, no auto duplicate | **done (T + live)** |
| L7.7 | A relay restart inside a schedule interval does not create a duplicate scheduled thread | `bridge.TestScheduleFirstRunIsImmediate`, `TestScheduleRestartWaitsForRemainder`, `TestScheduleOverdueRunsOnceAtStartup`, `store.TestScheduleStateRoundTrip` | persisted `schedule_state.last_run`; restart resumes at `last_run + Every` (10m into an hour waits 50m), overdue runs once; image `189d55ae` deployed with `RELAY_SCHEDULES` cleared; startup log shows `relay ready agents=13` and no `scheduled thread started` on restart | **done (T + live deploy)** |

The remaining P1 parity items are not implemented by design for this single-project relay:
native Omara integration registration, OAuth/install flow, multi-IM, multi-tenant/HA, metrics/PVC backup.


## Live run 9 — scheduled thread (2026-12-22 04:51 UTC)

Deployment image `56e356a5…` (started 04:51:32Z) with `RELAY_SCHEDULES` configured (one schedule, profile `relay-tools`).

| Step | Evidence |
| scheduler startup | pod log `scheduled thread started schedule=schedule-smoke conversation=chat:oc_9f5a…:thread:omt_184f891e01cf5c86 thread_id=omt_184f891e01cf5c86 agent_id=agt_x5tmeqg3ong5rmd6eq7lq5ir6m` |
| opening | Feishu message `om_x100b7d9453bff0a4b2aab5d80bba369` = `SCHEDULE_SMOKE 定时任务根消息` |
| agent | `agt_x5tmeqg3ong5rmd6eq7lq5ir6m`, profile `aprf_agrjx2ncxf3vfnpfnegqos4aku` |
| output | agent event 3 `SCHEDULED_OK` -> Feishu message `om_x100b7d94536360b0b024bf894aff79c` |

This closes L7.4. The scheduler is configured by `RELAY_SCHEDULES`; no Omnara upstream changes were required.

## Current target image 24h

Image `56e356a5…` started `2026-12-22T04:51:32Z`; 30m patrol and 24h summary are being reconfigured for this image (summary at `2026-12-23T05:00Z`).


## Live run 10 — group document creation + artifact dedupe (2026-12-22 06:22–06:32 UTC)

Deployment image `8d51aa4f…` (dedupe build). Group `relay-tools-test` (`oc_55575fe4915d6ae09541812bb5b27272`) selected `relay-tools`; agent `agt_weodod7ubje63jyxiqdx3zaakm` created `/workspace/relay-doc2.md`, uploaded artifact, and called `feishu_post_file`.

Evidence:
- `run_command` permission `int_agrjzcgqlb3u3mzm4pkpbg64jq` resolved from/through the group flow.
- One file message only: `om_x100b7d95bff980b8b04c56f7904921b` (`relay-doc2.md`).
- The redundant path got tool result `artifact already delivered` (L7.5/dedupe).
- The earlier same flow on pre-dedupe image produced two file messages (`om_x100b7d95ca18…` and `om_x100b7d95cb4a…`), which is why the claim table was added.

## Current target image 24h result (2026-12-23 08:30 UTC)

Image `d00c8f46…` (single default profile `relay-tools`) started `2026-12-22T08:11:18Z`; summary read at `2026-12-23T08:30:19Z` (24h19m uptime).

| Check | Result |
| --- | --- |
| Pod continuity | same pod, `status.startTime=2026-12-22T08:11:18Z`, `phase=Running`, `restartCount=0` at 08:30Z |
| patrol samples | 49 samples from 2026-12-22T08:16:35Z to 2026-12-23T08:16:13Z, **all** `Running restarts=0` |
| Flux | 49/49 samples `flux:True ReconciliationSucceeded`; no Ready or reason fluctuation |
| anomalies | none |

Patrol source: `/root/chat-relay-patrol-d00c8f46.log` (49 × 3-line blocks). Pod `startTime` plus `restartCount=0` cover the 5-minute gap before the first sample and the 14-minute gap after the last.

Conclusion: **L6.3 satisfied for `d00c8f46`** — Ready and continuous for >24h with zero restarts and no Flux fluctuation. `13c530ed` removed the duplicate artifact producer; `d00c8f46` removed the test-profile selection card from new conversations. No investigation needed.

## Superseded image 6abd3580 (no 24h result)

`6abd3580` started `2026-12-25T09:28:07Z`; it was replaced by `47b4bcde` at `2026-12-25T23:50:32Z` (~14h22m uptime). `/root/chat-relay-patrol-6abd3580.log` starts at `2026-12-25T14:32:54Z` and contains only 5 `6abd3580` samples before the image switches to `d6a4edbb`, so it cannot certify 24h. All 38 surviving samples show `restarts=0` and `flux:True ReconciliationSucceeded`, but they span three images.

**L6.3 is not satisfied for `6abd3580`.** Current image is `47b4bcde` (started `2026-12-25T23:50:32Z`); its 24h patrol is scheduled for `2026-12-27T00:00Z`.

## Current image 47b4bcde 24h result (2026-12-27 00:00 UTC)

Image `47b4bcde…` started `2026-12-25T23:50:32Z`; checked at `2026-12-27T00:01Z` (24h11m uptime), same Pod, `restartCount=0`.

| Check | Result |
| --- | --- |
| Pod continuity | same pod, `startTime=2026-12-25T23:50:32Z`, `Running`, `restartCount=0` at 00:01Z |
| patrol samples | 28 samples from `2026-12-26T10:08:04Z` to `2026-12-26T23:38:04Z`, all `Running restarts=0`, image `47b4bcde` |
| Flux | 28/28 `flux:True ReconciliationSucceeded`; no Ready/reason fluctuation |
| anomalies | none |

The patrol log starts ~10h after the pod, but the pod `startTime` plus `restartCount=0` covers the gap; no image or revision change occurred during the 24h.

Conclusion: **L6.3 satisfied for `47b4bcde`** — Ready and continuous for >24h, zero restarts, no Flux fluctuation. This image adds the reply-to-bot topic continuation rule.

## Superseded image b002e938 (no 24h result)

`b002e938` started `2026-12-23T12:04:31Z`, then was replaced by `d2d84c27` when PR #102 pinned the image at `2026-12-24T07:24:38Z` (~19h20m uptime). The patrol file `/root/chat-relay-patrol-b002e938.log` starts `2026-12-25T01:43:15Z`, i.e. after the replacement, and records no image digest; it cannot certify `b002e938`.

**L6.3 is not satisfied for `b002e938`** because it did not reach 24h. The last completed 24h remains `d00c8f46`. Current image `6abd3580` started `2026-12-25T09:28:07Z`; its 24h patrol is scheduled for `2026-12-26T09:30Z`.



## Worker machine image + pool (2026-12-24)

- Image: `swr.cn-north-9.myhuaweicloud.com/link-seek/omnara-relay-worker@sha256:9adbc8738c433c4634a0af6b0bd66cf6f500bf1f89b9c96d5e346836ad664c7a` (derived from `omnara-machine-test:0.2.38`, adds python3, python-docx, python-pptx, openpyxl, pypdf, poppler-utils, qpdf, git/jq/rg).
- Pool `relay-worker-pool` `mpo_agrklvjp7j4ydgh75icb2v6hxm` (kubernetes, 1 CPU / 2048 MB, max 3); project grant `pmpg_agrklvkxdzzctbduuzzpmtxlme` with `delete_after_idle_minutes=30`.
- `relay-tools` profile `aprf_agrjx2ncxf3vfnpfnegqos4aku` moved to config `acfg_agrklvmfs546nhxkbvxmmhrw5a`, compiled `machine_pool_id=mpo_agrklvjp7j4ydgh75icb2v6hxm`.
- Cleanup 2026-12-24: deleted test projects `k8s-test*` and `Default`, old pools `ui-b-pool`, `ui-self-pool`, `chat-self-pool`, `poc-self-a-pool`, `poc-remote-b-pool4`, and test profiles `ui-agent`, `free-chat-profile`, `subagent-test`; org now has only project `free-chat`, profile `relay-tools`, pool `relay-worker-pool`, and no idle machines.
- Existing agents migrated in place: 7 relay-tools group agents plus the DM agent (`agt_xrvsdk…`, profile `aprf_agrhjrtd…`) were updated to config `acfg_agrklvmfs546nhxkbvxmmhrw5a`; post-check `active agents still on old config: 0`.
- Live check: agent `agt_weymmyqgubefhhi6d5evtlxm5u` launched from the profile; machine Pod `omnara-mch-sjczomtdnfjyflu3625aogvgge` (machine `mch_agrklv4srb33xhzl2274ds3tem`) ran the worker image, not `buildpack-deps`; `python3 -c "import docx, pptx, openpyxl; print('WORKER_PY_OK')"` returned `WORKER_PY_OK` with exit 0 and no package install.

## Live run 11 — single-path document delivery (2026-12-22 07:28 UTC)

Image `13c530ed…` (07:26:15Z) with `tool_result` artifacts no longer auto-sent.

- DM agent `agt_xrvsdk…` created `/workspace/relay-doc4.md`, uploaded artifact `art_agrjzkarufznrjj4dxg5pc72nu`.
- `storage_upload` tool_result event 85 carries the `media_ref`, but the stream does not enqueue it.
- `feishu_post_file` tool result event 87 sent exactly one file: `om_x100b7d96214984b4b1fff8b8d5ee6de` (`relay-doc4.md`).
- The agent needed a new machine because the previous 30m-idle machine had already been deleted; it created `mch_agrjzjyc4b4i5gfbyeu6j23jwe` from `ui-self-pool`, which also confirms idle deletion/reprovisioning.
