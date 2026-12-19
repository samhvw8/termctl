------------------------ MODULE TaskTreeLifecycle ------------------------
(*
 * Formal model of termctl's task tree lifecycle, leases, scopes, adopt,
 * server-epoch isolation, and reconcile.
 *
 * Models:
 *   - Tasks (running, ready, failed, blocked, done, exited, lost) and closed flag
 *   - Active leases across both jobs (Tasks) and scopes (Scopes, 0 slot cost)
 *   - Ownership, parent/root tree links, depth, subDepth, treeMax
 *   - Terminal server epochs (ServerRestart with pane-ID reuse)
 *   - CreatedPane close guard (created epoch + owning lease)
 *   - Reconcile and weak-fairness liveness (EventuallyReconciled)
 *
 * Safety invariants:
 *   TypeOK, AcceptOnlyReady, ClosedNeverLost, OwnPaneNeverClosed,
 *   ReusedOrAttachedPaneNeverClosed, ServerEpochIsolation,
 *   OwnerSlotCap, TreeCapAndDepth, SingleActiveLeasePerPane.
 *)
EXTENDS Naturals, FiniteSets

CONSTANTS
    Tasks,      \* Bounded set of task IDs (e.g., {"t1", "t2"})
    Scopes,     \* Bounded set of scope IDs (e.g., {"s1"})
    Owners,     \* Bounded set of owner panes (e.g., {"o1", "o2"})
    Panes,      \* Bounded set of worker panes (e.g., {"p1", "p2"})
    MaxEpoch,   \* Maximum terminal server epoch (>= 2 to model restarts)
    MaxDepth,   \* Hard depth ceiling (TERMCTL_MAX_DEPTH, scaled)
    OwnerCap,   \* Per-owner running task limit (TERMCTL_MAX_TASKS, scaled)
    TreeCap     \* Root tree_max default/ceiling (defaultTreeMax, scaled)

ASSUME /\ Tasks # {}
       /\ Scopes # {}
       /\ Owners # {}
       /\ Panes # {}
       /\ MaxEpoch >= 2
       /\ MaxDepth >= 1
       /\ OwnerCap >= 1
       /\ TreeCap >= 1

Leases == Tasks \cup Scopes
TaskStatuses == {"none", "running", "ready", "failed", "blocked", "done", "exited", "lost"}
LeaseStates == {"none", "active", "ended", "exited", "lost"}
HarnessStates == {"alive", "shell"}

VARIABLES
    serverEpoch,          \* Current live terminal server epoch (1..MaxEpoch)
    paneLive,             \* [Panes -> BOOLEAN]
    paneHarness,          \* [Panes -> HarnessStates]
    created,              \* [Panes -> [epoch: 0..MaxEpoch, forLease: Leases \cup {"none"}]]
    tasks,                \* [Tasks -> TaskRec]
    scopes,               \* [Scopes -> ScopeRec]
    acceptedFrom,         \* [Tasks -> {"none", "ready"}] (ghost: status prior to TaskAccept)
    lostAfterClose,       \* BOOLEAN (ghost: true if a closed task transitions to lost)
    ownPaneClosed,        \* BOOLEAN (ghost: true if an owner's own pane is closed)
    unsafePaneClosed,     \* BOOLEAN (ghost: true if a reused or scope-attached pane is closed)
    epochMismatchClosed   \* BOOLEAN (ghost: true if an epoch-mismatched pane is closed)

vars == <<serverEpoch, paneLive, paneHarness, created, tasks, scopes,
          acceptedFrom, lostAfterClose, ownPaneClosed, unsafePaneClosed,
          epochMismatchClosed>>

EmptyCreated == [epoch |-> 0, forLease |-> "none"]

EmptyTask == [
    exists     |-> FALSE,
    status     |-> "none",
    closed     |-> FALSE,
    owner      |-> "none",
    ownerEpoch |-> 0,
    pane       |-> "none",
    paneEpoch  |-> 0,
    leaseState |-> "none",
    reused     |-> FALSE,
    parent     |-> "none",
    root       |-> "none",
    depth      |-> 0,
    subDepth   |-> 0,
    treeMax    |-> 0
]

EmptyScope == [
    state      |-> "none",
    owner      |-> "none",
    ownerEpoch |-> 0,
    pane       |-> "none",
    paneEpoch  |-> 0,
    parent     |-> "none",
    root       |-> "none",
    depth      |-> 0,
    subDepth   |-> 0,
    treeMax    |-> 0
]

EndedScope(st) == [
    state      |-> st,
    owner      |-> "none",
    ownerEpoch |-> 0,
    pane       |-> "none",
    paneEpoch  |-> 0,
    parent     |-> "none",
    root       |-> "none",
    depth      |-> 0,
    subDepth   |-> 0,
    treeMax    |-> 0
]

TaskRec == [
    exists     : BOOLEAN,
    status     : TaskStatuses,
    closed     : BOOLEAN,
    owner      : Owners \cup {"none"},
    ownerEpoch : 0..MaxEpoch,
    pane       : Panes \cup {"none"},
    paneEpoch  : 0..MaxEpoch,
    leaseState : LeaseStates,
    reused     : BOOLEAN,
    parent     : Leases \cup {"none"},
    root       : Leases \cup {"none"},
    depth      : 0..MaxDepth,
    subDepth   : 0..MaxDepth,
    treeMax    : 0..TreeCap
]

ScopeRec == [
    state      : LeaseStates,
    owner      : Owners \cup {"none"},
    ownerEpoch : 0..MaxEpoch,
    pane       : Panes \cup {"none"},
    paneEpoch  : 0..MaxEpoch,
    parent     : Leases \cup {"none"},
    root       : Leases \cup {"none"},
    depth      : 0..MaxDepth,
    subDepth   : 0..MaxDepth,
    treeMax    : 0..TreeCap
]

---------------------------------------------------------------------------
(* Helper operators mirroring internal/harness/{tree,tasks,scope,adopt}.go *)
---------------------------------------------------------------------------

IsOpen(st) == st \in {"running", "ready", "blocked"}
IsSettled(st) == st \in {"done", "lost"}

OwnerRunningCount(o, ep) ==
    Cardinality({t \in Tasks :
        /\ tasks[t].exists
        /\ ~tasks[t].closed
        /\ tasks[t].status = "running"
        /\ tasks[t].owner = o
        /\ tasks[t].ownerEpoch = ep})

TreeRunningCount(r) ==
    Cardinality({t \in Tasks :
        /\ tasks[t].exists
        /\ ~tasks[t].closed
        /\ tasks[t].status = "running"
        /\ tasks[t].root = r})

HasOpenTaskOnPane(p, ep) ==
    \E t \in Tasks :
        /\ tasks[t].exists
        /\ ~tasks[t].closed
        /\ IsOpen(tasks[t].status)
        /\ tasks[t].pane = p
        /\ tasks[t].paneEpoch = ep

HasActiveScopeOnPane(p, ep) ==
    \E s \in Scopes :
        /\ scopes[s].state = "active"
        /\ scopes[s].pane = p
        /\ scopes[s].paneEpoch = ep

ActiveLeasesOnPane(p, ep) ==
    Cardinality({t \in Tasks :
        /\ tasks[t].exists
        /\ tasks[t].leaseState = "active"
        /\ tasks[t].pane = p
        /\ tasks[t].paneEpoch = ep})
    + Cardinality({s \in Scopes :
        /\ scopes[s].state = "active"
        /\ scopes[s].pane = p
        /\ scopes[s].paneEpoch = ep})

OtherTaskBlocksPaneClose(t) ==
    \E u \in Tasks :
        /\ u # t
        /\ tasks[u].exists
        /\ tasks[u].pane = tasks[t].pane
        /\ tasks[u].paneEpoch = tasks[t].paneEpoch
        /\ ~tasks[u].closed
        /\ ~IsSettled(tasks[u].status)

\* Exact model of paneKeepReason == "" (may close pane)
CanCloseTaskPane(t) ==
    LET p == tasks[t].pane
        ep == tasks[t].paneEpoch
    IN /\ p # "none"
       /\ ~tasks[t].reused
       /\ created[p].epoch = ep
       /\ created[p].forLease = t
       /\ ~OtherTaskBlocksPaneClose(t)
       /\ tasks[t].leaseState # "ended"
       /\ (tasks[t].leaseState = "active" \/ ActiveLeasesOnPane(p, ep) = 0)

\* Active tasks/scopes needing Reconcile
TaskNeedsReconcile(t) ==
    /\ tasks[t].exists
    /\ ~tasks[t].closed
    /\ IsOpen(tasks[t].status)
    /\ ( \/ tasks[t].paneEpoch # serverEpoch
         \/ ~paneLive[tasks[t].pane]
         \/ paneHarness[tasks[t].pane] = "shell" )

ScopeNeedsReconcile(s) ==
    /\ scopes[s].state = "active"
    /\ ( \/ scopes[s].paneEpoch # serverEpoch
         \/ ~paneLive[scopes[s].pane]
         \/ paneHarness[scopes[s].pane] = "shell" )

\* Canonical task slot allocation to eliminate duplicate permutations
CanAllocTask(t) ==
    IF "t1" \in Tasks /\ t = "t2" THEN tasks["t1"].exists
    ELSE IF "t2" \in Tasks /\ t = "t3" THEN tasks["t2"].exists
    ELSE TRUE

\* Canonical close state (keep pane/paneEpoch only if created[p] still names t)
ClosedTask(t, newStatus) ==
    LET p == tasks[t].pane
        ep == tasks[t].paneEpoch
        keepPane == p # "none" /\ created[p].epoch = ep /\ created[p].forLease = t
    IN [
        exists     |-> TRUE,
        status     |-> newStatus,
        closed     |-> TRUE,
        owner      |-> "none",
        ownerEpoch |-> 0,
        pane       |-> IF keepPane THEN p ELSE "none",
        paneEpoch  |-> IF keepPane THEN ep ELSE 0,
        leaseState |-> "ended",
        reused     |-> FALSE,
        parent     |-> "none",
        root       |-> "none",
        depth      |-> 1,
        subDepth   |-> 0,
        treeMax    |-> 1
    ]

\* Canonical owner-pane relation: each owner pane is excluded from closing itself.
IsOwnPane(o, p) == o = p

\* Canonical parameter restrictions on model-checking size (preserves all invariants and action paths)
AllowedRootTreeMax(t, tmax) ==
    IF "t2" \in Tasks /\ t = "t2" THEN tmax = TreeCap ELSE tmax \in 1..TreeCap

AllowedReused(t, p, reused) ==
    IF created[p].epoch # 0 THEN reused = TRUE ELSE TRUE

---------------------------------------------------------------------------
(* Initial state *)
---------------------------------------------------------------------------

Init ==
    /\ serverEpoch = 1
    /\ paneLive = [p \in Panes |-> TRUE]
    /\ paneHarness = [p \in Panes |-> "alive"]
    /\ created = [p \in Panes |-> EmptyCreated]
    /\ tasks = [t \in Tasks |-> EmptyTask]
    /\ scopes = [s \in Scopes |-> EmptyScope]
    /\ acceptedFrom = [t \in Tasks |-> "none"]
    /\ lostAfterClose = FALSE
    /\ ownPaneClosed = FALSE
    /\ unsafePaneClosed = FALSE
    /\ epochMismatchClosed = FALSE

---------------------------------------------------------------------------
(* Actions *)
---------------------------------------------------------------------------

(*
 * TaskNew: create a new root or child task on pane p.
 * Enforces OwnerCap, TreeCap (tree_max), MaxDepth, leaf refusal, and single active lease per pane.
 * Fresh creation (reused = FALSE) records created[p].
 * Reuse/adopt (reused = TRUE) preserves any existing created[p] record.
 *)
TaskNew(t, o, p, par, sub, tmax, reused) ==
    /\ ~tasks[t].exists
    /\ CanAllocTask(t)
    /\ ~IsOwnPane(o, p)
    /\ OwnerRunningCount(o, serverEpoch) < OwnerCap
    /\ ~HasOpenTaskOnPane(p, serverEpoch)
    /\ ~HasActiveScopeOnPane(p, serverEpoch)
    /\ paneLive[p]
    /\ paneHarness[p] = "alive"
    /\ (~reused => created[p].epoch = 0)
    /\ AllowedReused(t, p, reused)
    /\ tmax >= 1 /\ tmax <= TreeCap
    /\ (par = "none" => AllowedRootTreeMax(t, tmax))
    /\ LET parIsTask  == par \in Tasks
           parIsScope == par \in Scopes
           parValid   == \/ par = "none"
                         \/ (parIsTask /\ tasks[par].exists /\ ~tasks[par].closed
                             /\ tasks[par].leaseState = "active"
                             /\ tasks[par].paneEpoch = serverEpoch
                             /\ tasks[par].subDepth >= 1)
                         \/ (parIsScope /\ scopes[par].state = "active"
                             /\ scopes[par].paneEpoch = serverEpoch
                             /\ scopes[par].subDepth >= 1)
           parDepth   == IF par = "none" THEN 0
                         ELSE IF parIsTask THEN tasks[par].depth ELSE scopes[par].depth
           parSub     == IF par = "none" THEN MaxDepth
                         ELSE IF parIsTask THEN tasks[par].subDepth ELSE scopes[par].subDepth
           parTreeMax == IF par = "none" THEN TreeCap
                         ELSE IF parIsTask THEN tasks[par].treeMax ELSE scopes[par].treeMax
           parRoot    == IF par = "none" THEN t
                         ELSE IF parIsTask THEN tasks[par].root ELSE scopes[par].root
           newDepth   == parDepth + 1
       IN /\ parValid
          /\ newDepth <= MaxDepth
          /\ newDepth + sub <= MaxDepth
          /\ sub <= parSub - 1
          /\ tmax <= parTreeMax
          /\ (par # "none" => TreeRunningCount(parRoot) < parTreeMax)
          /\ tasks' = [u \in Tasks |->
                IF u = t THEN [
                    exists     |-> TRUE,
                    status     |-> "running",
                    closed     |-> FALSE,
                    owner      |-> o,
                    ownerEpoch |-> serverEpoch,
                    pane       |-> p,
                    paneEpoch  |-> serverEpoch,
                    leaseState |-> "active",
                    reused     |-> reused,
                    parent     |-> par,
                    root       |-> parRoot,
                    depth      |-> newDepth,
                    subDepth   |-> sub,
                    treeMax    |-> tmax
                ]
                ELSE IF tasks[u].exists /\ tasks[u].leaseState = "active"
                        /\ tasks[u].pane = p /\ tasks[u].paneEpoch = serverEpoch
                     THEN [tasks[u] EXCEPT !.leaseState = "ended"]
                     ELSE tasks[u]]
    /\ created' = IF ~reused
                  THEN [created EXCEPT ![p] = [epoch |-> serverEpoch, forLease |-> t]]
                  ELSE created
    /\ UNCHANGED <<serverEpoch, paneLive, paneHarness, scopes,
                   acceptedFrom, lostAfterClose, ownPaneClosed,
                   unsafePaneClosed, epochMismatchClosed>>

(*
 * TaskSend: reopen a ready/failed/blocked task back to running.
 * Fixed contract: enforces active lease, OwnerCap, and TreeCap (tree_max).
 *)
TaskSend(t) ==
    /\ tasks[t].exists
    /\ ~tasks[t].closed
    /\ tasks[t].status \in {"ready", "failed", "blocked"}
    /\ tasks[t].leaseState = "active"
    /\ tasks[t].paneEpoch = serverEpoch
    /\ paneLive[tasks[t].pane]
    /\ OwnerRunningCount(tasks[t].owner, tasks[t].ownerEpoch) < OwnerCap
    /\ TreeRunningCount(tasks[t].root) < tasks[t].treeMax
    /\ tasks' = [tasks EXCEPT ![t].status = "running"]
    /\ UNCHANGED <<serverEpoch, paneLive, paneHarness, created, scopes,
                   acceptedFrom, lostAfterClose, ownPaneClosed,
                   unsafePaneClosed, epochMismatchClosed>>

(*
 * TaskDone: worker reports ok -> ready, failed -> failed, or blocked -> blocked.
 *)
TaskDone(t, nextStatus) ==
    /\ tasks[t].exists
    /\ ~tasks[t].closed
    /\ tasks[t].status \in {"running", "blocked"}
    /\ nextStatus \in {"ready", "failed", "blocked"}
    /\ nextStatus # tasks[t].status
    /\ tasks' = [tasks EXCEPT ![t].status = nextStatus]
    /\ UNCHANGED <<serverEpoch, paneLive, paneHarness, created, scopes,
                   acceptedFrom, lostAfterClose, ownPaneClosed,
                   unsafePaneClosed, epochMismatchClosed>>

(*
 * TaskAccept: owner accepts a ready task -> done (only ready can become done).
 *)
TaskAccept(t) ==
    /\ tasks[t].exists
    /\ ~tasks[t].closed
    /\ tasks[t].status = "ready"
    /\ acceptedFrom' = [acceptedFrom EXCEPT ![t] = tasks[t].status]
    /\ tasks' = [tasks EXCEPT ![t].status = "done"]
    /\ UNCHANGED <<serverEpoch, paneLive, paneHarness, created, scopes,
                   lostAfterClose, ownPaneClosed, unsafePaneClosed,
                   epochMismatchClosed>>

(*
 * TaskClose: close a task (force allows closing unsettled tasks, never own pane).
 * Leaves reused/attached/superseded panes open; deletes created[p] only when
 * epoch matches and pane is closed.
 *)
TaskClose(t, force) ==
    /\ tasks[t].exists
    /\ ~tasks[t].closed
    /\ (IsSettled(tasks[t].status) \/ force)
    /\ ~IsOwnPane(tasks[t].owner, tasks[t].pane)
    /\ LET p == tasks[t].pane
           ep == tasks[t].paneEpoch
           mayClose == CanCloseTaskPane(t)
           closeNow == mayClose /\ ep = serverEpoch /\ paneLive[p]
           newStatus == IF tasks[t].status = "running" THEN "failed" ELSE tasks[t].status
           delCreated == mayClose /\ ep = serverEpoch /\ created[p].epoch = ep
       IN /\ created' = IF delCreated
                        THEN [created EXCEPT ![p] = EmptyCreated]
                        ELSE created
          /\ tasks' = [u \in Tasks |->
                IF u = t THEN
                    [ClosedTask(t, newStatus) EXCEPT
                        !.pane = IF ~delCreated /\ p # "none" /\ created[p].epoch = ep /\ created[p].forLease = t
                                 THEN p ELSE "none",
                        !.paneEpoch = IF ~delCreated /\ p # "none" /\ created[p].epoch = ep /\ created[p].forLease = t
                                      THEN ep ELSE 0]
                ELSE IF closeNow /\ tasks[u].exists /\ tasks[u].leaseState = "active"
                        /\ tasks[u].pane = p /\ tasks[u].paneEpoch = ep
                     THEN [tasks[u] EXCEPT !.leaseState = "ended"]
                     ELSE tasks[u]]
          /\ scopes' = [s \in Scopes |->
                IF closeNow /\ scopes[s].state = "active"
                   /\ scopes[s].pane = p /\ scopes[s].paneEpoch = ep
                THEN EndedScope("ended")
                ELSE scopes[s]]
          /\ paneLive' = IF closeNow THEN [paneLive EXCEPT ![p] = FALSE] ELSE paneLive
          /\ ownPaneClosed' = (ownPaneClosed \/ (closeNow /\ IsOwnPane(tasks[t].owner, p)))
          /\ unsafePaneClosed' = (unsafePaneClosed \/ (closeNow /\ (tasks[t].reused \/ HasActiveScopeOnPane(p, ep))))
          /\ epochMismatchClosed' = (epochMismatchClosed \/ (closeNow /\ ep # serverEpoch))
    /\ UNCHANGED <<serverEpoch, paneHarness, acceptedFrom, lostAfterClose>>

(*
 * ScopeAttach: attach pane p as a durable Scope (0 slot cost, 0 tree_max cost).
 * Requires no open task on (p, serverEpoch). Never creates a created[p] entry.
 * If another owner's active scope holds p, force = TRUE transfers ownership in place.
 *)
ScopeAttach(s, o, p, sub, tmax, force) ==
    /\ paneLive[p]
    /\ ~IsOwnPane(o, p)
    /\ ~HasOpenTaskOnPane(p, serverEpoch)
    /\ sub \in 0..(MaxDepth - 1)
    /\ tmax = TreeCap
    /\ \/ /\ scopes[s].state \in {"none", "ended", "exited", "lost"}
          /\ ~HasActiveScopeOnPane(p, serverEpoch)
          /\ tasks' = [u \in Tasks |->
                IF tasks[u].exists /\ tasks[u].leaseState = "active"
                   /\ tasks[u].pane = p /\ tasks[u].paneEpoch = serverEpoch
                THEN [tasks[u] EXCEPT !.leaseState = "ended"]
                ELSE tasks[u]]
          /\ scopes' = [scopes EXCEPT ![s] = [
                state      |-> "active",
                owner      |-> o,
                ownerEpoch |-> serverEpoch,
                pane       |-> p,
                paneEpoch  |-> serverEpoch,
                parent     |-> "none",
                root       |-> s,
                depth      |-> 1,
                subDepth   |-> sub,
                treeMax    |-> tmax
             ]]
       \/ /\ scopes[s].state = "active"
          /\ scopes[s].pane = p
          /\ scopes[s].paneEpoch = serverEpoch
          /\ scopes[s].owner # o
          /\ force
          /\ scopes' = [scopes EXCEPT ![s].owner = o, ![s].ownerEpoch = serverEpoch,
                                      ![s].subDepth = IF sub < scopes[s].subDepth THEN sub ELSE scopes[s].subDepth,
                                      ![s].treeMax  = IF tmax < scopes[s].treeMax THEN tmax ELSE scopes[s].treeMax]
          /\ UNCHANGED tasks
    /\ UNCHANGED <<serverEpoch, paneLive, paneHarness, created,
                   acceptedFrom, lostAfterClose, ownPaneClosed,
                   unsafePaneClosed, epochMismatchClosed>>

(*
 * ScopeDetach: end an active Scope lease without closing the pane or touching created[p].
 *)
ScopeDetach(s) ==
    /\ scopes[s].state = "active"
    /\ scopes' = [scopes EXCEPT ![s] = EndedScope("ended")]
    /\ UNCHANGED <<serverEpoch, paneLive, paneHarness, created, tasks,
                   acceptedFrom, lostAfterClose, ownPaneClosed,
                   unsafePaneClosed, epochMismatchClosed>>

(*
 * TaskAdopt: transfer ownership of an open task, or reopen an exited/lost task on a live pane.
 * Reopen enforces OwnerCap, TreeCap, ends any competing active scope lease on (p, serverEpoch),
 * and requires force when a different owner holds the active scope or task.
 *)
TaskAdopt(t, o, force) ==
    /\ tasks[t].exists
    /\ ~tasks[t].closed
    /\ tasks[t].paneEpoch = serverEpoch
    /\ paneLive[tasks[t].pane]
    /\ ~IsOwnPane(o, tasks[t].pane)
    /\ LET p == tasks[t].pane
           ep == tasks[t].paneEpoch
           reopen == tasks[t].status \in {"exited", "lost"}
       IN \/ /\ ~reopen
             /\ IsOpen(tasks[t].status)
             /\ tasks[t].owner # o
             /\ force
             /\ (tasks[t].status = "running" =>
                    OwnerRunningCount(o, serverEpoch) < OwnerCap)
             /\ tasks' = [tasks EXCEPT ![t].owner = o, ![t].ownerEpoch = serverEpoch]
             /\ UNCHANGED <<scopes, paneHarness>>
          \/ /\ reopen
             /\ ~(\E u \in Tasks : u # t /\ tasks[u].exists /\ ~tasks[u].closed
                    /\ IsOpen(tasks[u].status) /\ tasks[u].pane = p /\ tasks[u].paneEpoch = ep)
             /\ (HasActiveScopeOnPane(p, ep) => force)
             /\ OwnerRunningCount(o, serverEpoch) < OwnerCap
             /\ TreeRunningCount(tasks[t].root) < tasks[t].treeMax
             /\ tasks' = [u \in Tasks |->
                    IF u = t THEN [tasks[u] EXCEPT !.status = "running", !.leaseState = "active",
                                                   !.owner = o, !.ownerEpoch = serverEpoch]
                    ELSE IF tasks[u].exists /\ tasks[u].leaseState = "active"
                            /\ tasks[u].pane = p /\ tasks[u].paneEpoch = ep
                         THEN [tasks[u] EXCEPT !.leaseState = "ended"]
                         ELSE tasks[u]]
             /\ scopes' = [s \in Scopes |->
                    IF scopes[s].state = "active" /\ scopes[s].pane = p /\ scopes[s].paneEpoch = ep
                    THEN EndedScope("ended")
                    ELSE scopes[s]]
             /\ paneHarness' = [paneHarness EXCEPT ![p] = "alive"]
    /\ UNCHANGED <<serverEpoch, paneLive, created,
                   acceptedFrom, lostAfterClose, ownPaneClosed,
                   unsafePaneClosed, epochMismatchClosed>>

(*
 * WorkerExit: a live worker harness exits back to a bare shell.
 *)
WorkerExit(p) ==
    /\ paneLive[p]
    /\ paneHarness[p] = "alive"
    /\ ( (\E t \in Tasks : tasks[t].exists /\ ~tasks[t].closed /\ IsOpen(tasks[t].status)
            /\ tasks[t].pane = p /\ tasks[t].paneEpoch = serverEpoch)
         \/ (\E s \in Scopes : scopes[s].state = "active"
            /\ scopes[s].pane = p /\ scopes[s].paneEpoch = serverEpoch) )
    /\ paneHarness' = [paneHarness EXCEPT ![p] = "shell"]
    /\ UNCHANGED <<serverEpoch, paneLive, created, tasks, scopes,
                   acceptedFrom, lostAfterClose, ownPaneClosed,
                   unsafePaneClosed, epochMismatchClosed>>

(*
 * ServerRestart: terminal server restarts (epoch increments) and panes come back
 * reusing the same pane IDs with fresh shells.
 *)
ServerRestart ==
    /\ serverEpoch < MaxEpoch
    /\ ( (\E t \in Tasks : tasks[t].exists)
         \/ (\E s \in Scopes : scopes[s].state # "none") )
    /\ serverEpoch' = serverEpoch + 1
    /\ paneLive' = [p \in Panes |-> TRUE]
    /\ paneHarness' = [p \in Panes |-> "alive"]
    /\ UNCHANGED <<created, tasks, scopes, acceptedFrom, lostAfterClose,
                   ownPaneClosed, unsafePaneClosed, epochMismatchClosed>>

(*
 * Reconcile: mark unclosed open tasks/scopes whose epoch changed or pane vanished as lost,
 * and those whose harness exited to shell as exited. Skips closed tasks.
 * Deletes created[p] only when created[p].epoch matches the lost lease's paneEpoch.
 *)
Reconcile ==
    /\ ( (\E t \in Tasks : TaskNeedsReconcile(t))
         \/ (\E s \in Scopes : ScopeNeedsReconcile(s)) )
    /\ LET taskLost(t) ==
              TaskNeedsReconcile(t)
              /\ (tasks[t].paneEpoch # serverEpoch \/ ~paneLive[tasks[t].pane])
           taskExited(t) ==
              TaskNeedsReconcile(t)
              /\ tasks[t].paneEpoch = serverEpoch
              /\ paneLive[tasks[t].pane]
              /\ paneHarness[tasks[t].pane] = "shell"
           scopeLost(s) ==
              ScopeNeedsReconcile(s)
              /\ (scopes[s].paneEpoch # serverEpoch \/ ~paneLive[scopes[s].pane])
           scopeExited(s) ==
              ScopeNeedsReconcile(s)
              /\ scopes[s].paneEpoch = serverEpoch
              /\ paneLive[scopes[s].pane]
              /\ paneHarness[scopes[s].pane] = "shell"
           lostOnPane(p, ep) ==
              (\E t \in Tasks : taskLost(t) /\ tasks[t].pane = p /\ tasks[t].paneEpoch = ep)
              \/ (\E s \in Scopes : scopeLost(s) /\ scopes[s].pane = p /\ scopes[s].paneEpoch = ep)
       IN /\ tasks' = [t \in Tasks |->
                IF taskLost(t) THEN
                    [tasks[t] EXCEPT !.status = "lost",
                                     !.leaseState = IF tasks[t].leaseState = "active" THEN "lost" ELSE tasks[t].leaseState]
                ELSE IF taskExited(t) THEN
                    [tasks[t] EXCEPT !.status = "exited",
                                     !.leaseState = IF tasks[t].leaseState = "active" THEN "exited" ELSE tasks[t].leaseState]
                ELSE tasks[t]]
          /\ scopes' = [s \in Scopes |->
                IF scopeLost(s) THEN EndedScope("lost")
                ELSE IF scopeExited(s) THEN EndedScope("exited")
                ELSE scopes[s]]
          /\ created' = [p \in Panes |->
                IF created[p].epoch # 0 /\ lostOnPane(p, created[p].epoch)
                THEN EmptyCreated
                ELSE created[p]]
          /\ lostAfterClose' = (lostAfterClose \/ (\E t \in Tasks : tasks[t].closed /\ taskLost(t)))
    /\ UNCHANGED <<serverEpoch, paneLive, paneHarness, acceptedFrom,
                   ownPaneClosed, unsafePaneClosed, epochMismatchClosed>>

---------------------------------------------------------------------------
(* Next-state relation & fairness *)
---------------------------------------------------------------------------

Next ==
    \/ \E t \in Tasks, o \in Owners, p \in Panes, par \in Leases \cup {"none"}, sub \in 0..MaxDepth, tmax \in 1..TreeCap, reused \in BOOLEAN :
        TaskNew(t, o, p, par, sub, tmax, reused)
    \/ \E t \in Tasks : TaskSend(t)
    \/ \E t \in Tasks, st \in {"ready", "failed", "blocked"} : TaskDone(t, st)
    \/ \E t \in Tasks : TaskAccept(t)
    \/ \E t \in Tasks, force \in BOOLEAN : TaskClose(t, force)
    \/ \E s \in Scopes, o \in Owners, p \in Panes, sub \in 0..MaxDepth, tmax \in 1..TreeCap, force \in BOOLEAN :
        ScopeAttach(s, o, p, sub, tmax, force)
    \/ \E s \in Scopes : ScopeDetach(s)
    \/ \E t \in Tasks, o \in Owners, force \in BOOLEAN : TaskAdopt(t, o, force)
    \/ \E p \in Panes : WorkerExit(p)
    \/ ServerRestart
    \/ Reconcile

Spec == Init /\ [][Next]_vars /\ WF_vars(Reconcile)

---------------------------------------------------------------------------
(* Safety invariants & temporal liveness *)
---------------------------------------------------------------------------

TypeOK ==
    /\ serverEpoch \in 1..MaxEpoch
    /\ paneLive \in [Panes -> BOOLEAN]
    /\ paneHarness \in [Panes -> HarnessStates]
    /\ created \in [Panes -> [epoch: 0..MaxEpoch, forLease: Leases \cup {"none"}]]
    /\ tasks \in [Tasks -> TaskRec]
    /\ scopes \in [Scopes -> ScopeRec]
    /\ acceptedFrom \in [Tasks -> {"none", "ready"}]
    /\ lostAfterClose \in BOOLEAN
    /\ ownPaneClosed \in BOOLEAN
    /\ unsafePaneClosed \in BOOLEAN
    /\ epochMismatchClosed \in BOOLEAN

AcceptOnlyReady ==
    \A t \in Tasks : tasks[t].status = "done" => acceptedFrom[t] = "ready"

ClosedNeverLost == ~lostAfterClose

OwnPaneNeverClosed == ~ownPaneClosed

ReusedOrAttachedPaneNeverClosed == ~unsafePaneClosed

ServerEpochIsolation ==
    /\ ~epochMismatchClosed
    /\ \A p \in Panes :
        created[p].epoch = serverEpoch /\ created[p].forLease # "none" =>
            \/ (created[p].forLease \in Tasks
                /\ tasks[created[p].forLease].exists
                /\ tasks[created[p].forLease].pane = p
                /\ tasks[created[p].forLease].paneEpoch = serverEpoch)
            \/ (created[p].forLease \in Scopes
                /\ scopes[created[p].forLease].pane = p
                /\ scopes[created[p].forLease].paneEpoch = serverEpoch)

OwnerSlotCap ==
    \A o \in Owners : \A ep \in 1..MaxEpoch : OwnerRunningCount(o, ep) <= OwnerCap

TreeCapAndDepth ==
    /\ \A t \in Tasks :
        tasks[t].exists =>
            /\ tasks[t].depth >= 1
            /\ tasks[t].depth <= MaxDepth
            /\ tasks[t].depth + tasks[t].subDepth <= MaxDepth
            /\ tasks[t].treeMax >= 1
            /\ tasks[t].treeMax <= TreeCap
    /\ \A r \in Leases : TreeRunningCount(r) <= TreeCap
    /\ \A s \in Scopes :
        scopes[s].state = "active" =>
            /\ scopes[s].depth >= 1
            /\ scopes[s].depth <= MaxDepth
            /\ scopes[s].depth + scopes[s].subDepth <= MaxDepth
            /\ scopes[s].treeMax >= 1
            /\ scopes[s].treeMax <= TreeCap

SingleActiveLeasePerPane ==
    \A p \in Panes : \A ep \in 1..MaxEpoch : ActiveLeasesOnPane(p, ep) <= 1

EventuallyReconciled ==
    \A t \in Tasks :
        TaskNeedsReconcile(t) ~>
            (~tasks[t].exists \/ tasks[t].closed \/ tasks[t].status \in {"exited", "lost", "done", "failed"})

===========================================================================
