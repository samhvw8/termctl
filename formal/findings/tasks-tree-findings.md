# Formal Verification Findings: Task Tree Lifecycle, Leases, Scopes, Adopt, and Reconcile

## Summary

- **Formal artifacts**:
  - TLA+ spec: `formal/tla/TaskTreeLifecycle.tla`, `formal/tla/TaskTreeLifecycle.cfg` (liveness + 2 server epochs + `MaxRound = 2`), `formal/tla/TaskTreeLifecycleSafety.cfg` (2 panes + overlapping owner `p1` + `TreeCap = 2` + `OwnerCap = 1`), `formal/tla/TaskTreeLifecycle.view.json`
  - Lean 4 proofs: `formal/lean/TaskTreeProofs.lean`
  - Conformance suite: `internal/harness/formal_task_conformance_test.go`
  - Regression suite: `internal/harness/formal_task_regression_test.go`
- **Confirmed bugs fixed**: 10 real bugs across `internal/harness/tasks.go`, `internal/harness/adopt.go`, and (via `reparentLease`) `internal/harness/scope.go` — 7 in round 1 plus 3 additional bugs found during independent adversarial audit (`adoptTask` non-reopen owner slot cap, `reparentLease` destination `treeMax` cap, `Accept` `sameServer` owner check & lock-time status re-check, plus `adoptTask` lock-time status/ownership/`paneRef` re-checks and `CloseWithNote` `ForLease`/scope-lease/settled re-checks).
- **Model checkers**:
  - `everystate 0.4.13`:
    - `TaskTreeLifecycle.cfg`: exit 0, 7,741,268 generated, 830,834 distinct, depth 20, 0 violations (5s), liveness `EventuallyReconciled` passed.
    - `TaskTreeLifecycleSafety.cfg`: exit 0, 7,555,605 generated, 696,264 distinct, depth 19, 0 violations (5s).
  - Official TLC 2.19 (`-coverage 1`):
    - `TaskTreeLifecycle.cfg`: exit 0, 7,741,268 generated, 830,834 distinct, depth 20, 0 violations (1m13s), all 12 actions (including `Init`) have positive distinct-state coverage (`TaskSend`: 13,298:244,932), liveness `EventuallyReconciled` and all 3 action properties (`AcceptOnlyReady`, `ClosedNeverLost`, `SafePaneClose`) passed.
    - `TaskTreeLifecycleSafety.cfg`: exit 0, 7,555,605 generated, 696,264 distinct, depth 19, 0 violations (40s), all active actions positive distinct-state coverage (`ServerRestart` intentionally disabled via `MaxEpoch = 1`; covered with `42,841:253,965` in `TaskTreeLifecycle.cfg`).
  - Lean 4.34.1: exit 0, zero warnings, zero `sorry`, zero `native_decide`, standard axioms only (`[propext, Classical.choice, Quot.sound]`).
  - `everystate conform`: all 3 real-Go conformance traces exit 0.

## Confirmed Bugs Found and Fixed

### 1. `Tasks.Send` bypassed per-owner slot cap (`defaultMaxTasks = 6`)
- **Root cause**: `internal/harness/tasks.go:1405-1445` (`Send`) transitioned a `ready`, `failed`, or `blocked` task back to `running` without checking `TERMCTL_MAX_TASKS` (default `6`).
- **BEFORE counterexample**:
  `TestFormalBug_SendBypassesOwnerSlotCap`:
  ```
  expected CodeGuard (exit 6) when Send would exceed owner slot cap, got err=<nil> status=running running=7
  ```
- **Fix**: Added `ownerRunningCount` and `checkReopenCaps` in `internal/harness/tasks.go`. When `j.Status != "running"`, `Send` enforces the owner slot cap and `tree_max` cap before calling `Msg` (so refused sends type nothing) and re-checks inside `Reg.Update`.
- **Limitation (explicitly noted)**: `Msg` still runs before `Reg.Update`, so under a concurrent race where another caller consumes the last slot between pre-check and `Reg.Update`, the prompt is already typed before `Reg.Update` returns `CodeGuard` without flipping `Status` to `running`.
- **AFTER**: `TestFormalBug_SendBypassesOwnerSlotCap` PASS (returns `CodeGuard` / exit 6, leaves status `ready`, types nothing).

### 2. `Tasks.Send` bypassed `tree_max` cap
- **Root cause**: `internal/harness/tasks.go:1405-1445` (`Send`) did not check `runningInTree(d, rootOf(l)) >= l.TreeMax` before reopening a non-`running` task back to `running`.
- **BEFORE counterexample**:
  `TestFormalBug_SendBypassesTreeMaxCap`:
  ```
  expected CodeGuard (exit 6) when Send would exceed tree_max, got err=<nil> status=running inTree=3
  ```
- **Fix**: Enforced via `checkReopenCaps` in `Send` (before `Msg` and inside `Reg.Update`).
- **AFTER**: `TestFormalBug_SendBypassesTreeMaxCap` PASS (returns `CodeGuard` / exit 6, leaves status `ready`, types nothing).

### 3. `Tasks.Send` reopened a superseded `done` task and typed into a reused pane
- **Root cause**: `internal/harness/tasks.go:1413` only rejected `lost` and `exited`, never checking `l.State != "active"`. When a task was accepted (`done`, unclosed) and its pane was reused by a newer task (`l.State = "ended"`), `Send` typed into the new task's pane and flipped the superseded task back to `running`.
- **BEFORE counterexample**:
  `TestFormalBug_SendOnSupersededDoneTask`:
  ```
  expected CodeUsage (exit 2) when sending to superseded task lease, got err=<nil> t1.Status=running
  ```
- **Fix**: Reject `l.State != "active"` in `Send` both before `Msg` and inside `Reg.Update` (exit 2). Note: `Send` on an *active* `done` task remains allowed and is now modeled in `TaskTreeLifecycle.tla`.
- **AFTER**: `TestFormalBug_SendOnSupersededDoneTask` PASS (returns `CodeUsage` / exit 2, leaves `t1` as `done`, types nothing into `t2`'s pane).

### 4. `Tasks.adoptTask` (reopen) bypassed per-owner slot cap and `tree_max` cap
- **Root cause**: `internal/harness/adopt.go:254-320` (`adoptTask` when `reopen == true`) moved an `exited`/`lost` task back to `running` without checking `TERMCTL_MAX_TASKS` or `tree_max`.
- **BEFORE counterexample**:
  `TestFormalBug_AdoptReopenBypassesOwnerAndTreeCaps`:
  ```
  owner_slot_cap: expected CodeGuard (exit 6) when Adopt reopen exceeds owner slot cap, got err=<nil> status=running running=7
  tree_max_cap:   expected CodeGuard (exit 6) when Adopt reopen exceeds tree_max, got err=<nil> status=running inTree=3
  ```
- **Fix**: Read `TERMCTL_MAX_TASKS` before `Reg.Update` and call `checkReopenCaps(d, cl, me.ID, t.callerRef(), me.Address(), limit)` inside `Reg.Update` after `reparentLease` and before setting `c.Status = "running"`.
- **AFTER**: `TestFormalBug_AdoptReopenBypassesOwnerAndTreeCaps/{owner_slot_cap,tree_max_cap}` PASS.

### 5. `holdsTask` ignored `j.Closed` and `ServerRef` epoch matching
- **Root cause**: `internal/harness/tasks.go:722-729` (`holdsTask`) checked only `open(j.Status) && d.leaseOf(j).Pane == paneID`, omitting both `!j.Closed` and `sameServer(jl.Ref, ref)`.
- **BEFORE counterexample**:
  `TestFormalBug_HoldsTaskIgnoresClosedAndServerEpoch`:
  ```
  closed_ready: expected closed ready task not to block reuse of live pane fake:20, got fake:20 already holds a running task
  server_epoch: expected epoch-1 open task not to block epoch-2 pane fake:102 with reused ID, got fake:102 already holds a running task
  ```
- **Fix**: Updated `holdsTask(d *Data, paneID string, ref map[string]string)` to check `open(j.Status) && !j.Closed && jl.Pane == paneID && sameServer(jl.Ref, ref)` and updated both callers (`reserveWith` and `New` reuse pre-check). Also updated `reserveWith` to use `ownerRunningCount(d, owner.ID, t.callerRef())`.
- **AFTER**: `TestFormalBug_HoldsTaskIgnoresClosedAndServerEpoch/{closed_ready,server_epoch}` PASS, and `TestFormalTaskConformance_ServerRestartEpochIsolation` asserts `holdsTask` directly *before* `Reconcile`.

### 6. `Tasks.Reconcile` `down` loop omitted `j.Closed` check inside `Reg.Update`
- **Root cause**: `internal/harness/tasks.go:548-555` (`Reconcile`, `down` loop) checked `if j == nil || !open(j.Status) { continue }` without checking `|| j.Closed`.
- **BEFORE counterexample**:
  `TestFormalBug_ReconcileDownLoopSkipsClosedCheck`:
  ```
  expected closed ready task never to become lost during Reconcile down loop, got Closed=true Status=lost
  ```
- **Fix**: Added `|| j.Closed` guard in the `down` loop inside `Reg.Update`.
- **AFTER**: `TestFormalBug_ReconcileDownLoopSkipsClosedCheck` PASS.

### 7. `Tasks.ClosePane` deleted `d.Created[p.ID]` without checking `sameServer`
- **Root cause**: `internal/harness/tasks.go:1307` (`ClosePane`) executed `delete(d.Created, p.ID)` unconditionally, unlike `Reconcile` and `CloseWithNote`.
- **BEFORE counterexample**:
  `TestFormalBug_ClosePaneIgnoresServerEpochOnCreatedDelete`:
  ```
  expected epoch-2 ClosePane not to delete epoch-1 CreatedPane record, got <nil>
  ```
- **Fix**: Guarded deletion with `if cp := d.Created[p.ID]; cp != nil && sameServer(cp.Ref, ref)`.
- **AFTER**: `TestFormalBug_ClosePaneIgnoresServerEpochOnCreatedDelete` PASS.

### 8. `Tasks.adoptTask` (non-reopen) bypassed per-owner slot cap and lock-time status/ownership/`paneRef` re-checks (audit round)
- **Root cause**: `internal/harness/adopt.go:254-309` did not check `ownerRunningCount < limit` when `!reopen && c.Status == "running"`, did not re-check `c.Status` (reopen vs settled) or `t.owns(cl)` inside `Reg.Update`, and ran `otherTaskOnPane(d, c, cl)` against stale `cl.Ref` instead of `paneRef`.
- **Fix**: Read `TERMCTL_MAX_TASKS` unconditionally in `adoptTask`; inside `Reg.Update`, re-check `curReopen == reopen`, `t.owns(cl)`, `settled(c.Status) && !reopen`, check `ownerRunningCount < limit` when `!reopen && c.Status == "running"`, and probe `otherTaskOnPane` with `paneRef`.
- **AFTER**: `TestFormalBug_AdoptNonReopenOwnerSlotCap` PASS.

### 9. `Tasks.reparentLease` bypassed destination `treeMax` cap (audit round)
- **Root cause**: `internal/harness/adopt.go:128-207` (used by `adoptTask` non-reopen and `Attach` Case 2 in `internal/harness/scope.go:504`) moved running jobs/descendants into a destination tree without checking `runningInTree(d, destRoot) + moving <= k.treeMax`.
- **Fix**: Before mutating `cl` or descendants when `pl != nil && root != oldRoot`, count moving running jobs not already in `root` (avoiding double-counting) and return `CodeGuard` if `runningInTree(d, root) + moving > k.treeMax`.
- **AFTER**: `TestFormalBug_ReparentLeaseEnforcesDestTreeMax/{adopt_running_subtree,attach_force_scope_with_running_children}` PASS.

### 10. `Tasks.Accept` omitted `sameServer` owner check and lock-time status re-check (audit round)
- **Root cause**: `internal/harness/tasks.go:2848-2858` compared bare `t.Sender.ID != l.Owner` instead of `!t.owns(l)` and wrote `d.Jobs[j.ID].Status = "done"` without re-checking `c != nil && !c.Closed && t.owns(cl) && c.Status == "ready"` inside `Reg.Update`. Also hardened `CloseWithNote` (`internal/harness/tasks.go:2757-2810`) to re-check `!settled(c.Status) && !force`, check `cp.ForLease == l.ID` when deleting `d.Created[l.Pane]`, and clear `s.Lease` when ending competing scope leases.
- **AFTER**: `TestFormalBug_AcceptOwnershipAndStatusRecheck/{same_server_owner_check,status_recheck_under_lock}` PASS.

## Other Audited Targets and Model-Scope Notes

- **`attach --force` and `adopt --force` single active lease invariant**:
  Every takeover/reopen path in `internal/harness/scope.go` (`Attach` Case 2/3), `internal/harness/adopt.go` (`adoptTask` reopen loop), and `internal/harness/tasks.go` (`reserveWith`) either upgrades the single active lease in place or ends competing active leases matching `(pane, sameServer)` inside `Reg.Update`.
- **`placeLease` edge cases (`internal/harness/tree.go:30-112`)**:
  - `maxDepth == 0` always refuses roots and children (proved in Lean 4: `placeLease_maxDepth_zero_refused`).
  - Legacy `Root == ""` derives `sub = max(0, maxDepth - parent.Depth)`, `treeMax = defaultTreeMax (12)`, `root = parent.ID`.
  - When a parent narrows `child.TreeMax` below current `runningInTree`, `placeLease` checks `n >= c.treeMax` (parent limit); the child still fails closed when spawning its own children. No code change made.
  - Note: `record()` (`tasks.go:1099`) unconditionally overwrites `d.Created[p.ID]`, and `sameServer` (`tasks.go:320`) matches any ref when stored `core_id` and `pid` are both empty (legacy compatibility).
- **TLA+ config split (explicit impact)**:
  - `TaskTreeLifecycle.cfg` uses `Panes = {"p1"}`, `Owners = {"o1", "o2"}`, `MaxEpoch = 2`, `MaxRound = 2` so exhaustive BFS + `EventuallyReconciled` liveness completes in ~1m13s in TLC 2.19 (5s in `everystate`). On 1 pane, `IsOwnPane`, concurrent `OwnerSlotCap` contention, and concurrent `OtherTaskBlocksPaneClose` are vacuously satisfied.
  - `TaskTreeLifecycleSafety.cfg` adds `Panes = {"p1", "p2"}` and overlapping owner `p1` (`Owners = {"o1", "p1"}`, `TreeCap = 2`, `OwnerCap = 1`, `MaxEpoch = 1`) so `OwnPaneNeverSupervised`, `OwnerSlotCap`, `TreeCapAndDepth`, and concurrent `OtherTaskBlocksPaneClose` are actively exercised.
  - Tautological ghost booleans (`acceptedFrom`, `lostAfterClose`, `ownPaneClosed`, `unsafePaneClosed`, `epochMismatchClosed`) were removed and replaced with real state invariants (`OwnPaneNeverSupervised`, `ServerEpochIsolation`, `OwnerSlotCap`, `TreeCapAndDepth`, `SingleActiveLeasePerPane`) and action properties (`AcceptOnlyReady`, `ClosedNeverLost`, `SafePaneClose`).

## Verification Results

### `everystate 0.4.13`
- `everystate -workers auto -config formal/tla/TaskTreeLifecycle.cfg formal/tla/TaskTreeLifecycle.tla`:
  - Exit status: `0` | Generated: `7,741,268` | Distinct: `830,834` | Depth: `20` | Time: `05s` | Collision optimistic: `3.1E-7`
- `everystate -workers auto -config formal/tla/TaskTreeLifecycleSafety.cfg formal/tla/TaskTreeLifecycle.tla`:
  - Exit status: `0` | Generated: `7,555,605` | Distinct: `696,264` | Depth: `19` | Time: `05s` | Collision optimistic: `2.6E-7`

### Official TLC 2.19 (`TaskTreeLifecycle.cfg`)
- Exit status: `0` | Generated: `7,741,268` | Distinct: `830,834` | Depth: `20` | Time: `01min 13s`
- Collision probability: optimistic `3.1E-7`, actual `1.1E-8`
- Action coverage (`distinct:total`):
  | Action | Distinct | Total |
  |---|---|---|
  | `Init` | 1 | 1 |
  | `TaskNew` | 11,829 | 14,960 |
  | `TaskSend` | 13,298 | 244,932 |
  | `TaskDone` | 115,213 | 515,641 |
  | `TaskAccept` | 58,611 | 98,906 |
  | `TaskClose` | 58,797 | 2,461,432 |
  | `ScopeAttach` | 171,175 | 2,567,472 |
  | `ScopeDetach` | 67,788 | 456,492 |
  | `TaskAdopt` | 3,576 | 312,981 |
  | `WorkerExit` | 206,804 | 235,182 |
  | `ServerRestart` | 42,841 | 253,965 |
  | `Reconcile` | 80,901 | 647,625 |

### Official TLC 2.19 (`TaskTreeLifecycleSafety.cfg`)
- Exit status: `0` | Generated: `7,555,605` | Distinct: `696,264` | Depth: `19` | Time: `40s`
- Collision probability: optimistic `2.6E-7`, actual `7.9E-8`
- Action coverage (`distinct:total`):
  | Action | Distinct | Total |
  |---|---|---|
  | `Init` | 1 | 1 |
  | `TaskNew` | 4,587 | 22,470 |
  | `TaskSend` | 944 | 443,536 |
  | `TaskDone` | 77,359 | 564,500 |
  | `TaskAccept` | 56,118 | 115,588 |
  | `TaskClose` | 37,879 | 2,019,230 |
  | `ScopeAttach` | 148,886 | 2,896,716 |
  | `ScopeDetach` | 66,757 | 365,754 |
  | `TaskAdopt` | 12,759 | 419,772 |
  | `WorkerExit` | 227,972 | 325,408 |
  | `ServerRestart` | 0 | 0 (`MaxEpoch = 1`) |
  | `Reconcile` | 63,002 | 382,630 |

### Lean 4.34.1
Command: `mise x http:lean@4.34.1 -- lean formal/lean/TaskTreeProofs.lean`
- Exit status: `0` (zero warnings, zero `sorry`, zero `native_decide`)
- Scope note: `closeGuard` mirrors `CloseWithNote` and `paneKeepReason` (`ClosePane` with `force = true` bypasses non-self guards and shares only the `ownPane` refusal).
- `task_tree_core_invariants` bundles `placeLease_depth_bound`, `placeLease_strict_depth_increase`, `placeLease_monotonic_narrowing`, `placeLease_tree_cap_preserved`, `close_pane_safety`, `close_unsafe_pane_never_closed`, `placeLease_leaf_refused`, `placeLease_zero_subDepth_refused`, and `placeLease_maxDepth_zero_refused`.
- Axiom output:
  ```
  'TermctlTaskTree.task_tree_core_invariants' depends on axioms: [propext, Classical.choice, Quot.sound]
  ```

### Conformance and Regression Tests
- `TestFormalTaskConformance_LifecycleAdoptAndScopes`: PASS (`0.08s`)
- `TestFormalTaskConformance_FreshSpawnAndClose`: PASS (`0.04s`)
- `TestFormalTaskConformance_ServerRestartEpochIsolation` (including pre-`Reconcile` `holdsTask` epoch checks): PASS (`0.04s`)
- All 10 `TestFormalBug_*` tests (14 subtests, including `TERMCTL_MAX_TASKS=6`/`TERMCTL_MAX_DEPTH=4` isolation via `newFormalRig`): PASS (including final re-run of `TestFormalBug_HoldsTaskIgnoresClosedAndServerEpoch` after fixing the `Harness: "generic"` typo: `0.05s`).
- `TERMCTL_FORMAL_STRICT=1 go test -race -count=1 ./internal/harness/...`: PASS (`23.540s`).
