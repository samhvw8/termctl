# `termctl` Channel Plugins

Each chat platform sits behind two pluggable contracts over the shared `chan:<id>` queue kernel:

1. **Shape 1 (`stdio` NDJSON subprocess):** Drop any executable (`termctl-chan-*` or executable `*.ts`) into `~/.config/termctl/channels/`, or declare `[[plugins]]` in `~/.config/termctl/channels.toml`, and run `harness-ops serve` or `harness-ops bridge`.
2. **Shape 2 (`HTTP + SSE`):** External connectors push inbound events to `POST /api/channels/inbound` and pull outbound replies via `/api/channels/outbox/stream`, `/claim`, `/ack`, and `/nack`.

## Included Plugins

| Plugin | Stack | Transport |
|---|---|---|
| `termctl-chan-telegram` | Zero-dep Go (`cmd/termctl-chan-telegram`) | Long polling (`getUpdates`) or optional webhook (`/hooks/telegram`), topic threads, 4096-rune chunking, `429 retry_after` |
| `termctl-chan-teams` | Zero-dep Go (`cmd/termctl-chan-teams`) | Dual mode via `/hooks/teams`: Outgoing Webhook (HMAC) + Workflows reply **or** Azure Bot Framework (RS256 JWKS + SSRF check + OAuth2) |
| `plugins/sdk-ts/` + `plugins/chan-template-ts/` | Zero-dep Bun / TypeScript | `defineChannelPlugin` (Shape 1 stdio) + `connectHTTPChannel` (Shape 2 HTTP+SSE) |

## Quick `channels.toml` Example

```toml
default_target = "supervisor"
flush_interval = "1.5s"

[[plugins]]
name = "telegram"
command = ["termctl-chan-telegram"]
allowed_users = ["123456789"]
env = { TELEGRAM_BOT_TOKEN = "${TELEGRAM_BOT_TOKEN}" }

[[plugins]]
name = "teams"
command = ["termctl-chan-teams"]
webhook = true
allowed_users = ["29:aad-user-id"]
env = { TEAMS_HMAC_SECRET = "${TEAMS_HMAC_SECRET}", TEAMS_REPLY_WEBHOOK_URL = "${TEAMS_REPLY_WEBHOOK_URL}" }

[[plugins]]
name = "slack"
command = ["bun", "run", "~/workspace/tools/termctl/plugins/chan-template-ts/index.ts"]
webhook = true
allowed_users = ["U012AB34"]
```
