---
name: meta-coordinator
description: "Coordinate multi-workstream agent runs as Lead Meta-Coordinator (global router), workspace Sub-Coordinator, Area Lead (--sub-depth 1), or Advisor: toggle harness-ops coordinator on|off|status, route across long-term leads, adapt policy by worktype, run drift-gated eviction audits, and recover from <lead-router-restore>, <meta-coordinator-restore>, or <area-lead-restore> hook notices. Formerly superagent mode. Use the agent-ops skill for pane/message/dialog/roster/memory primitives, and software-factory for pull-based claim boards and Decision Inbox."
argument-hint: "[on [context] | off | status | lead] <request>"
---

# meta-coordinator

Upper coordination layer built on top of `agent-ops`. Use the `agent-ops` skill for pane/message/dialog
primitives, `roster.md`, `roles.md`, and `memory.md`; use the `software-factory` skill for pull-based
claim boards (`board`) and human Decision Inbox (`ask`/`inbox`). Call `harness-ops` by name in every
command: a shell variable does not survive between tool calls.

```bash
harness-ops coordinator (on [--lead | --no-lead] [--name N] [--parent PANE] [--note F] [--context T] [--project D] | off | status [--all]) [--json]   # toggle Lead Router or sub-coordinator mode
harness-ops hook (session-start | prompt | post-compact | config [--bin PATH] [--write PATH] [--force]) [--format claude|agy]   # zero-IPC dynamic reminder hook (config prints or writes hooks.json)
harness-ops attach <pane> [--name N] [--about "..."] [--stall 30m] [--sub-depth K] [--mark M] [--notify] [--force]   # lead a session by scope, no task
harness-ops detach <scope|pane> [--keep] [--notify]  # let a session go without closing it
harness-ops report "<one line>" [--notify]           # run by an attached lead: report up without a task
harness-ops scope ls [--all] [--tree] | scope show <name>   # your attached sessions
harness-ops task new <harness> --title T (--brief "..." | --brief-file F) --cwd D [--reuse <target>] [--command CMD] [--max N] [--timeout S] [--sub-depth K] [--tree-max M] [--defer [--wait-ack S]] [--mark M]
harness-ops task ls [--all] [--tree] | task show <id> | task send <id> "<text>" | task accept <id> [--close] | task close [--tree] [--force] <id>
harness-ops resume <id|scope> | resume . [--tree]    # recover state, open scopes/tasks, notes, and last entries
harness-ops note <what> ["<text>" | --file F]        # file a policy pointer, brief, or handoff in the journal folder
harness-ops log [--project .] [--task <id>] [--scope <name|id>] [--pane <target>] [--since 2h] [-n 50]
harness-ops mark <self|id|scope|pane> <text> | --clear
harness-ops send <target> "<message>"                # route work to a sub-coordinator or area lead
harness-ops read <target> [-n 40]                    # inspect without interrupting
harness-ops ls [--mine]                              # check panes and status
harness-ops telemetry [--days N] [--limit N] [--json] [--reset]   # local operational telemetry summary
```

Meta-coordinator mode *(formerly superagent)* turns the current session into the coordinator of the
whole run. It routes work to long-term area leads, each the coordinator of its segment, plus an
optional advisor. Leads start the workers and verifiers; the meta-coordinator does so **only** in
special cases. It adapts to **workload** (concurrency, quota) and **worktype** (build, research,
writing, ops, or mixed). Toggle it on or off per session with `harness-ops coordinator on|off`.

## Coordinators: the meta-coordinator and its leads

Two levels coordinate, agents below them do the work. The meta-coordinator coordinates the whole run.
Each lead is a smaller coordinator for its own segment. Neither does the segment's work.

| Who | Lives | Takes from | Sends to | Keeps track of |
|---|---|---|---|---|
| Meta-coordinator | Longest: the whole horizon, across many requests, compactions and restarts | Sam | The segment's lead (started or reused). Special case: a worker or verifier directly (below) | Every lead, and what waits on Sam |
| Lead | Long: as long as its segment, across many requests | The meta-coordinator, or Sam directly | Agents it starts for the job: workers, verifiers, subagents, or (in `agy`) short-lived `swarm` members | Its segment's plan, its agents, its note |
| Worker | Medium: one job, kept warm through its fix rounds, closed when accepted | Whoever started it: its lead, or the meta-coordinator | Nobody below it; it reports to whoever started it | Its job |
| Verifier | Short: one check, closed after the verdict; a recheck starts with a clean context (new or `--reuse`) | Whoever started it: its lead, or the meta-coordinator | Nobody below it; it reports to whoever started it | Its check |

**The meta-coordinator starts a worker or verifier directly** only when a lead would cost more than
the job: it is too small to split, or a one-off outside every segment. It then keeps that agent
going, checks it and closes it, as a lead would. If the job grows, or keeps coming back, it goes to a
lead.

A shorter-lived agent's end never ends a longer-lived one. The worktype table below can shorten a
worker's life.

**Both stay free.** Judge a job by whether it holds your turn, not by its kind:

- **Do it yourself only** when it is fast and finishes quickly: a short look (read, search, check a
  state) or coordination (plan, split, route, message, decide, check a result, keep the note).
- **Delegate it** when it would edit files, run builds/tests, take long, or keep you waiting,
  however it starts. A job that starts fast but must be followed to its end counts. In doubt,
  delegate.
- **Approval covers the job, not who does it.** Sam's yes does not make it yours to run.
- **Hand over** the goal, any live handle (a session ID, a URL, a log) and the check.
- **Then end your turn;** the report wakes you. Do not block or poll for it.
- **Already in a long job?** Hand over the rest the same way and stop.

**The lead also keeps its agents going** until the request is done:

- **Short-term vs long-term workers:** spawn `harness-ops task new` (`--sub-depth 0`) for one-off or short jobs (fixes, reviews, audits), and `harness-ops spawn` + `attach --sub-depth 0 --notify` for recurring sub-tracks that stay alive across multiple requests.
- **Launch independent spawns in parallel:** start independent `task new` calls concurrently rather than sequentially so startup waits (`10s–120s` per Claude pane) do not stack.
- Start an agent for each job it splits off, or reuse one that already holds the context. Independent
  jobs run side by side.
- Keep each agent moving: answer its questions and safe dialogs, send the next round, act on a stall.
  If one fails or dies, follow the `agent-ops` skill (## Task or subagent); never restart an unexplained kill.
- Judge the result against the request from its evidence. A check that takes time goes to a verifier,
  never to you. Send the work back if it falls short, then accept it and close what is finished.
- **Never block on `task wait`:** end your turn after delegating and let the watcher wake you.
- Report up at each milestone, and when blocked. The meta-coordinator talks to the lead, not to its
  agents.

**Meta-coordinator routing discipline:**
- Register a workspace meta-coordinator explicitly with `harness-ops coordinator on` when you want a named note/context or Lead Router flag. Otherwise `harness-ops` auto-promotes callers on delegation/calls so zero-IPC hooks auto-apply (worker -> Area Lead, lead -> Sub-Coordinator, sub-coordinator -> Lead Router; never downgrades, skips leaf workers and upward replies).
- Opt out of auto-promotion and auto/implicit role hooks via `TERMCTL_AUTO_ROLE=off` (e.g. `mise.toml` `[env]`), workspace `.termctl.toml` (`auto_role = false`), `harness-ops config space . set auto-role off` (`--local` writes `.termctl.toml`), global `harness-ops config set auto-role off`, or per-session `harness-ops coordinator off` (clears both coordinator and auto-lead roles).
- Frame messages to leads as **delegation briefs** (*"assign/spawn a worker for X"*), **not** inline execution orders (*"build X / run Y"*).
- Keep the meta-coordinator and lead notes under `~80–100` lines as a live snapshot, **not** an append-only log.

## `agy` leads: native `swarm` vs `harness-ops`

> **Warning — `SwarmWait` blocks incoming messages:** while an `agy` lead waits in `SwarmWait`, its pane stays busy and **cannot** receive `harness-ops send` messages from the meta-coordinator. For any work taking `>2 min` when upstream messages may arrive, spawn a `harness-ops` worker (`task new` for short jobs, `spawn` + `attach --sub-depth 0` for long-term tracks) instead of native `swarm`.

When running in `agy` as an area lead *(or as a meta-coordinator handling a direct one-off outside
every lead)*, pick the transport by lifetime and reuse:

| Work shape | Use | Why |
|---|---|---|
| **Short-lived, isolated burst** (`<= 2 min`, no upstream msgs expected): quick councils, reviews, audits | `agy` native `swarm` (`swarm(action="add", workspace="share", ...)`, load `swarm_pane`) | Shared board, isolated working copies, fast spin-up and teardown (`kill` once merged/verified) |
| **Any `>2 min` job, warm, or reused**: area leads, builders kept warm across fix rounds, cross-harness or cross-family roles | `harness-ops` (`task new --sub-depth 0` for short jobs; `spawn` + `attach --sub-depth 0` for long-term tracks) | Persistent panes, keeps the lead pane free for incoming messages, registry tracking, watcher notices, `resume` after restart |

Rules when using native `swarm`:
- Call `swarm` explicitly as instructed here (and load `swarm_pane` before briefing and adding the
  first workers). Use `workspace: "share"` for workers that edit or build at the same time; keep
  readers and reviewers on default `inherit`.
- `swarm` workers do **not** appear in `harness-ops task ls`. Record their outcomes and decisions in
  your agent note, merge/verify their work, `kill` finished workers, and report milestones up with
  `harness-ops report "<summary>" --notify`.
- **Stall notices during `SwarmWait`:** `harness-ops` can fire `looks stalled` (`screen=not-busy, view=unchanged`) while an `agy` lead is legitimately parked in `SwarmWait` waiting on active native swarm workers. Always `read <id>` first and check the footer for `● Agent(worker: ...)` / `@ N/M sub` (plus board post count or `swarm-*` branches) before nudging or interrupting.

## The meta-coordinator note

One file holds the whole run: its rules, the state of each lead, and what waits on Sam. It is the
meta-coordinator's agent note (`agent-ops` `memory.md`), so it lives with the other notes:
`~/.local/state/agent-ops/agents/<project>/meta-coordinator.md` *(if reloading an older run, read
`receptionist.md` as a legacy fallback)*.

- **One writer:** only the meta-coordinator edits it. Leads report milestones with
  `harness-ops report "..." --notify`; you copy what matters into the note.
- **A snapshot, not a log.** Replace a lead's section when its state changes. Delete it when its scope
  is detached and accepted. Stay under about 80 lines. History stays in the journal (`harness-ops log`).
- **Update it** after every lead report, every decision you make for Sam, every question to Sam and his
  answer, and before you end a turn with work in flight.
- **Edit `## Runtime State` in place** to change the run (advisor on or off, a role override). Keep the
  top lines fixed, so mid-run edits keep prompt-cache hits. Then tell each active scope:
  `harness-ops send <scope> "Run state changed: re-read <note path> before your next spawn or escalation."`

```markdown
# Meta-coordinator — <project>
Rules: meta-coordinator skill · History: harness-ops log --project .
Updated: <local time>

## Runtime State
- Advisor: active | off
- Areas:
  - <area>: worktype=<build|research|writing|ops> · eviction=<drift-gated|per-slice|1-turn> · verifier=<tests|sources|rubric|none>
- Role command overrides (replace roster.md on the next task new): none

## Waiting on Sam
- <lead>: <question, one line> (asked <time>)   ← empty when nothing waits

## Leads
### <area> — scope <name> · pane <target> · <harness/model>
- Goal: <one line> · Note: <its agent note path>
- Status: working | idle | blocked | done-unaccepted
- Last heard: <time> — <last report, one line>
- Waiting on: Sam | advisor | worker <task id> | nothing
- Decided for Sam: <decision, time> (only within the mandate)
- Next check: <what you expect next, and by when>

## Parked
- <side issue a lead raised; not acted on>
```

## Compaction & per-turn reminders

The `termctl` hook (`hooks/termctl/hooks.json`, calling `harness-ops hook`) resolves every session's
role dynamically from its pane ID (`term.EnvPaneID`), `registry.json`, and `board.json` *(zero
terminal IPC, no static role prompts needed)*. Restore blocks point to global skill names
(`meta-coordinator`, `software-factory`, `agent-ops`) so recovery works from any repository:

| Tier | Registry / board state | Hook output & skill hint |
|---|---|---|
| **Lead Meta-Coordinator** *(global router)* | `coordinators[pane]` with `lead: true` *(at most **1** globally)* | `<lead-router-restore>` / `[lead-router]` (`skill: meta-coordinator`) with live routing directory of Sub-Coordinators and Area Leads across projects |
| **Sub-Coordinator** *(workspace / sub-workspace)* | `coordinators[pane]` with `lead: false` *(or implicit unleased owner of `sub_depth >= 1` scope / child coord)* | `<meta-coordinator-restore>` / `[meta-coordinator:<name>]` (`skill: meta-coordinator`) with child coordinators, owned leads, and `Reports to:` when `parent` is set |
| **Area Lead** | Active `lease` with `sub_depth >= 1` | `<area-lead-restore>` / `[area-lead:<name>]` (`skill: meta-coordinator`) with `Reports to:` owner and `harness-ops report "..." --notify` |
| **Factory Worker** *(branch)* | Active unexpired claim in `board.json` *(standalone pane, or overlaid on a managed worker)* | `<factory-worker-restore>` / `[factory:<id>]` (`skill: software-factory`) with oracle, claimed paths, and `board release --status verify` reminder |
| **Managed Worker** *(leaf)* | Active `lease` with `sub_depth == 0` and active `owner` *(no active board claim)* | **Restore-only** `<managed-worker-restore>` (`skill: agent-ops`) on `session-start`, `post-compact`, and new `CHECKPOINT` *(silent on ordinary `prompt`)* |
| **Normal Session** | Not in `coordinators`, no active `owner`, no active board claim | **Silent** *(exit `0`, zero tokens)* |

- **Compaction detection:** `prompt` checks `agy_transcript_path` (or `transcriptPath`) for top-level
  `"type":"CHECKPOINT"` JSONL records against `<stateRoot>/hook-state/<session>.json`. When the count
  advances, it fires one full restore block; otherwise it emits the compact anchor *(or nothing for
  ordinary managed leaf workers without a board claim)*.
- **Installing the hook:** print or write the embedded template without cloning this repo via
  `harness-ops hook config [--bin PATH] [--write PATH] [--force]`.

## Toggle

- **On (`meta-coordinator on [context]`):**
  1. Run `harness-ops resume .` and `scope ls --all`. If a meta-coordinator note exists (`resume`
     shows its `policy` pointer; also check legacy `receptionist.md`), reload it instead of starting
     a second run.
  2. Otherwise write the meta-coordinator note from the template: pick the tiers from the workload
     and set each area's worktype. Then file a pointer to it, so `harness-ops resume .` leads back
     to it: `harness-ops note policy "Meta-coordinator note: <note path>"`.
  3. Enable the reminder hook on this pane:
     `harness-ops coordinator on --lead --name router --note <note path>` for the single global chat
     router *(or `--name <workspace> --parent <lead-pane>` for a workspace sub-coordinator; optional:
     `harness-ops mark self META-COORDINATOR`)*.
  4. Attach each workstream pane as an area lead:
     `harness-ops attach <pane> --name <area> --about "note: <agent note path>; worktype: <type>" --sub-depth 1`.
     Each area lead and the advisor is a long-term agent with its own agent note (`agent-ops` `memory.md`). Reuse an
     area's existing name and note when `scope ls --all` or the notes folder has one.
     Then tell each lead its part: `harness-ops send <area> "You lead <area> as its coordinator. Load the meta-coordinator skill (## Coordinators): start agents for the work and keep them going (in agy, use native swarm for short-lived non-reused councils, reviews, or quick implementations). Note: <note path>."`
     A lead started with `task new` gets `--sub-depth 1` and the same line in its brief.
  5. Start or attach one **advisor** (role `advisor`, `--sub-depth 1`) only for 2+ concurrent areas,
     open design or research, or high-risk delivery. An agy advisor follows `agent-ops` `roster.md` (## agy members).
- **Status (`meta-coordinator status`):** run `harness-ops coordinator status`, `harness-ops scope ls --tree`
  and `task ls --tree`. Report the coordinator flag, active scopes, open tasks, `## Runtime State` and
  `## Waiting on Sam` from the note.
- **After compaction or restart** (restart in the same pane, so you still own your leads): run
  `harness-ops resume .` and `scope ls --tree`, then read the note before you route new work. Check
  each lead's `Last heard` against `harness-ops log --scope <name> --since <that time>` and update
  the note.
- **A lead or the advisor crashed** (`scope <name> (...): pane ... exited/lost`): start a replacement
  from `roster.md`, rebind it with `harness-ops attach <new-pane> --name <name> --about "note: <its note path>" --sub-depth 1`,
  and send it: read your note and the `meta-coordinator` skill (`## Coordinators`), then run `harness-ops resume <name>`.
- **Off (`meta-coordinator off`):**
  1. File the meta-coordinator note as the handoff: `harness-ops note handoff --file <note path>`.
  2. Run `harness-ops detach <scope>` on each attached scope. It leaves the panes open and stops the
     30 s idle watcher. Add `--keep` to keep the scope in the default `scope ls`.
  3. Accept and close finished Tier 2 tasks (`task ls`).
  4. Turn off the reminder hook on this pane: `harness-ops coordinator off` *(and `harness-ops mark self --clear` if you marked it)*, then return to normal single-agent mode.

## Adapt by worktype and workload

One run can hold areas of different worktypes. Set each area by its worktype:

| Worktype | Active tiers | Handoff | Worker reuse | External check |
|---|---|---|---|---|
| **Build** (code, data, infra) | Meta-coordinator, area lead, worker, verifier (+ advisor for design or review) | `brief.md`, plus `progress.md` for work over 1 turn | Keep the worker warm across fix rounds (`task send`); advisor audits `progress.md`; short verifier (`--reuse` per diff slice, or `agy` `swarm` for non-reused checks) | Tests, builds, linters, schema validators |
| **Research / analysis** | Meta-coordinator, area lead, advisor, workers | `brief.md` + `progress.md` (questions, sources checked, gaps) | New worker per sub-question (`--reuse`, or `agy` `swarm` for a one-shot sweep); keep the advisor warm for synthesis | Source and fact checks, rubric |
| **Writing / strategy** | Meta-coordinator, area lead, advisor (+ worker for drafts) | `brief.md` (audience, tone, limits) + the draft | Keep the drafter warm across revisions; advisor reviews against the brief; `deep` only for high-stakes positioning | Rubric, fact check, Sam's sign-off before anything goes out |
| **Ops / triage** | Meta-coordinator, area leads (+ fast leaf workers) | Short `brief.md` only | Short-lived workers; no standing advisor unless a root cause is unclear | Live status or log check; Sam's approval before any change or outward action |

Change `## Runtime State` as the load changes:
- **Low load:** detach the advisor (`detach advisor`); area leads run workers directly.
- **High load or high risk:** attach the advisor and require a `progress.md` drift audit before delivery.
- **Quota or latency pressure:** set a role command override. It applies on the next `task new`.

## Tiers and what each may do alone

termctl enforces the depth through `--sub-depth` (exit 6). Models come from `agent-ops` `roster.md` by role.

| Tier | Who | `--sub-depth` | How it starts | Safe actions without Sam |
|---|---|---|---|---|
| 0 | Meta-coordinator: this session, in any harness | root | Never started | Only fast reads and coordination (## Coordinators): intake, routing, `ls`/`scope ls`/`read`, attaching area leads, `answer`/`deny` on safe in-brief dialogs, a worker or verifier in the special case, `--accept-trust` on every `spawn`/`task new` (it only trusts folders under the user's trust roots) |
| 1 | `advisor` (review and drift audits) | `1` | `attach` | Plans, specs, review, `progress.md` drift audits, spawning `deep` when truly blocked. Read-only unless the brief grants edits |
| 1 | Area lead (one workstream) | `1` | `attach <pane> --name <area> --sub-depth 1` | Coordinates one area (## Coordinators): splits the request, starts tier 2 workers and verifiers by its worktype (or `agy` native `swarm` for short-lived non-reused councils, reviews, or quick implementations), keeps them going and checks them, reports milestones with `harness-ops report "..." --notify` |
| 2 | Worker (`builder` or `fast`) | `0` | `task new` | Works inside the brief's scope fence, keeps `progress.md` when required, reports with `task done` |
| 2 | Verifier (`fast` or `builder`) | `0` | `task new` / `--reuse` | Runs the external check on its slice; reports pass or fail with the raw output |
| 2 | `deep` (advisor only) | `0` | `task new` | Settles one narrowed deadlock, high-stakes trade-off, or second-family audit; closed after the verdict |

Escalation:
- **The meta-coordinator never spawns `deep`.** A cheap router cannot tell a real deadlock from a
  weak brief, and `deep` costs 10–20 times more per turn. Route to the advisor first.
- **Go to the advisor** when the direction is open, the cause is unclear, work needs review before it
  ships or goes out, or a worker fails its check twice (send the failed attempts).
- **Go to Sam** only for irreversible or outward actions (messages to people, publishing, spending,
  deleting data, deploys, credentials, a trust prompt outside the trust roots) or an unstated priority.

## Two-file handoff and drift-gated eviction

Multi-turn work gets `brief.md` and `progress.md`. A 1-turn task gets only `brief.md`.

- **`brief.md`** (`harness-ops note`, then `--brief-file`): fixed for the round. Goal, scope fence (what
  not to touch or chase), inputs and the external check. Include: *"Park unrelated notes, old TODOs,
  superseded docs and side questions under `Parked` in `progress.md`; never chase or act on them."*
- **`progress.md`** (`~/.cache/agent-ops/<YYMMDD-HHMMSS>-<task>-progress.md`): the worker's live state
  (`Active TODOs`, `Current state`, `Blockers & Parked`), pruned in place. Never append forever: stale
  items in a warm context cause unprompted detours (+77% tokens, +105% wait time).

**Drift audit** (the advisor, before it keeps a multi-step worker warm): read `brief.md` and
`progress.md` directly, without interrupting the worker. Check every active TODO and touched file
against the brief's goal and scope fence. Return one verdict:
- **`KEEP`:** everything traces to the brief and the checks advance. Continue with `task send`.
- **`PRUNE`:** 1–2 stray items listed but not acted on. Remove them from `progress.md`, continue with `task send`.
- **`EVICT`:** the worker acted on out-of-scope work, used stale state, or failed the same check
  twice. Reset it with `task new --reuse`, booted from `brief.md` and the pruned `progress.md`.
