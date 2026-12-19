/-
  Standalone Lean 4.34.1 proofs for termctl's pane target resolution,
  permission-dialog answering contract, and exit-code contract.

  Zero external dependencies, zero sorry, zero native_decide,
  zero custom axioms, zero unsafe / implemented_by declarations.
-/

namespace Termctl.Formal

/-! ## Exit codes matching internal/term/term.go -/

def codeOk      : Nat := 0
def codeBackend : Nat := 1
def codeUsage   : Nat := 2
def codeDraft   : Nat := 4
def codeTimeout : Nat := 5
def codeGuard   : Nat := 6
def codeDialog  : Nat := 7

/-! ## 1. Pane target resolution (exact model of term.Resolve) -/

structure Pane where
  id     : String
  native : String
  label  : String
  title  : String
  folder : String
  deriving Repr, DecidableEq

/-- Canonical normalized query matching strings.ToLower(strings.TrimSpace(target)). -/
def normTarget (s : String) : String :=
  s.trimAscii.toString.toLower

def hasFourChars (s : String) : Bool :=
  s.trimAscii.toString.length >= 4

def baseName (folder : String) : String :=
  if folder == "" then ""
  else
    let parts := folder.splitOn "/"
    match parts.reverse with
    | [] => ""
    | h :: _ => h

/-- Substring check (mirrors strings.Contains). -/
def containsSub (hay needle : String) : Bool :=
  needle.isEmpty || (hay.splitOn needle).length > 1

/-- Prefix check (mirrors strings.HasPrefix). -/
def isPref (s pre : String) : Bool :=
  s.startsWith pre

/-- The 6 precedence tiers of term.Resolve, in exact order. -/
def matchesTier (tier : Nat) (t : String) (has4 : Bool) (p : Pane) : Bool :=
  match tier with
  | 0 => p.id.toLower == t || (has4 && p.native.toLower == t)
  | 1 => p.label.toLower == t
  | 2 => p.title.toLower == t
  | 3 => p.folder != "" && (baseName p.folder).toLower == t
  | 4 => containsSub p.title.toLower t
  | 5 => has4 && (isPref p.native.toLower t || isPref p.id.toLower t)
  | _ => false

def filterTier (tier : Nat) (t : String) (has4 : Bool) (panes : List Pane) : List Pane :=
  panes.filter (matchesTier tier t has4)

inductive ResolveResult where
  | ok (p : Pane) (tier : Nat)
  | err (code : Nat)
  deriving Repr, DecidableEq

/-- Evaluate precedence tiers 0..5, returning the first tier with hits. -/
def resolveTiers (tiers : List Nat) (t : String) (has4 : Bool) (panes : List Pane) : ResolveResult :=
  match tiers with
  | [] => .err codeUsage
  | tier :: rest =>
    match filterTier tier t has4 panes with
    | [p] => .ok p tier
    | _ :: _ :: _ => .err codeUsage
    | [] => resolveTiers rest t has4 panes

/-- Exact model of fixed term.Resolve: rejects empty/whitespace targets with CodeUsage (2). -/
def resolve (panes : List Pane) (target : String) : ResolveResult :=
  let t := normTarget target
  if t == "" then .err codeUsage
  else resolveTiers [0, 1, 2, 3, 4, 5] t (hasFourChars target) panes

/-- Sender-pane refusal (mirrors Ops.Pick). -/
def pick (panes : List Pane) (senderId : Option String) (target : String) : ResolveResult :=
  match resolve panes target with
  | .err c => .err c
  | .ok p tier =>
    match senderId with
    | some sid => if p.id == sid then .err codeUsage else .ok p tier
    | none => .ok p tier

private theorem resolveTiers_spec
    (tiers : List Nat) (t : String) (has4 : Bool) (panes : List Pane) (p : Pane) (tier : Nat) :
    resolveTiers tiers t has4 panes = .ok p tier ->
    ∃ pre suf, tiers = pre ++ tier :: suf ∧
      (∀ prev ∈ pre, filterTier prev t has4 panes = []) ∧
      filterTier tier t has4 panes = [p] := by
  induction tiers with
  | nil =>
    intro h
    simp [resolveTiers] at h
  | cons hd tl ih =>
    intro h
    unfold resolveTiers at h
    cases hf : filterTier hd t has4 panes with
    | nil =>
      simp [hf] at h
      obtain ⟨pre, suf, hsplit, hprev, huniq⟩ := ih h
      refine ⟨hd :: pre, suf, by simp [hsplit], ?_, huniq⟩
      intro prev hp
      simp only [List.mem_cons] at hp
      cases hp with
      | inl heq => subst heq; exact hf
      | inr hmem => exact hprev prev hmem
    | cons a rest =>
      cases rest with
      | nil =>
        simp [hf] at h
        obtain ⟨hp, ht⟩ := h
        subst hp ht
        exact ⟨[], tl, rfl, by intro _ hm; simp at hm, hf⟩
      | cons b rest2 =>
        simp [hf] at h

private theorem resolveTiers_ambiguous_err
    (tiers : List Nat) (t : String) (has4 : Bool) (panes : List Pane) (hd : Nat) (tl : List Nat)
    (a b : Pane) (rest : List Pane) :
    tiers = hd :: tl ->
    filterTier hd t has4 panes = a :: b :: rest ->
    resolveTiers tiers t has4 panes = .err codeUsage := by
  intro ht hf
  subst ht
  unfold resolveTiers
  simp [hf]

/-- Theorem: empty/whitespace targets are ALWAYS refused with CodeUsage (2),
    resolve succeeds ONLY with a singleton match at the first non-empty tier (precedence),
    >= 2 matches at the winning tier are ALWAYS refused with CodeUsage (2), and
    pick ALWAYS refuses sender == target with CodeUsage (2). -/
theorem resolve_unique_and_non_ambiguous :
    (∀ panes target, normTarget target = "" -> resolve panes target = .err codeUsage) ∧
    (∀ panes target p tier,
      resolve panes target = .ok p tier ->
      ∃ pre suf, [0, 1, 2, 3, 4, 5] = pre ++ tier :: suf ∧
        (∀ prev ∈ pre, filterTier prev (normTarget target) (hasFourChars target) panes = []) ∧
        filterTier tier (normTarget target) (hasFourChars target) panes = [p]) ∧
    (∀ hd tl t has4 panes a b rest,
      filterTier hd t has4 panes = a :: b :: rest ->
      resolveTiers (hd :: tl) t has4 panes = .err codeUsage) ∧
    (∀ panes sid target p tier, pick panes (some sid) target = .ok p tier -> p.id ≠ sid) := by
  refine ⟨?empty, ?uniq, ?ambig, ?noself⟩
  · intro panes target h
    unfold resolve
    simp only [h]
    rfl
  · intro panes target p tier h
    unfold resolve at h
    dsimp only at h
    by_cases he : normTarget target = ""
    · simp [he] at h
    · simp [he] at h
      exact resolveTiers_spec [0, 1, 2, 3, 4, 5]
        (normTarget target) (hasFourChars target) panes p tier h
  · intro hd tl t has4 panes a b rest hf
    exact resolveTiers_ambiguous_err (hd :: tl) t has4 panes hd tl a b rest rfl hf
  · intro panes sid target p tier h
    unfold pick at h
    cases hr : resolve panes target with
    | err c => simp [hr] at h
    | ok q qtier =>
      simp [hr] at h
      split at h
      · cases h
      · cases h
        rename_i hne
        intro heq
        apply hne
        simp [heq]

/-! ## 2. Dialog answering state machine (exact model of Ops.Answer + recheck) -/

structure OptionItem where
  n       : Nat
  persist : Bool
  deriving Repr, DecidableEq

structure Dialog where
  fp        : String
  options   : List OptionItem
  selected  : Nat
  ambiguous : Bool
  hidden    : Bool
  truncated : Bool
  deriving Repr, DecidableEq

def findOption (opts : List OptionItem) (n : Nat) : Option OptionItem :=
  opts.find? (fun o => o.n == n)

structure AnswerOpts where
  n       : Nat
  deny    : Bool
  expect  : Option String
  persist : Bool
  deriving Repr, DecidableEq

inductive Key where
  | up
  | down
  | enter
  | escape
  deriving Repr, DecidableEq

structure AnswerOutcome where
  exitCode    : Nat
  keys        : List Key
  verifiedSel : Option Nat
  entered     : Bool
  escaped     : Bool
  deriving Repr, DecidableEq

/-- Arrow sequence moving selection from cur to target (never digit keys). -/
def arrowKeys (cur target : Nat) : List Key :=
  if cur < target then List.replicate (target - cur) .down
  else if target < cur then List.replicate (cur - target) .up
  else []

def applyArrows (cur : Nat) (ks : List Key) : Nat :=
  ks.foldl (fun s k =>
    match k with
    | .down => s + 1
    | .up => s - 1
    | _ => s) cur

private theorem applyArrows_down (cur k : Nat) :
    applyArrows cur (List.replicate k .down) = cur + k := by
  induction k generalizing cur with
  | zero => simp [applyArrows]
  | succ k ih =>
    simp [List.replicate_succ, applyArrows, List.foldl_cons]
    have h := ih (cur + 1)
    simp [applyArrows] at h
    omega

private theorem applyArrows_up (cur k : Nat) (hk : k ≤ cur) :
    applyArrows cur (List.replicate k .up) = cur - k := by
  induction k generalizing cur with
  | zero => simp [applyArrows]
  | succ k ih =>
    simp [List.replicate_succ, applyArrows, List.foldl_cons]
    have h := ih (cur - 1) (by omega)
    simp [applyArrows] at h
    omega

/-- Arrow navigation strictly converges to the requested target selection. -/
theorem arrow_navigation_converges (cur target : Nat) :
    applyArrows cur (arrowKeys cur target) = target := by
  unfold arrowKeys
  split
  · rw [applyArrows_down]
    omega
  · split
    · rw [applyArrows_up cur (cur - target) (by omega)]
      omega
    · simp [applyArrows]
      omega

/-- Exact safety guard shared by initial check and recheck (matches answerGuard in answer.go). -/
def answerGuard (d : Dialog) (n : Nat) (persistFlag : Bool) (isRecheck : Bool) : Option Nat :=
  if d.ambiguous then some codeGuard
  else if d.hidden then some codeGuard
  else if d.truncated then some codeGuard
  else
    match findOption d.options n with
    | none => some (if isRecheck then codeBackend else codeUsage)
    | some opt =>
      if opt.persist && !persistFlag then some codeGuard
      else none

/-- Exact model of Ops.Answer including recheck right before arrows, Enter, and Esc. -/
def runAnswer (initial : Option Dialog) (recheckArrows : Option Dialog)
    (recheckEnter : Option Dialog) (recheckEsc : Option Dialog) (opts : AnswerOpts) : AnswerOutcome :=
  match initial with
  | none => ⟨codeDialog, [], none, false, false⟩
  | some d =>
    match opts.expect with
    | some exp =>
      if d.fp != exp then ⟨codeDialog, [], none, false, false⟩
      else runAnswerAfterExpect d recheckArrows recheckEnter recheckEsc opts
    | none => runAnswerAfterExpect d recheckArrows recheckEnter recheckEsc opts
where
  runAnswerAfterExpect (d : Dialog) (ra re reEsc : Option Dialog) (opts : AnswerOpts) : AnswerOutcome :=
    if opts.deny then
      match reEsc with
      | none => ⟨codeBackend, [], none, false, false⟩
      | some now =>
        if now.fp != d.fp then ⟨codeBackend, [], none, false, false⟩
        else ⟨codeOk, [.escape], none, false, true⟩
    else
      match answerGuard d opts.n opts.persist false with
      | some c => ⟨c, [], none, false, false⟩
      | none =>
        if opts.n != d.selected then
          match ra with
          | none => ⟨codeBackend, [], none, false, false⟩
          | some nowA =>
            if nowA.fp != d.fp then ⟨codeBackend, [], none, false, false⟩
            else
              match answerGuard nowA opts.n opts.persist true with
              | some c => ⟨c, [], none, false, false⟩
              | none =>
                let ks := arrowKeys d.selected opts.n
                finishEnter d ks re opts
        else
          finishEnter d [] re opts
  finishEnter (d : Dialog) (ks : List Key) (re : Option Dialog) (opts : AnswerOpts) : AnswerOutcome :=
    match re with
    | none => ⟨codeBackend, ks, none, false, false⟩
    | some nowE =>
      if nowE.fp != d.fp then ⟨codeBackend, ks, none, false, false⟩
      else
        match answerGuard nowE opts.n opts.persist true with
        | some c => ⟨c, ks, none, false, false⟩
        | none =>
          if nowE.selected != opts.n then ⟨codeBackend, ks, none, false, false⟩
          else ⟨codeOk, ks ++ [.enter], some nowE.selected, true, false⟩

private theorem answerGuard_none_implies_safe (d : Dialog) (n : Nat) (pf isR : Bool) :
    answerGuard d n pf isR = none ->
    d.ambiguous = false ∧ d.hidden = false ∧ d.truncated = false ∧
    ∃ opt, findOption d.options n = some opt ∧ (opt.persist = true -> pf = true) := by
  intro h
  unfold answerGuard at h
  cases hamb : d.ambiguous with
  | true => simp [hamb] at h
  | false =>
    cases hhid : d.hidden with
    | true => simp [hamb, hhid] at h
    | false =>
      cases htr : d.truncated with
      | true => simp [hamb, hhid, htr] at h
      | false =>
        simp [hamb, hhid, htr] at h
        cases hopt : findOption d.options n with
        | none => simp [hopt] at h
        | some opt =>
          simp [hopt] at h
          refine ⟨rfl, rfl, rfl, opt, rfl, ?_⟩
          intro hper
          cases hpf : pf with
          | true => rfl
          | false => simp [hper, hpf] at h

private theorem finishEnter_safe_clean (d : Dialog) (ks : List Key) (re : Option Dialog) (opts : AnswerOpts) :
    (runAnswer.finishEnter d ks re opts).entered = true ->
    ∃ nowE opt,
      re = some nowE ∧
      nowE.fp = d.fp ∧
      nowE.selected = opts.n ∧
      (runAnswer.finishEnter d ks re opts).verifiedSel = some opts.n ∧
      nowE.ambiguous = false ∧
      nowE.hidden = false ∧
      nowE.truncated = false ∧
      findOption nowE.options opts.n = some opt ∧
      (opt.persist = true -> opts.persist = true) := by
  intro hent
  unfold runAnswer.finishEnter at hent ⊢
  cases re with
  | none => simp at hent
  | some nowE =>
    by_cases hfp : nowE.fp = d.fp
    · simp only [hfp, bne_self_eq_false, Bool.false_eq_true, ↓reduceIte] at hent ⊢
      cases hg : answerGuard nowE opts.n opts.persist true with
      | some c => simp [hg] at hent
      | none =>
        simp only [hg] at hent ⊢
        by_cases hsel : nowE.selected = opts.n
        · simp only [hsel, bne_self_eq_false, Bool.false_eq_true, ↓reduceIte] at hent ⊢
          obtain ⟨hamb, hhid, htr, opt, hopt, hper⟩ := answerGuard_none_implies_safe nowE opts.n opts.persist true hg
          exact ⟨nowE, opt, rfl, hfp, hsel, by simp, hamb, hhid, htr, hopt, hper⟩
        · have hbne : (nowE.selected != opts.n) = true := by simp [bne, hsel]
          simp [hbne] at hent
    · have hbne : (nowE.fp != d.fp) = true := by simp [bne, hfp]
      simp [hbne] at hent

private theorem afterExpect_entered_implies_finishEnter (d : Dialog) (ra re reEsc : Option Dialog) (opts : AnswerOpts) :
    (runAnswer.runAnswerAfterExpect d ra re reEsc opts).entered = true ->
    opts.deny = false ∧
    ∃ ks, runAnswer.runAnswerAfterExpect d ra re reEsc opts = runAnswer.finishEnter d ks re opts := by
  intro h
  unfold runAnswer.runAnswerAfterExpect at h ⊢
  cases hd : opts.deny with
  | true =>
    simp only [hd, ↓reduceIte] at h
    cases reEsc with
    | none => simp at h
    | some now =>
      by_cases hfp : now.fp = d.fp <;> simp [hfp, bne] at h
  | false =>
    simp only [hd, Bool.false_eq_true, ↓reduceIte] at h ⊢
    cases hg : answerGuard d opts.n opts.persist false with
    | some _ => simp [hg] at h
    | none =>
      simp only [hg] at h ⊢
      by_cases hneq : opts.n = d.selected
      · simp only [hneq, bne_self_eq_false, Bool.false_eq_true, ↓reduceIte] at h ⊢
        exact ⟨trivial, [], rfl⟩
      · have hbne : (opts.n != d.selected) = true := by simp [bne, hneq]
        simp only [hbne, ↓reduceIte] at h ⊢
        cases ra with
        | none => simp at h
        | some nowA =>
          by_cases hfp : nowA.fp = d.fp
          · simp only [hfp, bne_self_eq_false, Bool.false_eq_true, ↓reduceIte] at h ⊢
            cases hga : answerGuard nowA opts.n opts.persist true with
            | some _ => simp [hga] at h
            | none =>
              simp only [hga] at h ⊢
              exact ⟨trivial, arrowKeys d.selected opts.n, rfl⟩
          · have hfbne : (nowA.fp != d.fp) = true := by simp [bne, hfp]
            simp [hfbne] at h

/-- Master dialog answering safety contract. -/
theorem dialog_answer_safety_contract :
    -- 1. Expect mismatch returns CodeDialog (7) with zero keys sent
    (∀ d ra re reEsc opts exp,
      opts.expect = some exp -> d.fp != exp ->
      runAnswer (some d) ra re reEsc opts = ⟨codeDialog, [], none, false, false⟩) ∧
    -- 2. Enter only fires when initial dialog matched Expect (if set),
    --    rechecked dialog matches initial fp, is not Ambiguous/Hidden/Truncated,
    --    respects --persist, and has verifiedSelected = some opts.n
    (∀ init ra re reEsc opts,
      (runAnswer init ra re reEsc opts).entered = true ->
      opts.deny = false ∧
      ∃ d nowE opt,
        init = some d ∧
        (∀ exp, opts.expect = some exp -> d.fp = exp) ∧
        re = some nowE ∧
        nowE.fp = d.fp ∧
        nowE.selected = opts.n ∧
        (runAnswer init ra re reEsc opts).verifiedSel = some opts.n ∧
        nowE.ambiguous = false ∧
        nowE.hidden = false ∧
        nowE.truncated = false ∧
        findOption nowE.options opts.n = some opt ∧
        (opt.persist = true -> opts.persist = true)) ∧
    -- 3. Deny (opts.deny = true) can never press Enter (entered = false) and still works on unsafe dialogs
    (∀ d ra re nowEsc opts,
      opts.deny = true ->
      (opts.expect = none ∨ opts.expect = some d.fp) ->
      nowEsc.fp = d.fp ->
      runAnswer (some d) ra re (some nowEsc) opts = ⟨codeOk, [.escape], none, false, true⟩) ∧
    -- 4. Arrow navigation strictly converges to the requested option
    (∀ cur target, applyArrows cur (arrowKeys cur target) = target) := by
  refine ⟨?expect, ?enter, ?deny, arrow_navigation_converges⟩
  · intro d ra re reEsc opts exp hexp hne
    unfold runAnswer
    simp [hexp, hne]
  · intro init ra re reEsc opts hent
    cases init with
    | none => simp [runAnswer] at hent
    | some d =>
      unfold runAnswer at hent ⊢
      cases hexp : opts.expect with
      | none =>
        simp only [hexp] at hent ⊢
        obtain ⟨hd, ks, heq⟩ := afterExpect_entered_implies_finishEnter d ra re reEsc opts hent
        rw [heq] at hent ⊢
        obtain ⟨nowE, opt, hre, hfp, hsel, hvs, hamb, hhid, htr, hopt, hper⟩ := finishEnter_safe_clean d ks re opts hent
        refine ⟨hd, d, nowE, opt, rfl, (by intro _ hx; cases hx), hre, hfp, hsel, hvs, hamb, hhid, htr, hopt, hper⟩
      | some exp =>
        by_cases hne : d.fp = exp
        · simp only [hexp, hne, bne_self_eq_false, Bool.false_eq_true, ↓reduceIte] at hent ⊢
          obtain ⟨hd, ks, heq⟩ := afterExpect_entered_implies_finishEnter d ra re reEsc opts hent
          rw [heq] at hent ⊢
          obtain ⟨nowE, opt, hre, hfp, hsel, hvs, hamb, hhid, htr, hopt, hper⟩ := finishEnter_safe_clean d ks re opts hent
          refine ⟨hd, d, nowE, opt, rfl, (by intro _ hx; cases hx; exact hne), hre, hfp, hsel, hvs, hamb, hhid, htr, hopt, hper⟩
        · have hbne : (d.fp != exp) = true := by simp [bne, hne]
          simp [hexp, hbne] at hent
  · intro d ra re nowEsc opts hd hexp hfp
    have hnbne : (nowEsc.fp != d.fp) = false := by
      simp [bne, hfp]
    unfold runAnswer
    cases hexp with
    | inl hnone =>
      simp [hnone, runAnswer.runAnswerAfterExpect, hd, hnbne]
    | inr hsome =>
      simp [hsome, runAnswer.runAnswerAfterExpect, hd, hnbne]

/-! ## 3. Exit-code contract (disjointness between typed, draft refusal, and ambiguous delivery) -/

structure SubmitResult where
  typed     : Bool
  exitCode  : Nat
  ambiguous : Bool
  mayResend : Bool
  deriving Repr, DecidableEq

/-- Exact outcome table of Ops.Msg / Ops.submit. -/
def submitOutcome (refusedPre : Bool) (typed : Bool) (confirmed : Bool) (timedOut : Bool) : SubmitResult :=
  if refusedPre then
    ⟨false, codeDraft, false, true⟩
  else if !typed then
    ⟨false, codeGuard, false, true⟩
  else if timedOut then
    ⟨true, codeTimeout, true, false⟩
  else if confirmed then
    ⟨true, codeOk, false, false⟩
  else
    ⟨true, codeTimeout, true, false⟩

/-- Exit code contract: typed=true implies exitCode ≠ 4; exit 4 guarantees 0 typed bytes;
    exit 5 guarantees ambiguous delivery and forbids automatic resend. -/
theorem exit_code_contract_disjoint (refusedPre typed confirmed timedOut : Bool) :
    let r := submitOutcome refusedPre typed confirmed timedOut
    (r.typed = true -> r.exitCode ≠ codeDraft) ∧
    (r.exitCode = codeDraft -> r.typed = false) ∧
    (r.exitCode = codeTimeout -> r.ambiguous = true ∧ r.mayResend = false) := by
  cases refusedPre <;> cases typed <;> cases confirmed <;> cases timedOut <;>
    decide

/-! ## Master Theorem & Axiom Audit -/

theorem target_and_dialog_core_invariants :
    -- Target resolution: empty refusal, tier precedence + singleton uniqueness, ambiguity refusal, non-self
    ((∀ panes target, normTarget target = "" -> resolve panes target = .err codeUsage) ∧
     (∀ panes target p tier,
       resolve panes target = .ok p tier ->
       ∃ pre suf, [0, 1, 2, 3, 4, 5] = pre ++ tier :: suf ∧
         (∀ prev ∈ pre, filterTier prev (normTarget target) (hasFourChars target) panes = []) ∧
         filterTier tier (normTarget target) (hasFourChars target) panes = [p]) ∧
     (∀ hd tl t has4 panes a b rest,
       filterTier hd t has4 panes = a :: b :: rest ->
       resolveTiers (hd :: tl) t has4 panes = .err codeUsage) ∧
     (∀ panes sid target p tier, pick panes (some sid) target = .ok p tier -> p.id ≠ sid)) ∧
    -- Dialog answer safety contract
    ((∀ d ra re reEsc opts exp,
       opts.expect = some exp -> d.fp != exp ->
       runAnswer (some d) ra re reEsc opts = ⟨codeDialog, [], none, false, false⟩) ∧
     (∀ init ra re reEsc opts,
       (runAnswer init ra re reEsc opts).entered = true ->
       opts.deny = false ∧
       ∃ d nowE opt,
         init = some d ∧
         (∀ exp, opts.expect = some exp -> d.fp = exp) ∧
         re = some nowE ∧
         nowE.fp = d.fp ∧
         nowE.selected = opts.n ∧
         (runAnswer init ra re reEsc opts).verifiedSel = some opts.n ∧
         nowE.ambiguous = false ∧
         nowE.hidden = false ∧
         nowE.truncated = false ∧
         findOption nowE.options opts.n = some opt ∧
         (opt.persist = true -> opts.persist = true)) ∧
     (∀ d ra re nowEsc opts,
       opts.deny = true ->
       (opts.expect = none ∨ opts.expect = some d.fp) ->
       nowEsc.fp = d.fp ->
       runAnswer (some d) ra re (some nowEsc) opts = ⟨codeOk, [.escape], none, false, true⟩) ∧
     (∀ cur target, applyArrows cur (arrowKeys cur target) = target)) ∧
    -- Exit code disjointness contract
    (∀ refusedPre typed confirmed timedOut,
      let r := submitOutcome refusedPre typed confirmed timedOut
      (r.typed = true -> r.exitCode ≠ codeDraft) ∧
      (r.exitCode = codeDraft -> r.typed = false) ∧
      (r.exitCode = codeTimeout -> r.ambiguous = true ∧ r.mayResend = false)) := by
  exact ⟨resolve_unique_and_non_ambiguous,
         dialog_answer_safety_contract,
         exit_code_contract_disjoint⟩

#print axioms target_and_dialog_core_invariants

end Termctl.Formal
