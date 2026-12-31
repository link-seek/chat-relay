# IM provider abstraction (RFC)

Status: accepted, interface-only phase.

## Decision

`chat-relay` keeps one bridge/agent core and treats each IM as an adapter behind
`internal/im.Provider`. Feishu is the first implementation. We do **not** add a
WeCom implementation until the interface has been exercised by the Feishu
adapter and contract tests.

## Contract

- `Provider`: name, inbound `Start`, `Sender`, `Files`, `Cards`, `Capabilities`.
- `Message`: provider, event, chat, thread/root/parent, sender, text, mentions,
  attachments.
- `Target`: chat/thread/reply message for outbound sends.
- `Card`: opaque provider-rendered JSON; `CardBuilder` owns rendering.
- `Capabilities`: `Threads`, `Cards`, `EditableCards`, `GroupInboundFiles`,
  `OutboundFiles`, `Streaming`, `MaxTextBytes`.
- `Key`: `<provider>:chat:<chat-id>[:thread:<thread-id>]` or `<provider>:dm:<id>`;
  legacy `chat:`/`dm:` keys are read as Feishu.

## Provider capability matrix

| Capability | Feishu | WeCom smart robot |
| --- | --- | --- |
| Threads | yes | no |
| Group inbound files | yes | no (files only in single chat) |
| Group inbound messages | all / mention / reply-to-bot | @ only |
| Cards | interactive card | template card |
| Editable cards | yes | limited |
| Native streaming | no (text chunks) | yes |
| Long connection | yes | yes (WebSocket) |

## Rules

- Bridge imports `internal/im`, never a provider package.
- A provider owns protocol parsing, card rendering, file transfer and
  acknowledgement deadlines.
- A deployment runs one provider at a time; multi-provider routing is deferred.
- Existing Feishu behavior must remain unchanged during the adapter migration.
- Unsupported capabilities must return typed errors, never silently no-op.

## Phases

1. `internal/im` contract (this change): types, interfaces, key parsing, tests.
2. Feishu adapter: move `internal/chat` behind `internal/im/feishu`; bridge
   migrated; behavior regression tests.
3. Contract tests: `imtest` suite; Feishu passes; future providers skip
   unsupported capabilities.
4. WeCom smart robot adapter: WS transport, @-only group handling, template
   cards, single-chat files.
5. Optional single-process multi-provider registry and provider-prefixed DB
   migration.

## Non-goals

- Abstracting reactions, presence, history, read receipts or every platform
  message type.
- Writing a WeCom implementation in phase 1.
- Multi-tenant routing.
