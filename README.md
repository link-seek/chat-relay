# chat-relay

A long-running relay service between a chat platform and an agent platform: it receives
messages over an outbound long connection, launches or feeds agents, streams their output
back into the originating conversation, and renders approvals as interactive cards.

No public ingress is required: the service connects outbound to the chat platform's
persistent-connection endpoint, and outbound to the agent platform's HTTP API.

Status: **M0 — skeleton, configuration, state store, CI.**

## Architecture

```
chat platform  <-- long connection (outbound) --+
                                                |
                                         [ internal/chat ]   events in, messages/cards out
                                                |
                                         [ internal/bridge ]  routing, idempotency, mapping
                                                |
                                    +-----------+-----------+
                                    |                       |
                          [ internal/store ]        [ internal/upstream ]
                            local SQLite              HTTP API + SSE
                                                          |
                                                  agent platform
```

Detailed design: [`docs/design.md`](docs/design.md).
Acceptance matrix: [`docs/acceptance.md`](docs/acceptance.md).

## Build

```sh
CGO_ENABLED=0 go build -trimpath -ldflags="-s -w" -o relay ./cmd/relay
```

The resulting binary is static and runs on `gcr.io/distroless/static`.

The long-connection SDK module path is pinned in `go.mod`; everything else uses the
standard library.

## Run

All configuration comes from the environment; see [`.env.example`](.env.example).
Startup fails fast and names the missing key.

```sh
./relay
```

The process exposes only two HTTP endpoints on `RELAY_HTTP_ADDR`:

- `GET /healthz` — liveness
- `GET /readyz` — readiness (store opened, migrations applied)

## Repository layout

```
cmd/relay/          entry point, lifecycle, health endpoints
internal/config/    environment -> typed configuration
internal/store/     SQLite schema and queries (conversation mapping, dedup, cursors, outbox)
internal/upstream/  agent platform client: launch, inputs, events, SSE, interactions
internal/chat/      chat platform adapter: long connection, event parsing, message/card sending
internal/bridge/    orchestration: routing, thread mapping, card rendering, reconciliation
docs/               design and acceptance documents
deploy/             Kubernetes manifests shipped with the image digest
```

## Testing

```sh
go vet ./...
go test ./... -race
```

Tests never touch the network: upstream and chat HTTP API calls are exercised against
`httptest` fakes, and the store runs against a temporary SQLite file.

## Contributing

Issues are welcome. Pull requests are not accepted, to keep licensing and maintenance
under a single owner.

## License

Licensed under **PolyForm Noncommercial 1.0.0** — noncommercial use only.
See [LICENSE](LICENSE).
