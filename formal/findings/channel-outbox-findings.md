# Channel Outbox & Security Boundary Formal Verification Findings

Scope: `internal/harness/channel.go`, `internal/channel/supervisor.go`, `internal/web/channels.go`, `cmd/termctl-chan-teams/jwt.go:158-182` (`validateServiceURL`), plus read-only formal proofs over `internal/harness/inbox.go:589-637` (`SanitizeTerminalText`) and `internal/web/server.go:214-309` (`authEnabled`, `authenticate`, `sameOriginOK`, `guard`).

Tools used:
- `everystate 0.4.13` (model check + `conform` runtime trace verification)
- Official `TLC 2.19` (`tla2tools.jar`, rev `5a47802`, with `-coverage 1` and temporal liveness)
- `Lean 4.34.1` (standalone, zero Lake/Mathlib deps, zero `sorry`/`native_decide`/custom axioms)
- `go test -race -count=1` with `TERMCTL_FORMAL_STRICT=1`

---

## Summary of Bugs Found & Fixed

| # | Severity | Location | Finding | Status |
|---|---|---|---|---|
| 1 | High | `internal/harness/channel.go:748-859` | Zombie `AckOutbound`/`NackOutbound` race: neither checked `it.Status` or a monotonic lease-fencing token. A stale worker could flip `"sent"` → `"dead"`, resurrect `"dead"` → `"sent"`, push `Attempts` past `MaxAttempts`, or wipe another live worker's active claim. | Fixed (`ClaimSeq` + terminal-state guards + `*Fenced` APIs) |
| 2 | High | `internal/channel/supervisor.go:23-69,280-360` | Initial fix-round `pluginProc.inFlight` used `map[string]uint64`, which overwrote `seq=1` with `seq=2` on same-bridge reclaim after lease expiry, letting attempt 1's delayed reply pop `seq=2`. | Fixed (FIFO `map[string][]uint64`, `ClaimNextOutboundExcluding`, and `dispatchItem` duplicate-dispatch refusal) |
| 3 | High | `internal/web/channels.go:139-185` | Initial fix-round HTTP `/ack` and `/nack` silently fell back to unfenced `AckOutbound`/`NackOutbound` when `claim_seq` was omitted or `0`, allowing live-claim hijacks over HTTP. | Fixed (`claim_seq > 0` required; missing/zero returns `CodeGuard` / HTTP `409 Conflict`) |
| 4 | Medium | `internal/harness/channel.go:223-227` | `ChannelStore.Update` called `pruneChannels(d, now)` **after** `fn(d, now)` instead of before. An inbound event arriving strictly after `seenEventTTL` (24h) hit the expired `d.SeenEvents` entry, was wrongly dropped as `dedup=true`, and only pruned afterward. Caught by `everystate conform`. | Fixed (moved `pruneChannels(d, now)` before `fn(d, now)`) |
| 5 | Medium | `internal/harness/channel.go:679-721` | `ClaimNextOutbound` evaluated `now-it.ClaimedAt <= leaseSec` using the *caller's* `leaseSec` instead of persisting claim-time lease duration, letting a poller with a shorter `leaseSec` steal a live claim early. | Fixed (persisted `LeaseUntil` on `OutboxItem`, cleared on ack/nack/replay; legacy fallback when `LeaseUntil == 0`) |
| 6 | Medium | `internal/harness/channel.go:838-849` | `retryAfterSec = NaN` bypassed `delay < exp` leaving `NextAt = NaN` (making `it.NextAt > now` false so the item became immediately reclaimable with 0 backoff); `+Inf` permanently wedged `NextAt`. | Fixed (`math.IsNaN(delay) \|\| delay < exp` clamps to `exp`; `+Inf` clamps to `300`) |
| 7 | Low | `cmd/termctl-chan-teams/jwt.go:177` | `strings.HasSuffix(host, suf)` without `len(host) > len(suf)` accepted bare `.botframework.com` (empty subdomain label; unresolvable in DNS). | Fixed (`len(host) > len(suf) && strings.HasSuffix(host, suf)`) |

---

## Bug 1: Zombie `AckOutbound` / `NackOutbound` Race

### Root Cause
Before the fix, `internal/harness/channel.go` had no `ClaimSeq` fencing token on `OutboxItem` and no status guard in either `AckOutbound` or `NackOutbound`:
- `AckOutbound(id)` unconditionally set `it.Status = "sent"`, cleared `ClaimedAt`/`ClaimPid`/`LastError`, and emitted a duplicate `channel.sent` journal event even when `it.Status == "dead"` or another live worker held the claim.
- `NackOutbound(id, errMsg, retryAfterSec)` unconditionally incremented `it.Attempts`, cleared `ClaimedAt`/`ClaimPid`, overwrote `it.LastError`, and flipped `it.Status = "dead"` when `it.Attempts >= maxAtt`, even when `it.Status == "sent"`, `it.Status == "dead"`, or another live worker held the claim.

### BEFORE Counterexamples (Ephemeral Pre-Fix Unguarded Model)
Reproduced against an ephemeral pre-fix unguarded model (`ChannelOutboxBuggy.tla`, not committed under `formal/tla/`) matching the original `AckOutbound`/`NackOutbound` with `Workers = {"w1","w2"}`, `Items = {"o1"}`, `MaxAttempts = 2`, `LeaseDur = 1`, `MaxTime = 4`, `MaxSeq = 4`. Both `TLC 2.19` and `everystate 0.4.13` exited with status `12` and violated all three outbox safety invariants:

#### 1a. `FencedClaimIntegrity` violated in 6 states (TLC 2.19: 471 generated / 261 distinct, depth 9; everystate: 147 generated / 85 distinct, depth 6)
```text
State 1: Init (status[o1]="none", claimOwner[o1]="none", claimSeq[o1]=0, tokens={})
State 2: Enqueue("o1") -> status="pending", nextAt=0
State 3: ClaimNext("w1","o1") -> claimOwner="w1", claimSeq=1, liveOwner="w1", liveSeq=1, tokens={(w1,o1,1)}
State 4: WorkerCrash("w1") -> workerAlive[w1]=FALSE, liveOwner="none", liveSeq=0
State 5: ClaimNext("w2","o1") -> claimOwner="w2", claimSeq=2, liveOwner="w2", liveSeq=2, tokens={(w1,o1,1),(w2,o1,2)}
State 6: AckUnguarded(w1,o1,1) -> status="sent", everSent={"o1"}, claimOwner="none", claimedAt=-1
         WHILE liveOwner="w2", liveSeq=2, claimSeq=2!  <-- VIOLATES FencedClaimIntegrity
```

#### 1b. `TerminalMonotonicity` violated in 10 states (everystate: 2,559 generated / 995 distinct, depth 10)
```text
State 1..5: Enqueue -> ClaimNext(w1,1) -> WorkerCrash(w1) -> ClaimNext(w2,2)
State 6: NackUnguarded(w1,o1,1) -> attempts=1, nextAt=1, claimOwner="none" (wiped w2's claim!)
State 7: AdvanceTime -> now=1
State 8: ClaimNext("w2","o1") -> claimSeq=3, tokens={(w2,o1,2),(w2,o1,3)}
State 9: AckUnguarded(w2,o1,3) -> status="sent", everSent={"o1"}
State 10: NackUnguarded(w2,o1,2) -> status="dead", everDead={"o1"}, attempts=2
          <-- VIOLATES TerminalMonotonicity ("sent" flipped to "dead")
```

#### 1c. `AttemptsBounded` violated in 10 states (everystate: 2,565 generated / 997 distinct, depth 10)
```text
State 1..8: same as above (attempts=1, claimSeq=3, tokens={(w2,o1,2),(w2,o1,3)})
State 9: NackUnguarded(w2,o1,2) -> status="dead", everDead={"o1"}, attempts=2 (= MaxAttempts)
State 10: NackUnguarded(w2,o1,3) -> status="dead", attempts=3 (> MaxAttempts!)
          <-- VIOLATES AttemptsBounded
```

### Surgical Fixes (Bugs 1–7)
1. **`internal/harness/channel.go`**:
   - Added monotonic `ClaimSeq uint64` (`json:"claim_seq,omitempty"`) and `LeaseUntil float64` (`json:"lease_until,omitempty"`) on `OutboxItem`.
   - `ClaimNextOutboundExcluding` skips IDs in `exclude`, persists `LeaseUntil = now + leaseSec` (with legacy `it.ClaimedAt + leaseSec` fallback when `LeaseUntil == 0`), clamps invalid `leaseSec` (`<= 0`, `NaN`, `Inf`) to `120`, and increments `it.ClaimSeq++`. `ClaimNextOutbound` delegates with `exclude = nil`.
   - `ReplayOutbound` resets `status/attempts/claim_pid/claimed_at/lease_until` while preserving `it.ClaimSeq` monotonically so pre-replay zombie tokens remain stale.
   - `AckOutbound(id)` (backward-compatible Go API) is an idempotent no-op when already `"sent"` (without journaling a duplicate `channel.sent`) and returns `CodeGuard` when `"dead"`.
   - `NackOutbound(id, errMsg, retryAfterSec)` (backward-compatible Go API) refuses `"sent"` and `"dead"` with `CodeGuard`.
   - Added `AckOutboundFenced(id, claimSeq)` and `NackOutboundFenced(id, claimSeq, errMsg, retryAfterSec)`: require `claimSeq > 0`, `it.ClaimSeq == claimSeq`, and `it.ClaimedAt != 0` on `"pending"` items (allowing idempotent retry of the winning `claimSeq` on `"sent"`). Any stale/missing token returns `CodeGuard` without mutating durable state.
   - `nackOutbound` (`channel.go:844-848`): clamps `NaN` and negative `retryAfterSec` (including `-Inf`) to `exp`, and clamps `+Inf` to `300`.
   - `ChannelStore.Update` (`channel.go:224`): calls `pruneChannels(d, now)` before `fn(d, now)`.
2. **`internal/channel/supervisor.go`**:
   - Tracks `inFlight map[string][]uint64` (FIFO queue per `outbox_id`) on each `pluginProc`.
   - `dispatchReadyOutbound` calls `ClaimNextOutboundExcluding` with `p.inFlightIDs()`, and `dispatchItem` refuses duplicate in-flight dispatch for the same `outbox_id` on the same `proc` until settled.
   - `ack`/`nack` frames pop the oldest queued `claimSeq` (`popInFlight`) and route through `AckOutboundFenced`/`NackOutboundFenced`. Send failures pop the just-pushed tail entry (`removeLastInFlight`) and call `NackOutboundFenced`.
   - Unsolicited `ack`/`nack` frames with no in-flight entry pop `0` and are rejected with `CodeGuard`.
   - Verified by `TestBridgeInFlightFIFOAndDuplicateDispatchRefusal` in `internal/channel/bridge_test.go`.
   - *(Note: `proc.ready` is set on `"ready"` frame but is not currently gated before `ClaimNextOutboundExcluding`; left unchanged as pre-existing behavior.)*
3. **`internal/web/channels.go`**:
   - `handleChannelOutboxAck` and `handleChannelOutboxNack` require `claim_seq > 0` and return `term.CodeGuard` (`409 Conflict`) when missing or zero.
   - Updated `internal/web/channels_test.go` to pass `claim_seq` and assert `409 Conflict` for missing and stale `claim_seq`.
   - Updated `plugins/sdk-ts/index.ts:226-254` (forwarding `claim_seq` on `/ack` and `/nack`), `plugins/sdk-ts/sdk.test.ts:88-98` (asserting `409` on missing `claim_seq`), and `e2e/channel_bridge_test.go:395-410` (forwarding `claimed.Item.ClaimSeq` on `/ack`).
4. **`cmd/termctl-chan-teams/jwt.go:177`**:
   - Changed suffix check to `len(host) > len(suf) && strings.HasSuffix(host, suf)`.

---

## Read-Only Security Audits & Modeling Boundaries

1. **`routePermits` (`internal/harness/channel.go:424-434`)**:
   - Intentional fail-closed **user-priority**: when both `AllowedUsers` and `AllowedChats` are non-empty, `len(r.AllowedUsers) == 0` is false, so `AllowedChats` does not widen access to unlisted senders.
   - Proved in Lean (`route_permits_fail_closed`, `route_permits_empty_refuses`, `route_permits_user_priority`) and tested in `TestFormalChannelRoutePermitsUserPriority`.
2. **`Server.sameOriginOK` + `Server.authenticate` + `Server.guard` (`internal/web/server.go:214-309`)**:
   - Proved fail-closed in Lean (`web_guard_fail_closed`).
   - Minor note (unmodified): `authenticate` compares against `strings.TrimSpace(s.cfg.Token)`, whereas `sameOriginOK` compares against raw `s.cfg.Token` (strictly stricter on whitespace tokens; no fail-open).
3. **TLA+ model abstractions (`formal/tla/ChannelOutboxProtocol.tla` / `.cfg`)**:
   - Bounded model checks `Items={"o1"}`, `Events={"e1"}`, `AllowedSenders={"ok"}`, `Senders={"ok","bad"}`; cross-item claim selection and multi-event pruning are outside the 1-item/1-event model check.
   - `staleRejected` is a diagnostic-only coverage flag (not read by any invariant or property).
   - Omitted Go details: `adapter:` prefix on `SeenEvents`, empty `EventID` dedup bypass, `AllowAll`/`AllowedChats`/`in.Policy`/`matchStoredRoute`, and winning-token idempotent re-ack on `"sent"` (TLA+ removes `t` from `tokens` on first ack).
4. **Lean 4 scope boundaries (`formal/lean/ChannelSecurityProofs.lean`)**:
   - `sanitizeTerminal` covers ESC `[` CSI, ESC `]` OSC (BEL/ST), 2-byte ESC, C0, DEL, and C1 (`0x80..0x9f`); DCS/APC/PM/SOS payloads, C1-CSI trailing bytes, and Unicode BiDi controls (`U+202A..202E`/`U+2066..2069`) are outside scope.
   - `nackStep` models terminal-state guarding and `retryAfter : Nat`; `ClaimSeq`, `ClaimedAt`, and IEEE-754 float edge cases are verified in Go (`TestFormalChannelClaimPersistsLeaseUntilAndClampsNonFiniteBackoff`).
   - `validateServiceURL` and `webGuardOK` operate on pre-parsed fields (`net/url.Parse`, `net.ParseIP`, non-443 port numbers, HMAC cookie signing/verification, `SameSite`/`Secure` attrs, and header-absent CSRF are outside scope).

---

## AFTER Verification Results

### 1. TLA+ Model Checking (`formal/tla/ChannelOutboxProtocol.tla` + `.cfg`)
Constants: `Workers={"w1","w2"}`, `Items={"o1"}`, `Senders={"ok","bad"}`, `AllowedSenders={"ok"}`, `Events={"e1"}`, `MaxAttempts=2`, `LeaseDur=1`, `DedupTTL=1`, `MaxTime=3`, `MaxSeq=5`, `CrashBudget=1`.

| Checker | States Generated | Distinct States | Depth / Diameter | Invariants | Liveness (`OutboxEventualResolution`) | Runtime | Exit |
|---|---:|---:|---:|---|---|---:|---:|
| `everystate 0.4.13` | 68,938 | 13,778 | 17 | 6/6 PASS | PASS | 00s | 0 |
| `TLC 2.19` | 68,938 | 13,778 | 17 | 6/6 PASS | PASS | 01s | 0 |

Invariants verified: `TypeOK`, `TerminalMonotonicity`, `FencedClaimIntegrity`, `AttemptsBounded`, `NoUnauthorizedInbound`, `InboundDedupExact`.

Action coverage (`TLC 2.19 -coverage 1`, zero dead `0:0` actions):
- `Init`: 1 / 1
- `Enqueue`: 49 / 108
- `ClaimNext`: 1,533 / 5,850
- `WorkerCrash`: 414 / 4,682
- `LeaseExpire`: 253 / 624
- `AckFenced`: 1,518 / 16,316
- `NackFenced`: 824 / 16,316
- `AdvanceTime`: 2,225 / 3,372
- `ReceiveInbound`: 6,961 / 20,701
- `Terminating`: 0 / 1,088 (terminal stutter self-loops)

### 2. Lean 4.34.1 Proofs (`formal/lean/ChannelSecurityProofs.lean`)
Command: `mise x http:lean@4.34.1 -- lean formal/lean/ChannelSecurityProofs.lean` → **exit 0, zero warnings, zero errors**.
Axiom audit:
```text
'ChannelSecurityProofs.channel_security_core_invariants' depends on axioms: [propext, Classical.choice, Quot.sound]
```
Zero `sorry`, zero `native_decide`, zero custom `axiom`/`unsafe`/`implemented_by`.

Theorems proved:
- `sanitize_terminal_safe`, `sanitize_terminal_idempotent`, `sanitize_terminal_preserves_plain`
- `route_permits_fail_closed`, `route_permits_empty_refuses`, `route_permits_user_priority`
- `backoff_bounded_and_terminating`
- `teams_service_url_ssrf_safe`, `teams_rejects_evil_lookalike`, `teams_rejects_bare_dot_suffix`, `teams_rejects_http`, `teams_rejects_userinfo`, `teams_rejects_raw_ip`, `teams_accepts_valid_subdomain`
- `web_guard_fail_closed`
- `channel_security_core_invariants` (master conjunction)

### 3. Conformance & Regression Tests (`TERMCTL_FORMAL_STRICT=1 go test -race -count=1`)
- `internal/harness/formal_channel_conformance_test.go`: all 3 traces (`sent_and_zombie`, `stale_ack_rejected`, `dead_letter`) record state directly from live `ChannelStore` structs and verified-dead child PID (`deadTestPID`), and pass `everystate conform`.
- `internal/harness/formal_channel_regression_test.go`: zombie fenced Ack/Nack, terminal guards, monotonic `ClaimSeq` across `ReplayOutbound`, `routePermits` user-priority, `seenEventTTL` boundary, `LeaseUntil` persistence against shorter caller `leaseSec`, and `NaN`/`+Inf`/`-Inf` backoff clamping.
- `internal/channel/bridge_test.go`: `TestBridgeInFlightFIFOAndDuplicateDispatchRefusal`.
- `internal/web/channels_test.go`: HTTP `409 Conflict` when `claim_seq` is missing or stale on `/ack` and `/nack`.
- Package results:
  - `github.com/samhvw8/termctl/internal/harness`: PASS (20.504s)
  - `github.com/samhvw8/termctl/internal/channel`: PASS (5.072s)
  - `github.com/samhvw8/termctl/internal/web`: PASS (2.530s, outside sandbox for loopback `httptest`)
  - `github.com/samhvw8/termctl/cmd/termctl-chan-teams`: PASS (1.540s, outside sandbox for loopback `httptest`)
