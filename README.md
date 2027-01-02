<p align="center">
  <img src="docs/assets/hero-banner.png" alt="termctl terminal driver and multi-agent orchestrator" width="100%">
</p>

# termctl

Drive terminal panes across iTerm2, tmux, Herdr, and Rex, supervise coding-agent sessions with draft/idle safety, and answer agent decisions from your terminal, desktop, phone, Telegram, or MS Teams.

[![Go 1.27](https://img.shields.io/badge/Go-1.27-00ADD8?style=flat-square&logo=go)](go.mod)
[![Terminals](https://img.shields.io/badge/Terminals-iTerm2%20%7C%20tmux%20%7C%20Herdr%20%7C%20Rex-1e293b?style=flat-square)](#supported-terminals)
[![Channels](https://img.shields.io/badge/Channels-Telegram%20%7C%20Teams%20%7C%20Bun%20SDK-0f766e?style=flat-square)](#4-talk-to-your-supervisor-from-telegram-ms-teams-or-bun-plugins)
[![License: MIT / GPL-2.0-derived](https://img.shields.io/badge/License-MIT%20%2F%20GPL--2.0%20proto-64748b?style=flat-square)](#licence)

```sh
mise use -g github:samhvw8/termctl   # installs termctl, harness-ops, termctl-chan-telegram, termctl-chan-teams
```

<details>
<summary>Build from source or enable iTerm2 API</summary>

```sh
mise run install   # builds all four Go binaries into ~/.local/bin
```

Go binaries have zero runtime dependencies (`bun` is optional and only needed for TypeScript plugins in `plugins/`). For iTerm2, turn on **Settings > General > Magic > Enable Python API** (termctl connects with its own Go WebSocket client and runs no Python).

</details>

---

## What You Can Do

### 1. Move, swap, and expand live panes without restarting processes

Regroup busy shells and coding-agent panes in place. Running processes keep their PID, scrollback, label, and task record across moves (`--where auto` splits your tab up to 12 panes).

![termctl Layer 1 layout demo](docs/assets/demo-termctl.gif)

```sh
termctl arrange --layout main-left            # 45% main stage left, peers stacked right
termctl swap api tests                        # trade two live panes (zero restart)
termctl expand --mode focus-left              # enlarge focused stage while keeping peers visible
termctl expand active --mode cycle            # bind to a hotkey (e.g. Cmd+Ctrl+Shift+L)
termctl move worker --to new                  # pop a pane out into its own tab
```

### 2. Supervise and delegate to coding agents safely

Send prompts only when a pane is idle with no unsent draft, watch workers for permission dialogs, inspect screens as PNGs (`read --image`, 2-3x fewer tokens than text), and spin up blind reviewers.

```sh
harness-ops ls --mine                         # panes you started, with live status or dialog FP
harness-ops attach tmux:%1 --name supervisor  # durable scope that survives restarts
harness-ops task new claude --title "Auth" \
  --brief "Fix JWT expiry" --cwd ~/repo \
  --sub-depth 1 --accept-trust                # starts worker, tracks brief, watches dialogs
harness-ops msg worker "Check test logs"      # refuses drafts (exit 4); queues when busy
harness-ops answer worker 1 --expect a1b2c3d4 # answer permission prompt safely without raw digits
harness-ops read worker --image --px 14       # render pane screen to PNG and print its path
```

### 3. Triage agents from terminal, Herdr Desktop, or phone

Run an oracle-backed factory board (`board`) where workers claim specs without stepping on each other's files, escalate high-risk approvals (`ask`) with markdown previews, and review everything from `ui`, the Herdr Desktop panel, or a mobile browser behind your tunnel.

| Interactive TUI & Herdr Mobile (`harness-ops ui`) | AFK Web Inbox & Live Fleet (`harness-ops serve`) |
|---|---|
| ![termctl TUI demo](docs/assets/demo-tui.gif) | ![termctl Web Inbox demo](docs/assets/demo-web.gif) |
| Split desktop + 50-col mobile views, 1-key Inbox approvals, Factory specs, and Fleet screens. | Mobile-first SPA with live SSE, symlink-safe markdown previews, Factory claims, and PNG captures. |

```sh
harness-ops board post --title "Verify Teams JWT" \
  --oracle "go test -race ./cmd/termctl-chan-teams" \
  --paths "cmd/termctl-chan-teams/jwt.go" --risk high
harness-ops ask --title "Ship v0.25.0?" --summary "All 35 E2E checks passed." \
  --option "*Approve:Deploy staging" --option "Hold:Wait" --risk high

harness-ops ui                                # raw TTY dashboard (desktop split + 50-col mobile)
harness-ops serve --listen 127.0.0.1:7509 --token SECRET   # AFK Web Inbox behind your reverse proxy
harness-ops herdr-mod install --layout --switch   # native Herdr Desktop panel + personal layout
harness-ops hook config                            # print embedded hook config for Claude Code / hordo
```

### 4. Talk to your supervisor from Telegram, MS Teams, or Bun plugins

Hook Telegram, MS Teams, or custom Bun/TypeScript plugins straight into a supervisor pane. Incoming messages wait cleanly behind drafts and bursts (`batch-window`), and agents reply back using the same `msg` command.

```toml
# ~/.config/termctl/channels.toml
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

```sh
harness-ops serve --listen 127.0.0.1:7509 --token "$WEB_TOKEN" --channels-config ~/.config/termctl/channels.toml
# Message arrives in pane tagged "chan:tg-4a91c2 via harness-ops". Reply with:
harness-ops msg chan:tg-4a91c2 "Staging deploy is live."
```

| Plugin / SDK | What it gives you |
|---|---|
| `termctl-chan-telegram` | Zero-dep Go binary. `getUpdates` long polling or webhook secret, topic threads (`message_thread_id`), `@mention` group filter, 4000-rune chunking, `429 retry_after` backoff. |
| `termctl-chan-teams` | Zero-dep Go binary. `/hooks/teams` supports Outgoing Webhooks (HMAC-SHA256) + Workflows replies, or Azure Bot Framework (RS256 JWKS JWT, OAuth2, `serviceUrl` domain check). |
| `plugins/sdk-ts/` | Zero-dep Bun/TypeScript SDK (`defineChannelPlugin` over stdio NDJSON, or `connectHTTPChannel` over HTTP+SSE) with [chan-template-ts](plugins/chan-template-ts/index.ts) for Slack, Lark, or Discord. |

### 5. Meta-Coordinator routing, Herdr cockpit, and zero-IPC hooks

Set up the Herdr Desktop cockpit and dynamic role hooks in three commands without cloning this repo:

```sh
mise use -g github:samhvw8/termctl@latest
harness-ops herdr-mod install --layout --switch
harness-ops hook config   # print embedded hooks.json for Claude Code or hordo
```

`herdr-mod layout` reads your own `~/.config/herdr-app/layouts/main.json` read-only and writes a personal `layouts/termctl.json` with `termctl-pane` headers and `termctl-inbox` docked on the right (`360px`). It refuses to overwrite Herdr's shipped layouts (`main`, `terminals`, `win98`) and backs up edited files to `.bak-<unix>` when run with `--force`. `herdr-mod status` checks drift against `main.json` without touching it.

`termctl-inbox` also registers **Command Palette (`Cmd+Shift+P`)** actions backed by `arrange.js` (tab layouts: `Auto-Arrange Tab (Cycle Layout)`, `Main Left`, `Main Top`, `Tiled Grid`, `Focus Left (70/30)`, `Columns`, `Rows`, `Prioritize Active/Blocked`), `role_dialog.js` (polished 2×2-card role/attach modal: `Role & Attach…`, `Make Lead Meta-Coordinator`, `Make Sub-Coordinator`, `Make Standalone Coordinator`, `Make Area Lead`, `Attach to Same-Folder Sub-Coordinator`, `Attach to Lead Meta-Coordinator`, `Detach / Turn Off Role`, `Adopt All Agent Panes in Tab`, `Toggle Auto-Role for Folder`), `move_space.js` (live cross-space pane movement: `Move Pane to Another Space…`, `Move Pane to Next Space`, `Move Pane to Previous Space`, `Move Pane to New Space`, with `SAME REPO` matching and `Enter` new-space creation), `regroup.js` (`Regroup Panes by Repo / Folder…`, resolving git roots, existing space prefixes, or project markers locally and on remote Herdr machines with duplicate-space guards), and navigation/hygiene (`Jump to Parent Coordinator`, `Jump to Lead Coordinator`, `Jump to Next Pending Ask / Blocked`, `Archive All Settled Tasks`, `Run State GC`, `Toggle Stage Mode`, `Open Router Cockpit`, `Open Ops Deck`, `Open Factory Board`, `Open Pulse`, `Sidebar Lens — Auto / Ops / Router / Factory / Pulse`). Bind any command in `~/.config/herdr-app/keys.json`:

```json
"ctrl-cmd-l": "termctl-inbox.arrange-cycle",
"alt-cmd-r": "termctl-inbox.role-picker",
"alt-cmd-m": "termctl-inbox.move-space"
```

For **Rex**, install the embedded Lua command palette plugin (`rex-mod/termctl.lua`, `20` palette actions including role/attach triage, multi-select `Regroup Panes by Repo / Folder…`, typed new-window creation in `Move Pane to Another Window…`, and `Toggle Sidebar (TUI)`):

```sh
harness-ops rex-mod install --wire --reload   # add --bind for alt+cmd+r/i/g/s defaults
harness-ops rex-mod status                    # check install/drift state and init.lua wiring
```

Run one global router and any number of workspace sub-coordinators:

```sh
harness-ops coordinator on --lead --name router
harness-ops coordinator on --name api --parent hc:t1t
harness-ops coordinator status --all
```

The `harness-ops hook` command reads only your pane ID from the environment and `~/.local/state/termctl/registry.json` (zero IPC). Calling or spawning downward via `harness-ops` (`task new`/`review`, `spawn` without `--transfer`, `attach`, `task adopt`, `task send`, `msg`/`send`) automatically promotes the caller pane so hooks apply immediately without running `coordinator on` (worker -> Area Lead, lead -> Sub-Coordinator, sub-coordinator -> Lead Router; never downgrades, skips leaf workers and upward replies). It injects a different reminder per panel:

- **Lead router** (`lead: true`): live routing directory of active sub-coordinators and area leads across projects.
- **Sub-coordinator** (`lead: false`): child coordinators, owned leads, and `Reports to:` when `parent` is set.
- **Area lead** (`sub_depth >= 1` or auto-promoted `AutoLead`): coordination rules and `report --notify` back to its owner (standalone auto-leads recover with `harness-ops resume .` and omit `harness-ops report`).
- **Managed worker** (`sub_depth == 0` with active owner): restore reminder on session start or compaction only, silent on normal prompts.
- **Normal pane**: silent (exit 0, zero tokens).

Opt out of auto-promotion and auto/implicit role hooks (explicit `coordinator on` and supervised `sub_depth >= 1` leases remain active) in precedence order:

```sh
# 1. Env var (e.g. mise.toml [env])
TERMCTL_AUTO_ROLE=off

# 2. Workspace local TOML (.termctl.toml, walks up to .git inclusive, stops before $HOME)
harness-ops config space . set auto-role off --local

# 3. Per-space entry in ~/.config/termctl/config (or [space."<dir>"] TOML section)
harness-ops config space . set auto-role off

# 4. Global default
harness-ops config set auto-role off

# Clear current session role (coordinator + auto-lead)
harness-ops coordinator off
```

Inspect local command and hook friction anytime with `harness-ops telemetry` (writes sanitized metadata only to `~/.cache/termctl/telemetry.jsonl`, zero message text or secrets, disable with `TERMCTL_TELEMETRY=0`).

---

## Supported Terminals

| Backend | Live Move / Swap / Arrange | Notes |
|---|---|---|
| **iTerm2** (3.7+) | Yes (`move_session`, `apply_layout`) | Native Go WebSocket client (`get_session_status`, two-line `mark` titles, role badge/tab colors). No `it2` subprocess. |
| **tmux** | Yes (`join-pane`, `break-pane`, `swap-pane`, `select-layout`) | Tested on private sockets across unit and E2E suites. |
| **Herdr (`hc`)** | Placement only (`herdr.space`, `herdr.tab`) | Tested on private `herdr-core` (`mise run test:hc`). Uses `harness-ops msg`/`slash` (`send-text` refused because `hc send` submits); blocked panes disallow `--force`. |
| **Rex** | Yes (same-session move/swap/resize, `--where window` new session) | Tested on private Rex server (`mise run test:rex`). Found via `REX_BIN_DIR`, `PATH`, or app bundle; updates `block.label` and `window.label`. |
| **Ghostty** | Unsupported | Exits 1 with `"not supported"` because Ghostty 1.4 exposes no screen read or status events. |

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
harness-ops config [--json] [--all | keys | get KEY | set KEY VALUE | unset KEY | harness [NAME] ... | space [DIR] ... | edit [NAME]]   # global, per-harness (agy: msg-queue=off, deliver-when-busy=on), and per-space auto-role settings; interactive TUI via edit; termctl config is the same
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
harness-ops coordinator (on|off|status) [--pane TARGET] [--lead|--no-lead] [--name N] [--parent PANE]   # toggle Lead Router or sub-coordinator mode
harness-ops role <lead|sub-coord|coord|area-lead|off|status|attach|adopt-batch|auto-role> [options]   # shared role/attach/adopt/auto-role CLI
harness-ops hook (session-start|prompt|post-compact|config) [options]   # zero-IPC 5-tier reminder hook (config prints or writes hooks.json)
harness-ops serve [ensure|status|stop] [--listen 127.0.0.1:7509] [--token T]   # mobile-first AFK web inbox & singleton SSE daemon
harness-ops herdr-mod <install|layout|status> [options]  # install mods, generate personal layout from main.json, or check drift
harness-ops rex-mod <install|status> [options]           # install Rex Lua plugin (termctl.lua), wire init.lua, or check drift
harness-ops telemetry [--days N] [--limit N] [--json] [--reset]   # summarize local operational telemetry (~/.cache/termctl/telemetry.jsonl)
```

</details>

<details>
<summary>Tasks, Blind Review, Closing Panes & State Directory Rules</summary>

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
- **Draft & idle safety:** `msg` and `slash` refuse (exit `4`) when a draft sits on the input line (`--force` sends `ctrl-u` first). With `batch-window` enabled (`auto` by default), notices coalesce (`500ms`/`1s`/`1.5s`, max `6s`) and wait up to 10 minutes until the owner pane is idle — except harnesses with `deliver-when-busy = on` (such as `agy` by default, which also sets `msg-queue = off` because it queues natively), where notices send straight through while working while still blocking on drafts, hidden input boxes, and native `blocked` status. Payloads over 800 characters or containing newlines write to a journal file under `~/.local/state/termctl/projects/<project>/`.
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
