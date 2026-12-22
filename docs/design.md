# Design

A relay between a **chat platform** (the front end people type into) and an **agent
platform** (the back end that runs agents). The relay is a single long-running process.

## Goals

- A user mentions the bot in a group, or sends it a direct message, and gets an agent
  working on that conversation.
- Follow-up messages in the same conversation reach the same agent.
- Agent output comes back as chat messages; approvals and questions come back as
  interactive cards, answerable from the chat.
- The process survives disconnects, restarts and missed event hints without duplicating
  messages or losing pending approvals.
- One static binary, no system dependencies, no inbound network exposure.

## Non-goals

- Multi-tenant hosting. One deployment serves one chat tenant and one upstream project.
- Administering the chat platform's console or the upstream platform's configuration.
- Being an agent runtime. The relay never runs models or tools itself.
- Horizontal scaling. One replica owns the connection and the local database.

## Topology

```
                    outbound only
  chat platform  <───────────────>  relay  ───────────────>  agent platform
   (long conn)                    (this process)             (HTTP + SSE)
```

There is **no inbound webhook**: the relay dials the chat platform's persistent-connection
endpoint (official SDK, module pinned in `go.mod`). Consequence: no public DNS, no TLS
termination, no signature/encryption handling for inbound traffic, and the deployment
needs nothing but egress.

The only listening socket is a probe server (`RELAY_HTTP_ADDR`) exposing `/healthz` and
`/readyz`.

## Components

| Package | Responsibility |
| ------- | -------------- |
| `internal/config` | Environment → typed struct. Fails fast, naming the missing key. |
| `internal/store` | SQLite (pure-Go driver) schema and queries: conversation mapping, event dedup, SSE cursors, interaction cache, outbox. |
| `internal/upstream` | Agent platform client: launch, inputs, event history, SSE stream, interactions list/resolve. |
| `internal/chat` | Chat adapter: long-connection client, event → internal event (text/file/image), resource download, message/card/file sending, card callback normalization. |
| `internal/bridge` | Orchestration. Owns routing and idempotency; depends on the two interfaces above, not on their vendor SDKs. |

`internal/bridge` imports only small internal interfaces (`chat.Sender`, `upstream.Client`,
`store.Store`), so the transport layer can be replaced without touching business rules.

## Conversation model

A **conversation key** identifies where a person is talking, and maps to exactly one agent.

| Chat shape | Conversation key |
| ---------- | ---------------- |
| Group message in a threaded (topic) chat | `chat:<chat_id>:thread:<root_message_id>` |
| Group message in a plain chat | `chat:<chat_id>` — one agent per group; a per-message key would launch a new agent for every mention (and exhaust machine pools) |
| Direct message | `dm:<chat_id>` |
| Slash-style command in a conversation | same key as that conversation |

Rules:

1. On the first message for an unknown key, launch an agent with
   `Idempotency-Key: launch:<key>:<first_event_id>` and bind the returned agent id.
2. Later messages post to `agents/{id}/inputs` with `Idempotency-Key: input:<event_id>`.
3. Every message is attributed with an actor so upstream records who spoke:
   `{"provider_tenant_id":"<chat tenant>","provider_user_id":"<user id>"}`.
4. `/new` archives nothing; it simply unbinds the key so the next message launches a fresh
   agent. `/stop` cancels the current turn. `/status` reports agent state and open
   interactions.

### Profiles and attachments

- Without `UPSTREAM_PROFILES` (or with a single entry), a new conversation launches with
  `UPSTREAM_PROFILE_ID`. With `UPSTREAM_PROFILES=name=id,name=id` (>1 entry), the first
  message is stored as a `pending_launches` row (1 hour TTL) and answered with a selection
  card; an allowlisted operator's click launches the chosen profile. Attachments are
  downloaded only after the choice.
- Inbound `file` and `image` messages carry `file_key`/`image_key`. The bridge downloads
  `GET /im/v1/messages/{message_id}/resources/{key}?type=file|image`, then sends each as a
  `media` block (`media_type`, `filename`, base64 `data`) alongside any text. Limits:
  20 files/input, 10 MiB/file, 24 MiB combined.


### Relay-only tool and schedule parity

To match Slack integration behavior without changing Omnara upstream, the relay implements
three custom tools as a worker against Omnara's public tool-call API:

- `feishu_post_message` → `SendText` to the agent's bound conversation
- `feishu_post_file` → download an artifact and `SendFile`
- `feishu_fetch_file` → download a historical message resource and return a `media` block

The worker polls `GET /tool-calls?state=ready&type=custom`, resolves `agent_id` through
SQLite, executes one action and submits `POST /agents/{id}/tool-calls/{call}/result`.
`RELAY_SCHEDULES` (optional JSON) drives scheduled topic roots: send opening message,
resolve the thread id, launch the selected profile and bind `chat:<chat_id>:thread:<id>`.
### Resource pools

The relay never provisions machines itself. A profile's `machine_sources` asks Omnara for
pool capacity at launch (one machine by default; `max_machines` is the agent's ceiling).
This project has three native pool grants: `ui-b-pool` max 3, `ui-self-pool` max 3 and
`chat-self-pool` max 1, so the project peak is 7 machines. All three grants set the native
`delete_after_idle_minutes` override to 30; idle deletion waits for no queued/active process
and frees the slot. Machine-local files are lost when the machine is deleted; conversation
events and artifacts remain in Omnara. A profile with no `machine_sources` (for example
`subagent-test`) launches without consuming a pool slot and is useful for interaction-only
tests.

- Agent timelines reference stored bytes with `{"type":"media_ref","artifact_id":"art_…"}`
  blocks. The stream consumes `model_output` and `tool_result` media refs, queues a
  `kind: "file"` outbox row, downloads artifact metadata + content (`GET
  /agents/{id}/artifacts/{id}` and `/content`), uploads via `POST /im/v1/files`, and posts a
  `file` message. Artifact cap is 30 MiB.
- Open interactions are listed with `include_subagents=true`; each card stores the
  interaction's own `agent_id` so a subagent approval resolves against the subagent while
  the card and subsequent output remain in the parent conversation.

## Upstream contract

Paths are relative to `UPSTREAM_BASE_URL` and the `orgs/{org}/projects/{project}` prefix.
Every request carries `Authorization: Bearer $UPSTREAM_API_TOKEN`.

| Purpose | Request |
| ------- | ------- |
| Launch | `POST /agents` — body `{"profile": ID, "name": ..., "initial_input": {"content_blocks":[...],"actor":{...}}}`; header `Idempotency-Key`. `201` first success, `200` on replay with only the current agent. |
| Send input | `POST /agents/{id}/inputs` — body `{"content_blocks":[...],"actor":{...}}`; header `Idempotency-Key`. `201` accepted, `409` on conflicting replay. |
| Content blocks | Text: `{"type":"text","text":...}`. Attachment: `{"type":"media","media_type":"image/png","filename":"chart.png","data":"<base64>"}`. Upstream stores media as an artifact and the timeline exposes `{"type":"media_ref","artifact_id":"art_…"}`. |
| History | `GET /agents/{id}/events?after_sequence=N&limit=100` |
| Stream | `GET /agents/{id}/events/stream?stream_deltas=true` with `Last-Event-ID` for resume |
| Artifacts | `GET /agents/{id}/artifacts/{artifact_id}` (metadata) and `GET /agents/{id}/artifacts/{artifact_id}/content` (immutable bytes) |
| Interactions | `GET /agents/{id}/interactions?state=open&include_subagents=true` (form in `request`) |
| Resolve | `POST /agents/{id}/interactions/{iid}/resolve` — body `{"answers":[{"option_indices":[...],"text":"..."}],"actor":{...}}` |

### Streaming semantics

- SSE event names: `agent_input`, `model_output`, `tool_result`, `context_checkpoint`,
  `tool_call_update`, `model_output_delta`, `error`.
- Only saved events carry an SSE `id` (their sequence). Reconnect with `Last-Event-ID` to
  resume; deltas lost while disconnected are not replayed, the final `model_output` is.
- `model_output_delta` is a preview only. The relay renders progress out of it, but only
  `model_output` text becomes a chat message.
- `tool_call_update` frames carry `interaction_update` (id, kind, state). They are
  best-effort and may arrive out of order or be missed → reconciliation is mandatory.
- On `error` frame the server closes the response: retry only on `service_unavailable`.

### Interaction semantics

- `request` = `{title, context:[{label,value}], questions:[{prompt, options:[{label,
  allows_text?}], multiple?}]}`.
- Permission forms always have exactly one question: option 0 `Allow`, option 1 `Deny`
  (`Deny` allows free text, which becomes the model-visible reason).
- Resolution is **first writer wins**: the same answers replayed return `200`; different
  answers, or answers to a canceled interaction, return `409` (`idempotency_key_conflict`).
- Interactions cancel when the guarded work is canceled (input with
  `cancel_open_interactions`, `/stop`, archive). Cancellation must close the card in chat.

## Data model

SQLite, WAL mode, single writer. All timestamps stored as UTC seconds.

```sql
CREATE TABLE conversations (
  key         TEXT PRIMARY KEY,          -- chat:...:thread:... | dm:...
  agent_id    TEXT NOT NULL,
  profile_id  TEXT NOT NULL,
  created_at  INTEGER NOT NULL
);

CREATE TABLE processed_events (
  event_id    TEXT PRIMARY KEY,          -- chat platform event id
  agent_id    TEXT,
  created_at  INTEGER NOT NULL
);

CREATE TABLE interactions (
  id          TEXT PRIMARY KEY,          -- upstream interaction id
  agent_id    TEXT NOT NULL,
  conversation TEXT NOT NULL,
  message_id  TEXT,                      -- chat message id of the card
  kind        TEXT NOT NULL,             -- permission | question
  state       TEXT NOT NULL,             -- open | resolved | canceled
  updated_at  INTEGER NOT NULL
);

CREATE TABLE cursors (
  agent_id      TEXT PRIMARY KEY,
  last_sequence INTEGER NOT NULL
);

CREATE TABLE outbox (
  id          INTEGER PRIMARY KEY AUTOINCREMENT,
  conversation TEXT NOT NULL,
  payload     TEXT NOT NULL,             -- text send or artifact file send (kind=file)
  state       TEXT NOT NULL,             -- pending | sent | failed
  attempts    INTEGER NOT NULL DEFAULT 0,
  next_at     INTEGER NOT NULL
);

CREATE TABLE pending_launches (
  conversation TEXT PRIMARY KEY,
  chat_id      TEXT NOT NULL,
  text         TEXT NOT NULL,
  actor_tenant TEXT NOT NULL,
  actor_user   TEXT NOT NULL,
  event_id     TEXT NOT NULL,
  message_id   TEXT NOT NULL DEFAULT '', -- source message for deferred attachment download
  attachments  TEXT NOT NULL DEFAULT '[]',
  expires_at   INTEGER NOT NULL
);
```

Why an outbox: outbound sends must survive a crash between "agent produced text" and
"chat API accepted it". Insert → send → mark sent; a worker retries `pending` rows with
exponential backoff.

## Flows

**Inbound message.** Event arrives → dedupe by `event_id` → parse mentions/thread and
attachments → compute conversation key → look up binding → download attachments → launch
or post input with text/media blocks → record cursor → ack.

**Outbound stream.** One goroutine per bound agent keeps a SSE connection. `model_output`
text is appended to the outbox for that conversation; `model_output` media refs auto-queue a file row (tool_result artifacts are explicit-only); the outbox worker downloads/upload/posts them and
records the chat message id. `tool_call_update` with `interaction_update` triggers a
reconcile pass for that agent rather than trusting the frame.

**Interaction.** Reconcile lists open interactions, renders a card per interaction (one
`message_id` recorded), and posts it. Questions with an `allows_text` option wrap their
buttons in a JSON 2.0 form container with an optional `reason_<q>` input; the callback's
`form_value` is forwarded as the answer text. A card callback is validated against
`RELAY_OPERATOR_IDS`, then resolved upstream with the actor of the clicking user. On
success the callback response carries a read-only replacement card (`card.type: raw`);
on `409` the card is refreshed from the all-states interaction list and returned
read-only. Reconcile also compares cached open cards with all upstream states and PATCHes
stale cards read-only when an interaction was resolved in the dashboard or canceled.

**Reconcile.** Every `RELAY_RECONCILE_INTERVAL` (default 5m) and on startup: for each
bound agent, compare stored open interactions with upstream, re-render stale cards, and
flush cursors. Stream hints are treated as accelerators only.

## Reliability

| Failure | Response |
| ------- | -------- |
| SSE disconnect | Reconnect with exponential backoff (1s..60s, jitter), `Last-Event-ID` from `cursors`. |
| Missed `tool_call_update` | Periodic reconcile catches open interactions; hints never required for correctness. |
| Chat send failure / rate limit | Outbox retry with backoff; `429` waits `Retry-After`; permanent errors mark `failed` and log once. |
| Duplicate chat event delivery | `processed_events` insert is the gate; duplicates are dropped. |
| Duplicate upstream input | Per-event `Idempotency-Key`; replay is harmless. |
| Process restart | Startup reconcile + cursor replay; outbox drains; no duplicate messages because each send is marked before the next retry window. |
| Upstream 409 on resolve | Treat as "someone else answered": refresh card, do not retry blindly. |

Process lifecycle: `errgroup` over the long connection, stream workers, outbox worker and
reconcile ticker. Any critical task returning an error triggers shutdown and lets the
orchestrator restart the pod — a partially alive relay is worse than a restarting one.

## Security

- Credentials only from the environment; nothing secret in logs, errors, or the database.
  Log redaction helper strips `Authorization` values and tokens from formatted payloads.
- Card callbacks are authorized: only ids in `RELAY_OPERATOR_IDS` may resolve interactions.
  Everyone else gets an ephemeral "not allowed" toast response.
- The probe server binds `RELAY_HTTP_ADDR`, serves only `/healthz` and `/readyz`, and
  returns 404 for everything else.
- Container runs non-root, read-only root filesystem, with the SQLite file on a writable
  volume.

## Observability

- Structured `slog` JSON on stdout: `event`, `conversation`, `agent_id`, `interaction_id`,
  `chat_message_id`, plus durations for upstream calls.
- `/readyz` fails until migrations complete; `/healthz` is process liveness only.
- Counters to add in M4: messages sent/failed, stream reconnects, reconcile findings.

## Testing

- `internal/store`: dedup, cursor monotonicity, outbox ordering and backoff against a
  temporary database.
- `internal/upstream`: `httptest` server asserting method, path, idempotency header, body
  shape; SSE parser tests over a scripted stream, including resume headers.
- `internal/chat`: event parsing from recorded fixtures; card JSON snapshot tests.
- `internal/bridge`: table-driven routing tests with fake sender/client/store, including
  inbound attachment launch/input, deferred profile-choice download, artifact file outbox
  delivery and stream media_ref handling.
- Everything runs offline; CI sets `CGO_ENABLED=0` to prove the static build.

## Deploy

Single replica. `deploy/` holds the Kubernetes manifests, shipped in the same commit as
the image digest they pin. Volume claim for `RELAY_DB_PATH`; image on
`gcr.io/distroless/static`; probes hit `/healthz` and `/readyz`; no Service exposure.

## Naming conventions

The repository is intentionally provider-agnostic: packages, docs, environment variables
and log fields use `chat` and `upstream`. Provider identifiers appear only where a
protocol requires them (the SDK module path in `go.mod`, HTTP paths, and payload keys
defined by the upstream API).

## Open questions

1. Thread roots: some group types have no thread concept; the fallback key is the
   conversation alone, which means one agent per group. Acceptable for now.
2. Attachments are sent as generic `stream` file messages (not inline image messages) and
   are capped at 30 MiB by the chat platform; larger artifacts are dropped after outbox
   retries are exhausted.
3. Multi-replica scaling would require moving the store to a shared database and
   partitioning connections; explicitly out of scope.
