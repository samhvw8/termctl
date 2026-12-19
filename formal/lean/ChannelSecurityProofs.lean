/-
  Standalone Lean 4.34.1 security proofs for termctl's channel bridge,
  terminal sanitization, Teams SSRF guard, and web auth/CSRF guard.

  Zero external dependencies (no Lake, no Mathlib).
  Zero sorry, zero native_decide, zero custom axioms/unsafe/implemented_by.

  Go sources modeled:
    - internal/harness/inbox.go:589-637      (SanitizeTerminalText)
    - internal/harness/channel.go:424-434    (routePermits)
    - internal/harness/channel.go:813-859    (nackOutbound backoff & dead-lettering)
    - cmd/termctl-chan-teams/jwt.go:158-182  (validateServiceURL)
    - internal/web/server.go:214-309         (authEnabled, authenticate, sameOriginOK, guard)

  Scope boundaries (modeled explicitly as abstractions):
    - sanitizeTerminal covers ESC [ CSI, ESC ] OSC (BEL/ST), 2-byte ESC, C0, DEL,
      and C1 (0x80..0x9f); DCS/APC/PM/SOS payloads, C1-CSI trailing bytes, and
      Unicode BiDi controls (U+202A..202E, U+2066..2069) are outside scope.
    - nackStep models terminal-state guarding and retryAfter : Nat; ClaimSeq,
      ClaimedAt, and IEEE-754 float edge cases (NaN/Inf/negative) are enforced
      in Go (channel.go:844-848) and verified by Go regression tests.
    - validateServiceURL and webGuardOK operate on pre-parsed URL/request fields
      (net/url.Parse, net.ParseIP, arbitrary non-443 port numbers, HMAC cookie
      signing/verification, SameSite/Secure attrs, and header-absent CSRF are
      outside scope).
-/

namespace ChannelSecurityProofs

-- ============================================================================
-- 1. Terminal Sanitization (internal/harness/inbox.go:587-637)
--    Modeled over arbitrary unbounded List Nat (Unicode scalar code points).
-- ============================================================================

def isSafeRune (r : Nat) : Bool :=
  (r >= 0x20) && (r != 0x7f) && !(r >= 0x80 && r <= 0x9f)

theorem isSafeRune_iff (r : Nat) :
    isSafeRune r = true ↔ r ≥ 0x20 ∧ r ≠ 0x7f ∧ ¬(0x80 ≤ r ∧ r ≤ 0x9f) := by
  unfold isSafeRune
  simp only [Bool.and_eq_true, Bool.not_eq_true', Bool.and_eq_false_iff,
             decide_eq_true_eq, decide_eq_false_iff_not, bne_iff_ne]
  omega

theorem isSafeRune_space : isSafeRune 0x20 = true := by
  decide

theorem safe_excludes_dangerous (r : Nat) (h : isSafeRune r = true) :
    r ≠ 0x1b ∧ ¬(r < 0x20) ∧ r ≠ 0x7f ∧ ¬(0x80 ≤ r ∧ r ≤ 0x9f) ∧
    r ≠ 0x0a ∧ r ≠ 0x0d ∧ r ≠ 0x09 := by
  have hs := (isSafeRune_iff r).mp h
  omega

/-- Skip CSI sequence body: ESC [ ... final byte in 0x40..0x7e (inclusive). -/
def skipCSI : List Nat → List Nat
  | [] => []
  | r :: rest =>
      if r >= 0x40 && r <= 0x7e then rest
      else skipCSI rest

/-- Skip OSC sequence body: ESC ] ... BEL (0x07) or ST (ESC \). -/
def skipOSC : List Nat → List Nat
  | [] => []
  | [r] => if r == 0x07 then [] else []
  | r1 :: r2 :: rest =>
      if r1 == 0x07 then r2 :: rest
      else if r1 == 0x1b && r2 == 0x5c then rest
      else skipOSC (r2 :: rest)

theorem skipCSI_length_le (xs : List Nat) : (skipCSI xs).length ≤ xs.length := by
  induction xs with
  | nil => simp [skipCSI]
  | cons r rest ih =>
      unfold skipCSI
      split
      · simp
      · exact Nat.le_trans ih (Nat.le_succ _)

theorem skipOSC_length_le (xs : List Nat) : (skipOSC xs).length ≤ xs.length := by
  match xs with
  | [] => simp [skipOSC]
  | [r] =>
      unfold skipOSC
      split <;> simp
  | r1 :: r2 :: rest =>
      unfold skipOSC
      split
      · simp
      · split
        · simp; omega
        · have ih := skipOSC_length_le (r2 :: rest)
          simp only [List.length_cons] at ih ⊢
          omega
termination_by xs.length

/-- Exact rune-level model of harness.SanitizeTerminalText. -/
def sanitizeTerminal : List Nat → List Nat
  | [] => []
  | r :: [] =>
      if r == 0x1b then []
      else if r == 0x0a || r == 0x0d || r == 0x09 then [0x20]
      else if r < 0x20 || r == 0x7f || (r >= 0x80 && r <= 0x9f) then []
      else [r]
  | r :: next :: rest =>
      if r == 0x1b then
        if next == 0x5b then sanitizeTerminal (skipCSI rest)
        else if next == 0x5d then sanitizeTerminal (skipOSC rest)
        else sanitizeTerminal rest
      else if r == 0x0a || r == 0x0d || r == 0x09 then
        0x20 :: sanitizeTerminal (next :: rest)
      else if r < 0x20 || r == 0x7f || (r >= 0x80 && r <= 0x9f) then
        sanitizeTerminal (next :: rest)
      else
        r :: sanitizeTerminal (next :: rest)
termination_by xs => xs.length
decreasing_by
  · have h := skipCSI_length_le rest; simp; omega
  · have h := skipOSC_length_le rest; simp; omega
  · simp; omega
  · simp
  · simp
  · simp

/-- Safety: every emitted rune is safe (zero ESC, C0, DEL, C1, \n, \r, \t). -/
theorem sanitize_terminal_safe (xs : List Nat) :
    ∀ r ∈ sanitizeTerminal xs, isSafeRune r = true := by
  match xs with
  | [] =>
      simp [sanitizeTerminal]
  | [a] =>
      unfold sanitizeTerminal
      by_cases h1 : (a == 0x1b) = true
      · simp [h1]
      · by_cases h2 : (a == 0x0a || a == 0x0d || a == 0x09) = true
        · simp [h1, h2, isSafeRune_space]
        · by_cases h3 : (a < 0x20 || a == 0x7f || (a >= 0x80 && a <= 0x9f)) = true
          · simp [h1, h2, h3]
          · simp [h1, h2, h3]
            rw [isSafeRune_iff]
            simp only [Bool.not_eq_true, Bool.or_eq_false_iff, Bool.and_eq_false_iff,
                       decide_eq_false_iff_not, beq_eq_false_iff_ne] at h3
            omega
  | a :: b :: rest =>
      unfold sanitizeTerminal
      by_cases h1 : (a == 0x1b) = true
      · simp only [h1]
        by_cases hcsi : (b == 0x5b) = true
        · simp only [hcsi]
          exact sanitize_terminal_safe (skipCSI rest)
        · simp only [hcsi]
          by_cases hosc : (b == 0x5d) = true
          · simp only [hosc]
            exact sanitize_terminal_safe (skipOSC rest)
          · simp only [hosc]
            exact sanitize_terminal_safe rest
      · simp only [h1]
        by_cases h2 : (a == 0x0a || a == 0x0d || a == 0x09) = true
        · simp only [h2]
          intro r hr
          rcases List.mem_cons.mp hr with rfl | hmem
          · exact isSafeRune_space
          · exact sanitize_terminal_safe (b :: rest) r hmem
        · simp only [h2]
          by_cases h3 : (a < 0x20 || a == 0x7f || (a >= 0x80 && a <= 0x9f)) = true
          · simp only [h3]
            exact sanitize_terminal_safe (b :: rest)
          · simp only [h3]
            intro r hr
            rcases List.mem_cons.mp hr with rfl | hmem
            · rw [isSafeRune_iff]
              simp only [Bool.not_eq_true, Bool.or_eq_false_iff, Bool.and_eq_false_iff,
                         decide_eq_false_iff_not, beq_eq_false_iff_ne] at h3
              omega
            · exact sanitize_terminal_safe (b :: rest) r hmem
termination_by xs.length
decreasing_by
  · have h := skipCSI_length_le rest; simp; omega
  · have h := skipOSC_length_le rest; simp; omega
  · simp; omega
  · simp
  · simp
  · simp

/-- Preservation: inputs containing only safe runes pass through unchanged. -/
theorem sanitize_terminal_preserves_plain (xs : List Nat)
    (h : ∀ r ∈ xs, isSafeRune r = true) :
    sanitizeTerminal xs = xs := by
  match xs with
  | [] =>
      simp [sanitizeTerminal]
  | [a] =>
      have ha := (isSafeRune_iff a).mp (h a (by simp))
      unfold sanitizeTerminal
      have h1 : (a == 0x1b) = false := by simp; omega
      have h2 : (a == 0x0a || a == 0x0d || a == 0x09) = false := by simp; omega
      have h3 : (a < 0x20 || a == 0x7f || (a >= 0x80 && a <= 0x9f)) = false := by simp; omega
      simp [h1, h2, h3]
  | a :: b :: rest =>
      have ha := (isSafeRune_iff a).mp (h a (by simp))
      have htail : ∀ r ∈ (b :: rest), isSafeRune r = true :=
        fun r hr => h r (List.mem_cons_of_mem a hr)
      unfold sanitizeTerminal
      have h1 : (a == 0x1b) = false := by simp; omega
      have h2 : (a == 0x0a || a == 0x0d || a == 0x09) = false := by simp; omega
      have h3 : (a < 0x20 || a == 0x7f || (a >= 0x80 && a <= 0x9f)) = false := by simp; omega
      simp [h1, h2, h3, sanitize_terminal_preserves_plain (b :: rest) htail]
termination_by xs.length

/-- Idempotence: sanitizing an already-sanitized string is a no-op. -/
theorem sanitize_terminal_idempotent (xs : List Nat) :
    sanitizeTerminal (sanitizeTerminal xs) = sanitizeTerminal xs :=
  sanitize_terminal_preserves_plain (sanitizeTerminal xs) (sanitize_terminal_safe xs)

-- ============================================================================
-- 2. Inbound Route Allowlist (internal/harness/channel.go:421-432)
-- ============================================================================

structure ChannelRoute where
  allowAll     : Bool
  allowedUsers : List String
  allowedChats : List String
  deriving Repr

def stringSliceHas (items : List String) (want : String) : Bool :=
  if want == "" then false
  else items.contains want

def routePermits (r : ChannelRoute) (senderID chatID : String) : Bool :=
  if r.allowAll then true
  else if stringSliceHas r.allowedUsers senderID then true
  else if r.allowedUsers.isEmpty && stringSliceHas r.allowedChats chatID then true
  else false

theorem stringSliceHas_true_iff (items : List String) (want : String) :
    stringSliceHas items want = true ↔ want ≠ "" ∧ want ∈ items := by
  unfold stringSliceHas
  by_cases h : want == ""
  · simp [h]
    exact fun hne => absurd (beq_iff_eq.mp h) hne
  · simp only [h, Bool.false_eq_true, ↓reduceIte, List.contains_eq_mem, decide_eq_true_eq]
    constructor
    · intro hm
      refine ⟨?_, hm⟩
      intro heq
      exact h (beq_iff_eq.mpr heq)
    · exact And.right

/-- Exact fail-closed characterization of ChannelStore.routePermits. -/
theorem route_permits_fail_closed (r : ChannelRoute) (senderID chatID : String) :
    routePermits r senderID chatID = true ↔
      r.allowAll = true ∨
      (senderID ≠ "" ∧ senderID ∈ r.allowedUsers) ∨
      (r.allowedUsers = [] ∧ chatID ≠ "" ∧ chatID ∈ r.allowedChats) := by
  unfold routePermits
  cases ha : r.allowAll
  · cases hu : stringSliceHas r.allowedUsers senderID
    · have hu' : ¬(senderID ≠ "" ∧ senderID ∈ r.allowedUsers) :=
        fun hh => by rw [(stringSliceHas_true_iff r.allowedUsers senderID).mpr hh] at hu; cases hu
      have he : r.allowedUsers.isEmpty = true ↔ r.allowedUsers = [] := by
        cases r.allowedUsers <;> simp
      simp [hu', he, stringSliceHas_true_iff]
    · have hu' := (stringSliceHas_true_iff r.allowedUsers senderID).mp hu
      simp [hu']
  · simp

/-- Empty route (no allowAll, no allowedUsers, no allowedChats) always refuses. -/
theorem route_permits_empty_refuses (senderID chatID : String) :
    routePermits ⟨false, [], []⟩ senderID chatID = false := by
  have h := route_permits_fail_closed ⟨false, [], []⟩ senderID chatID
  cases hr : routePermits ⟨false, [], []⟩ senderID chatID
  · rfl
  · simp [hr] at h

/-- When allowedUsers is non-empty, allowedChats never widens access (user-priority). -/
theorem route_permits_user_priority (users chats : List String) (senderID chatID : String)
    (hnonempty : users ≠ [])
    (hnotuser : senderID ∉ users) :
    routePermits ⟨false, users, chats⟩ senderID chatID = false := by
  cases hr : routePermits ⟨false, users, chats⟩ senderID chatID
  · rfl
  · have hc := (route_permits_fail_closed ⟨false, users, chats⟩ senderID chatID).mp hr
    simp [hnotuser, hnonempty] at hc

-- ============================================================================
-- 3. NackOutbound Backoff & Dead-Letter Termination
--    (internal/harness/channel.go:748-785, with terminal-state guard)
-- ============================================================================

def nackExp (attempts : Nat) : Nat :=
  min (Nat.pow 2 (min attempts 8)) 300

def nackBackoff (attempts retryAfter : Nat) : Nat :=
  max retryAfter (nackExp attempts)

theorem nackExp_le_256 (attempts : Nat) : nackExp attempts ≤ 256 := by
  unfold nackExp
  have hle : min attempts 8 ≤ 8 := Nat.min_le_right attempts 8
  have hpow : Nat.pow 2 (min attempts 8) ≤ Nat.pow 2 8 := Nat.pow_le_pow_right (by omega) hle
  have : Nat.pow 2 8 = 256 := by decide
  omega

theorem nackExp_pos (attempts : Nat) : 1 ≤ nackExp attempts := by
  unfold nackExp
  have hpow : 1 ≤ Nat.pow 2 (min attempts 8) := Nat.one_le_pow _ _ (by omega)
  omega

theorem nackExp_ge_2_of_pos (attempts : Nat) (h : 1 ≤ attempts) :
    2 ≤ nackExp attempts := by
  unfold nackExp
  have hm : 1 ≤ min attempts 8 := by omega
  have hpow : Nat.pow 2 1 ≤ Nat.pow 2 (min attempts 8) := Nat.pow_le_pow_right (by omega) hm
  have : Nat.pow 2 1 = 2 := by decide
  omega

theorem nackBackoff_pos (attempts retryAfter : Nat) :
    1 ≤ nackBackoff attempts retryAfter := by
  unfold nackBackoff
  have h := nackExp_pos attempts
  omega

theorem nackBackoff_ge_2_of_pos (attempts retryAfter : Nat) (h : 1 ≤ attempts) :
    2 ≤ nackBackoff attempts retryAfter := by
  unfold nackBackoff
  have he := nackExp_ge_2_of_pos attempts h
  omega

theorem nackBackoff_capped (attempts retryAfter : Nat) :
    nackBackoff attempts retryAfter ≤ max retryAfter 300 := by
  unfold nackBackoff
  have he := nackExp_le_256 attempts
  omega

inductive OutboxStatus where
  | pending
  | sent
  | dead
  deriving DecidableEq, Repr

structure OutboxState where
  status      : OutboxStatus
  attempts    : Nat
  maxAttempts : Nat
  deriving Repr

/-- Guarded NackOutbound step: refuses terminal states ("sent", "dead"). -/
def nackStep (st : OutboxState) : OutboxState :=
  match st.status with
  | .pending =>
      let effMax := if st.maxAttempts == 0 then 8 else st.maxAttempts
      let nextAtt := st.attempts + 1
      if nextAtt >= effMax then { st with status := .dead, attempts := nextAtt }
      else { st with status := .pending, attempts := nextAtt }
  | .sent => st
  | .dead => st

def nackIter : Nat → OutboxState → OutboxState
  | 0, st => st
  | n + 1, st => nackIter n (nackStep st)

theorem nackStep_dead_fixed (st : OutboxState) (hd : st.status = .dead) :
    nackStep st = st := by
  simp [nackStep, hd]

theorem nackStep_sent_fixed (st : OutboxState) (hs : st.status = .sent) :
    nackStep st = st := by
  simp [nackStep, hs]

theorem nackIter_pending_exact (k att maxAtt : Nat) (hmax : 0 < maxAtt)
    (hlt : att + k < maxAtt) :
    nackIter k ⟨.pending, att, maxAtt⟩ = ⟨.pending, att + k, maxAtt⟩ := by
  induction k generalizing att with
  | zero => simp [nackIter]
  | succ k ih =>
      have hne : (maxAtt == 0) = false := by simp; omega
      have hng : ¬(att + 1 ≥ maxAtt) := by omega
      simp [nackIter, nackStep, hne, hng]
      have := ih (att + 1) (by omega)
      rw [this]
      congr 1; omega

/-- Master backoff + termination theorem for NackOutbound. -/
theorem backoff_bounded_and_terminating (maxAtt : Nat) (hmax : 0 < maxAtt) :
    (∀ a ra : Nat, 1 ≤ nackBackoff a ra ∧ nackBackoff a ra ≤ max ra 300) ∧
    (∀ a ra : Nat, 1 ≤ a → 2 ≤ nackBackoff a ra) ∧
    (∀ k < maxAtt, (nackIter k ⟨.pending, 0, maxAtt⟩).status = .pending ∧
                   (nackIter k ⟨.pending, 0, maxAtt⟩).attempts = k) ∧
    (nackIter maxAtt ⟨.pending, 0, maxAtt⟩).status = .dead ∧
    (nackIter maxAtt ⟨.pending, 0, maxAtt⟩).attempts = maxAtt ∧
    (∀ extra : Nat, nackIter extra (nackIter maxAtt ⟨.pending, 0, maxAtt⟩) =
                    nackIter maxAtt ⟨.pending, 0, maxAtt⟩) := by
  have hpend : ∀ k < maxAtt,
      nackIter k ⟨.pending, 0, maxAtt⟩ = ⟨.pending, k, maxAtt⟩ := by
    intro k hk
    have := nackIter_pending_exact k 0 maxAtt hmax (by omega)
    simpa using this
  have hdead : nackIter maxAtt ⟨.pending, 0, maxAtt⟩ = ⟨.dead, maxAtt, maxAtt⟩ := by
    cases maxAtt with
    | zero => omega
    | succ m =>
        have hstep1 : nackIter (m + 1) ⟨.pending, 0, m + 1⟩ =
            nackStep (nackIter m ⟨.pending, 0, m + 1⟩) := by
          clear hpend
          suffices ∀ n (st : OutboxState), nackIter (n + 1) st = nackStep (nackIter n st) by
            exact this m ⟨.pending, 0, m + 1⟩
          intro n
          induction n with
          | zero => intro st; rfl
          | succ n ihn =>
              intro st
              show nackIter (n + 1) (nackStep st) = nackStep (nackIter n (nackStep st))
              exact ihn (nackStep st)
        rw [hstep1, hpend m (by omega)]
        simp [nackStep]
  refine ⟨?_, ?_, ?_, ?_, ?_, ?_⟩
  · intro a ra; exact ⟨nackBackoff_pos a ra, nackBackoff_capped a ra⟩
  · intro a ra ha; exact nackBackoff_ge_2_of_pos a ra ha
  · intro k hk; rw [hpend k hk]; exact ⟨rfl, rfl⟩
  · rw [hdead]
  · rw [hdead]
  · intro extra
    rw [hdead]
    induction extra with
    | zero => rfl
    | succ e ihe =>
        simp only [nackIter]
        have hf : nackStep ⟨.dead, maxAtt, maxAtt⟩ = ⟨.dead, maxAtt, maxAtt⟩ :=
          nackStep_dead_fixed _ rfl
        rw [hf, ihe]

-- ============================================================================
-- 4. MS Teams Service URL SSRF Guard (cmd/termctl-chan-teams/jwt.go:158-182)
-- ============================================================================

structure ParsedURL where
  scheme      : String   -- lowercased scheme from net/url.Parse
  hasUserInfo : Bool     -- u.User != nil
  hostLower   : String   -- strings.ToLower(u.Hostname())
  isRawIP     : Bool     -- net.ParseIP(host) != nil
  deriving Repr

/-- Strict subdomain suffix match (models len(host) > len(suf) && strings.HasSuffix(host, suf)). -/
def listEndsWithStrict (s suf : List Char) : Bool :=
  (s.length > suf.length) && (s.reverse.take suf.length == suf.reverse)

def isTrustedTeamsHost (hostLower : String) : Bool :=
  let cs := hostLower.toList
  listEndsWithStrict cs ".botframework.com".toList ||
  listEndsWithStrict cs ".trafficmanager.net".toList ||
  listEndsWithStrict cs ".teams.microsoft.com".toList

/-- Exact model of validateServiceURL (jwt.go:158-182).
    Note: ParsedURL omits port, so non-443 ports on matching subdomains remain allowed. -/
def validateServiceURL (u : ParsedURL) (allowInsecure : Bool) : Bool :=
  if allowInsecure then
    u.scheme == "http" || u.scheme == "https"
  else
    if u.scheme != "https" || u.hasUserInfo then false
    else if u.isRawIP then false
    else isTrustedTeamsHost u.hostLower

/-- When allowInsecure = false, accepted URLs must be https, no userinfo,
    not a raw IP, and strictly a non-empty dot-subdomain of an allowlisted Microsoft domain. -/
theorem teams_service_url_ssrf_safe (u : ParsedURL)
    (h : validateServiceURL u false = true) :
    u.scheme = "https" ∧
    u.hasUserInfo = false ∧
    u.isRawIP = false ∧
    isTrustedTeamsHost u.hostLower = true := by
  unfold validateServiceURL at h
  simp only [Bool.false_eq_true, ↓reduceIte] at h
  by_cases h1 : (u.scheme != "https" || u.hasUserInfo) = true
  · simp [h1] at h
  · simp only [h1] at h
    by_cases h2 : u.isRawIP = true
    · simp [h2] at h
    · simp only [h2] at h
      simp only [Bool.not_eq_true, Bool.or_eq_false_iff, bne_eq_false_iff_eq] at h1
      have h2f : u.isRawIP = false := by cases hb : u.isRawIP <;> simp_all
      exact ⟨h1.1, h1.2, h2f, h⟩

theorem teams_rejects_evil_lookalike :
    validateServiceURL ⟨"https", false, "evil-botframework.com", false⟩ false = false := by
  decide

theorem teams_rejects_http :
    validateServiceURL ⟨"http", false, "smba.trafficmanager.net", false⟩ false = false := by
  decide

theorem teams_rejects_userinfo :
    validateServiceURL ⟨"https", true, "smba.trafficmanager.net", false⟩ false = false := by
  decide

theorem teams_rejects_raw_ip :
    validateServiceURL ⟨"https", false, "127.0.0.1", true⟩ false = false := by
  decide

theorem teams_accepts_valid_subdomain :
    validateServiceURL ⟨"https", false, "smba.trafficmanager.net", false⟩ false = true := by
  decide

theorem teams_rejects_bare_dot_suffix :
    validateServiceURL ⟨"https", false, ".botframework.com", false⟩ false = false := by
  decide

-- ============================================================================
-- 5. Web Auth & Same-Origin Guard (internal/web/server.go:216-306)
-- ============================================================================

structure WebConfig where
  tokenRaw           : String
  tokenTrimmed       : String
  proxyHeaderTrimmed : String
  deriving Repr

structure WebRequest where
  isSafeMethod      : Bool   -- GET or HEAD
  hasBearerPrefix   : Bool
  bearerMatchesRaw  : Bool   -- constant-time match against cfg.Token
  bearerMatchesTrim : Bool   -- constant-time match against TrimSpace(cfg.Token)
  cookieValid       : Bool   -- HMAC-verified unexpired session cookie
  proxyUserPresent  : Bool   -- TrimSpace(Header.Get(TrustProxyHeader)) != ""
  secFetchSite      : String -- lowercased trimmed Sec-Fetch-Site
  originPresent     : Bool
  originValid       : Bool   -- http/https, no userinfo, EqualFold(host, r.Host)
  refererPresent    : Bool
  refererValid      : Bool   -- http/https, no userinfo, EqualFold(host, r.Host)
  deriving Repr

def webAuthEnabled (cfg : WebConfig) : Bool :=
  cfg.tokenTrimmed != "" || cfg.proxyHeaderTrimmed != ""

def webAuthenticate (cfg : WebConfig) (req : WebRequest) : Bool :=
  if !webAuthEnabled cfg then true
  else if cfg.proxyHeaderTrimmed != "" && req.proxyUserPresent then true
  else if cfg.tokenTrimmed != "" &&
          ((req.hasBearerPrefix && req.bearerMatchesTrim) || req.cookieValid) then true
  else false

def webSameOriginOK (cfg : WebConfig) (req : WebRequest) : Bool :=
  if req.isSafeMethod then true
  else if cfg.tokenRaw != "" && req.hasBearerPrefix then
    req.bearerMatchesRaw
  else
    let sfsOK :=
      req.secFetchSite == "" ||
      req.secFetchSite == "same-origin" ||
      req.secFetchSite == "none"
    if !sfsOK then false
    else if req.originPresent then req.originValid
    else if req.refererPresent then req.refererValid
    else true

def webGuardOK (cfg : WebConfig) (req : WebRequest) : Bool :=
  webSameOriginOK cfg req && webAuthenticate cfg req

/-- Master fail-closed properties of Server.sameOriginOK + Server.authenticate + Server.guard. -/
theorem web_guard_fail_closed (cfg : WebConfig) (req : WebRequest) :
    (webGuardOK cfg req = true →
      webSameOriginOK cfg req = true ∧ webAuthenticate cfg req = true) ∧
    (webAuthEnabled cfg = true →
      !(cfg.proxyHeaderTrimmed != "" && req.proxyUserPresent) = true →
      !(req.hasBearerPrefix && req.bearerMatchesTrim) = true →
      req.cookieValid = false →
      webGuardOK cfg req = false) ∧
    (req.isSafeMethod = false →
      cfg.tokenRaw ≠ "" →
      req.hasBearerPrefix = true →
      req.bearerMatchesRaw = false →
      webGuardOK cfg req = false) ∧
    (req.isSafeMethod = false →
      !(cfg.tokenRaw != "" && req.hasBearerPrefix) = true →
      req.secFetchSite ≠ "" →
      req.secFetchSite ≠ "same-origin" →
      req.secFetchSite ≠ "none" →
      webGuardOK cfg req = false) ∧
    (req.isSafeMethod = false →
      !(cfg.tokenRaw != "" && req.hasBearerPrefix) = true →
      req.originPresent = true →
      req.originValid = false →
      webGuardOK cfg req = false) ∧
    (req.isSafeMethod = false →
      !(cfg.tokenRaw != "" && req.hasBearerPrefix) = true →
      req.originPresent = false →
      req.refererPresent = true →
      req.refererValid = false →
      webGuardOK cfg req = false) := by
  refine ⟨?_, ?_, ?_, ?_, ?_, ?_⟩
  · intro h
    unfold webGuardOK at h
    exact Bool.and_eq_true _ _ |>.mp h
  · intro ha hp hb hc
    have hauth : webAuthenticate cfg req = false := by
      unfold webAuthenticate
      have hp' : (cfg.proxyHeaderTrimmed != "" && req.proxyUserPresent) = false := by
        cases h0 : (cfg.proxyHeaderTrimmed != "" && req.proxyUserPresent) <;> simp_all
      have hb' : (req.hasBearerPrefix && req.bearerMatchesTrim) = false := by
        cases h0 : (req.hasBearerPrefix && req.bearerMatchesTrim) <;> simp_all
      simp [ha, hp', hb', hc]
    unfold webGuardOK
    rw [hauth]; simp
  · intro hm ht hb hbm
    have hso : webSameOriginOK cfg req = false := by
      unfold webSameOriginOK
      have htn : (cfg.tokenRaw != "") = true := by simp [ht]
      simp [hm, htn, hb, hbm]
    unfold webGuardOK
    rw [hso]; rfl
  · intro hm hnb h1 h2 h3
    have hso : webSameOriginOK cfg req = false := by
      unfold webSameOriginOK
      have hnb' : (cfg.tokenRaw != "" && req.hasBearerPrefix) = false := by
        cases hb : (cfg.tokenRaw != "" && req.hasBearerPrefix) <;> simp_all
      simp [hm, hnb', h1, h2, h3]
    unfold webGuardOK
    rw [hso]; rfl
  · intro hm hnb ho hov
    have hso : webSameOriginOK cfg req = false := by
      unfold webSameOriginOK
      have hnb' : (cfg.tokenRaw != "" && req.hasBearerPrefix) = false := by
        cases hb : (cfg.tokenRaw != "" && req.hasBearerPrefix) <;> simp_all
      simp [hm, hnb', ho, hov]
    unfold webGuardOK
    rw [hso]; rfl
  · intro hm hnb ho hr hrv
    have hso : webSameOriginOK cfg req = false := by
      unfold webSameOriginOK
      have hnb' : (cfg.tokenRaw != "" && req.hasBearerPrefix) = false := by
        cases hb : (cfg.tokenRaw != "" && req.hasBearerPrefix) <;> simp_all
      simp [hm, hnb', ho, hr, hrv]
    unfold webGuardOK
    rw [hso]; rfl

-- ============================================================================
-- 6. Master Conjunction Theorem
-- ============================================================================

theorem channel_security_core_invariants :
    (∀ xs : List Nat, ∀ r ∈ sanitizeTerminal xs, isSafeRune r = true) ∧
    (∀ xs : List Nat, sanitizeTerminal (sanitizeTerminal xs) = sanitizeTerminal xs) ∧
    (∀ xs : List Nat, (∀ r ∈ xs, isSafeRune r = true) → sanitizeTerminal xs = xs) ∧
    (∀ r sender chat,
      routePermits r sender chat = true ↔
        r.allowAll = true ∨
        (sender ≠ "" ∧ sender ∈ r.allowedUsers) ∨
        (r.allowedUsers = [] ∧ chat ≠ "" ∧ chat ∈ r.allowedChats)) ∧
    (∀ maxAtt, 0 < maxAtt →
      (∀ a ra : Nat, 1 ≤ nackBackoff a ra ∧ nackBackoff a ra ≤ max ra 300) ∧
      (∀ a ra : Nat, 1 ≤ a → 2 ≤ nackBackoff a ra) ∧
      (∀ k < maxAtt, (nackIter k ⟨.pending, 0, maxAtt⟩).status = .pending ∧
                     (nackIter k ⟨.pending, 0, maxAtt⟩).attempts = k) ∧
      (nackIter maxAtt ⟨.pending, 0, maxAtt⟩).status = .dead ∧
      (nackIter maxAtt ⟨.pending, 0, maxAtt⟩).attempts = maxAtt ∧
      (∀ extra : Nat, nackIter extra (nackIter maxAtt ⟨.pending, 0, maxAtt⟩) =
                      nackIter maxAtt ⟨.pending, 0, maxAtt⟩)) ∧
    (∀ u, validateServiceURL u false = true →
      u.scheme = "https" ∧
      u.hasUserInfo = false ∧
      u.isRawIP = false ∧
      isTrustedTeamsHost u.hostLower = true) ∧
    (validateServiceURL ⟨"https", false, "evil-botframework.com", false⟩ false = false) ∧
    (validateServiceURL ⟨"https", false, ".botframework.com", false⟩ false = false) ∧
    (validateServiceURL ⟨"http", false, "smba.trafficmanager.net", false⟩ false = false) ∧
    (∀ cfg req,
      (webGuardOK cfg req = true →
        webSameOriginOK cfg req = true ∧ webAuthenticate cfg req = true) ∧
      (webAuthEnabled cfg = true →
        !(cfg.proxyHeaderTrimmed != "" && req.proxyUserPresent) = true →
        !(req.hasBearerPrefix && req.bearerMatchesTrim) = true →
        req.cookieValid = false →
        webGuardOK cfg req = false) ∧
      (req.isSafeMethod = false →
        cfg.tokenRaw ≠ "" →
        req.hasBearerPrefix = true →
        req.bearerMatchesRaw = false →
        webGuardOK cfg req = false) ∧
      (req.isSafeMethod = false →
        !(cfg.tokenRaw != "" && req.hasBearerPrefix) = true →
        req.secFetchSite ≠ "" →
        req.secFetchSite ≠ "same-origin" →
        req.secFetchSite ≠ "none" →
        webGuardOK cfg req = false) ∧
      (req.isSafeMethod = false →
        !(cfg.tokenRaw != "" && req.hasBearerPrefix) = true →
        req.originPresent = true →
        req.originValid = false →
        webGuardOK cfg req = false) ∧
      (req.isSafeMethod = false →
        !(cfg.tokenRaw != "" && req.hasBearerPrefix) = true →
        req.originPresent = false →
        req.refererPresent = true →
        req.refererValid = false →
        webGuardOK cfg req = false)) :=
  ⟨sanitize_terminal_safe,
   sanitize_terminal_idempotent,
   sanitize_terminal_preserves_plain,
   route_permits_fail_closed,
   backoff_bounded_and_terminating,
   teams_service_url_ssrf_safe,
   teams_rejects_evil_lookalike,
   teams_rejects_bare_dot_suffix,
   teams_rejects_http,
   web_guard_fail_closed⟩

#print axioms channel_security_core_invariants

end ChannelSecurityProofs
