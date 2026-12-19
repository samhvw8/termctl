# Channel Outbox & Security Boundary Formal Verification Findings

Scope: `internal/harness/channel.go`, `internal/channel/supervisor.go`, `internal/web/channels.go`, plus read-only formal proofs over `internal/harness/inbox.go:587-637` (`SanitizeTerminalText`), `cmd/termctl-chan-teams/jwt.go:158-182` (`validateServiceURL`), and `internal/web/server.go:216-306` (`authEnabled`, `authenticate`, `sameOriginOK`, `guard`).

Tools used:
- `everystate 0.4.13` (model check + `conform` runtime trace verification)
- Official `TLC 2.19` (`tla2tools.jar`, rev `5a47802`, with `-coverage 1` and temporal liveness)
- `Lean 4.34.1` (standalone, zero Lake/Mathlib deps, zero `sorry`/`native_decide`/custom axioms)
- `go test -race` with `TERMCTL_FORMAL_STRICT=1`

---

## Summary of Bugs Found & Fixed

| # | Severity | Location | Finding | Status |
|---|---|---|---|---|
| 1 | High | `internal/harness/channel.go:717-785` | Zombie `AckOutbound`/`NackOutbound` race: neither checked `it.Status` or a monotonic lease-fencing token. A stale worker could flip `"sent"` → `"dead"`, resurrect `"dead"` → `"sent"`, push `Attempts` past `MaxAttempts`, or wipe another live worker's active claim. | Fixed (`ClaimSeq` + terminal-state guards + `*Fenced` APIs + callers wired in `supervisor.go` and `web/channels.go`) |
| 2 | Medium | `internal/harness/channel.go:223-227` | `ChannelStore.Update` called `pruneChannels(d, now)` **after** `fn(d, now)` instead of before. An inbound event arriving strictly after `seenEventTTL` (24h) hit the expired `d.SeenEvents` entry, was wrongly dropped as `dedup=true`, and only pruned afterward. Caught by `everystate conform`. | Fixed (moved `pruneChannels(d, now)` before `fn(d, now)`) |

---

## Bug 1: Zombie `AckOutbound` / `NackOutbound` Race

### Root Cause
Before the fix, `internal/harness/channel.go:717-785` had no `ClaimSeq` fencing token on `OutboxItem` and no status guard in either `AckOutbound` or `NackOutbound`:
- `AckOutbound(id)` unconditionally set `it.Status = "sent"`, cleared `ClaimedAt`/`ClaimPid`/`LastError`, and emitted a duplicate `channel.sent` journal event even when `it.Status == "dead"` or another live worker held the claim.
- `NackOutbound(id, errMsg, retryAfterSec)` unconditionally incremented `it.Attempts`, cleared `ClaimedAt`/`ClaimPid`, overwrote `it.LastError`, and flipped `it.Status = "dead"` when `it.Attempts >= maxAtt`, even when `it.Status == "sent"`, `it.Status == "dead"`, or another live worker held the claim.

### BEFORE Counterexamples (Unguarded Model)
Running both `TLC 2.19` and `everystate 0.4.13` against the unguarded model (`ChannelOutboxBuggy.tla`, matching the original `AckOutbound`/`NackOutbound` with `Workers = {"w1","w2"}`, `Items = {"o1"}`, `MaxAttempts = 2`, `LeaseDur = 1`, `MaxTime = 4`, `MaxSeq = 4`) exited with status `12` and violated all three outbox safety invariants:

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

### Surgical Fix
1. **`internal/harness/channel.go`**:
   - Added monotonic `ClaimSeq uint64` (`json:"claim_seq,omitempty"`) to `OutboxItem`.
   - `ClaimNextOutbound` increments `it.ClaimSeq++` on every claim.
   - `ReplayOutbound` resets `status/attempts/claim_pid/claimed_at` while **preserving** `it.ClaimSeq` monotonically so pre-replay zombie tokens remain stale.
   - `AckOutbound(id)` (backward compatible) is now an idempotent no-op when already `"sent"` (without journaling a duplicate `channel.sent`) and returns `CodeGuard` when `"dead"`.
   - `NackOutbound(id, errMsg, retryAfterSec)` (backward compatible) refuses `"sent"` and `"dead"` with `CodeGuard`.
   - Added `AckOutboundFenced(id, claimSeq)` and `NackOutboundFenced(id, claimSeq, errMsg, retryAfterSec)`: require `claimSeq > 0`, `it.ClaimSeq == claimSeq`, and `it.ClaimedAt != 0` on `"pending"` items (and allow idempotent retry of the winning `claimSeq` on `"sent"`). Any stale/missing token returns `CodeGuard` without mutating durable state.
2. **`internal/channel/supervisor.go`**:
   - Tracks `inFlight map[string]uint64` per `pluginProc` (guarded by `proc.mu`) so unmodified stdio Go and Bun/TS plugins get lease-fencing automatically without breaking the NDJSON wire protocol.
   - Routes `ack`, `nack`, and send-failure paths through `AckOutboundFenced` / `NackOutboundFenced`.
   - Unsolicited `ack`/`nack` frames without an in-flight entry pass `claimSeq = 0` and are rejected with `CodeGuard`.
3. **`internal/web/channels.go`**:
   - Accepts optional `"claim_seq"` in `POST /api/channels/outbox/{id}/ack` and `/nack`. When `claim_seq > 0`, routes through `AckOutboundFenced` / `NackOutboundFenced`; otherwise falls back to terminal-state-safe `AckOutbound` / `NackOutbound`.

---

## Bug 2: Expired `SeenEvents` Dropped First Post-TTL Delivery

### Root Cause
In `internal/harness/channel.go:223-227`, `ChannelStore.Update` executed `fn(d, now)` before `pruneChannels(d, now)`. When `TestFormalChannelConformanceSentAndZombieRejection` advanced the clock by `seenEventTTL + 1` (24h + 1s) and re-sent `EventID: "e1"`, `ReceiveInbound` still saw the expired key in `d.SeenEvents`, returned `dedup = true`, dropped the legitimate event, and only then deleted the expired key.

### Surgical Fix
Moved `pruneChannels(d, now)` before `fn(d, now)` in `ChannelStore.Update` (`internal/harness/channel.go:224`). Added regression test `TestFormalChannelInboundSeenEventExpiresBeforeDedup` confirming:
- At exactly `seenEventTTL` (`now - ts == seenEventTTL`): still deduplicated (`dedup = true`).
- At `seenEventTTL + 1` (`now - ts > seenEventTTL`): accepted on the very first call (`dedup = false`).

---

## Read-Only Security Audits & Observations

1. **`routePermits` (`internal/harness/channel.go:421-432`)**:
   - Confirmed intentional fail-closed **user-priority**: when both `AllowedUsers` and `AllowedChats` are non-empty, `len(r.AllowedUsers) == 0` is false, so `AllowedChats` does not widen access to unlisted senders.
   - Empty routes (`AllowAll == false`, empty `AllowedUsers`, empty `AllowedChats`) and empty `senderID`/`chatID` always return `false`.
   - Exact semantics proved in Lean (`route_permits_fail_closed`, `route_permits_empty_refuses`, `route_permits_user_priority`) and tested in `TestFormalChannelRoutePermitsUserPriority`. No code change made.
2. **`NackOutbound` Backoff (`internal/harness/channel.go:757-773`)**:
   - `exp = float64(int(1) << min(it.Attempts, 8))` maxes out at `256`, which is strictly below the `if exp > 300 { exp = 300 }` cap; `delay = max(retryAfterSec, exp)` is always `>= 2` for `attempts >= 1` and `<= max(retryAfterSec, 300)`.
   - Minor note (unmodified): in Go float64 arithmetic, passing `retryAfterSec = NaN` makes `delay < exp` false and leaves `NextAt = NaN`.
3. **`validateServiceURL` (`cmd/termctl-chan-teams/jwt.go:158-182`)**:
   - Proved strict SSRF safety in Lean when `allowInsecure = false`: accepted URLs must have `scheme == "https"`, `hasUserInfo == false`, `isRawIP == false`, and a host ending in `.botframework.com`, `.trafficmanager.net`, or `.teams.microsoft.com` (bare `botframework.com` and lookalikes like `evil-botframework.com` are rejected).
   - Minor note (unmodified): Go checks `strings.HasSuffix(host, suf)` without `len(host) > len(suf)`, so syntactically degenerate `https://.botframework.com` passes the string check (non-resolvable in DNS; not a practical SSRF).
4. **`Server.sameOriginOK` + `Server.authenticate` + `Server.guard` (`internal/web/server.go:216-306`)**:
   - Proved fail-closed in Lean (`web_guard_fail_closed`).
   - Minor note (unmodified): `authenticate` compares against `strings.TrimSpace(s.cfg.Token)`, whereas `sameOriginOK` compares against raw `s.cfg.Token`. If a token contains leading/trailing whitespace, `sameOriginOK` is strictly stricter (no fail-open bypass).

---

## AFTER Verification Results

### 1. TLA+ Model Checking (`formal/tla/ChannelOutboxProtocol.tla` + `.cfg`)
Constants: `Workers={"w1","w2"}`, `Items={"o1"}`, `Senders={"ok","bad"}`, `AllowedSenders={"ok"}`, `Events={"e1"}`, `MaxAttempts=2`, `LeaseDur=1`, `DedupTTL=1`, `MaxTime=3`, `MaxSeq=5`, `CrashBudget=1`.

| Checker | States Generated | Distinct States | Depth / Diameter | Invariants | Liveness (`OutboxEventualResolution`) | Runtime | Exit |
|---|---:|---:|---:|---|---|---:|---:|
| `everystate 0.4.13` | 68,938 | 13,778 | 17 | 6/6 PASS | PASS | 00s | 0 |
| `TLC 2.19` | 68,938 | 13,778 | 17 | 6/6 PASS | PASS | 02s | 0 |

Invariants verified: `TypeOK`, `TerminalMonotonicity`, `FencedClaimIntegrity`, `AttemptsBounded`, `NoUnauthorizedInbound`, `InboundDedupExact`.

Action coverage (`TLC 2.19 -coverage 1`, zero dead actions):
- `Init`: 1 / 1
- `Enqueue`: 39 / 118
- `ClaimNext`: 1,362 / 5,853
- `WorkerCrash`: 333 / 4,692
- `LeaseExpire`: 225 / 624
- `AckFenced`: 1,403 / 16,319 (7,494 valid acks, 8,828 stale/zombie rejections)
- `NackFenced`: 696 / 16,319 (7,494 valid nacks: 2,864 dead-letter / 4,630 retry; 8,828 stale/zombie rejections)
- `AdvanceTime`: 2,060 / 3,390
- `ReceiveInbound`: 7,659 / 20,731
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
- `teams_service_url_ssrf_safe`, `teams_rejects_evil_lookalike`, `teams_rejects_http`, `teams_rejects_userinfo`, `teams_rejects_raw_ip`, `teams_accepts_valid_subdomain`
- `web_guard_fail_closed`
- `channel_security_core_invariants` (master conjunction)

### 3. Conformance & Regression Tests (`TERMCTL_FORMAL_STRICT=1 go test -race`)
- `TestFormalChannelConformanceSentAndZombieRejection`: PASS (`everystate conform` exit 0)
- `TestFormalChannelConformanceDeadLetter`: PASS (`everystate conform` exit 0)
- `TestFormalChannelZombieAckNackCannotCorruptLiveClaimOrTerminals`: PASS
- `TestFormalChannelRoutePermitsUserPriority`: PASS
- `TestFormalChannelInboundSeenEventExpiresBeforeDedup`: PASS
- Full package race suite (`TERMCTL_FORMAL_STRICT=1 go test -race`):
  - `github.com/samhvw8/termctl/internal/harness`: PASS (18.159s)
  - `github.com/samhvw8/termctl/internal/channel`: PASS (5.018s)
  - `github.com/samhvw8/termctl/internal/web`: PASS (1.960s, run outside sandbox for loopback `httptest`)
  - `github.com/samhvw8/termctl/cmd/termctl-chan-teams`: PASS (1.296s, run outside sandbox for loopback `httptest`)
