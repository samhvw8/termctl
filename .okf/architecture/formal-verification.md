---
type: Architecture
title: Formal verification (TLA+, Lean 4, Spock, and trace conformance)
description: Four TLA+ state machines (5 configs, everystate 0.4.14), four standalone Lean 4.34.1 proof modules, a Spock Herdr workspace-sync model (1 fixed + 6 mutant models), live-recorded everystate conform Go tests, and the real bugs caught and fixed.
tags: [architecture, formal-verification, tla-plus, lean4, spock, conformance, safety]
keywords: [tla, tlc, everystate, lean, spock, proof, invariant, liveness, conform, model-checking, claim-seq, lastOwner, globDirPrefix, refuseShellLive]
covers:
  - formal/**
  - internal/harness/formal_*_test.go
  - internal/harness/tree.go
  - internal/harness/tasks.go
  - internal/harness/adopt.go
  - internal/harness/channel.go
  - internal/harness/board.go
  - internal/harness/inbox.go
  - internal/harness/ops.go
  - internal/harness/answer.go
  - internal/term/term.go
status: stable
generated: { by: human:sam, at: '2026-12-19T07:50:00+07:00' }
sources:
  - id: tasks-tla
    resource: formal/tla/TaskTreeLifecycle.tla
    title: Task tree lifecycle, scopes, adopt, epochs, and reconcile TLA+ spec
  - id: tasks-lean
    resource: formal/lean/TaskTreeProofs.lean
    title: Standalone Lean 4 proofs for capsOf, placeLease, runningInTree, and closeGuard
  - id: channel-tla
    resource: formal/tla/ChannelOutboxProtocol.tla
    title: Channel outbox fencing, crash recovery, allowlist, and dedup TLA+ spec
  - id: channel-lean
    resource: formal/lean/ChannelSecurityProofs.lean
    title: Standalone Lean 4 proofs for SanitizeTerminalText, routePermits, backoff, SSRF, and web guard
  - id: board-tla
    resource: formal/tla/BoardAndInboxProtocol.tla
    title: Claim board path mutex, ownership, and Decision Inbox TLA+ spec
  - id: board-lean
    resource: formal/lean/BoardOverlapProofs.lean
    title: Standalone Lean 4 proofs for globDirPrefix soundness, symmetry, reflexivity, and board mutex
  - id: dialog-tla
    resource: formal/tla/SubmitAndDialogProtocol.tla
    title: Submit clear-first, live shell, and dialog TOCTOU TLA+ spec
  - id: dialog-lean
    resource: formal/lean/TargetAndDialogProofs.lean
    title: Standalone Lean 4 proofs for term.Resolve, Ops.Answer, and exit-code disjointness
  - id: herdr-spock
    resource: formal/spock/HerdrWorkspaceSync.spock
    title: Typed Spock model for Herdr workspace sync, tab reuse, docked-state ownership, and UI safety
---

# Overview

`termctl` verifies its core concurrency, safety, and security invariants through four paired pillars runnable via `mise run verify:formal`:

1. **Exhaustive TLA+ model checking** (`everystate 0.4.14`; Java TLC removed so `verify:tla` has zero JVM dependency) across 5 configs checking safety invariants, action properties, deadlock freedom, and temporal liveness under `WF_vars`.[^tasks-tla][^channel-tla][^board-tla][^dialog-tla]
2. **Standalone Lean 4.34.1 mathematical proofs** (`formal/lean/lean-toolchain`, zero Lake/Mathlib deps, zero `sorry`, zero `native_decide`, standard axioms `[propext, Classical.choice, Quot.sound]` only) proving unbounded properties outside finite TLC bounds.[^tasks-lean][^channel-lean][^board-lean][^dialog-lean]
3. **Live-recorded trace conformance** (`everystate conform`) driven by Go tests under `TERMCTL_FORMAL_STRICT=1` against real `Tasks`, `ChannelStore`, `BoardStore`, `InboxStore`, `Ops.Msg`, and `Ops.Answer`.
4. **Typed Spock UI/sync protocol checking** (`spock check --exact` + `spock lint`, `formal/spock/HerdrWorkspaceSync.spock`): checks the multi-instance Herdr workspace sync invariants (`at_most_one_workspace_tab`, `new_tab_honors_own_mode`, `tab_title_matches_mode`, `docked_owns_shared_state`, `open_form_stays_visible`, `force_release_requires_confirm`) plus 6 negative mutant models proving each invariant can fail.[^herdr-spock]
5. **Targeted regression and property tests** covering every confirmed bug witness and 4,000 randomized `filepath.Match` overlap trials.

`mise run test` and `mise run check` remain independent of Java and Lean.

# Four Verification Pillars

| Pillar | TLA+ Spec & Config(s) | States (gen / distinct / depth) | Liveness / Action Props | Lean 4 Module & Master Theorem |
|---|---|---|---|---|
| Task tree & lifecycle | `TaskTreeLifecycle.tla` (`TaskTreeLifecycle.cfg`, `TaskTreeLifecycleSafety.cfg`) | `7,741,268 / 830,834 / 20` (liveness, 1 pane, 2 epochs) and `7,555,605 / 696,264 / 19` (safety, 2 panes, overlapping owner `p1`) | `EventuallyReconciled`, `AcceptOnlyReady`, `ClosedNeverLost`, `SafePaneClose` | `TaskTreeProofs.lean` (`TermctlTaskTree.task_tree_core_invariants`)[^tasks-tla][^tasks-lean] |
| Channel outbox & security | `ChannelOutboxProtocol.tla` | `68,938 / 13,778 / 17` | `OutboxEventualResolution` | `ChannelSecurityProofs.lean` (`ChannelSecurityProofs.channel_security_core_invariants`)[^channel-tla][^channel-lean] |
| Claim board & inbox | `BoardAndInboxProtocol.tla` | `354,200 / 17,388 / 15` (with `lastOwner` + `failed → open` `Reopen` + `LastClaimConsistency`) | `ExpiredClaimEventuallyReclaimable` | `BoardOverlapProofs.lean` (`BoardOverlapProofs.board_overlap_core_invariants`)[^board-tla][^board-lean] |
| Submit, dialog & targeting | `SubmitAndDialogProtocol.tla` | `16,077 / 9,849 / 9` | `ProtocolTerminatesCleanly` | `TargetAndDialogProofs.lean` (`Termctl.Formal.target_and_dialog_core_invariants`)[^dialog-tla][^dialog-lean] |
| Herdr workspace sync (Spock) | `formal/spock/HerdrWorkspaceSync.spock` (`fixed` + 6 mutant models) | `33,985 / 3,942 / 11` (`fixed`, `--exact`) | 6 safety invariants (`C1`, `C2`, `L1`, `M6`, `H1`) | — *(typed Spock 0.21.0)*[^herdr-spock] |

Total TLA+ model-checked state space: `15,736,088` generated states, `1,568,113` distinct states, `0` invariant/liveness/deadlock violations. *(Plus `33,985 / 3,942` exact Spock states on `HerdrWorkspaceSync.spock` `fixed`.)*

# Bugs Found and Fixed

Every fix below is backed by a BEFORE counterexample/regression test documented in `formal/findings/`:

- **Task tree (`formal/findings/tasks-tree-findings.md`):**
  - `Tasks.Send` bypassed owner slot cap (`6`) and `tree_max` cap on reopen, and reopened superseded `done` leases on reused panes (`internal/harness/tasks.go`).
  - `Tasks.adoptTask` bypassed owner slot cap and `tree_max` cap on reopen and owner slot cap on non-reopen, skipped lock-time status/ownership re-checks, and probed `otherTaskOnPane` against stale `cl.Ref` (`internal/harness/adopt.go`).
  - `Tasks.reparentLease` (shared by `adoptTask` non-reopen and `Scope.Attach` Case 2) moved running descendants into a destination tree without enforcing destination `treeMax` (`internal/harness/adopt.go`).
  - `Tasks.Accept` skipped `sameServer` owner check and lock-time `!Closed && Status == "ready"` re-check (`internal/harness/tasks.go`).
  - `holdsTask` ignored `!j.Closed` and `sameServer`; `Reconcile` `down` loop omitted `|| j.Closed`; `ClosePane` deleted `d.Created[p.ID]` without `sameServer`; `CloseWithNote` omitted `cp.ForLease == l.ID`, `s.Lease = ""`, and lock-time `!settled && !force` checks (`internal/harness/tasks.go`).
- **Channel outbox & security (`formal/findings/channel-outbox-findings.md`):**
  - Zombie `AckOutbound`/`NackOutbound` race allowed stale workers to corrupt `"sent"`/`"dead"` items or live claims; fixed with monotonic `ClaimSeq`, terminal guards, `AckOutboundFenced`/`NackOutboundFenced`, persisted `LeaseUntil`, and `NaN`/`+Inf` backoff clamping (`internal/harness/channel.go`).
  - `pluginProc.inFlight` overwritten on same-bridge reclaim; fixed with FIFO `map[string][]uint64`, `ClaimNextOutboundExcluding`, and duplicate-dispatch refusal (`internal/channel/supervisor.go`).
  - HTTP `/ack` and `/nack` fell back to unfenced calls when `claim_seq` was `0`/omitted; now require `claim_seq > 0` (`internal/web/channels.go`), forwarded by `plugins/sdk-ts/index.ts` and `e2e/channel_bridge_test.go`.
  - `ChannelStore.Update` ran `pruneChannels` after `fn` instead of before, dropping the first post-TTL inbound event (`internal/harness/channel.go`).
  - `validateServiceURL` accepted bare `.botframework.com`; now enforces `len(host) > len(suf)` (`cmd/termctl-chan-teams/jwt.go`).
- **Claim board & Decision Inbox (`formal/findings/board-inbox-findings.md`):**
  - `PathsOverlap` sliced inside segments (`globBasePrefix`) and omitted `"\\"` in `hasGlobMeta`; fixed with segment-aligned `globDirPrefix` and `"\\"` (`internal/harness/board.go`).
  - `BoardStore.Renew` and `Release` allowed empty `owner` without `Force` to hijack live claims; now trim `owner` and require `!force && (owner == "" || it.Claim.Owner != owner)` (`internal/harness/board.go`).
  - `InboxStore.Dismiss` lacked `status != "pending"` guard, left `by` untrimmed, and preserved stale non-nil `Answer` on corrupt `pending` rows (`internal/harness/inbox.go`).
- **Submit, dialogs & target resolution (`formal/findings/submit-dialog-findings.md`):**
  - `recheck`/`awaitSelected` checked only `Fingerprint`, missing same-fingerprint flips of `Hidden`, `Truncated`, `Ambiguous`, and `Persist`; extracted `answerGuard` re-validation on approval paths (`internal/harness/answer.go`).
  - `refuseShell` trusted stale pane snapshots; added fail-closed `refuseShellLive` (`CodeBackend` on list error, `CodeGuard` on missing pane or shell) propagated into `Clear`/`Slash` (`internal/harness/ops.go`).
  - `term.Resolve` accepted empty/whitespace targets; now returns `CodeUsage` (`internal/term/term.go`).

# Running the Suite

```sh
mise run verify:tla      # everystate 0.4.14 on all 5 TLA+ configs (no JVM required)
mise run verify:lean     # Lean 4.34.1 type-check + #print axioms on all 4 modules
mise run verify:spock    # spock check --exact + spock lint on formal/spock
mise run verify:conform  # TERMCTL_FORMAL_STRICT=1 go test -race -count=1 formal tests
mise run verify:formal   # all four above
```

Known intentional limits and model abstractions (such as `Tasks.Send` typing before lock-time `Reg.Update` re-check, `BoardStore.Release` non-claimed items, `InboxStore.Reply` `Force: true`, aspirational `AskExpire`, and Lean string-to-`GlobSeg` / pre-parsed trust boundaries) are documented in `formal/findings/*.md`.

[^tasks-tla]: formal/tla/TaskTreeLifecycle.tla
[^tasks-lean]: formal/lean/TaskTreeProofs.lean
[^channel-tla]: formal/tla/ChannelOutboxProtocol.tla
[^channel-lean]: formal/lean/ChannelSecurityProofs.lean
[^board-tla]: formal/tla/BoardAndInboxProtocol.tla
[^board-lean]: formal/lean/BoardOverlapProofs.lean
[^dialog-tla]: formal/tla/SubmitAndDialogProtocol.tla
[^dialog-lean]: formal/lean/TargetAndDialogProofs.lean
[^herdr-spock]: formal/spock/HerdrWorkspaceSync.spock
