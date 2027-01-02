---
type: Architecture
title: Factory board and Decision Inbox
description: Oracle-first Usenet claim board, structured human Decision Inbox, shared operator ControlPlane, TUI dashboard, Herdr desktop GPUI mod, and AFK Web Inbox.
tags: [architecture, factory, inbox, tui, web, herdr]
status: stable
generated: { by: agy/gemini-4-neon, at: '2026-12-18T01:10:00+07:00' }
sources:
  - id: board
    resource: internal/harness/board.go
    title: Usenet claim board store and path overlap engine
  - id: inbox
    resource: internal/harness/inbox.go
    title: Structured AskItem store and UnifiedInbox merger
  - id: control
    resource: internal/harness/control.go
    title: Shared multi-backend operator ControlPlane
  - id: tui
    resource: internal/tui/model.go
    title: Interactive TUI model and responsive renderer
  - id: web
    resource: internal/web/server.go
    title: Fail-closed AFK Web Inbox HTTP/SSE server
  - id: herdr-mod
    resource: herdr-mod/termctl-inbox/main.js
    title: Native Herdr desktop GPUI mod
  - id: factory-skill
    resource: skills/software-factory/SKILL.md
    title: Software Factory mode workflow rules
---

# Overview

Software Factory mode and the Decision Inbox separate machine-readable human coordination from raw terminal scraping:

1. **Usenet claim board (`board.json`):** parallel workers pull oracle-backed specs and acquire TTL-expiring path locks (`internal/harness/board.go`) without a central manager routing every turn.[^board]
2. **Structured Decision Inbox (`inbox.json`):** agents call `harness-ops ask` to publish typed options, risk badges, and artifact links; `UnifiedInbox` merges them with live pane permission dialogs from `registry.json` (`internal/harness/inbox.go`).[^inbox]
3. **Shared operator `ControlPlane`:** enumerates all available backends (`iTerm2`, `tmux`, `hc`, `rex`) and executes replies, dialog answers/denies, board releases, and pane reads/sends/interrupts (`internal/harness/control.go`).[^control]

# Usenet claim board

Each spec (`b` + 6 hex) requires a `--title` and an executable `--oracle` plus optional `--paths`, `--risk` (`low|medium|high`), and `--spec`.

- `BoardStore.Claim` refuses with exit `6` (`CodeGuard`) when another live claim in the same project holds an overlapping path (`PathsOverlap` checks exact match, directory prefix, and globs).
- Stale claims expire automatically once `now >= expires_at` (`DefaultClaimTTL` = `30m`), returning the item to `open`.
- Releasing a live claim without matching `--owner` requires `--force` (HTTP `409` / exit `6`). Releasing to `verify`, `needs-human`, `failed`, or `done` clears `claim` while copying the owner into `last_claim` (so review pills and owner jumps keep working without affecting path-overlap or TTL expiry); returning to `open` or re-claiming clears `last_claim`.
- `BoardStore` uses `withFlock` (`board.lock`) and `atomicWriteJSON` (`.board-*` temp rename + directory `fsync`), preserving unknown JSON fields.
- **Standalone skill & hook reminders:** workflows live in the standalone `software-factory` skill (`skills/software-factory/SKILL.md`). The zero-IPC `harness-ops hook` reads `board.json` directly and emits `<factory-worker-restore>` (on `session-start`, `post-compact`, and new `CHECKPOINT` records) and `[factory:<id>]` (on ordinary `prompt` turns) pointing to `software-factory` whenever the pane, task ID, or scope name holds an unexpired claim.

# Structured Decision Inbox

Agents working in headless or noisy TUIs (such as `agy`) escalate decisions via `harness-ops ask` instead of printing prose choices in scrollback:

- **Synchronous (`--wait`):** sets `waiter_pid` and polls until answered or dismissed (exit `5` on timeout).
- **Asynchronous (default):** returns the `a` + 6 hex ID immediately. When a human answers from CLI, TUI, Herdr mod, or Web UI and no live `waiter_pid` exists, `ControlPlane.DeliverAskReply` pushes `[inbox <id> answered by <by>] ...` to the asking pane with `SenderTag("inbox")`.
- **Stale-item reconciliation:** `UnifiedInbox` auto-dismisses pending `AskItem`s whose `TaskID` already ended or closed (`by: "task-ended"`), and binds lease dialog targets to `j.ID` only while the job is running. `ControlPlane.InspectDialog` and `ResolveDialogOperator` reconcile stale `DialogMark`s in `registry.json` when the live pane has returned to its input prompt (or shell) or moved to a newer dialog fingerprint. `ControlPlane.SnapshotWithOpts` always emits empty JSON arrays (`[]`, never `null`) for `inbox`, `board`, `fleet` (when included), `coordinators`, `scopes`, and `tasks`.[^inbox][^control]
- **Optional ping hook:** when `notify-cmd` is configured (`~/.config/termctl/config` or `TERMCTL_NOTIFY_CMD`), `harness-ops ask` spawns it asynchronously (5s timeout) with `TERMCTL_ASK_ID`, `TERMCTL_ASK_TITLE`, `TERMCTL_ASK_RISK`, `TERMCTL_ASK_SUMMARY`, and `TERMCTL_WEB_URL`.

# Three operator surfaces

All three surfaces share `ControlPlane` and never invent separate state files:[^control]

| Surface | Package / Files | Transport | Best for |
|---|---|---|---|
| **Interactive TUI** (`harness-ops ui`) | `internal/tui/`, `internal/cli/ui.go` | Raw TTY (`termios` + ANSI), 50-col mobile and wide split modes | SSH, tmux, and `hc` terminals viewed on **Herdr Mobile**[^tui] |
| **Herdr Desktop Mod** (`herdr-mod`) | `herdr-mod/termctl-inbox/`, `herdr-mod/termctl-pane/`, `internal/cli/herdr_mod.go` | Auto-started singleton loopback SSE server (`serve ensure` + `net.connect` stream), `fetch()` actions, `setShared("termctl.state")`, `termctl.inboxAliveCount` ref-count across docked and full tabs, and `watchFolder` fallback | Desktop side panel + pane headers beside live Herdr terminals[^herdr-mod] |
| **AFK Web Inbox** (`harness-ops serve`) | `internal/web/`, `internal/cli/serve.go` | Embedded SPA + REST + SSE (`/api/events`) + PNG screens (`internal/look`) + [channel bridge](/architecture/channel-bridge.md) (`--channels-config`) | Phone/browser triage behind Pocket ID / Cloudflare Tunnel (`ops.3cxo.work`)[^web] |

- **Herdr Desktop Mods (`herdr-mod`):** `harness-ops herdr-mod install [--only inbox|pane] [--dir PATH] [--layout] [--layout-name NAME] [--from main] [--layouts-dir PATH] [--width 360] [--force] [--switch]` installs both `termctl-inbox` (`main.js`, `sse.js`, `helpers.js`, `arrange.js`, `role_dialog.js`, `move_space.js`, `regroup.js`, `views_shared.js`, `views_workspaces.js`, `mod.json`) and `termctl-pane` (`main.js`, `mod.json`) into `~/.config/herdr-app/mods/`. `herdr-mod layout` *(or `install --layout`)* reads the user's own `layouts/main.json` read-only, replaces `pane.header.content.mod` with `"termctl-pane"`, docks a right-side `termctl-inbox` block (`termctl-inbox-panel`, default `360px`), sets `"title": "Herdr (<name>)"`, refuses shipped layout names (`main`, `terminals`, `win98`) with exit `6`, stays idempotent, and backs up hand-edited targets to `.bak-<unix>` on `--force`. `herdr-mod status` checks drift read-only (`up to date`, `out of date — <from>.json updated`, or `installed (custom)`). `harness-ops hook config [--bin PATH] [--write PATH] [--force]` prints or writes the embedded `hooks/termctl/hooks.json` template (`hooks/embed.go`). `termctl-inbox` is a unified adaptive cockpit across all three split skills (`agent-ops`, `meta-coordinator`, `software-factory`), driven by `on_size_change` and `props()?.mode`: compact vertical rail (`< 120px`, showing active lens dot, pending ask count, and active board count), adaptive sidebar (`120..699px`) with a compact header (`Ops` / `Router` / `Factory` / `Pulse` + `↺` auto-reset + SSE dot + `⇄` regroup + `↻` refresh + `↗` expand), always-on slim `ATTENTION` strip, dismissible `actionErr` separate from `connErr`, role-aware focused-pane context card (full Lead/Sub-Coord controls on coordinators, Factory Claim card with live TTL, 2-click `Force release` on live leases, `Reopen` / `Done` on review states, slim role bar on Area Leads/tasks, and ultra-slim 1-line bar on plain panes), and auto-detected lens tabs (counting only active non-dropped scopes, pin-on-click, auto-pinning `factory` while the spec composer is open; `Factory` includes all 7 status filters backed by `board=all`, editable `PROJECT *` inline `+ Post Spec` form over `POST /api/board` preserving drafts on failure, claim/last-worker `Focus`/`Peek`, and linked ask chips). In `Ops` sidebar and `Ops Deck`, `ACTIVE SCOPES & TASKS` shows only live active scopes and non-settled tasks (keeping unclosed `failed`/`exited` tasks visible with a 1-click `Archive` button); settled tasks (`done`, `lost` without dialogs) fold newest-first under a collapsed `▸ FINISHED (N)` section with 2-click `Archive all` + `Cancel` and per-task `Archive` buttons, inactive scopes fold under `▸ INACTIVE LEADS (N)`, active scope cards show `Detach` (2-click confirm + `Cancel`) while inactive scopes show `Archive`, a `GC` button runs `POST /api/state/gc` with a dismissible result banner, and `renderPaneRow` clamps long pane statuses (`shortPaneStatus`) into a 1-word badge plus a separate truncated detail line, replaces generic `"Default"` titles with folder basenames, and shows `shortPath(fp.folder)` before a shortened 8-char iTerm2 ID. Full-width tabs (`>= 700px` or `mode: "ops" | "router" | "factory" | "pulse" | "mission"`, reused via `tab.select` + `termctl.workspaceTarget`) open **Ops Deck** (urgency-sorted 2-column pane grid + live screen drawer), **Router Cockpit** (`mode: "mission"` compat, wide coordinator card + recursive `ROUTING TREE` with collapsible `DROPPED LEADS` + Attention + Pulse + board summary), **Factory Board** (KPI strip including `DONE` + inline spec composer + 3-column Kanban `Open` / `Claimed` / `Verify & Needs Human` + collapsible `Done / Failed` + Decision Inbox column), and **Pulse** telemetry; all three multi-column workspace rows use `items_stretch()` so overflow columns scroll cleanly. Only the docked sidebar publishes `setShared("termctl.state")`, `setBadge`, and notifications. `Stage View` (`toggle-stage`) focuses the target coordinator pane via `pane.focus`, switches target cleanly when already in stage, zooms it when sharing a split tab, hides Herdr's left sidebar (`layout.hide`), and resizes the cockpit (`layout.resize`), restoring everything on exit or toggle OFF. It calls `close(_cx)` cleanly on reload, attaches an HTTP/1.0 SSE stream over `net.connect` (`sse.js`), fetches `/api/snapshot?fleet=1&board=all` and `/api/telemetry/summary`, and publishes `setShared("termctl.state")` (`coordinatorsByPane`, `leadCoordinator`, `primaryCoordinator`, `stageMode`, `claimByPane` with `liveClaim` + `extraCount` from `claim || last_claim`, `pendingByPane`, `activeTasksCount`, `blockedCount`, `scopeByPane`, `taskByPane`). `termctl-pane` renders Lead Router (gold `★ LEAD ROUTER`), Sub-Coordinator (teal `★ COORD: <name>` + `↑ <parent>`), `Stage`/`Exit Stage` and `Mission` pills, clickable Factory claim pills even on `WORKER` panes (`CLAIM <id> · <ttl>` / `VERIFY <id>` / `NEEDS HUMAN <id>` / `FAILED <id>`, with `+N` overflow count, selecting or opening `Factory Board`), `LEAD:`/`TASK:` role pills, clickable `Inbox (N)` pills, and `→ Lead` / `→ Coord` jump pills with zero extra IPC. When Herdr is hidden (`window()?.visible === false`), background polling/SSE pauses until visible again. If the local server cannot start, `termctl-inbox` falls back to a debounced `watchFolder` loop using `board ls --all --json`.[^herdr-mod]
- **Archive & 3-stage age-based GC (`internal/harness/gc.go`):** Archive helpers never close live panes — `task archive (ID | --settled) [--force] [--json]` (`POST /api/tasks/{id}/archive`, `POST /api/tasks/archive-settled`) and `scope archive (NAME | ID) [--json]` (`POST /api/scopes/{id}/archive`) operate directly on `Registry` without needing a terminal backend, ending active/`exited` leases and recording `task.archive`/`scope.archive` journal entries; `detach --force` also allows `Sender == nil`. `state gc [--dry-run] [--json] [--archive-after DUR] [--purge-after DUR] [--archive-settled]` (`POST /api/state/gc`) routes through `ControlPlane.RunGC` (multi-backend safe-skip) using one `scan(d)` path on an in-memory copy for `--dry-run`: (1) mark dead active leases, open jobs, stale coordinators, and dead `CreatedPane` entries (`>60s`) `lost` with `task.lost`/`scope.lost` journal entries; (2) auto-archive terminal jobs and unbound inactive scopes older than `gc-archive-after` (default `7d`, `TERMCTL_GC_ARCHIVE_AFTER`) — `--archive-settled` archives `done`/`lost` immediately while preserving `j.Ended`/`s.DroppedAt` historical timestamps; and (3) purge closed jobs, dropped scopes, orphaned old notices, unreachable ended leases (preserving active and `Parent`/`Root`-referenced lease chains without seeding from `d.Created`), stale `CreatedPane` entries, `done` board items, and resolved (`answered`/`dismissed`) inbox asks older than `gc-purge-after` (default `30d`, `TERMCTL_GC_PURGE_AFTER`). `harness-ops serve` reads config live via `GCArchiveAfterFunc`/`GCPurgeAfterFunc`, runs Stages 2 & 3 (`SkipLiveCheck: true`) automatically every `6h` (`DefaultAutoGCInterval`), and waits for any in-flight GC pass to exit on shutdown.
- **Inbound channel Lead Router fallback:** when a chat bridge message arrives in `ControlPlane.DeliverInboundChannel` without a thread target (`TargetScope`/`TargetPane`) or `channels.json` `DefaultTarget`, it falls back to the active `lead: true` coordinator pane in `registry.json`.[^control]
- **Singleton loopback SSE server (`serve ensure|status|stop`):** `internal/web/daemon.go` writes `<stateRoot>/serve.json` (`0600`) with PID, bound address, URL, version, and auto-generated 32-hex bearer token whenever `serve` binds loopback. `serve ensure` acquires `serve.lock`, reuses a healthy instance whose `version` matches `cli.Version` (and cleanly restarts an older daemon while preserving its loopback address and bearer token), falls back to `127.0.0.1:0` if `7509` is taken by another process, and spawns a detached child (`Setsid: true`). `serve stop` sends `SIGTERM` (then `SIGKILL` after 2 s) and cleans `serve.json`. `/api/events` emits per-file `changed` arrays on a 250 ms poll tick.[^web]
- **Backend scoping (`ControlPlane.Backend`):** when `--backend` or `-L <socket>` is given (`harness-ops serve` or `ui`), `ControlPlane` restricts `ListAllPanes` and `OpenBackend` to that single backend rather than enumerating other desktop backends (`iTerm2`, `hc`, `rex`).[^control]
- **Isolated state guard (`ControlPlane.ValidateIsolation`):** when `TERMCTL_STATE_DIR` (or `ControlPlane.Root`) is non-live (`harness.IsIsolatedStateDir`), `serve`, `ui`, `bridge`, `ListAllPanes`, and `OpenBackend` fail closed with exit `6` (`CodeGuard`) unless scoped to an isolated backend (`--backend tmux -L <private-socket>`, `hc` with `HC_SESSION` and unset `HC_SOCKET`, `rex` with `REX_SERVER`, or a test `Factory`) or explicitly overridden with `--allow-live-backends` (`ControlPlane.AllowLiveBackends`). This prevents test runners or fuzzers with isolated state dirs from reading or sending to unrelated live desktop panes (`TestControlPlaneValidateIsolation`, `TestServeRefusesIsolatedStateWithoutBackendOrOverride`).[^control]
- **Terminal & wake-up sanitization:** `harness.SanitizeTerminalText` strips ANSI CSI/OSC sequences, BEL, and C0/C1 control bytes in `FormatReplyNotice`, `ControlPlane.SendPane`, and `tui.Render`, preventing untrusted asks, board specs, or pane titles from injecting escape sequences or extra command lines.[^inbox][^tui]

## Security guards on `serve`

`web.ValidateConfig` fails closed with exit `2` if `--listen` is non-loopback or `--require-auth` is set without `--token` (`TERMCTL_WEB_TOKEN`) or `--trust-proxy-header`.[^web]

- **CSRF & auth checks:** mutating `POST` handlers (including `/api/logout`) verify constant-time `Authorization: Bearer` tokens before bypassing browser checks, enforce strict `Sec-Fetch-Site` (`same-origin` or `none`), and parse `Origin` (or `Referer` when `Origin` is absent) via `url.Parse` to reject scheme mismatches and `user@host` authority tricks.[^web]
- **Artifact preview containment:** `readSafeArtifactPreview` resolves symlinks (`filepath.EvalSymlinks`), pins previews to configured `--project` (or safe non-system, non-dotfile user project roots via `isSafeProjectRoot`), `stateRoot`, and `~/.cache`/`~/.local/state/agent-ops`, blocks secret paths/extensions (`.env*`, `.ssh`, `*secret*`, `*credential*`, `.pem`, `.key`, `.sqlite*`, `.db`), and rejects NUL-containing binaries.[^web]

# Local operational telemetry

`internal/harness/telemetry.go` records lightweight operational metrics to `~/.cache/termctl/telemetry.jsonl` (`$TERMCTL_STATE_DIR/telemetry.jsonl` for isolated runs, or `$TERMCTL_TELEMETRY_DIR`). Keeping the live file under `~/.cache/termctl/` (outside `~/.local/state/termctl/`) prevents Herdr's `watchFolder` fallback from spinning on telemetry writes.

- **Privacy & bounds:** stores only canonical command/route names, surface (`cli`, `hook`, `http`, `sse`, `herdr`, `web`), backend, harness format, exit/HTTP status, `duration_ms`, and short sanitized tokens (`[A-Za-z0-9._:/-]`) — never prompts, message text, or credentials. Rotates to `telemetry.jsonl.1` at `5 MB` (`DefaultTelemetryMaxBytes`). Set `TERMCTL_TELEMETRY=0` to disable recording.
- **Surfaces:** `App.Harness` and `App.Termctl` log CLI verbs and reminder hooks (`reminded` vs `silent`); `Server.guardRoute` wraps non-SSE `/api/*` routes (tagging `X-Termctl-Surface: herdr` vs `web`); `handleEvents` logs one `sse.session` summary on disconnect; `POST /api/telemetry` accepts `herdr.*`/`web.*` client events from `termctl-inbox` (`sse_connect`, `sse_disconnect`, `sse_fallback`, `tab`, `action_error`); `GET /api/telemetry/summary` serves read-only rolled-up stats for the Herdr `Pulse` tab and Mission Control view without inflating counts.
- **Summary command:** `harness-ops telemetry [--days N] [--limit N] [--json] [--reset]` prints totals, error rate, surface/backend/harness/err-kind counts, `lead_busy_no_workers`, hook/SSE/Herdr rollups, and per-command `p50`/`p95` latency.

[^board]: internal/harness/board.go
[^inbox]: internal/harness/inbox.go
[^control]: internal/harness/control.go
[^tui]: internal/tui/model.go
[^web]: internal/web/server.go
[^herdr-mod]: herdr-mod/termctl-inbox/main.js
