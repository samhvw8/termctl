# Formal Verification Findings: Submit, Clear-First, Dialog Answering, and Target Resolution

Scope:
- `internal/harness/ops.go` (`Msg`, `Clear`, `Slash`, `AssertCleared`, `refuseShell`, `refuseShellLive`, `liveProcess`, `submitChecked`, `awaitTyped`)
- `internal/harness/answer.go` (`Answer`, `answerGuard`, `recheck`, `awaitSelected`, `awaitGone`)
- `internal/harness/dialog.go` (`readDialog`, `fingerprint`, `Option.Persist`, `Ambiguous`, `Hidden`, `Truncated`)
- `internal/term/term.go` (`Resolve`)

Verification artifacts:
- TLA+ spec: `formal/tla/SubmitAndDialogProtocol.tla`, `formal/tla/SubmitAndDialogProtocol.cfg`, `formal/tla/SubmitAndDialogProtocol.view.json`
- Lean 4.34.1 proofs: `formal/lean/TargetAndDialogProofs.lean`
- Conformance tests: `internal/harness/formal_dialog_conformance_test.go`
- Regression tests: `internal/harness/formal_dialog_regression_test.go`

## Confirmed Bugs Found and Fixed

### 1. `recheck` ignored same-fingerprint flips of `Hidden`, `Truncated`, `Ambiguous`, and `Persist`

- **Root cause:** `recheck` (pre-fix `internal/harness/answer.go:185`, post-fix `internal/harness/answer.go:203`) checked only `now == nil || now.Fingerprint != d.Fingerprint`. Meanwhile `fingerprint` (`internal/harness/dialog.go:315`, pre-fix `:303`) hashes only `unspaced(Question)`, `unspaced(Body)`, and `unspaced(Option.Text)` (truncated to 32 bits via `sha256[:4]`):
  - `Hidden` is line-anchored in `internal/harness/profiles/agy.toml:37` (`^⋯|(\.\.\.|…)$`), so wrapping `echo foo ... bar` onto `echo foo ...\nbar` keeps the same `unspaced` fingerprint while flipping `Hidden` from `false` to `true`.
  - `Truncated` is excluded from `fingerprint`, so scrolling the top rule off screen while preserving visible body lines keeps the same fingerprint while flipping `Truncated` from `false` to `true`.
  - `oneShotRe` and `refuseRe` match `squash(text)` (whitespace-preserving), whereas `fingerprint` uses `unspaced(text)` (whitespace-stripping), so `"Yes, proceed"` (`Persist=false`) and `"Yes,proceed"` (`Persist=true`) share the exact same fingerprint.
  - `Ambiguous` is also excluded from `recheck` (reachable under a 32-bit `sha256[:4]` prefix collision).
- **BEFORE counterexamples** (`go test -v -run 'TestFormalReg_' ./internal/harness/...`):
  - `TestFormalReg_RecheckCatchesHiddenFlipSameFingerprint`: `fp=aab3583b` flipped `Hidden: false -> true`; `Ops.Answer` pressed **`keys=[enter]`**.
  - `TestFormalReg_RecheckCatchesHiddenFlipBeforeArrows`: `Hidden: false -> true` before arrow navigation; `Ops.Answer` pressed **`keys=[down]`**.
  - `TestFormalReg_RecheckCatchesTruncatedFlipSameFingerprint`: `fp=9cf5185d` flipped `Truncated: false -> true`; `Ops.Answer` pressed **`keys=[enter]`**.
  - `TestFormalReg_RecheckCatchesPersistFlipSameFingerprint`: `fp=0d94e202` flipped `Persist: false -> true` with `Persist: false`; `Ops.Answer` pressed **`keys=[enter]`**.
- **Surgical fix:** Extracted `answerGuard` in `internal/harness/answer.go` and called it from `Answer`, `recheck` (when `!opts.Deny`), and `awaitSelected`. Approval paths now re-verify `!Ambiguous`, `!Hidden`, `!Truncated`, option presence (`now.Option(n) != nil`), and `!opt.Persist || opts.Persist` before arrow keys and before Enter, returning `CodeGuard` (6) on safety violations and `CodeBackend` (1) if the chosen option vanished. `Deny` (`Esc`) still works on unsafe dialogs with a matching fingerprint. `fingerprint` itself was kept unchanged to preserve CLI `--expect` stability across harmless wrapping.

### 2. `refuseShell` trusted stale `p.Process` snapshots (and initial fix had fail-open + `Slash`/`Clear` gaps)

- **Root cause:** Pre-fix `internal/harness/ops.go:220` (`refuseShell`) returned `nil` immediately whenever `!isShell(p.Process)`, without calling `ListPanes()`. If a caller held a `*term.Pane` snapshot with `Process: "claude"` and the harness exited to a shell before `Msg --force` (where `CheckDraft` skips `d == nil`) or during `/clear` in `Msg --clear-first` (where `AssertCleared` ignores `left == nil`), `Msg` typed and executed the message directly in the shell.
  - Follow-up audit caught two additional gaps in the first fix: (a) `liveShell` failed open (returning `""`) when `ListPanes()` errored or omitted `p.ID`; and (b) `Slash`/`Clear` inside `Msg --clear-first` called `o.Submit` with `liveShellCheck = false` instead of propagating the live check.
- **BEFORE counterexamples:**
  - `TestFormalReg_MsgClearFirstRefusesShellAfterClear`: harness transitioned to `zsh` after `/clear`; `Ops.Msg` returned `err=<nil>`, `Typed:true`, `texts=[/clear echo pwned — fake:1 via harness-ops]`.
  - `TestFormalReg_MsgForceRefusesStalePaneShell`: stale snapshot `Process="claude"` while live `ListPanes()` reported `zsh`; `Ops.Msg` with `Force: true` returned `err=<nil>`, `Typed:true`, `texts=[echo pwned — fake:1 via harness-ops] keys=[enter]`.
- **Surgical fix:** Added `liveProcess` and fail-closed `refuseShellLive` in `internal/harness/ops.go`:
  - Returns `CodeBackend` (1) if `ListPanes()` errors.
  - Returns `CodeGuard` (6) if `p.ID` is missing from `ListPanes()` or its live foreground process is a shell.
  - Wired `liveShellCheck := opts.ClearFirst || opts.Force || !opts.Retry` through `Msg`, `clear`, `slash`, and `submitChecked`, so direct `Msg`, `Slash`, `Clear`, `--force`, and `--clear-first` all refresh the live foreground process before typing `/clear` or the message.
  - `Watch` notice delivery (`Retry: true`, reusing the round's `ListLive` snapshot) keeps its single-list-per-round invariant (`TestWatchReadsWorkersInParallelAndListsPanesOnce` passes with `lists == 1`).

### 3. `term.Resolve` accepted empty and whitespace-only targets

- **Root cause:** `internal/term/term.go:358` (`Resolve`) did not reject `t == ""`. An empty or whitespace-only target matched any sole unlabeled pane via tier 2 (`label`: `"" == ""`) or any sole pane via tier 5 (`title contains`: `strings.Contains(s, "") == true`).
- **BEFORE counterexample:**
  - `TestFormalReg_ResolveRefusesEmptyAndWhitespace`: `term.Resolve(panes, "")` returned `fake:1`, `err=<nil>`.
- **Surgical fix:** Added `if t == "" { return nil, TargetErr("empty target. Run: ls") }` at the start of `term.Resolve`, returning `CodeUsage` (2).

## Non-Bug Checked

- **`Msg --clear-first --force` leftover text after `/clear`:** `AssertCleared` runs unconditionally even when `opts.Force == true` (`internal/harness/ops.go:749`, definition `:659`) and returns `CodeDraft` (4) with `Typed: false` (`TestFormalReg_MsgClearFirstLeftoverDraftExitCode4` passed before and after fixes). When `/clear` itself stays on the input line across Enter retries, `Msg` returns `CodeTimeout` (5) with `Typed: false` and message not typed (`TestClearFirstRefusesWhenSlashStaysInInput` passes).

## Verification Results

### `everystate 0.4.13`
- Command: `everystate -config formal/tla/SubmitAndDialogProtocol.cfg formal/tla/SubmitAndDialogProtocol.tla`
- Result: exit `0`, no error found (`00s`).
- States: `16,077` generated, `9,849` distinct, depth `9`, `0` left on queue.
- Exit codes aligned with Go: `{0, 1, 2, 4, 5, 6, 7}` (`recheck`/`awaitSelected`/drift return `1`, initial missing/`Expect` mismatch returns `7`).
- Non-vacuous key-trace invariants: `NeverDigitKeyOnDialog` and `DenyNeverPressesEnter` assert directly over `keysSent`. `MsgRetryCheck` models the post-exit-5 retry decision (`~ambiguousOut` gate). `Exit4GuaranteesZeroTyped` asserts `~typedMsg /\ (~msgClearFirst => ~typedClear)` (allowing `/clear` before `AssertCleared` exits `4`).
- Guard monitors: `NeverTypeIntoShell`, `NeverJoinDraftWithoutForce`, `NeverJoinClearAndMessage`, `PersistGuardRequired`, `NoApproveUnsafeDialog`, `NoEnterOnWrongSelection` are mutation-testing flags documenting the guard contracts.

### Official TLC 2.19
- Command: `java -cp /Users/samhv/.local/share/mise/installs/http-tla2tools/1.7.4/tla2tools.jar tlc2.TLC -workers auto -cleanup -coverage 1 -config formal/tla/SubmitAndDialogProtocol.cfg formal/tla/SubmitAndDialogProtocol.tla`
- Result: exit `0`, no error found (`18s`).
- States: `16,077` generated, `9,849` distinct, depth `9`.
- Liveness: `ProtocolTerminatesCleanly` (`<> (mode = "done" /\ exitCode \in {0, 1, 2, 4, 5, 6, 7})`) verified under `WF_vars(SystemNext)`.
- Action coverage (distinct:generated):
  - `Init`: `1:1`
  - `StartMsg`: `64:64`, `StartDialog`: `2304:2304`
  - `MsgRefuseShell`: `96:192`, `MsgClearCheck`: `16:64`, `MsgClearConfirm`: `30:45`, `MsgAssertCleared`: `6:10`, `MsgDraftCheck`: `19:64`, `MsgSubmit`: `14:34`, `MsgConfirm`: `32:42`, `MsgRetryCheck`: `18:18`
  - `DialogRead`: `2304:4608`, `DialogRecheckEsc`: `2016:2781`, `DialogRecheckArrows`: `154:218`, `DialogAwaitSelected`: `178:190`, `DialogRecheckEnter`: `368:412`
  - `EnvDropToShell`: `103:193`, `EnvLeftoverAfterClear`: `2:4`, `EnvMsgUnstuck`: `8:43`, `EnvDialogReplace`: `1216:2348`, `EnvDialogFlipSameFp`: `828:4696`, `EnvDialogDriftSelection`: `72:102`
  - `StutterDone`: `0:4538`

### Lean 4.34.1
- Command: `mise x http:lean@4.34.1 -- lean formal/lean/TargetAndDialogProofs.lean`
- Result: exit `0`, zero warnings, zero errors, zero `sorry`, zero `native_decide`, zero custom axioms.
- Theorems:
  - `resolve_unique_and_non_ambiguous` (empty/whitespace refusal, tier precedence with empty earlier tiers, singleton match at winning tier, ambiguity refusal for `>= 2` matches, sender-pane refusal)
  - `arrow_navigation_converges`
  - `dialog_answer_safety_contract` (exposes `init = some d`, `opts.expect = some exp -> d.fp = exp`, `re = some nowE`, `nowE.fp = d.fp`, `!ambiguous`, `!hidden`, `!truncated`, `persist` check, `verifiedSel = some opts.n`, `Deny` safe on unsafe dialogs)
  - `exit_code_contract_disjoint` (outcome table disjointness between `typed = true`, exit `4`, and exit `5`)
  - `target_and_dialog_core_invariants`
- `#print axioms target_and_dialog_core_invariants`: `[propext, Classical.choice, Quot.sound]`.

### Go Conformance and Regression Tests
- `TestFormalDialogConformance` (`internal/harness/formal_dialog_conformance_test.go`): 11 live-recorded traces captured by instrumented `msgRecorder` / `dialogRecorder` wrappers during real `Ops.Msg` and `Ops.Answer` runs against `termtest.Fake`, validated by `everystate conform` (MsgHappy, MsgDraftRefused, MsgClearFirstHappy, MsgClearFirstDropsToShell, MsgClearFirstLeftoverDraft, MsgAmbiguousTimeoutExit5, DialogArrowAndEnterHappy, DialogExpectMismatch, DialogHiddenFlipOnRecheck, DialogDenyOnHiddenAllowed, DialogReplacedOnRecheckExit1).
- `TestFormalReg_*` (`internal/harness/formal_dialog_regression_test.go`): 10 bug regression tests (7 original failing-before fixes + 3 fail-closed `refuseShellLive` / `Clear` live-shell fixes) plus 1 pre-existing non-bug check (`TestFormalReg_MsgClearFirstLeftoverDraftExitCode4`).
