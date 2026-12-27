---
name: software-factory
description: "Run Software Factory mode with harness-ops: Usenet claim board (board post/ls/show/claim/renew/release), oracle-first specs, TTL path leases, 4-tier verification gates, structured human Decision Inbox escalations (harness-ops ask/inbox), control-plane surfaces (ui, herdr-mod, serve), and restoring after <factory-worker-restore> or [factory:...] hook notices. Use the agent-ops skill for worktrees and pane messaging, and meta-coordinator for mixed-workstream push routing."
argument-hint: "[post | claim | verify | ask | ui | serve] <request>"
---

# software-factory

Pull-based production-line branch built on top of `agent-ops`. Use the `agent-ops` skill for git
worktrees (`worktree.md`), pane messaging, and task primitives; use `meta-coordinator` when routing
across mixed workstreams through long-term area leads. Call `harness-ops` by name in every command:
a shell variable does not survive between tool calls.

```bash
harness-ops board post --title T --oracle CMD [--paths P] [--risk low|medium|high] [--spec S | --spec-file F]
harness-ops board ls [--project DIR] [--status S] [--json]
harness-ops board show <id> [--json]
harness-ops board claim <id> [--ttl 30m] [--owner O] [--task T]
harness-ops board renew <id> [--ttl 30m]
harness-ops board release <id> [--status open|verify|needs-human|done|failed] [--summary S] [--evidence E] [--force]
harness-ops ask --title T --summary S [--kind decision|approval|info|artifact] [--risk low|medium|high] [--option "*Label:Desc"]... [--artifact PATH] [--board ID] [--wait [--timeout S]]
harness-ops inbox ls [--all] [--project DIR] [--json]
harness-ops inbox show <id> [--json]
harness-ops inbox reply <id> (--pick N | --approve | --reject | --text "...") [--note "..."] [--no-notify]
harness-ops inbox dismiss <id> [--no-notify]
harness-ops task review <id> --blind --harness claude --model <m> [--brief-file F]
harness-ops ui [--tab inbox|board|fleet] [--project DIR]   # interactive TUI dashboard (alias: tui; works in any terminal and Herdr Mobile)
harness-ops serve [ensure | status | stop] [--listen 127.0.0.1:7509] [--token T] [--trust-proxy-header H]   # AFK mobile-first web inbox & singleton SSE daemon
harness-ops herdr-mod (install [--layout] [--switch] | layout [--name N] [--force] [--dry-run] [--switch] | status)   # install native Herdr cockpit mods or check drift
harness-ops telemetry [--days N] [--limit N] [--json] [--reset]   # local operational telemetry summary
```

Software factory mode turns a project into an **outcome-driven production line**: failing specs enter
a shared claim board, isolated workers pull and prove fixes against executable oracles, tiered gates
filter out bad diffs before merge, and only high-risk or ambiguous calls escalate to the human
Decision Inbox.

This complements `meta-coordinator`. Meta-coordinator mode routes across mixed workstreams
(build, research, writing, ops) through area leads; **factory mode** replaces manual per-turn task
pushing with a pull queue, path leases, and automated verification gates.

## Core primitives

| Stage | Mechanism | Command / Tool |
|---|---|---|
| **1. Intake (Oracle-first)** | Every unit of work carries a failing executable oracle (`--oracle`), declared file paths (`--paths`), and risk (`low \| medium \| high`) | `harness-ops board post` |
| **2. Usenet claim board** | Workers check active path leases, atomically claim one open item with a TTL (`--ttl 30m`), and renew if work runs long | `harness-ops board ls` · `board claim` · `board renew` |
| **3. Isolated build** | Each worker builds in its own worktree (`agent-ops` `worktree.md`) until `--oracle` passes, then removes any `known_failure` marker in the same commit | `git coworktree add` · `board release` |
| **4. Tiered verification** | Tier 0 deterministic checks → Tier 1 fast yes/no classifier (TypeSafe/Jev when present) → Tier 2 blind review → Tier 3 human gate | `task review --blind` · `harness-ops ask` |
| **5. Closed feedback loop** | Verification failures, production alerts, or review rejections post new failing-oracle specs back to the board instead of silent ad-hoc edits | `harness-ops board post` |
| **6. Human control plane** | One structured Inbox across all backends (`iTerm2`, `tmux`, `hc`, `rex`) in terminal TUI, Herdr desktop mod, and AFK web view | `harness-ops ui` · `herdr-mod` · `harness-ops serve` |

## 1. Intake: failing oracle first

Never post vague prose tasks to a factory queue. A spec is **ready** only when:
- `--oracle "<command>"` fails on current `HEAD` and passes when the spec is met (a test, reproducer, diff check, or `known_failure` marker).
- `--paths "<glob-or-dir>,..."` names the files or directories the worker expects to touch.
- `--risk low|medium|high` grades blast radius:
  - `low`: isolated tests, docs, pure refactors inside declared paths.
  - `medium`: shared modules, API contracts, schema/config changes.
  - `high`: auth, payments/money, data deletion, infra/deploy, security, or irreversible external actions.

```bash
harness-ops board post \
  --title "Fix TTL expiry race on claim renew" \
  --oracle "go test ./internal/harness -run TestBoardClaimExpiry" \
  --paths "internal/harness/board.go,internal/harness/board_test.go" \
  --risk low \
  --spec "Renewing an expired claim must fail unless re-claimed atomically."
```

## 2. Pull loop & path leases (Usenet board)

Parallel workers pull work without a central manager routing every turn:

1. **List open specs and live path claims:**
   ```bash
   harness-ops board ls --project .
   ```
2. **Claim one open item atomically:**
   ```bash
   harness-ops board claim <id> --owner <pane-or-task> --ttl 30m
   ```
   - If another worker holds an unexpired claim on `<id>` **or** on overlapping `--paths` in the same project, `board claim` refuses with exit `6`. Pick another item or wait.
   - Claims expire automatically after `--ttl` (default `30m`), returning the item to `open` so a crashed worker never stalls the factory.
3. **Renew before TTL expiry on longer runs:**
   ```bash
   harness-ops board renew <id> --ttl 30m
   ```
4. **Work in a git worktree** (`agent-ops` `worktree.md`), stay inside the claimed `--paths`, run `--oracle` until it passes, and run `git status` / `git diff` to confirm no stray files changed.
5. **Hand off to verification or release back to open:**
   ```bash
   harness-ops board release <id> --status verify --summary "Oracle passes; 2 tests added" --evidence "go test ./internal/harness/... ok"
   # Or if blocked/incomplete:
   harness-ops board release <id> --status open --summary "Blocked: needs API schema call"
   ```

## 3. Tiered verification gate

No worker approves its own change. Route items at `status = verify` by risk:

| Tier | Check | Runs on | Pass → | Fail → |
|---|---|---|---|---|
| **0. Deterministic** | `--oracle`, full suite, linter, path-fence check (diff stays inside claimed `--paths`) | All items (`low`, `medium`, `high`) | `low` → `done` (or Tier 1 if configured); `medium`/`high` → Tier 2 | Post failing detail back (`board release --status open` or new `board post`) |
| **1. Fast classifier** *(optional)* | TypeSafe/Jev yes-or-no invariants + 5-axis risk check *(impact, verification, alignment, error detection, rollback cost)* | `low` / `medium` when project uses `typesafe-ai` | `low` → `done`; `medium` → Tier 2 | Escalate to `high` or return to worker |
| **2. Blind review** | `harness-ops task review <id> --blind` on another context/model family (`other-family`) checking spec vs diff | `medium`, `high`, or Tier 1 escalation | `medium` → `done`; `high` → Tier 3 | Post review findings as new `board post` or `task send` fix round |
| **3. Human gate** | Structured decision card via `harness-ops ask` with risk badge, diff/test evidence, and explicit options | `high`, irreversible/outward actions, or 2× failed checks | `board release <id> --status done` | `board release <id> --status failed` or post revised spec |

## 4. Structured human escalation (`ask`)

When human input is needed (Tier 3 gate, ambiguous requirement, outward/destructive action, or credential/trust boundary), **never** dump raw prose and wait passively in terminal scrollback. Send a structured card:

```bash
harness-ops ask \
  --kind approval \
  --risk high \
  --board <board-id> \
  --title "Merge migration dropping legacy v1 table?" \
  --summary "Oracle and blind review pass; touches production schema rollback path." \
  --option "*Approve merge:Run migrate + mark board done" \
  --option "Hold & inspect:Keep branch open for manual review" \
  --artifact reports/261218-migration/index.html \
  --wait --timeout 3600
```

- With `--wait`, `ask` blocks until Sam answers from the terminal TUI (`harness-ops ui`), Herdr desktop mod (`termctl-inbox`), or AFK web UI (`harness-ops serve`), and prints the chosen action as JSON/text.
- Without `--wait`, `ask` returns the ask ID immediately so your turn can end; when Sam replies, `harness-ops` delivers a wake-up message (`[inbox <id> answered by ...]`) straight to your pane.

## 5. Compaction & lease reminders

The zero-IPC hook (`hooks/termctl/hooks.json`, calling `harness-ops hook`) reads `board.json` directly alongside `registry.json` *(no terminal IPC)*:

- **Active unexpired claim** matching your pane ID, active task ID, or scope name emits:
  - `<factory-worker-restore>` on `session-start`, `post-compact`, or a new compaction `CHECKPOINT`, listing each claim's ID, title, oracle, and paths, and pointing to `load skill software-factory`.
  - `[factory:<id>]` on ordinary `prompt` turns with claimed paths, oracle reminder, and `(skill: software-factory)`.
- **Overlay:** when a managed leaf worker holds an active board claim, the factory reminder overlays onto its restore and prompt turns. Once the claim is released or expires, the hook returns silent on ordinary prompts again.
- **No active claim:** normal sessions stay completely silent *(zero tokens)*.

## 6. Control plane (local, Herdr, and AFK)

Run whichever surface matches where you are:

- **Any terminal / SSH / Herdr Mobile:**
  ```bash
  harness-ops ui
  # Inside hc (survives lid close & shows in Herdr Mobile):
  hc run --bg --keep --name inbox harness-ops ui
  ```
- **Herdr Desktop App:** install the native GPUI mods and personal layout (`harness-ops herdr-mod install --layout --switch`) for live Inbox, Board, and multi-backend Fleet right beside your terminals. Check drift anytime with `harness-ops herdr-mod status`.
- **AFK on phone / browser (`ops.3cxo.work`):**
  ```bash
  harness-ops serve --listen 127.0.0.1:7509
  ```
  Tunnel `127.0.0.1:7509` via Cloudflare Tunnel or `3cxo` nginx with Pocket ID auth (see `.okf/playbooks/afk-web-inbox.md`).
