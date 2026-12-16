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
| L1.1 | Mention in a group launches exactly one agent | T: routing table test + E | agent id bound to key | pending |
| L1.2 | Second message in the same thread feeds the same agent | T | no second launch, input idempotency key | pending |
| L1.3 | A different thread in the same group gets its own agent | T | two distinct bindings | pending |
| L1.4 | Direct message starts and continues one agent | T + E | binding `dm:` | pending |
| L1.5 | Duplicate delivery of the same event is a no-op | T | `processed_events` single row | pending |
| L1.6 | Long output is split at platform limits and keeps code blocks intact | T | chunk boundaries + reassembled text equal | pending |
| L1.7 | Empty or error output does not spam the chat | T | no outbox row | pending |
| L1.8 | Bot removed from a group does not crash the relay | T | error logged, worker continues | pending |

## L2 — interactions

| ID | Claim | How | Evidence | State |
| -- | ----- | --- | -------- | ----- |
| L2.1 | Permission card renders title, context and Allow/Deny | T (card JSON snapshot) + E | card payload | pending |
| L2.2 | Allow resolves with option 0 and the agent continues | T + E | interaction state `resolved`, next output | pending |
| L2.3 | Deny with a reason forwards the text upstream | T | resolve body includes `text` | pending |
| L2.4 | Question cards render single, multi and free-text forms | T | card JSON variants | pending |
| L2.5 | Answering in the upstream dashboard first leaves the card read-only | M + T | card refreshed, no overwrite | pending |
| L2.6 | Canceled interaction closes the card | T | card replaced with canceled state | pending |
| L2.7 | Double click resolves once; the second attempt gets 409 and a refresh | T | two resolves, one effective | pending |
| L2.8 | Non-operator clicks are rejected | T | toast returned, no upstream call | pending |

## L3 — profiles and files

| ID | Claim | How | Evidence | State |
| -- | ----- | --- | -------- | ----- |
| L3.1 | Multiple profiles produce a selection card, launch waits for the choice | T + E | launch happens after selection | pending |
| L3.2 | Selection expires and a late click is rejected | T | expiry timestamp checked | pending |
| L3.3 | Agent artifacts are sent as file messages | T + E | file key + message id | pending |
| L3.4 | User-sent files and images reach the agent | T + E | upload + input blocks | pending |
| L3.5 | Subagent interactions are routed to the parent conversation | T | reconcile includes subagent scope | pending |

## L4 — reliability

| ID | Claim | How | Evidence | State |
| -- | ----- | --- | -------- | ----- |
| L4.1 | SSE reconnect resumes from the stored cursor (three drops) | T + M | reconnect log lines with sequence | pending |
| L4.2 | Restart replays cursors and does not resend delivered messages | M | outbox states + no duplicate ids | pending |
| L4.3 | Missed `tool_call_update` is caught by the reconcile sweep | T | pending interaction found | pending |
| L4.4 | Chat rate limiting is retried with backoff and `Retry-After` honored | T | attempt timestamps | pending |
| L4.5 | Outbox failure is bounded and marked `failed`, never silently dropped | T | attempts + state | pending |

## L5 — security and operations

| ID | Claim | How | Evidence | State |
| -- | ----- | --- | -------- | ----- |
| L5.1 | Logs never contain tokens or secrets | T (redaction table) | scan of test output | pending |
| L5.2 | Only allowlisted users can resolve interactions | T | rejection path covered | pending |
| L5.3 | Resolution actor records the clicking user | T + E | upstream actor id | pending |
| L5.4 | `/healthz` and `/readyz` behave; every other path 404s | T | status codes | pending |
| L5.5 | Container runs non-root with a read-only root filesystem | M (deploy manifest) | pod spec | pending |

## L6 — delivery

| ID | Claim | How | Evidence | State |
| -- | ----- | --- | -------- | ----- |
| L6.1 | CI builds a static binary (`CGO_ENABLED=0`) | CI job | `ldd` output empty | pending |
| L6.2 | Image and manifest are shipped in one commit, digest pinned | PR diff | digest + manifest | pending |
| L6.3 | Deployment reaches Ready and stays up 24h without intervention | M | uptime + restart count | pending |
| L6.4 | Rollback by digest succeeds and the probe turns green | M | digest swap + probe | pending |

## Real-tenant acceptance (human)

| ID | Script | State |
| -- | ------ | ----- |
| U1 | Mention the bot in the test group, get an answer | pending |
| U2 | Reply in the same thread, confirm it is the same conversation | pending |
| U3 | Trigger an approval, deny it with a reason, confirm the agent acknowledges | pending |

Sign-off: a row moves to done only with the evidence column filled in the same PR or the
release record.
