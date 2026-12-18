<p align="center">
  <img src="docs/assets/hero-banner.png" alt="termctl terminal driver and multi-agent orchestrator" width="100%">
</p>

# termctl

Terminal driver and multi-agent orchestrator (`harness-ops`) for coding-agent TUIs, Software Factory workflows, and external chat bridges.

[![Go 1.27](https://img.shields.io/badge/Go-1.27-00ADD8?style=flat-square&logo=go)](go.mod)
[![Backends](https://img.shields.io/badge/Backends-iTerm2%20%7C%20tmux%20%7C%20Herdr%20%7C%20Rex-1e293b?style=flat-square)](#backends)
[![Plugins](https://img.shields.io/badge/Channels-Telegram%20%7C%20Teams%20%7C%20Bun%20SDK-0f766e?style=flat-square)](#3-channel-bridge-telegram-ms-teams--bunts-plugins)
[![License: MIT / GPL-2.0-derived](https://img.shields.io/badge/License-MIT%20%2F%20GPL--2.0%20proto-64748b?style=flat-square)](#licence)

---

## Live Demos

### `termctl` Layer 1: Live Pane Layouts (`arrange`, `swap`, `expand`)

![termctl Layer 1 layout demo](docs/assets/demo-termctl.gif)

Regroup live `tmux`, `iTerm2`, and `Rex` panes (`tiled`, `main-left`, `main-top`, `swap`, `focus-left`, `focus-wrap`, `even`) with **zero** process restarts (`PID` stays identical across moves).

| Interactive TUI & Herdr Mobile (`harness-ops ui`) | AFK Web Inbox & Live Fleet (`harness-ops serve`) |
|---|---|
| ![termctl TUI demo](docs/assets/demo-tui.gif) | ![termctl Web Inbox demo](docs/assets/demo-web.gif) |
| Split desktop + 50-col mobile views, 1-key Inbox approval, Factory specs, and Fleet screen previews. | Mobile-first SPA with SSE updates, symlink-safe markdown previews, Factory claims, and PNG terminal captures. |

---

## Architecture

![termctl and channel bridge architecture](docs/assets/architecture.svg)

- **Layer 1 (`termctl`):** drives live panes, layouts, and ANSI/PNG screen captures across `iTerm2`, `tmux`, `Herdr hc`, and `Rex` without restarting running programs.
- **Layer 2 (`harness-ops`):** adds draft detection, idle gating, `d.Notices` adaptive batch queuing, permission dialog watchers, durable `Scope` leases, and an append-only journal.
- **Factory & Decision Inbox:** coordinates parallel workers via an oracle-first claim board (`board.json`) and structured human approval cards (`inbox.json`) shared across TUI, native Herdr Desktop mod, and AFK Web Inbox.
- **5-Brick Channel Bridge (`chan:<id>`):** routes Telegram, MS Teams, and Bun/TS plugins into bound supervisor scopes or main panes through `d.Notices`, while `harness-ops msg chan:<id>` queues outbound replies with lock-safe backoff retries.

---

## Install

```sh
mise use -g github:samhvw8/termctl   # latest release (macOS or Linux)
```

From a local checkout:

```sh
mise run install   # builds termctl, harness-ops, termctl-chan-telegram, termctl-chan-teams into ~/.local/bin
```

Go binaries have zero runtime dependencies (`bun` is only needed if you run TypeScript plugins under `plugins/`). For iTerm2, enable **Settings > General > Magic > Enable Python API** (termctl uses its own Go WebSocket client and runs no Python).

---

## Quick Start

### 1. Supervise Coding Agents

```sh
harness-ops ls --mine                                  # inspect panes, tasks, and open dialogs
harness-ops attach tmux:%1 --name supervisor           # durable scope surviving session restarts
harness-ops task new claude --title "Auth fix" \
  --brief "Fix JWT expiry check" --cwd ~/repo \
  --sub-depth 1 --accept-trust
harness-ops msg worker-a "Check failing test"          # draft-checked + queued via batch-window
```

### 2. Software Factory & AFK Triage

```sh
harness-ops board post --title "Harden Teams JWT" \
  --oracle "go test -race ./cmd/termctl-chan-teams" \
  --paths "cmd/termctl-chan-teams/jwt.go" --risk high
harness-ops ask --title "Ship v0.24.0?" \
  --summary "All 35 E2E checks passed." \
  --option "*Approve:Deploy staging" --option "Hold:Wait" --risk high

harness-ops ui                                         # interactive terminal UI (desktop + 50-col mobile)
harness-ops serve --listen 127.0.0.1:7509 --token SECRET   # AFK Web UI (tunnel behind ops.3cxo.work)
harness-ops herdr-mod install                          # native Herdr Desktop side panel
```

### 3. Channel Bridge (Telegram, MS Teams & Bun/TS Plugins)

Put your routes and plugins in `~/.config/termctl/channels.toml` (or drop executables into `~/.config/termctl/channels/`):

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
```

Start the bridge alone or alongside Web Inbox:

```sh
harness-ops serve --listen 127.0.0.1:7509 --token "$WEB_TOKEN" --channels-config ~/.config/termctl/channels.toml
# Inbound messages arrive in your pane tagged "chan:tg-4a91c2 via harness-ops".
# Reply from any agent pane with the normal msg command:
harness-ops msg chan:tg-4a91c2 "Staging rollout complete."
```

| Plugin / SDK | Stack | Transport & Highlights |
|---|---|---|
| `termctl-chan-telegram` | Zero-dep Go | `getUpdates` long polling (or webhook secret), Forum Topics (`message_thread_id`), group `@mention` filter, 4000-rune chunking, `429 retry_after` nack |
| `termctl-chan-teams` | Zero-dep Go | Dual mode at `/hooks/teams`: Outgoing Webhook (constant-time HMAC-SHA256) + Workflows reply, or Azure Bot Framework (RS256 JWKS JWT, OAuth2, `serviceUrl` SSRF allowlist) |
| `plugins/sdk-ts/` + `plugins/chan-template-ts/` | Zero-dep Bun / TS | Runtime extensibility (`defineChannelPlugin` for stdio NDJSON and `connectHTTPChannel` for HTTP+SSE) to add Slack, Lark, or Discord without recompiling |

---

## Pane Movement & Backends

`move`, `pull`, `swap`, `arrange`, and `expand` regroup running panes while keeping their PID, scrollback, label, task, and registry record intact (`--where auto` splits the caller's tab up to 12 panes).

| Backend | `move`, `pull` | `move --to new` | `swap` | `arrange` / `expand` |
|---|---|---|---|---|
| **tmux** | yes (`join-pane`) | yes (`break-pane`) | yes (`swap-pane`) | yes (`select-layout`; `even` = `tiled`) |
| **iTerm2** (3.7+) | yes (`move_session`) | yes (`move_session_to_new_tab`) | yes (`apply_layout`) | yes (`apply_layout`, even sizes) |
| **Rex** | yes (`session.move_block`), same session | yes (new window + placeholder closed) | yes (`rex swap`), same session | yes (`resize_pane` for `even`; places blocks) |
| **Herdr (`hc`)** | no | no | no | no (uses `herdr.space` / `herdr.tab` placement + `termctl_*` labels) |
| **Ghostty** | no | no | no | unsupported (no screen-read API) |

<a id="backends"></a>

| Backend | Status & Notes |
|---|---|
| `iterm2` | Tested. Native Go WebSocket client (`get_session_status`, two-line `mark` titles, role badge/tab colors; no `it2` subprocess). |
| `tmux` | Tested on a private socket in CI and E2E suites. |
| `hc` | Tested on private `herdr-core` (`mise run test:hc`). `termctl send-text` refused (`hc send` always submits); uses `harness-ops msg` / `slash`. Blocked programs cannot be messaged (`--force` disallowed). |
| `rex` | Tested on private Rex server (`mise run test:rex`). Found via `REX_BIN_DIR`, `PATH`, or app bundle. Never starts a server; `--where window` opens a new session. |
| `ghostty` | Unsupported: exits with `"not supported"` because Ghostty 1.4 exposes no screen read or status events. |

---

## Reference Details

<details>
<summary>Full Command Cheatsheet (`termctl` & `harness-ops`)</summary>

```sh
termctl ls [--json] [--all]                  # panes
termctl which <target>                       # resolve a target; never sends
termctl spawn [--where auto|tab|split|window] [--cwd D] [--title T] [CMD...]
termctl send-text <target> <text...>         # literal, no Enter
termctl send-key <target> <key...>           # enter, escape, ctrl-c, ctrl-u, up, ...
termctl capture <target> [-n 40]
termctl close <target>
termctl move <target> --to <tab>             # into another tab; <tab>: new, self, tab-of:<pane>, or a tab ID from ls
termctl pull <target>                        # into your tab (move --to self)
termctl swap <a> <b>                         # trade places
termctl arrange [<tab>] --layout even|rows|columns|tiled|main-left|main-top|lens|focus-left|focus-wrap [--main <pane>]
termctl arrange active --layout main-top       # for a hotkey: the tab in front, its focused pane as main
termctl arrange active --layout next           # cycle main-top, main-left, tiled, focus-left, focus-wrap
termctl expand [<tab>] [--mode toggle|cycle|lens|focus-left|focus-wrap] [--main <pane>]
termctl expand active --mode cycle             # cycle lens -> focus-left -> focus-wrap -> restore
termctl name <label>
termctl whoami

harness-ops ls [--json] [--all] [--mine]     # --mine: only panes you started
harness-ops msg [--force] [--clear-first] [--again] [--no-queue | --queue] [--defer [--wait-ack [S]]] [--timeout S] <target> <text...>
harness-ops ack <id> [note...]               # the one reply to a deferred task or message; nothing is typed
harness-ops slash [--force] [--wait] <target> </command>
harness-ops clear [--force] <target>         # /clear alone, then wait for idle
harness-ops wait-idle [--timeout S] <target>
harness-ops spawn <harness> [--where auto|tab|split|window] --cwd D [--prompt T | --prompt-file F] [--label L] [--mark TEXT] [--command CMD] [--transfer]
harness-ops close [--force] <target>         # only panes made by spawn/task new; never your own
harness-ops interrupt [--key K] <target>     # stop the current turn (Esc on claude, omp and agy)
harness-ops move|pull|swap|arrange|expand ...   # as termctl; a moved pane keeps its label and task; arrange supports --prioritize
harness-ops read [-n 40] [--squeeze] [--image [--gray] [--px N]] <target>   # the screen as text, or the path of a PNG
harness-ops mark (<target> | self) (TEXT... | --clear)   # mark a pane's job (alias: badge); --mark on spawn/attach/task new
harness-ops which|name|whoami                # as agent-ops; send = msg
harness-ops config [get KEY | set KEY VALUE | unset KEY]   # settings (spawn-backend, batch-window); termctl config is the same
harness-ops profile ls [--json]                              # list embedded + external TOML harness profiles
harness-ops profile show <name> [--json]                     # show resolved profile configuration
harness-ops profile test <name> (--pane P | --file F) [--json]   # test input, busy, dialog and trust parsers on a screen

harness-ops task new <harness> --title T (--brief TEXT | --brief-file F) --cwd D [--where auto|tab|split|window] [--reuse <target>] [--max N]
                     [--sub-depth K] [--tree-max M] [--mark TEXT] [--defer [--wait-ack [S]]]
harness-ops task ls [--all] [--tree] [--json]       # --tree: sub-tasks nested under the task they came from
harness-ops task show <id> [--json]
harness-ops task send [--force] <id> <text...>       # on a ready task: opens the next round
harness-ops task wait <id> | --any [--timeout S]
harness-ops task done <id> --status ok|failed|blocked (--summary TEXT | --summary-file F)   # the worker reports
harness-ops task progress <id> --summary TEXT [--notify]   # a progress line; the status stays
harness-ops task accept <id> [--close]               # the lead's verdict: only this makes a task done
harness-ops task review <id> --blind --harness H [--model M] [--brief-file F]
harness-ops task close [--force] [--tree] <id>       # refused until accepted, unless --force; --tree: and the tasks under it
harness-ops task adopt <id>|<pane> [--force]         # become the owner of a task, or of a pane with no task
harness-ops resume <id>|<dir> [--tree]               # --tree: one line per task under it

harness-ops board <post|ls|show|claim|renew|release> # Software Factory Usenet claim board (oracle-first specs + path TTL leases)
harness-ops ask --title T --summary S [options]      # send a structured card to the Decision Inbox (--wait blocks; else async reply)
harness-ops inbox <ls|show|reply|dismiss|answer|deny|send>   # list and resolve Decision Inbox cards & pane permission dialogs
harness-ops channel <ls|outbox|bind|route|enqueue|replay|drop>   # manage chat bridge threads (chan:<id>), routes, and outbox queue
harness-ops bridge [--config PATH]                   # run stdio NDJSON / Bun plugins and standalone pane flusher
harness-ops ui [--tab inbox|board|fleet] [--project D]       # interactive TUI dashboard (alias: tui; adapts to 50-col mobile)
harness-ops serve [--listen 127.0.0.1:7509] [--token T]      # mobile-first AFK web inbox (SSE, artifact preview, PNG screens, webhooks)
harness-ops herdr-mod <install|status>               # install or check the native Herdr desktop GPUI mod (termctl-inbox)
```

</details>

<details>
<summary>Tasks, Review, Closing Panes & State Directory Rules</summary>

A task is one harness session tracked in `~/.local/state/termctl/registry.json` (beside `board.json`, `inbox.json`, and `channels.json`). `task new` starts the harness, submits the brief, and sets the pane label.

| Status | Meaning |
|---|---|
| `running` | Worker owns the job. |
| `ready` | Worker reported success via `task done`; session stays open for the lead. |
| `failed`, `blocked` | Worker reported failure or block; session stays open. |
| `done` | Lead accepted via `task accept`. |
| `exited` | Pane survived, harness process exited (error remains readable). |
| `lost` | Pane vanished or never started. |

- **Task guards (exit 6):** max 6 running tasks per owner (`--max`, `TERMCTL_MAX_TASKS`), total depth 4 (`TERMCTL_MAX_DEPTH`), default `--sub-depth 0` (leaf task cannot spawn), 12 running tasks per tree (`--tree-max`), 10-minute duplicate `msg` guard (`--again` overrides), and `task adopt` refuses while the old owner is alive (`--force` overrides).
- **Review modes:** same-session `task send` sends findings to the worker; `task review --blind` starts an isolated session without the worker's summary (read-only `--permission-mode dontAsk` verified on Claude Code).
- **State directory:** `~/.local/state/termctl` holds live running tasks. Set `TERMCTL_STATE_DIR` to a temp directory for experiments and remove it with `harness-ops state clean` (which refuses the live state directory).
- **Closing panes:** `close` acts only on panes started by `spawn` or `task new`, never your own pane, and refuses busy harnesses or unaccepted tasks unless `--force`.

</details>

<details>
<summary>Target Resolution, Safety Rules & Exit Codes</summary>

- **Global flags (before subcommand):** `--backend iterm2|tmux|rex|hc|ghostty`, `-L <tmux-socket>`. Detected automatically from `TMUX`, `HC_TERMINAL_ID`, `REX_SESSION`, and `ITERM_SESSION_ID`. Spawn backend resolves `--backend` -> `TERMCTL_SPAWN_BACKEND` -> `spawn-backend` in `~/.config/termctl/config` -> current terminal.
- **Target order:** exact pane ID, label, exact title, folder basename, title substring, ID prefix (4+ chars), or `chan:<id>` for chat threads. Ambiguous targets or your own pane exit `2` (never falls back to focus).
- **Draft & idle safety:** `msg` and `slash` refuse (exit `4`) when a draft sits on the input line (`--force` sends `ctrl-u` first). With `batch-window` enabled (`auto` by default), notices coalesce (`500ms`/`1s`/`1.5s`, max `6s`) and wait up to 10 minutes until the owner pane is idle. Payloads over 800 characters or containing newlines write to a journal file under `~/.local/state/termctl/projects/<project>/`.
- **External harness profiles:** drop `<name>.toml` in `~/.config/termctl/harnesses` (`$TERMCTL_HARNESS_DIR`) and test with `harness-ops profile test`.
- **Dialog watching:** `task wait` and `ls --mine` surface permission dialogs as `dialog <fp>`. Answer via `harness-ops answer TARGET N --expect FP` (adding `--persist` for permanent allow choices) or `deny`.

| Exit Code | Meaning |
|---|---|
| `0` | Success |
| `1` | Backend error |
| `2` | Refused target or invalid usage |
| `4` | Draft on target input line (nothing typed) |
| `5` | Wait timed out, or text remained on input line (read pane; do not resend) |
| `6` | Safety limit / fail-closed policy guard (`--again` or `--force` where permitted) |
| `7` | No expected permission dialog on screen |

</details>

---

## Licence

termctl is under the [MIT licence](LICENSE), with one exception.

`internal/iterm2api/api.proto` and the generated `api.pb.go` copy message names and field numbers from iTerm2's `proto/api.proto`. iTerm2 is distributed under GPL-2.0, so these two files are marked as derived from it and are not covered by the MIT licence. Both are compiled into the binaries. If GPL-2.0 applies to those files, it also applies to a distributed binary.
