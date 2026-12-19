/-
  Formal soundness and mutual-exclusion proofs for termctl's board path-overlap
  engine (internal/harness/board.go) using segment-aligned globDirPrefix.
-/

namespace BoardOverlapProofs

abbrev Segment := String
abbrev ConcretePath := List Segment

/-- A single segment of a normalized slash-separated glob pattern.
    `wild pred` models any intra-segment pattern (`*`, `?`, `[...]`, or Unix `\` escape).
    `doublestar` models `**` matching zero or more path segments. -/
inductive GlobSeg where
  | lit (s : Segment)
  | wild (pred : Segment → Prop)
  | doublestar

abbrev GlobPat := List GlobSeg

/-- Semantic matching of a concrete path against a glob pattern. -/
inductive Matches : GlobPat → ConcretePath → Prop where
  | nil : Matches [] []
  | lit (s : Segment) (ps : GlobPat) (fs : ConcretePath) :
      Matches ps fs → Matches (GlobSeg.lit s :: ps) (s :: fs)
  | wild (pred : Segment → Prop) (s : Segment) (ps : GlobPat) (fs : ConcretePath) :
      pred s → Matches ps fs → Matches (GlobSeg.wild pred :: ps) (s :: fs)
  | doublestar_nil (ps : GlobPat) (fs : ConcretePath) :
      Matches ps fs → Matches (GlobSeg.doublestar :: ps) fs
  | doublestar_cons (s : Segment) (ps : GlobPat) (fs : ConcretePath) :
      Matches (GlobSeg.doublestar :: ps) fs → Matches (GlobSeg.doublestar :: ps) (s :: fs)

/-- Segment-aligned literal prefix relation corresponding to
    `a == b || strings.HasPrefix(b, a + "/")` on normalized relative paths. -/
def isPrefixSeg : List Segment → List Segment → Bool
  | [], _ => true
  | _ :: _, [] => false
  | a :: as, b :: bs => (a == b) && isPrefixSeg as bs

def prefixRel (a b : List Segment) : Bool :=
  isPrefixSeg a b || isPrefixSeg b a

/-- Returns the longest prefix of complete literal segments strictly before the
    first segment containing glob metacharacters (`wild` or `doublestar`).
    An empty result `[]` represents `"*"` (unrestricted root prefix).
    Note: rooted Go globs like `"/*.go"` fall back to `"*"` in Go (`board.go:265-270`),
    whereas `[lit "", wild _]` yields `[""]` here (still sound for paths starting with `""`). -/
def globDirPrefix : GlobPat → List Segment
  | [] => []
  | GlobSeg.lit s :: rest => s :: globDirPrefix rest
  | GlobSeg.wild _ :: _ => []
  | GlobSeg.doublestar :: _ => []

/-- Strips a single trailing `/**` or `/*` wildcard suffix, mirroring Go `stripGlobSuffix`.
    Trust boundary: Lean operates on pre-parsed `GlobSeg` lists assuming Go's `hasGlobMeta`
    and string splitter classify every `*`, `?`, `[`, and Unix `\` segment as `wild`/`doublestar`. -/
def stripGlobSuffix : GlobPat → GlobPat
  | [] => []
  | [GlobSeg.doublestar] => []
  | [GlobSeg.wild _] => []
  | x :: rest => x :: stripGlobSuffix rest

/-- Exact model of the fixed Go `PathsOverlap` over normalized segment lists.
    Empty patterns return `false`. Non-empty patterns check exact/prefix match
    on stripped suffixes, and if either contains glob metadata, compare their
    segment-aligned `globDirPrefix` values. -/
def pathsOverlap (p1 p2 : GlobPat) : Bool :=
  match p1, p2 with
  | [], _ => false
  | _, [] => false
  | _, _ =>
    let s1 := stripGlobSuffix p1
    let s2 := stripGlobSuffix p2
    let g1 := globDirPrefix s1
    let g2 := globDirPrefix s2
    prefixRel g1 g2

/-- First-match overlap check over two declared path lists, mirroring `PathsListOverlap`. -/
def pathsListOverlap (a b : List GlobPat) : Bool :=
  a.any (fun pa => b.any (fun pb => pathsOverlap pa pb))

/-! ### Helper lemmas on `isPrefixSeg` and `prefixRel` -/

theorem isPrefixSeg_refl (a : List Segment) : isPrefixSeg a a = true := by
  induction a with
  | nil => rfl
  | cons x xs ih => simp [isPrefixSeg, ih]

theorem prefixRel_refl (a : List Segment) : prefixRel a a = true := by
  simp [prefixRel, isPrefixSeg_refl]

theorem prefixRel_symm (a b : List Segment) : prefixRel a b = prefixRel b a := by
  simp [prefixRel, Bool.or_comm]

theorem isPrefixSeg_nil_left (b : List Segment) : isPrefixSeg [] b = true := rfl

theorem isPrefixSeg_of_append (a b : List Segment) : isPrefixSeg a (a ++ b) = true := by
  induction a with
  | nil => rfl
  | cons x xs ih => simp [isPrefixSeg, ih]

/-- Two segment-aligned prefixes of the same concrete path must be comparable. -/
theorem two_prefixes_comparable (a b f : List Segment) :
    isPrefixSeg a f = true → isPrefixSeg b f = true → prefixRel a b = true := by
  intro ha hb
  induction a generalizing b f with
  | nil => simp [prefixRel, isPrefixSeg]
  | cons x xs ih =>
    cases b with
    | nil => simp [prefixRel, isPrefixSeg]
    | cons y ys =>
      cases f with
      | nil => simp [isPrefixSeg] at ha
      | cons z zs =>
        simp only [isPrefixSeg, Bool.and_eq_true, beq_iff_eq] at ha hb
        rcases ha with ⟨rfl, hxs⟩
        rcases hb with ⟨rfl, hys⟩
        have hrel := ih ys zs hxs hys
        simp only [prefixRel, Bool.or_eq_true] at hrel ⊢
        cases hrel with
        | inl h => exact Or.inl (by simp [isPrefixSeg, h])
        | inr h => exact Or.inr (by simp [isPrefixSeg, h])

/-- `globDirPrefix (stripGlobSuffix p)` is always a segment-aligned prefix of
    every concrete file matching `p`. -/
theorem globDirPrefix_strip_is_prefix (p : GlobPat) (f : ConcretePath) :
    Matches p f → isPrefixSeg (globDirPrefix (stripGlobSuffix p)) f = true := by
  intro h
  induction h with
  | nil => rfl
  | lit s ps fs _ ih =>
    cases ps with
    | nil =>
      simp [stripGlobSuffix, globDirPrefix, isPrefixSeg]
    | cons q qs =>
      simp only [stripGlobSuffix, globDirPrefix, isPrefixSeg, beq_self_eq_true, Bool.true_and]
      exact ih
  | wild pred s ps fs _ _ =>
    cases ps with
    | nil =>
      simp [stripGlobSuffix, globDirPrefix, isPrefixSeg]
    | cons q qs =>
      simp [stripGlobSuffix, globDirPrefix, isPrefixSeg]
  | doublestar_nil ps fs _ =>
    cases ps with
    | nil =>
      simp [stripGlobSuffix, globDirPrefix, isPrefixSeg]
    | cons q qs =>
      simp [stripGlobSuffix, globDirPrefix, isPrefixSeg]
  | doublestar_cons s ps fs _ _ =>
    cases ps with
    | nil =>
      simp [stripGlobSuffix, globDirPrefix, isPrefixSeg]
    | cons q qs =>
      simp [stripGlobSuffix, globDirPrefix, isPrefixSeg]

/-! ### Core `pathsOverlap` theorems -/

theorem pathsOverlap_sound (p1 p2 : GlobPat) (f : ConcretePath)
    (h1 : Matches p1 f) (h2 : Matches p2 f) :
    p1 ≠ [] → p2 ≠ [] → pathsOverlap p1 p2 = true := by
  intro hp1 hp2
  cases p1 with
  | nil => exact absurd rfl hp1
  | cons a as =>
    cases p2 with
    | nil => exact absurd rfl hp2
    | cons b bs =>
      have ha : isPrefixSeg (globDirPrefix (stripGlobSuffix (a :: as))) f = true :=
        globDirPrefix_strip_is_prefix (a :: as) f h1
      have hb : isPrefixSeg (globDirPrefix (stripGlobSuffix (b :: bs))) f = true :=
        globDirPrefix_strip_is_prefix (b :: bs) f h2
      simpa [pathsOverlap] using two_prefixes_comparable _ _ f ha hb

theorem pathsOverlap_symm (p1 p2 : GlobPat) :
    pathsOverlap p1 p2 = pathsOverlap p2 p1 := by
  cases p1 <;> cases p2 <;> simp [pathsOverlap, prefixRel_symm]

theorem pathsOverlap_refl (p : GlobPat) (hp : p ≠ []) :
    pathsOverlap p p = true := by
  cases p with
  | nil => exact absurd rfl hp
  | cons a as => simp [pathsOverlap, prefixRel_refl]

theorem pathsListOverlap_sound (ps1 ps2 : List GlobPat) (f : ConcretePath)
    (h1 : ∃ p1 ∈ ps1, p1 ≠ [] ∧ Matches p1 f)
    (h2 : ∃ p2 ∈ ps2, p2 ≠ [] ∧ Matches p2 f) :
    pathsListOverlap ps1 ps2 = true := by
  rcases h1 with ⟨p1, hp1mem, hp1ne, hm1⟩
  rcases h2 with ⟨p2, hp2mem, hp2ne, hm2⟩
  simp only [pathsListOverlap, List.any_eq_true]
  exact ⟨p1, hp1mem, p2, hp2mem, pathsOverlap_sound p1 p2 f hm1 hm2 hp1ne hp2ne⟩

/-- Regression witness: `a/x*b` and `a/xy*` both share directory prefix `["a"]`,
    so `pathsOverlap` returns `true` (unlike the buggy `globBasePrefix`). -/
theorem witness_partial_segment_overlap (p1 p2 : Segment → Prop) :
    pathsOverlap [GlobSeg.lit "a", GlobSeg.wild p1] [GlobSeg.lit "a", GlobSeg.wild p2] = true := by
  simp [pathsOverlap, stripGlobSuffix, globDirPrefix, prefixRel, isPrefixSeg]

/-- Precision witness: `a/foo/*.go` and `a/bar/*.go` remain disjoint (`false`). -/
theorem witness_sibling_dirs_disjoint (p1 p2 : Segment → Prop) :
    pathsOverlap
      [GlobSeg.lit "a", GlobSeg.lit "foo", GlobSeg.wild p1]
      [GlobSeg.lit "a", GlobSeg.lit "bar", GlobSeg.wild p2] = false := by
  simp [pathsOverlap, stripGlobSuffix, globDirPrefix, prefixRel, isPrefixSeg]

/-! ### Inductive board mutual exclusion -/

abbrev Owner := String
abbrev Project := String

structure LiveClaim where
  owner   : Owner
  project : Project
  paths   : List GlobPat

def concreteListsOverlap (a b : List GlobPat) : Prop :=
  ∃ p1 ∈ a, ∃ p2 ∈ b, p1 ≠ [] ∧ p2 ≠ [] ∧ ∃ f : ConcretePath, Matches p1 f ∧ Matches p2 f

/-- Safety invariant: no two live claims in the same project owned by distinct
    agents can match a common concrete file. -/
def BoardMutex (claims : List LiveClaim) : Prop :=
  ∀ c1 ∈ claims, ∀ c2 ∈ claims,
    c1.project = c2.project →
    c1.owner ≠ c2.owner →
    ¬ concreteListsOverlap c1.paths c2.paths

/-- Go `BoardStore.Claim` overlap guard against all existing live claims. -/
def claimAllowed (claims : List LiveClaim) (cand : LiveClaim) : Prop :=
  ∀ other ∈ claims,
    other.project = cand.project →
    other.owner ≠ cand.owner →
    pathsListOverlap cand.paths other.paths = false

theorem no_concrete_overlap_of_guard_false (a b : List GlobPat)
    (hguard : pathsListOverlap a b = false) :
    ¬ concreteListsOverlap a b := by
  intro ⟨p1, hp1, p2, hp2, hp1ne, hp2ne, f, hm1, hm2⟩
  have htrue : pathsListOverlap a b = true :=
    pathsListOverlap_sound a b f ⟨p1, hp1, hp1ne, hm1⟩ ⟨p2, hp2, hp2ne, hm2⟩
  rw [hguard] at htrue
  contradiction

theorem concreteListsOverlap_symm (a b : List GlobPat) :
    concreteListsOverlap a b → concreteListsOverlap b a := by
  intro ⟨p1, hp1, p2, hp2, hp1ne, hp2ne, f, hm1, hm2⟩
  exact ⟨p2, hp2, p1, hp1, hp2ne, hp1ne, f, hm2, hm1⟩

theorem board_mutual_exclusion_inductive (claims : List LiveClaim) (cand : LiveClaim)
    (hinv : BoardMutex claims)
    (hguard : claimAllowed claims cand) :
    BoardMutex (cand :: claims) := by
  intro c1 hc1 c2 hc2 hproj howner
  simp only [List.mem_cons] at hc1 hc2
  cases hc1 with
  | inl heq1 =>
    subst heq1
    cases hc2 with
    | inl heq2 =>
      subst heq2
      exact absurd rfl howner
    | inr hmem2 =>
      exact no_concrete_overlap_of_guard_false c1.paths c2.paths
        (hguard c2 hmem2 hproj.symm (Ne.symm howner))
  | inr hmem1 =>
    cases hc2 with
    | inl heq2 =>
      subst heq2
      intro hov
      exact no_concrete_overlap_of_guard_false c2.paths c1.paths
        (hguard c1 hmem1 hproj howner)
        (concreteListsOverlap_symm c1.paths c2.paths hov)
    | inr hmem2 =>
      exact hinv c1 hmem1 c2 hmem2 hproj howner

/-- Releasing or expiring any subset of live claims preserves `BoardMutex`. -/
theorem release_or_expire_preserves_mutex (claims remaining : List LiveClaim)
    (hsub : ∀ c ∈ remaining, c ∈ claims)
    (hinv : BoardMutex claims) :
    BoardMutex remaining := by
  intro c1 hc1 c2 hc2 hproj howner
  exact hinv c1 (hsub c1 hc1) c2 (hsub c2 hc2) hproj howner

/-! ### Empty-owner and foreign-owner ownership guard model
    Trust boundary: Go calls `strings.TrimSpace(owner)` before passing `callerOwner` here. -/

def canMutateClaim (claimOwner callerOwner : Owner) (force : Bool) : Bool :=
  force || (!callerOwner.isEmpty && (callerOwner == claimOwner))

theorem empty_owner_nonforce_refused (claimOwner : Owner) :
    canMutateClaim claimOwner "" false = false := by
  simp [canMutateClaim]

theorem foreign_owner_nonforce_refused (claimOwner callerOwner : Owner)
    (hne : callerOwner ≠ claimOwner) :
    canMutateClaim claimOwner callerOwner false = false := by
  simp [canMutateClaim, hne]

/-! ### Master theorem -/

theorem board_overlap_core_invariants :
    (∀ p1 p2 f, Matches p1 f → Matches p2 f → p1 ≠ [] → p2 ≠ [] → pathsOverlap p1 p2 = true) ∧
    (∀ p1 p2, pathsOverlap p1 p2 = pathsOverlap p2 p1) ∧
    (∀ p, p ≠ [] → pathsOverlap p p = true) ∧
    (∀ ps1 ps2 f,
      (∃ p1 ∈ ps1, p1 ≠ [] ∧ Matches p1 f) →
      (∃ p2 ∈ ps2, p2 ≠ [] ∧ Matches p2 f) →
      pathsListOverlap ps1 ps2 = true) ∧
    (∀ claims cand, BoardMutex claims → claimAllowed claims cand → BoardMutex (cand :: claims)) ∧
    (∀ claims remaining, (∀ c ∈ remaining, c ∈ claims) → BoardMutex claims → BoardMutex remaining) ∧
    (∀ claimOwner, canMutateClaim claimOwner "" false = false) ∧
    (∀ claimOwner callerOwner, callerOwner ≠ claimOwner → canMutateClaim claimOwner callerOwner false = false) :=
  ⟨pathsOverlap_sound,
   pathsOverlap_symm,
   pathsOverlap_refl,
   pathsListOverlap_sound,
   board_mutual_exclusion_inductive,
   release_or_expire_preserves_mutex,
   empty_owner_nonforce_refused,
   foreign_owner_nonforce_refused⟩

#print axioms board_overlap_core_invariants

end BoardOverlapProofs
