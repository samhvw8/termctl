# Agent guide — termctl

termctl drives terminal panes through backends (iTerm2, tmux, Herdr `hc`, Rex; Ghostty is unsupported: it has no screen-read API).
`harness-ops` sits on top and talks to coding-agent TUIs: draft check, slash commands,
idle waits, spawn, tagged messages. It replaced the logic of the old `agent-msg` script;
the `agent-ops` skill now calls `harness-ops` directly.

Project knowledge lives in `.okf/`. Update it in the same change as the code it
describes, and run the validator.

## Layout

| Path | What |
|---|---|
| `cmd/` | `termctl`, `harness-ops`, `termctl-chan-telegram`, and `termctl-chan-teams` entry points |
| `internal/term/` | Layer 1: backends (`tmux.go`, `iterm2.go`, `hc.go`, `rex.go`, `ghostty.go`), target resolution, process helpers |
| `internal/iterm2api/` | iTerm2 client: `api.proto` holds only the messages we use, `client.go` connects and calls |
| `internal/harness/` | Layer 2: `profiles.go` (screens), `ops.go`, `tasks.go`, `registry.go`, `board.go` (Usenet claim board), `inbox.go` (Decision Inbox), `channel.go` (`chan:<id>` queues), `control.go` (shared operator ControlPlane) |
| `internal/channel/` | Pluggable chat bridge: NDJSON `stdio` protocol, `channels.toml` loader + drop-in discovery, supervised `Bridge` |
| `internal/look/` | `read --image` and `--squeeze`: lays out and renders a captured screen as a PNG (`Plan`, `Render`, `RenderStyled`) |
| `internal/tui/` | Responsive interactive ANSI TUI (`harness-ops ui` / `tui`) for desktop and narrow Herdr Mobile panes |
| `internal/web/` | Mobile-first AFK Web Inbox server + embedded SPA (`harness-ops serve`) with SSE and PNG screens |
| `herdr-mod/` | Embedded native Herdr desktop GPUI mods (`termctl-inbox`, `termctl-pane`) installed via `harness-ops herdr-mod install` |
| `skills/agent-ops/` | Foundation `agent-ops` skill (panes, messaging, tasks, scopes, dialogs, `pair`, `live-team`, `swarm`) |
| `skills/meta-coordinator/` | Upper-layer `meta-coordinator` skill (Lead Router, Sub-Coordinator, Area Lead, Advisor; formerly `superagent`) |
| `skills/software-factory/` | Branch `software-factory` skill (claim board, oracle-first specs, 4-tier verification, Decision Inbox, `ui`/`serve`/`herdr-mod`) |
| `hooks/termctl/` | `hordo` hook (`hooks.json`) running `harness-ops hook` for dynamic coordinator, area-lead, factory-worker, and managed-worker reminders |
| `plugins/` | Zero-dep Bun/TypeScript channel SDK (`sdk-ts/`), runnable `chan-echo-ts`, and `chan-template-ts` starter |
| `internal/cli/` | Both command lines |
| `internal/termtest/` | Fake backend and the fake harness REPL for tests |
| `e2e/` | Real binaries against tmux on a private socket, and the opt-in iTerm2 and hc tests |
| `scripts/dist.sh`, `.github/workflows/release.yml` | Release archives, built and published on a version tag |

## Commands

```sh
mise run test          # unit + tmux integration on a private socket
mise run test:iterm    # opt-in: acts only on scratch iTerm2 tabs it opens, closes them
mise run test:hc       # opt-in: a private herdr-core (own HC_SESSION and XDG paths), stopped at the end
mise run test:dialogs  # opt-in, costs model turns: real claude (haiku) and agy dialogs on iTerm2 scratch tabs, private tmux, Rex and hc; prints the matrix and notice latency
mise run check         # tests + OKF validator
mise run install       # build termctl, harness-ops, and Go channel plugins into ~/.local/bin
mise run proto         # regenerate the iTerm2 messages after editing api.proto
```

Releases: push a `v*` tag. See `.okf/playbooks/cut-a-release.md`.

## Rules

- Exit codes are the contract: 0 ok, 1 backend error, 2 refused target/usage, 4 draft on input line (for msg and slash: the text was not typed), 5 wait timeout, or typed text that stayed on the input line (it may still arrive: never resend), 6 refused by a safety limit, 7 no dialog on screen or not the one expected.
- A dialog answer never uses digit keys (they submit at once on Claude Code): arrows, a check on screen, then Enter. A choice that widens permission needs `--persist`.
- Never send to a pane resolved by focus. A target that is not unique, or is your own pane, is refused.
- Layer 1 knows nothing about harnesses. Harness logic goes in `internal/harness/`.
- Moving or arranging panes never restarts a program. A backend that cannot move a live pane has no `Mover`/`Breaker`/`Swapper`/`Arranger` method and is refused by name.
- **`~/.local/state/termctl` is live data for other agents' running tasks. Never delete it or anything in it, by hand or by script.** Run every experiment, test and manual script with `TERMCTL_STATE_DIR` set to a temp directory. Clean up with `harness-ops state clean`, which refuses the live directory.
- Tests never touch the real registry: a test binary that resolves the default state directory panics.
- Tests never read the user's config (`~/.config/termctl/config`): `TestMain` in `internal/cli` and `e2e` points `TERMCTL_CONFIG` at a temp file and unsets `TERMCTL_SPAWN_BACKEND`. A new test package that runs the CLI does the same.
- Tests that open panes must create them, and close them. tmux tests use private sockets named `termctl-test-*`; hc tests use a private core: `HC_SESSION=termctl-test-*` with their own `XDG_RUNTIME_DIR`, `XDG_STATE_HOME` and `XDG_CONFIG_HOME`. Never run `hc` without those set, and unset `HC_SOCKET` (it wins over `HC_SESSION`, and the user's shell exports it): every hc command auto-starts a core, and the user's core is live data. Example: `env -u HC_SOCKET -u HC_TERMINAL_ID -u HC_TERMINAL_SOCKET HC_SESSION=termctl-test-x XDG_RUNTIME_DIR=… XDG_STATE_HOME=… XDG_CONFIG_HOME=… hc …`.
- Parsing a harness screen against a real capture: add the capture to `internal/harness/profiles_test.go`.
- Private servers keep sockets under `/tmp` (a Unix socket path is limited to about 104 bytes); `TERMCTL_TEST_SHORT_DIR` moves them, for example to a short symlink into a scratch folder.
- A real harness started by a test gets `TERMCTL_STATE_DIR` and `PATH` in its command line: an iTerm2 tab has iTerm2's environment, not the test's, and a worker that runs `harness-ops task done` would otherwise reach the live registry.
- A session that ends within seconds makes iTerm2 raise a modal that stalls its whole API. Never spawn something that can exit at once without the wrapper in `iterm2Command`.

## Code intelligence

Indexed with Panograph (`.panograph/`). Use `pano_query` / `pano_impact` (or `pano find` / `pano blast`) for symbol and call-graph questions before grepping.
