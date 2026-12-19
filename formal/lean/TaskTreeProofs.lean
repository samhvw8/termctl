/-
  Standalone formal proofs for termctl's task tree placement (`capsOf`,
  `placeLease`, `runningInTree`) and pane close-guard invariants.

  Mirrors:
    - internal/harness/tree.go: capsOf, rootOf, runningInTree, placeLease
    - internal/harness/tasks.go: CloseWithNote, paneKeepReason (ClosePane only shares the ownPane refusal when force = true)
    - internal/harness/view.go: isRunningJob, createdFor

  Zero external dependencies, zero sorry, zero native_decide, zero custom axioms.
-/

namespace TermctlTaskTree

def defaultTreeMax : Nat := 12

structure Lease where
  id       : String
  depth    : Nat
  subDepth : Nat
  treeMax  : Nat
  root     : String
  parent   : Option String
  isJob    : Bool
  running  : Bool
  closed   : Bool
deriving Repr, DecidableEq

structure Caps where
  depth   : Nat
  sub     : Nat
  treeMax : Nat
  root    : String
deriving Repr, DecidableEq

def rootOf (l : Lease) : String :=
  if l.root != "" then l.root else l.id

def isRunningJob (l : Lease) : Bool :=
  l.isJob && l.running && !l.closed

/-- Exact mirror of `runningInTree(d, root)` in `internal/harness/tree.go`. -/
def runningInTree (leases : List Lease) (root : String) : Nat :=
  match leases with
  | [] => 0
  | l :: ls =>
      (if isRunningJob l && (rootOf l == root) then 1 else 0) + runningInTree ls root

/-- Exact mirror of `capsOf(parent, maxDepth)` in `internal/harness/tree.go`. -/
def capsOf (parent : Option Lease) (maxDepth : Nat) : Caps :=
  match parent with
  | none =>
      { depth := 0, sub := maxDepth, treeMax := defaultTreeMax, root := "" }
  | some p =>
      if p.root == "" then
        { depth := p.depth, sub := maxDepth - p.depth, treeMax := defaultTreeMax, root := p.id }
      else
        { depth := p.depth, sub := p.subDepth, treeMax := p.treeMax, root := p.root }

inductive PlaceError
  | leaf
  | depthLimit
  | subDepthLimit
  | treeMaxLimit
  | treeRunningLimit
deriving Repr, DecidableEq

/-- Exact mirror of `placeLease(d, l, pl, sub, treeMax, maxDepth, countsTree)`
    for non-negative `sub`, `treeMax`, `maxDepth`. -/
def placeLease
    (leases : List Lease)
    (l : Lease)
    (pl : Option Lease)
    (sub : Nat)
    (treeMaxReq : Nat)
    (maxDepth : Nat)
    (countsTree : Bool) : Except PlaceError Lease :=
  let c := capsOf pl maxDepth
  if pl.isSome && (c.sub < 1) then
    .error .leaf
  else
    let depth := c.depth + 1
    if depth > maxDepth then
      .error .depthLimit
    else if depth + sub > maxDepth then
      .error .depthLimit
    else if sub > c.sub - 1 then
      .error .subDepthLimit
    else if pl.isSome && (treeMaxReq != 0) && (treeMaxReq > c.treeMax) then
      .error .treeMaxLimit
    else
      let effTreeMax := if treeMaxReq == 0 then c.treeMax else treeMaxReq
      let root := match pl with | none => l.id | some _ => c.root
      if pl.isSome && countsTree && (runningInTree leases root >= c.treeMax) then
        .error .treeRunningLimit
      else
        .ok { l with
          depth    := depth,
          subDepth := sub,
          treeMax  := effTreeMax,
          root     := root,
          parent   := pl.map (·.id)
        }

/-- Helper: `placeLease` succeeds only if every guard passes and produces the exact fields. -/
private theorem placeLease_ok_spec
    {leases : List Lease} {l child : Lease} {pl : Option Lease}
    {sub treeMaxReq maxDepth : Nat} {countsTree : Bool}
    (h : placeLease leases l pl sub treeMaxReq maxDepth countsTree = .ok child) :
    let c := capsOf pl maxDepth
    (pl.isSome → 1 ≤ c.sub)
    ∧ child.depth = c.depth + 1
    ∧ child.depth ≤ maxDepth
    ∧ child.depth + child.subDepth ≤ maxDepth
    ∧ child.subDepth = sub
    ∧ sub ≤ c.sub - 1
    ∧ (pl.isSome → child.treeMax ≤ c.treeMax)
    ∧ child.treeMax = (if treeMaxReq == 0 then c.treeMax else treeMaxReq)
    ∧ child.root = (match pl with | none => l.id | some _ => c.root)
    ∧ (pl.isSome → countsTree = true → runningInTree leases c.root < c.treeMax)
    ∧ child.isJob = l.isJob
    ∧ child.running = l.running
    ∧ child.closed = l.closed
    ∧ child.id = l.id := by
  unfold placeLease at h
  dsimp only at h
  cases pl with
  | none =>
    simp only [Option.isSome_none, Bool.false_and, Bool.false_eq_true, ↓reduceIte] at h
    split at h
    · cases h
    next hDepth =>
      split at h
      · cases h
      next hDepthSub =>
        split at h
        · cases h
        next hSub =>
          cases h
          refine ⟨by simp, rfl, by dsimp only; omega, by dsimp only; omega, rfl, by omega, by simp, rfl, rfl, by simp, rfl, rfl, rfl, rfl⟩
  | some p =>
    simp only [Option.isSome_some, Bool.true_and] at h
    split at h
    · cases h
    next hNotLeaf =>
      split at h
      · cases h
      next hDepth =>
        split at h
        · cases h
        next hDepthSub =>
          split at h
          · cases h
          next hSub =>
            split at h
            · cases h
            next hTreeMax =>
              split at h
              · cases h
              next hRun =>
                cases h
                refine ⟨?_, rfl, ?_, ?_, rfl, ?_, ?_, rfl, rfl, ?_, rfl, rfl, rfl, rfl⟩
                · intro _
                  simp only [decide_eq_true_eq] at hNotLeaf
                  omega
                · dsimp only; omega
                · dsimp only; omega
                · omega
                · intro _
                  by_cases hZero : treeMaxReq = 0
                  · simp [hZero]
                  · have hNe : (treeMaxReq != 0) = true := by simp [hZero]
                    simp only [hNe, Bool.true_and, decide_eq_true_eq] at hTreeMax
                    simp only [hZero, beq_iff_eq, ↓reduceIte]
                    omega
                · intro _ hCount
                  simp only [hCount, Bool.true_and, decide_eq_true_eq] at hRun
                  exact Nat.lt_of_not_ge hRun

/-- 1. Every lease accepted by `placeLease` respects `1 ≤ depth`, `depth ≤ maxDepth`,
    and `depth + subDepth ≤ maxDepth`. -/
theorem placeLease_depth_bound
    {leases : List Lease} {l child : Lease} {pl : Option Lease}
    {sub treeMaxReq maxDepth : Nat} {countsTree : Bool}
    (h : placeLease leases l pl sub treeMaxReq maxDepth countsTree = .ok child) :
    1 ≤ child.depth ∧ child.depth ≤ maxDepth ∧ child.depth + child.subDepth ≤ maxDepth := by
  have hs := placeLease_ok_spec h
  refine ⟨?_, hs.2.2.1, hs.2.2.2.1⟩
  rw [hs.2.1]
  omega

/-- 2. Every child lease has strictly greater depth than its parent (`child.depth = p.depth + 1`). -/
theorem placeLease_strict_depth_increase
    {leases : List Lease} {l child p : Lease}
    {sub treeMaxReq maxDepth : Nat} {countsTree : Bool}
    (h : placeLease leases l (some p) sub treeMaxReq maxDepth countsTree = .ok child) :
    child.depth = p.depth + 1 ∧ p.depth < child.depth := by
  have hs := placeLease_ok_spec h
  have hCapDepth : (capsOf (some p) maxDepth).depth = p.depth := by
    simp only [capsOf]
    split <;> rfl
  have hd : child.depth = p.depth + 1 := by
    rw [hs.2.1, hCapDepth]
  exact ⟨hd, by omega⟩

/-- 3. A leaf parent (`root ≠ ""` and `subDepth = 0`, or legacy with `depth ≥ maxDepth`)
    is always refused with `PlaceError.leaf`. -/
theorem placeLease_leaf_refused
    {leases : List Lease} {l p : Lease}
    {sub treeMaxReq maxDepth : Nat} {countsTree : Bool}
    (hLeaf : (capsOf (some p) maxDepth).sub = 0) :
    placeLease leases l (some p) sub treeMaxReq maxDepth countsTree = .error .leaf := by
  unfold placeLease
  simp [hLeaf]

/-- Special case: any non-legacy parent with `subDepth = 0` is refused as a leaf. -/
theorem placeLease_zero_subDepth_refused
    {leases : List Lease} {l p : Lease}
    {sub treeMaxReq maxDepth : Nat} {countsTree : Bool}
    (hRoot : p.root ≠ "")
    (hSub : p.subDepth = 0) :
    placeLease leases l (some p) sub treeMaxReq maxDepth countsTree = .error .leaf := by
  apply placeLease_leaf_refused
  unfold capsOf
  simp [hRoot, hSub]

/-- Special case: `maxDepth = 0` refuses every lease (root or child). -/
theorem placeLease_maxDepth_zero_refused
    {leases : List Lease} {l : Lease} {pl : Option Lease}
    {sub treeMaxReq : Nat} {countsTree : Bool} :
    ∃ e : PlaceError, placeLease leases l pl sub treeMaxReq 0 countsTree = .error e := by
  cases pl with
  | none =>
    refine ⟨.depthLimit, ?_⟩
    unfold placeLease capsOf
    simp
  | some p =>
    unfold placeLease
    dsimp only
    split
    · exact ⟨.leaf, rfl⟩
    · have hDepth : (capsOf (some p) 0).depth + 1 > 0 := by omega
      refine ⟨.depthLimit, ?_⟩
      simp [hDepth]

/-- 4. Monotonic narrowing: a child lease's `subDepth` is strictly less than its parent's
    capability `sub`, and its `treeMax` never exceeds its parent's capability `treeMax`. -/
theorem placeLease_monotonic_narrowing
    {leases : List Lease} {l child p : Lease}
    {sub treeMaxReq maxDepth : Nat} {countsTree : Bool}
    (h : placeLease leases l (some p) sub treeMaxReq maxDepth countsTree = .ok child) :
    let c := capsOf (some p) maxDepth
    child.subDepth < c.sub ∧ child.treeMax ≤ c.treeMax := by
  have hs := placeLease_ok_spec h
  have hSubPos : 1 ≤ (capsOf (some p) maxDepth).sub := hs.1 (by simp)
  have hSubEq : child.subDepth = sub := hs.2.2.2.2.1
  have hSubLe : sub ≤ (capsOf (some p) maxDepth).sub - 1 := hs.2.2.2.2.2.1
  have hTreeLe : child.treeMax ≤ (capsOf (some p) maxDepth).treeMax := hs.2.2.2.2.2.2.1 (by simp)
  exact ⟨by omega, hTreeLe⟩

/-- 5. Tree cap preservation:
    - For a child Job (`countsTree = true`), inserting `child` keeps `runningInTree ≤ c.treeMax`.
    - For a Scope/bare lease (`isJob = false`), inserting `child` adds exactly `0` to `runningInTree`. -/
theorem placeLease_tree_cap_preserved
    {leases : List Lease} {l child p : Lease}
    {sub treeMaxReq maxDepth : Nat} {countsTree : Bool}
    (h : placeLease leases l (some p) sub treeMaxReq maxDepth countsTree = .ok child) :
    let c := capsOf (some p) maxDepth
    (countsTree = true → runningInTree (child :: leases) c.root ≤ c.treeMax)
    ∧ (l.isJob = false → runningInTree (child :: leases) c.root = runningInTree leases c.root) := by
  have hs := placeLease_ok_spec h
  constructor
  · intro hCount
    have hLt : runningInTree leases (capsOf (some p) maxDepth).root < (capsOf (some p) maxDepth).treeMax :=
      hs.2.2.2.2.2.2.2.2.2.1 (by simp) hCount
    unfold runningInTree
    split <;> omega
  · intro hNotJob
    have hChildNotJob : child.isJob = false := by
      rw [hs.2.2.2.2.2.2.2.2.2.2.1, hNotJob]
    simp [runningInTree, isRunningJob, hChildNotJob]

/-- Close-guard inputs mirroring `CloseWithNote` and `paneKeepReason`
    (`ClosePane` with `force = true` bypasses the non-self guards and only enforces `ownPane`). -/
structure CloseCtx where
  ownPane             : Bool
  settled             : Bool
  force               : Bool
  hasPane             : Bool
  reused              : Bool
  createdMatchesEpoch : Bool
  createdForLease     : Bool
  otherTaskBlocks     : Bool
  leaseEnded          : Bool
  leaseActive         : Bool
  otherActiveOnPane   : Bool
deriving Repr, DecidableEq

inductive CloseDecision
  | refused
  | closeRecordOnly
  | closeRecordAndPane
deriving Repr, DecidableEq

/-- Exact decision function for closing a task/pane. -/
def closeGuard (ctx : CloseCtx) : CloseDecision :=
  if ctx.ownPane then
    .refused
  else if !ctx.settled && !ctx.force then
    .refused
  else if ctx.hasPane
       && !ctx.reused
       && ctx.createdMatchesEpoch
       && ctx.createdForLease
       && !ctx.otherTaskBlocks
       && !ctx.leaseEnded
       && (ctx.leaseActive || !ctx.otherActiveOnPane) then
    .closeRecordAndPane
  else
    .closeRecordOnly

/-- 6a. Own pane is ALWAYS refused, even when `force = true`. -/
theorem close_pane_safety (ctx : CloseCtx) (hOwn : ctx.ownPane = true) :
    closeGuard ctx = .refused := by
  unfold closeGuard
  simp [hOwn]

/-- 6b. Reused, epoch-mismatched, unowned, superseded, or blocked panes are NEVER closed. -/
theorem close_unsafe_pane_never_closed (ctx : CloseCtx)
    (hUnsafe : ctx.reused = true
      ∨ ctx.createdMatchesEpoch = false
      ∨ ctx.createdForLease = false
      ∨ ctx.otherTaskBlocks = true
      ∨ ctx.leaseEnded = true) :
    closeGuard ctx ≠ .closeRecordAndPane := by
  unfold closeGuard
  rcases hUnsafe with h | h | h | h | h <;>
    simp [h] <;> split <;> (try split) <;> decide

/-- 7. Master theorem bundling all core task-tree and close-safety invariants. -/
theorem task_tree_core_invariants
    {leases : List Lease} {l child p : Lease}
    {sub treeMaxReq maxDepth : Nat} {countsTree : Bool}
    (hPlace : placeLease leases l (some p) sub treeMaxReq maxDepth countsTree = .ok child)
    (ctx : CloseCtx) :
    let c := capsOf (some p) maxDepth
    (1 ≤ child.depth ∧ child.depth ≤ maxDepth ∧ child.depth + child.subDepth ≤ maxDepth)
    ∧ (child.depth = p.depth + 1 ∧ p.depth < child.depth)
    ∧ (child.subDepth < c.sub ∧ child.treeMax ≤ c.treeMax)
    ∧ (countsTree = true → runningInTree (child :: leases) c.root ≤ c.treeMax)
    ∧ (l.isJob = false → runningInTree (child :: leases) c.root = runningInTree leases c.root)
    ∧ (ctx.ownPane = true → closeGuard ctx = .refused)
    ∧ ((ctx.reused = true
          ∨ ctx.createdMatchesEpoch = false
          ∨ ctx.createdForLease = false
          ∨ ctx.otherTaskBlocks = true
          ∨ ctx.leaseEnded = true) →
        closeGuard ctx ≠ .closeRecordAndPane)
    ∧ (∀ {sub' treeMaxReq' : Nat} {countsTree' : Bool} {l' p' : Lease},
        (capsOf (some p') maxDepth).sub = 0 →
        placeLease leases l' (some p') sub' treeMaxReq' maxDepth countsTree' = .error .leaf)
    ∧ (∀ {sub' treeMaxReq' : Nat} {countsTree' : Bool} {l' p' : Lease},
        p'.root ≠ "" → p'.subDepth = 0 →
        placeLease leases l' (some p') sub' treeMaxReq' maxDepth countsTree' = .error .leaf)
    ∧ (∀ {sub' treeMaxReq' : Nat} {countsTree' : Bool} {l' : Lease} {pl' : Option Lease},
        ∃ e : PlaceError, placeLease leases l' pl' sub' treeMaxReq' 0 countsTree' = .error e) := by
  have hd := placeLease_depth_bound hPlace
  have hs := placeLease_strict_depth_increase hPlace
  have hm := placeLease_monotonic_narrowing hPlace
  have ht := placeLease_tree_cap_preserved hPlace
  refine ⟨hd, hs, hm, ht.1, ht.2, close_pane_safety ctx, close_unsafe_pane_never_closed ctx, ?_, ?_, ?_⟩
  · intro sub' treeMaxReq' countsTree' l' p' hLeaf
    exact placeLease_leaf_refused hLeaf
  · intro sub' treeMaxReq' countsTree' l' p' hRoot hSub
    exact placeLease_zero_subDepth_refused hRoot hSub
  · intro sub' treeMaxReq' countsTree' l' pl'
    exact placeLease_maxDepth_zero_refused

#print axioms task_tree_core_invariants

end TermctlTaskTree
