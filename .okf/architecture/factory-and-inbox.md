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
    resource: skills/agent-ops/factory.md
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
- `BoardStore` uses `withFlock` (`board.lock`) and `atomicWriteJSON` (`.board-*` temp rename + directory `fsync`), preserving unknown JSON fields.

# Structured Decision Inbox

Agents working in headless or noisy TUIs (such as `agy`) escalate decisions via `harness-ops ask` instead of printing prose choices in scrollback:

- **Synchronous (`--wait`):** sets `waiter_pid` and polls until answered or dismissed (exit `5` on timeout).
- **Asynchronous (default):** returns the `a` + 6 hex ID immediately. When a human answers from CLI, TUI, Herdr mod, or Web UI and no live `waiter_pid` exists, `ControlPlane.DeliverAskReply` pushes `[inbox <id> answered by <by>] ...` to the asking pane with `SenderTag("inbox")`.
- **Optional ping hook:** when `notify-cmd` is configured (`~/.config/termctl/config` or `TERMCTL_NOTIFY_CMD`), `harness-ops ask` spawns it asynchronously (5s timeout) with `TERMCTL_ASK_ID`, `TERMCTL_ASK_TITLE`, `TERMCTL_ASK_RISK`, `TERMCTL_ASK_SUMMARY`, and `TERMCTL_WEB_URL`.

# Three operator surfaces

All three surfaces share `ControlPlane` and never invent separate state files:[^control]

| Surface | Package / Files | Transport | Best for |
|---|---|---|---|
| **Interactive TUI** (`harness-ops ui`) | `internal/tui/`, `internal/cli/ui.go` | Raw TTY (`termios` + ANSI), 50-col mobile and wide split modes | SSH, tmux, and `hc` terminals viewed on **Herdr Mobile**[^tui] |
| **Herdr Desktop Mod** (`herdr-mod`) | `herdr-mod/termctl-inbox/`, `internal/cli/herdr_mod.go` | Native GPUI mod watching `~/.local/state/termctl` and invoking `harness-ops` | Desktop side panel beside live Herdr terminals[^herdr-mod] |
| **AFK Web Inbox** (`harness-ops serve`) | `internal/web/`, `internal/cli/serve.go` | Embedded SPA + REST + SSE (`/api/events`) + PNG screens (`internal/look`) + [channel bridge](/architecture/channel-bridge.md) (`--channels-config`) | Phone/browser triage behind Pocket ID / Cloudflare Tunnel (`ops.3cxo.work`)[^web] |

- **Herdr Desktop Mod (`herdr-mod`):** `herdr-mod/termctl-inbox/main.js` resolves `harness-ops` via `$PATH` first and falls back to `~/.local/bin/harness-ops` only when `harness-ops` is missing from `$PATH` (exit `127`), with guarded `JSON.parse` and error surfacing across all three tabs.[^herdr-mod]
- **Backend scoping (`ControlPlane.Backend`):** when `--backend` or `-L <socket>` is given (`harness-ops serve` or `ui`), `ControlPlane` restricts `ListAllPanes` and `OpenBackend` to that single backend rather than enumerating other desktop backends (`iTerm2`, `hc`, `rex`).[^control]
- **Isolated state guard (`ControlPlane.ValidateIsolation`):** when `TERMCTL_STATE_DIR` (or `ControlPlane.Root`) is non-live (`harness.IsIsolatedStateDir`), `serve`, `ui`, `bridge`, `ListAllPanes`, and `OpenBackend` fail closed with exit `6` (`CodeGuard`) unless scoped to an isolated backend (`--backend tmux -L <private-socket>`, `hc` with `HC_SESSION` and unset `HC_SOCKET`, `rex` with `REX_SERVER`, or a test `Factory`) or explicitly overridden with `--allow-live-backends` (`ControlPlane.AllowLiveBackends`). This prevents test runners or fuzzers with isolated state dirs from reading or sending to unrelated live desktop panes (`TestControlPlaneValidateIsolation`, `TestServeRefusesIsolatedStateWithoutBackendOrOverride`).[^control]
- **Terminal & wake-up sanitization:** `harness.SanitizeTerminalText` strips ANSI CSI/OSC sequences, BEL, and C0/C1 control bytes in `FormatReplyNotice`, `ControlPlane.SendPane`, and `tui.Render`, preventing untrusted asks, board specs, or pane titles from injecting escape sequences or extra command lines.[^inbox][^tui]

## Security guards on `serve`

`web.ValidateConfig` fails closed with exit `2` if `--listen` is non-loopback or `--require-auth` is set without `--token` (`TERMCTL_WEB_TOKEN`) or `--trust-proxy-header`.[^web]

- **CSRF & auth checks:** mutating `POST` handlers (including `/api/logout`) verify constant-time `Authorization: Bearer` tokens before bypassing browser checks, enforce strict `Sec-Fetch-Site` (`same-origin` or `none`), and parse `Origin` (or `Referer` when `Origin` is absent) via `url.Parse` to reject scheme mismatches and `user@host` authority tricks.[^web]
- **Artifact preview containment:** `readSafeArtifactPreview` resolves symlinks (`filepath.EvalSymlinks`), pins previews to configured `--project` (or safe non-system, non-dotfile user project roots via `isSafeProjectRoot`), `stateRoot`, and `~/.cache`/`~/.local/state/agent-ops`, blocks secret paths/extensions (`.env*`, `.ssh`, `*secret*`, `*credential*`, `.pem`, `.key`, `.sqlite*`, `.db`), and rejects NUL-containing binaries.[^web]

[^board]: internal/harness/board.go
[^inbox]: internal/harness/inbox.go
[^control]: internal/harness/control.go
[^tui]: internal/tui/model.go
[^web]: internal/web/server.go
[^herdr-mod]: herdr-mod/termctl-inbox/main.js
