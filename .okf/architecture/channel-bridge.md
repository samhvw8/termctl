---
type: Architecture
title: Pluggable Channel Bridge (Slack, MS Teams, Telegram, Bun/TS)
description: Five-brick modular chat bridge connecting external chat platforms through durable inbound/outbound queues into supervisor scopes or main panes.
tags: [architecture, channel, plugin, telegram, teams, bun, queue]
status: stable
generated: { by: human:sam, at: '2026-12-18T07:45:00+07:00' }
sources:
  - id: store
    resource: internal/harness/channel.go
    title: ChannelStore threads, routes, allowlist, and outbox queue
  - id: control
    resource: internal/harness/control.go
    title: ControlPlane inbound QueueMsg delivery and standalone flusher
  - id: supervisor
    resource: internal/channel/supervisor.go
    title: Shape 1 stdio NDJSON plugin supervisor and webhook router
  - id: web-channels
    resource: internal/web/channels.go
    title: Shape 2 HTTP/SSE endpoints and /hooks/{adapter} webhook ingress
  - id: telegram
    resource: cmd/termctl-chan-telegram/main.go
    title: Zero-dep Go Telegram Bot plugin
  - id: teams
    resource: cmd/termctl-chan-teams/main.go
    title: Zero-dep Go dual-mode MS Teams plugin
  - id: sdk-ts
    resource: plugins/sdk-ts/index.ts
    title: Zero-dep Bun/TypeScript runtime plugin SDK
---

# Five Lego bricks

1. **Channel kernel (`channels.json`):** `ChannelStore` binds each external chat or topic thread to a deterministic `chan:<adapter>-<6hex>` identifier (`internal/harness/channel.go`) and backs replies (`harness-ops msg chan:<id> "..."`) with a durable `outbox` queue (`withFlock`, `claim_pid` lease, exponential backoff up to 8 attempts, dead-lettering, and claim-check blob files in `channels-blobs/`).[^store]
2. **Dual plugin connector:**
   - **Shape 1 (`stdio` NDJSON):** `channel.Bridge` (`internal/channel/supervisor.go`) supervises plugins configured in `~/.config/termctl/channels.toml` (or drop-in executables / `*.ts` under `~/.config/termctl/channels/`), exchanging `ready`, `inbound`, `send`, `ack`, `nack`, `http`, `http_res`, and `log` JSON lines.[^supervisor]
   - **Shape 2 (`HTTP + SSE`):** `harness-ops serve` exposes authenticated `GET /api/channels`, `POST /api/channels/inbound`, `GET /api/channels/outbox/stream`, `POST /api/channels/outbox/claim`, `/ack`, `/nack`, plus `POST /hooks/{adapter}` forwarding webhook HTTP traffic to a running plugin.[^web-channels]
3. **Fail-closed policy & Scope routing:** `ChannelStore.ReceiveInbound` refuses unconfigured routes and non-allowlisted senders/chats with `CodeGuard`, deduplicates `event_id` for 24h, strips terminal CSI/OSC/control bytes (`SanitizeTerminalText` / `SanitizeChannelBody`), and targets a durable `Scope` (e.g. `supervisor`) or explicit pane address.[^store]
4. **Standalone main-pane flusher:** `ControlPlane.DeliverInboundChannel` pushes messages through `Tasks.QueueMsg` (`d.Notices`, idle + no-draft gate, `batch-window`), tagged `— chan:<id> via harness-ops`. When no watcher runs on a standalone main pane, `Bridge` ticks `ControlPlane.FlushPendingChannelNotices` so queued messages still dequeue cleanly when the pane goes idle.[^control]
5. **Platform plugins:** zero-dep Go binaries (`termctl-chan-telegram` with long polling or secret-token webhook, topic threads, and `429 retry_after`; dual-mode `termctl-chan-teams` supporting Outgoing Webhook HMAC + Workflows replies or Azure Bot Framework RS256 JWKS JWT + OAuth2 + `serviceUrl` SSRF check) plus zero-dep Bun/TypeScript SDK (`plugins/sdk-ts/index.ts`).[^telegram][^teams][^sdk-ts]

# Security boundaries

- Inbound events require an explicit route allowlist (`allowed_users`, `allowed_chats`, or `allow_all`), failing closed (`CodeGuard`) and journaling `channel.denied` otherwise.[^store]
- `/hooks/{adapter}` enforces a 1 MiB body limit; MS Teams validates constant-time HMAC-SHA256 or Bot Framework RS256 JWKS JWTs and restricts `serviceUrl` to HTTPS Microsoft Bot/Teams domains (`*.botframework.com`, `*.trafficmanager.net`, `*.teams.microsoft.com`) to prevent OAuth2 bearer token SSRF.[^web-channels][^teams]

[^store]: internal/harness/channel.go
[^control]: internal/harness/control.go
[^supervisor]: internal/channel/supervisor.go
[^web-channels]: internal/web/channels.go
[^telegram]: cmd/termctl-chan-telegram/main.go
[^teams]: cmd/termctl-chan-teams/main.go
[^sdk-ts]: plugins/sdk-ts/index.ts
