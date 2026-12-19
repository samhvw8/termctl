# Formal Verification Findings: Task Tree Lifecycle, Leases, Scopes, Adopt, and Reconcile

## Summary

- **Formal artifacts**:
  - TLA+ spec: `formal/tla/TaskTreeLifecycle.tla`, `formal/tla/TaskTreeLifecycle.cfg`, `formal/tla/TaskTreeLifecycle.view.json`
  - Lean 4 proofs: `formal/lean/TaskTreeProofs.lean`
  - Conformance suite: `internal/harness/formal_task_conformance_test.go`
  - Regression suite: `internal/harness/formal_task_regression_test.go`
- **Confirmed bugs fixed**: 7 real bugs (across `internal/harness/tasks.go` and `internal/harness/adopt.go`), all reproduced with failing Go tests before patching and passing with `-race` after patching.
- **Model checkers**:
  - `everystate 0.4.13`: exit 0, 2,002,222 generated, 215,756 distinct, depth 18, 0 violations (1s).
  - Official TLC 2.19: exit 0, 2,002,222 generated, 215,756 distinct, depth 18, 0 violations, liveness `EventuallyReconciled` verified (17s), all 11 actions non-dead under `-coverage 1`.
  - Lean 4.34.1: exit 0, zero warnings, zero `sorry`, zero `native_decide`, standard axioms only (`[propext, Classical.choice, Quot.sound]`).
  - `everystate conform`: both real-Go conformance traces exit 0.

## Confirmed Bugs Found and Fixed

### 1. `Tasks.Send` bypassed per-owner slot cap (`defaultMaxTasks = 6`)
- **Root cause**: `internal/harness/tasks.go:1405-1445` (`Send`) transitioned a `ready`, `failed`, or `blocked` task back to `running` without checking `TERMCTL_MAX_TASKS` (default `6`).
- **BEFORE counterexample**:
  `TestFormalBug_SendBypassesOwnerSlotCap`:
  ```
  expected CodeGuard (exit 6) when Send would exceed owner slot cap, got err=<nil> status=running running=7
  ```
- **Fix**: Added `ownerRunningCount` and `checkReopenCaps` in `internal/harness/tasks.go`. When `j.Status != "running"`, `Send` enforces the owner slot cap and `tree_max` cap both before calling `Msg` (so nothing is typed on refusal) and again inside `Reg.Update` (preventing concurrent TOCTOU races).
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
- **Fix**: Reject `l.State != "active"` in `Send` both before `Msg` and inside `Reg.Update` (exit 2).
- **AFTER**: `TestFormalBug_SendOnSupersededDoneTask` PASS (returns `CodeUsage` / exit 2, leaves `t1` as `done`, types nothing into `t2`'s pane).

### 4. `Tasks.adoptTask` (reopen) bypassed per-owner slot cap and `tree_max` cap
- **Root cause**: `internal/harness/adopt.go:254-320` (`adoptTask` when `reopen == true`) moved an `exited`/`lost` task back to `running` without checking `TERMCTL_MAX_TASKS` or `tree_max`.
- **BEFORE counterexample**:
  `TestFormalBug_AdoptReopenBypassesOwnerAndTreeCaps`:
  ```
  owner_slot_cap: expected CodeGuard (exit 6) when Adopt reopen exceeds owner slot cap, got err=<nil> status=running running=7
  tree_max_cap:   expected CodeGuard (exit 6) when Adopt reopen exceeds tree_max, got err=<nil> status=running inTree=3
  ```
- **Fix**: Read `TERMCTL_MAX_TASKS` before `Reg.Update` when `reopen == true`, and call `checkReopenCaps(d, cl, me.ID, t.callerRef(), me.Address(), limit)` inside `Reg.Update` after `reparentLease` (so the destination owner and tree are checked) and before setting `c.Status = "running"`.
- **AFTER**: `TestFormalBug_AdoptReopenBypassesOwnerAndTreeCaps/{owner_slot_cap,tree_max_cap}` PASS.

### 5. `holdsTask` ignored `j.Closed` and `ServerRef` epoch matching
- **Root cause**: `internal/harness/tasks.go:722-729` (`holdsTask`) checked only `open(j.Status) && d.leaseOf(j).Pane == paneID`, omitting both `!j.Closed` and `sameServer(jl.Ref, ref)`.
  - A closed `ready`/`blocked` task (`open(status) == true, Closed == true`) blocked reuse of its live pane forever.
  - An open task from server epoch 1 blocked an unrelated pane with the same ID after a terminal server restart (epoch 2).
- **BEFORE counterexample**:
  `TestFormalBug_HoldsTaskIgnoresClosedAndServerEpoch`:
  ```
  closed_ready: expected closed ready task not to block reuse of live pane fake:20, got fake:20 already holds a running task
  server_epoch: expected epoch-1 open task not to block epoch-2 pane fake:102 with reused ID, got fake:102 already holds a running task
  ```
- **Fix**: Updated `holdsTask(d *Data, paneID string, ref map[string]string)` to check `open(j.Status) && !j.Closed && jl.Pane == paneID && sameServer(jl.Ref, ref)` and updated both callers (`reserveWith` and `New` reuse pre-check). Also updated `reserveWith`'s owner running count to use `ownerRunningCount(d, owner.ID, t.callerRef())`.
- **AFTER**: `TestFormalBug_HoldsTaskIgnoresClosedAndServerEpoch/{closed_ready,server_epoch}` PASS.

### 6. `Tasks.Reconcile` `down` loop omitted `j.Closed` check inside `Reg.Update`
- **Root cause**: `internal/harness/tasks.go:548-555` (`Reconcile`, `down` loop) checked `if j == nil || !open(j.Status) { continue }` without checking `|| j.Closed` (unlike the read phase at line 433 and the `lost` loop at line 540). A `ready`/`blocked` task closed between `Read()` and `Update()` while its server was unreachable past `unreachableTTL` transitioned to `lost`.
- **BEFORE counterexample**:
  `TestFormalBug_ReconcileDownLoopSkipsClosedCheck`:
  ```
  expected closed ready task never to become lost during Reconcile down loop, got Closed=true Status=lost
  ```
- **Fix**: Added `|| j.Closed` guard in the `down` loop inside `Reg.Update`.
- **AFTER**: `TestFormalBug_ReconcileDownLoopSkipsClosedCheck` PASS (closed `ready` task remains `Closed=true, Status="ready"`).

### 7. `Tasks.ClosePane` deleted `d.Created[p.ID]` without checking `sameServer`
- **Root cause**: `internal/harness/tasks.go:1307` (`ClosePane`) executed `delete(d.Created, p.ID)` unconditionally, unlike `Reconcile` (line 513) and `CloseWithNote` (line 2751). Force-closing a pane with a reused ID on server epoch 2 wiped server epoch 1's `CreatedPane` record.
- **BEFORE counterexample**:
  `TestFormalBug_ClosePaneIgnoresServerEpochOnCreatedDelete`:
  ```
  expected epoch-2 ClosePane not to delete epoch-1 CreatedPane record, got <nil>
  ```
- **Fix**: Guarded deletion with `if cp := d.Created[p.ID]; cp != nil && sameServer(cp.Ref, ref)`.
- **AFTER**: `TestFormalBug_ClosePaneIgnoresServerEpochOnCreatedDelete` PASS.

## Other Audited Targets (No Bug Found)

- **`attach --force` and `adopt --force` single active lease invariant**:
  Every takeover/reopen path in `internal/harness/scope.go` (`Attach` Case 2 and Case 3), `internal/harness/adopt.go` (`adoptTask` reopen loop), and `internal/harness/tasks.go` (`reserveWith`) either upgrades the single active lease in place or ends every other active lease matching `(pane, sameServer)` inside `Reg.Update`. No dual-active-lease path was found.
- **`placeLease` edge cases (`internal/harness/tree.go:30-112`)**:
  - `maxDepth == 0`: always refuses roots (`depth = 1 > 0`) and children (leaf refusal or `depth > 0`). Proved in Lean 4 (`placeLease_maxDepth_zero_refused`).
  - Legacy `Root == ""`: `capsOf` derives `sub = max(0, maxDepth - parent.Depth)`, `treeMax = defaultTreeMax (12)`, `root = parent.ID`.
  - **Observation (not a violation)**: When a parent with `treeMax = 8` and `runningInTree = 5` starts a child requesting `--tree-max 3`, `placeLease` checks `n >= c.treeMax` (`5 >= 8`), so the child is allowed with `child.TreeMax = 3` while the tree already runs `6`. That child still fails closed on its own children (`6 >= 3`). No code change made since `tree.go`'s error message explicitly checks the parent's tree limit `c.treeMax`.

## Verification Results

### `everystate 0.4.13`
Command: `everystate -workers auto -config formal/tla/TaskTreeLifecycle.cfg formal/tla/TaskTreeLifecycle.tla`
- Exit status: `0`
- States generated: `2,002,222`
- Distinct states: `215,756`
- Diameter (depth): `18`
- Outdegree: avg `1`, min `0`, max `21`, p95 `4`
- Time: `01s`
- Invariants (`TypeOK`, `AcceptOnlyReady`, `ClosedNeverLost`, `OwnPaneNeverClosed`, `ReusedOrAttachedPaneNeverClosed`, `ServerEpochIsolation`, `OwnerSlotCap`, `TreeCapAndDepth`, `SingleActiveLeasePerPane`): all passed.
- Liveness (`EventuallyReconciled` under `WF_vars(Reconcile)`): passed.

### Official TLC 2.19
Command: `java -cp /Users/samhv/.local/share/mise/installs/http-tla2tools/1.7.4/tla2tools.jar tlc2.TLC -workers auto -cleanup -coverage 1 -config formal/tla/TaskTreeLifecycle.cfg formal/tla/TaskTreeLifecycle.tla`
- Exit status: `0`
- States generated: `2,002,222`
- Distinct states: `215,756`
- Diameter (depth): `18`
- Collision probability: optimistic `2.1E-8`, actual fingerprints `7.5E-9`
- Time: `17s`
- Action coverage (`distinct:total`):
  | Action | Distinct | Total |
  |---|---|---|
  | `Init` | 1 | 1 |
  | `TaskNew` | 5,917 | 8,028 |
  | `TaskSend` | 0 | 48,952 |
  | `TaskDone` | 28,412 | 142,273 |
  | `TaskAccept` | 15,166 | 26,497 |
  | `TaskClose` | 14,592 | 637,856 |
  | `ScopeAttach` | 42,139 | 671,232 |
  | `ScopeDetach` | 19,173 | 116,268 |
  | `TaskAdopt` | 722 | 82,976 |
  | `WorkerExit` | 56,638 | 60,844 |
  | `ServerRestart` | 11,047 | 67,835 |
  | `Reconcile` | 21,949 | 170,760 |

  Note on scope: `TaskTreeLifecycle.cfg` uses `Panes = {"p1"}` to keep exhaustive TLC + liveness under 20s; multi-level parent-child placement (`depth`, `subDepth`, `treeMax` narrowing, leaf refusal, and `tree_max` preservation for jobs vs 0-slot scopes) is proved unboundedly in Lean 4 and tested directly in Go regression tests.

### Lean 4.34.1
Command: `mise x http:lean@4.34.1 -- lean formal/lean/TaskTreeProofs.lean`
- Exit status: `0` (zero warnings, zero `sorry`, zero `native_decide`)
- Theorems proved:
  - `placeLease_depth_bound`
  - `placeLease_strict_depth_increase`
  - `placeLease_leaf_refused`
  - `placeLease_zero_subDepth_refused`
  - `placeLease_maxDepth_zero_refused`
  - `placeLease_monotonic_narrowing`
  - `placeLease_tree_cap_preserved` (jobs bounded by `c.treeMax`; scopes contribute `0`)
  - `close_pane_safety` (`ownPane = true` always refused even when `force = true`)
  - `close_unsafe_pane_never_closed`
  - `task_tree_core_invariants`
- Axiom output:
  ```
  'TermctlTaskTree.task_tree_core_invariants' depends on axioms: [propext, Classical.choice, Quot.sound]
  ```

### Conformance and Regression Tests
- `TERMCTL_FORMAL_STRICT=1 go test -race -v -run 'TestFormal' ./internal/harness/...`:
  - `TestFormalTaskConformance_LifecycleAdoptAndScopes` (13 observations via `everystate conform`): PASS (`0.08s`)
  - `TestFormalTaskConformance_ServerRestartEpochIsolation` (5 observations via `everystate conform`): PASS (`0.04s`)
  - All 7 `TestFormalBug_*` tests (9 subtests): PASS
- `TERMCTL_FORMAL_STRICT=1 go test -race ./internal/harness/...`: PASS (`17.531s`).
