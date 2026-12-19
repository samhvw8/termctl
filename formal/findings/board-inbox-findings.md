# Board, Path-Overlap, and Decision Inbox — Formal Verification Findings

## Scope

- Go sources audited:
  - `internal/harness/board.go` (`BoardStore`: `Post`, `Claim`, `Renew`, `Release`, `expireClaims`, `normalizeBoardPath`, `stripGlobSuffix`, `hasGlobMeta`, `globDirPrefix`, `PathsOverlap`, `PathsListOverlap`)
  - `internal/harness/inbox.go` (`InboxStore`: `Ask`, `Reply`, `Dismiss`, `UnifiedInbox`)
- Callers checked: `internal/cli/board.go`, `internal/cli/inbox.go`, `internal/harness/control.go`, `internal/tui/model.go`, `internal/web/api.go`.
- Note on `InboxStore.Expire`: `InboxStore` has no `Expire` method in Go. Only `BoardStore` implements TTL expiry (`expireClaims`). `BoardAndInboxProtocol.tla` still models `AskExpire` for protocol completeness, transitioning pending asks to `status = "dismissed"`, `answer = "expired"`, `by = "clock"`.

---

## Confirmed Bugs & Fixes

### Bug 1 — `PathsOverlap` partial-segment and backslash-escape soundness bugs

- **Root cause:** `internal/harness/board.go:254-308` (pre-fix)
  - `globBasePrefix` sliced up to the first `*`, `?`, or `[`, leaving partial path segments (`"a/x*b"` -> `"a/x"`, `"a/xy*"` -> `"a/xy"`). The segment-prefix check (`pa == pb || HasPrefix(pa, pb+"/") || HasPrefix(pb, pa+"/")`) then returned `false` even though concrete file `"a/xyb"` matches both patterns.
  - `hasGlobMeta` checked only `"*?["`, omitting Unix `filepath.Match` escape character `"\\"`, so `PathsOverlap("a/x\\y", "a/xy")` returned `false` even though `filepath.Match("a/x\\y", "a/xy") == true`.
- **BEFORE witnesses (Go):**
  - `PathsOverlap("a/x*b", "a/xy*") = false` (witness `"a/xyb"`, both `filepath.Match` return `true`)
  - `PathsOverlap("a/x?b", "a/xy*") = false` (witness `"a/xyb"`)
  - `PathsOverlap("a/f[oo]o", "a/fo*") = false` (witness `"a/foo"`)
  - `PathsOverlap("a/x*b/c", "a/xy*/c") = false` (witness `"a/xyb/c"`)
  - `PathsOverlap("a/foo*bar", "a/foobar*") = false` (witness `"a/foobar"`)
  - `PathsOverlap("a/x\\y", "a/xy") = false` (witness `"a/xy"`, caught by randomized property test)
  - `PathsOverlap("x*b", "xy*") = false` (witness `"xyb"`)
- **BEFORE counterexample (TLC 2.19, `exit=12`, 278 generated / 75 distinct states, depth 5):**
  - `Invariant PathMutualExclusion is violated.`
  - State 1: `b1 = absent`, `b2 = absent`
  - State 2: `Post("b1", "a/x*b")`
  - State 3: `Post("b2", "a/xy*")`
  - State 4: `Claim("b1", "w1")` -> `b1` claimed by `"w1"`
  - State 5: `Claim("b2", "w2")` -> `b2` claimed by `"w2"` simultaneously because `globBasePrefix` returned `"a/x"` vs `"a/xy"` (`false`)
- **Fix:** Replaced `globBasePrefix` with segment-aligned `globDirPrefix` (longest prefix of complete literal segments strictly before the first segment containing glob meta, returning `"*"` if the first segment contains glob meta or the joined prefix is empty for rooted globs like `"/*.go"`). Included `"\\"` in `hasGlobMeta`.
- **Preserved precision:** Disjoint cases remain `false` (`"a/foo/*.go"` vs `"a/bar/*.go"`, `"a/foo.go"` vs `"a/bar.go"`, `"a/foo/**"` vs `"a/foobar/x.go"`, `"a/**"` vs `"b/**"`, `"a/x/y/*.go"` vs `"a/x/z/*.go"`, `"a/b"` vs `"a/bc"`).

### Bug 2 — Empty-owner ownership bypass in `BoardStore.Renew` and `BoardStore.Release`

- **Root cause:** `internal/harness/board.go:549` (`Renew`) and `internal/harness/board.go:589` (`Release`) (pre-fix)
  - Guard `!force && owner != "" && it.Claim.Owner != owner` evaluated to `false` whenever `owner == ""`, allowing any unattributed non-force caller to renew or release another agent's active claim.
  - Neither method trimmed whitespace from `owner`.
- **BEFORE witnesses (Go):**
  - `Renew(id, "", 30m, false)` on claim owned by `"agent-1"` returned `err=<nil>`.
  - `Release(id, {Owner: "", Status: "open", Force: false})` on claim owned by `"agent-1"` returned `err=<nil>` and cleared `Claim` to `nil`.
- **BEFORE counterexample (TLC 2.19, `exit=12`, 40 generated / 32 distinct states, depth 4):**
  - `Invariant ClaimOwnershipIntegrity is violated.`
  - State 1: `b1 = absent`, `ownershipViolation = FALSE`
  - State 2: `Post("b1", "a/x*b")`
  - State 3: `Claim("b1", "w1")` -> `b1` claimed by `"w1"`
  - State 4: `Renew("b1", "", FALSE)` -> `ownershipViolation = TRUE`
- **Fix:** Trimmed `owner` with `strings.TrimSpace` in both `Renew` and `Release`, changed both guards to `!force && (owner == "" || it.Claim.Owner != owner)`, returning `term.CodeGuard` with an explicit `--owner <holder> or --force` message when `owner == ""`. Passed trimmed `owner` to `Journal.Record` in `Release`.
- **Caller check:** `internal/harness/control.go:487` and `internal/cli/inbox.go:102` pass `Force: true`. `internal/cli/board.go:247,273` pass `--owner` or caller `paneID` plus `--force`. No caller depended on empty-owner non-force mutation.

### Bug 3 — `InboxStore.Dismiss` overwrites already-resolved `AskItem`

- **Root cause:** `internal/harness/inbox.go:494-504` (pre-fix)
  - Unlike `InboxStore.Reply` (which refuses `it.Status != "pending" && !opts.Force` with `CodeGuard`), `InboxStore.Dismiss` had no status guard.
  - A stale surface (TUI, Web, or CLI) calling `Dismiss` after another surface called `Reply` silently flipped `Status` from `"answered"` to `"dismissed"` while preserving the operator's `Answer` (e.g. `Action: "Approve"`), leaving inconsistent state and overwriting `UpdatedAt`.
  - Calling `Dismiss` on an already-`"dismissed"` item silently succeeded, mutated `UpdatedAt`, and appended duplicate `inbox.dismiss` journal entries.
- **BEFORE witnesses (Go):**
  - `Dismiss(ask.ID, "tui")` after `Reply(..., Pick:"1", By:"web")` returned `err=<nil>`, mutating `status=dismissed` with `answer={Pick:1 Action:Approve By:web At:2010}` and `updatedAt=2020`.
- **BEFORE counterexample (TLC 2.19, `exit=12`, 265 generated / 74 distinct states, depth 4):**
  - `Invariant AskResolutionIntegrity is violated.`
  - State 1: `a1 = [status: "absent", answer: "none", by: ""]`
  - State 2: `AskCreate("a1")` -> `status: "pending"`
  - State 3: `AskReply("a1", "web")` -> `status: "answered", answer: "approve", by: "web"`
  - State 4: `AskDismiss("a1", "tui")` -> `status: "dismissed", answer: "approve", by: "web"`
- **Fix:** Added `if it.Status != "pending" { return term.Errf(term.CodeGuard, "inbox %s is already %s", id, it.Status) }` inside `InboxStore.Dismiss`, trimmed `by` with `strings.TrimSpace` before storing/logging, and unconditionally overwrote `it.Answer` with the dismissal record (instead of keeping a stale non-nil `Answer` on corrupt `pending` JSON).
- **Caller check:** `internal/tui/model.go:406` and `internal/web/api.go:337` both propagate errors returned from `DismissAsk`.

---

## AFTER Verification Metrics

### TLA+ Model Checking (`formal/tla/BoardAndInboxProtocol.tla`)

Constants: `BoardIds = {"b1", "b2"}`, `AskIds = {"a1"}`, `Owners = {"w1", "w2"}`, `Surfaces = {"web", "tui"}`, `MaxTTL = 2`, `MaxAttempts = 2`.
Modeled paths: `b1` uses `"a/x*b"` (`globDirPrefix = "a"`); `b2` uses either `"a/xy*"` (overlapping, `globDirPrefix = "a"`) or `"b/bar/*.go"` (disjoint, `globDirPrefix = "b/bar"`).

Note: During conformance testing, an initial draft used `"a/bar/*.go"` as the disjoint path for `b2`; Go's conservative `globDirPrefix` correctly refused claiming `"a/bar/*.go"` while `"a/x*b"` (`prefix = "a"`) was live, because `HasPrefix("a/bar", "a/")` is `true`. Updating the modeled disjoint path to `"b/bar/*.go"` aligned the modeled disjoint witness with Go's `globDirPrefix`.

| Tool | Exit | States generated | Distinct states | Depth | Liveness | Time |
|---|---:|---:|---:|---:|---|---:|
| `everystate 0.4.13` | `0` | `187,818` | `7,392` | `15` | PASS (`2` branches) | `00s` |
| Official `TLC 2.19` (`-workers auto -cleanup -coverage 1`) | `0` | `187,818` | `7,392` | `15` | PASS (`2` branches) | `01s` |

Invariants checked (0 violations): `TypeOK`, `PathMutualExclusion`, `ClaimOwnershipIntegrity`, `ClaimFieldConsistency`, `AttemptsMonotonic`, `AskResolutionIntegrity`.

Liveness property checked under `WF_vars(Expire(id))`: `ExpiredClaimEventuallyReclaimable` (`(status = "claimed" /\ ttlLeft = 0) ~> (status = "open")`).

TLC 2.19 action coverage (`new:total` invocations, zero dead actions):
- `Init`: `1:1`
- `Post`: `6:699`
- `Claim`: `157:2345`
- `Renew`: `0:23300`
- `Release`: `441:148444`
- `ClockTick`: `1170:4660`
- `Expire`: `0:2339`
- `AskCreate`: `782:1091`
- `AskReply`: `1892:2112`
- `AskDismiss`: `1951:2112`
- `AskExpire`: `992:1056`
- `Idle`: `0:160`

### Lean 4 Proofs (`formal/lean/BoardOverlapProofs.lean`)

Verified with `mise x http:lean@4.34.1 -- lean formal/lean/BoardOverlapProofs.lean` (`exit 0`, zero Lake/Mathlib deps, zero `sorry`, zero `native_decide`, zero custom axioms):
- `pathsOverlap_sound`: `∀ p1 p2 f, Matches p1 f → Matches p2 f → p1 ≠ [] → p2 ≠ [] → pathsOverlap p1 p2 = true`
- `pathsOverlap_symm`: `∀ p1 p2, pathsOverlap p1 p2 = pathsOverlap p2 p1`
- `pathsOverlap_refl`: `∀ p, p ≠ [] → pathsOverlap p p = true`
- `pathsListOverlap_sound`
- `witness_partial_segment_overlap` & `witness_sibling_dirs_disjoint`
- `board_mutual_exclusion_inductive`
- `release_or_expire_preserves_mutex`
- `empty_owner_nonforce_refused` & `foreign_owner_nonforce_refused`
- Master theorem: `board_overlap_core_invariants`
- `#print axioms board_overlap_core_invariants`: `[propext, Classical.choice, Quot.sound]`

### Go Regression & Conformance Tests

- `internal/harness/formal_board_regression_test.go`:
  - `TestPathsOverlapSoundnessWitnesses`: PASS
  - `TestPathsOverlapRandomizedSoundness` (4,000 randomized pattern pairs vs `filepath.Match`): PASS
  - `TestBoardEmptyOwnerBypassRefused`: PASS
  - `TestInboxDismissCannotOverwriteResolved` (including 20 concurrent `Reply` vs `Dismiss` race rounds): PASS
- `internal/harness/formal_board_conformance_test.go`:
  - `TestFormalBoardAndInboxConformance`: PASS (`0.04s`, 2 traces verified by `everystate conform`)
- Full suite (`TERMCTL_FORMAL_STRICT=1 go test -race ./internal/harness/... ./internal/cli/... ./internal/tui/...`): PASS (`internal/harness` `19.503s`, `internal/cli` `6.552s`, `internal/tui` `1.384s`)

## Known Model Abstractions / Intentional Gaps

- **`ownershipViolation` monitor:** In `BoardAndInboxProtocol.tla`, `~ownershipViolation` inside `ClaimOwnershipIntegrity` is a mutation-testing guard monitor (it fails only when the `Renew`/`Release` guard is weakened, as in pre-fix runs).
- **TLA+ path table:** `GlobDirPrefix` uses a 3-entry `CASE` table with `PrefixRel(a, b) == (a = b)` and 2 concrete witness files (`"a/xyb"`, `"b/bar/x.go"`). General `globDirPrefix` soundness over arbitrary patterns is proved in Lean (`BoardOverlapProofs.lean`), and string-level `filepath.Match` checks run in Go property tests.
- **`ExpiredClaimEventuallyReclaimable`:** Holds under `WF_vars(Expire(id))` because `Renew`/`Release` require `ttlLeft > 0`. In Go, `expireClaims` runs eagerly inside `Read`/`Update`, so `(claimed, ttlLeft = 0)` is never externally observable through `BoardStore` (the conformance test snapshots `b1Pre` before calling `bs.Get()`).
- **`BoardStore.Release` on non-claimed items:** Go (`board.go:600-613`) skips ownership and `Force` checks whenever `Status != "claimed" || Claim == nil` (allowing unflagged `open -> done` or reopening `done`/`failed` to `open`). TLA+ restricts non-claimed `Release` to `force = TRUE` on `verify`/`needs-human`/`open` (`attempts >= 1`) and treats `done`/`failed` as terminal.
- **`InboxStore.Reply` force override:** Go `Reply` (`inbox.go:445`) accepts `Force: true` to overwrite `answered`/`dismissed` items, and HTTP `/api/inbox/{id}/reply` (`internal/web/api.go:327`) exposes `req.Force`. TLA+ `AskReply` models non-force resolution only (`pending -> answered`).
- **`AskExpire`:** Aspirational action in `BoardAndInboxProtocol.tla`; Go `InboxStore` has no TTL or `Expire` method.
- **Unmodeled board dimensions:** TLA+ omits `sameProject` scoping (all items share one project), same-owner re-claim (TTL reset without incrementing `Attempts`), multi-path slices and empty `Paths`, and Go's unbounded `Attempts` (`MaxAttempts = 2` bounds TLC).
- **Lean trust boundaries:** `BoardOverlapProofs.lean` takes pre-parsed `GlobSeg` lists (Go's string parser / `hasGlobMeta` is verified by Go tests, not Lean), models `canMutateClaim` after `strings.TrimSpace`, and leaves rooted `"/*.go"` as `[""]` rather than Go's `"*"` fallback.
- **Coverage note:** TLC actions `Renew` (`0:23300`), `Expire` (`0:2339`), and `Idle` (`0:160`) are enabled (non-dead) and visit already-discovered states (`0` new distinct states).
