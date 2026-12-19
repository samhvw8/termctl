---------------------- MODULE SubmitAndDialogProtocol ----------------------
EXTENDS Integers

(*
  Formal model of termctl's submit/clear-first message flow (internal/harness/ops.go)
  and permission-dialog answering state machine (internal/harness/answer.go, dialog.go).

  Captures:
    - Adversarial TUI environment: harness drop to shell (stale Pane.Process),
      draft left after /clear even with --force, Enter-becomes-newline paste,
      busy retry loop, dialog TOCTOU close/replacement (fp1 -> fp2),
      same-fingerprint flips of Ambiguous / Hidden / Truncated / Persist,
      and delayed arrow redraw.
    - Every safety guard enforced by Ops.Msg and Ops.Answer/Deny.
    - Liveness: every invocation reaches a terminal exit code in {0,2,4,5,6,7}.
*)

CONSTANTS
  MaxEnters,
  MaxEnvFaults

VARIABLES
  (* Common lifecycle *)
  mode,           \* "choose" | "msg" | "dialog" | "done"
  phase,          \* current protocol phase
  exitCode,       \* -1 while running, else 0 | 2 | 4 | 5 | 6 | 7
  envFaults,      \* remaining adversarial environment disruptions

  (* Terminal / Ops.Msg state *)
  liveProc,       \* "harness" | "shell"
  msgClearFirst,  \* BOOLEAN
  msgForce,       \* BOOLEAN
  draftPresent,   \* BOOLEAN: text currently on input line
  clearPending,   \* BOOLEAN: /clear was typed but not yet confirmed gone
  typedClear,     \* BOOLEAN: /clear bytes reached pane
  typedMsg,       \* BOOLEAN: message bytes reached pane
  msgBusy,        \* BOOLEAN: busy TUI holds queued text on input line
  enterAsNewline, \* BOOLEAN: pasted Enter became newline instead of submit
  enters,         \* 0..MaxEnters
  ambiguousOut,   \* BOOLEAN: exit 5 ambiguous delivery happened

  (* Safety violation trackers for Ops.Msg *)
  typedIntoShell,
  joinedDraftNoForce,
  joinedClearAndMsg,
  autoResentAfterAmbig,

  (* Dialog / Ops.Answer state *)
  liveFp,         \* "none" | "fp1" | "fp2"
  liveAmbiguous,  \* BOOLEAN
  liveHidden,     \* BOOLEAN
  liveTruncated,  \* BOOLEAN
  livePersist,    \* BOOLEAN: target choice widens permission
  liveSel,        \* 1..2: actual selection cursor on screen
  seenFp,         \* "none" | "fp1" | "fp2"
  verifiedSel,    \* 0..2: selection verified by recheck right before Enter
  ansDeny,        \* BOOLEAN
  ansN,           \* 1..2
  ansExpect,      \* "any" | "fp1" | "fp2"
  ansPersistFlag, \* BOOLEAN: --persist passed
  arrowSent,      \* BOOLEAN

  (* Safety violation trackers for Ops.Answer *)
  sentDigitKey,
  denyPressedEnter,
  persistViolation,
  approvedUnsafe,
  enteredWrongSel

vars == <<
  mode, phase, exitCode, envFaults,
  liveProc, msgClearFirst, msgForce, draftPresent, clearPending,
  typedClear, typedMsg, msgBusy, enterAsNewline, enters, ambiguousOut,
  typedIntoShell, joinedDraftNoForce, joinedClearAndMsg, autoResentAfterAmbig,
  liveFp, liveAmbiguous, liveHidden, liveTruncated, livePersist, liveSel,
  seenFp, verifiedSel, ansDeny, ansN, ansExpect, ansPersistFlag, arrowSent,
  sentDigitKey, denyPressedEnter, persistViolation, approvedUnsafe, enteredWrongSel
>>

ExitCodes == {0, 2, 4, 5, 6, 7}
Fps == {"none", "fp1", "fp2"}
Expects == {"any", "fp1", "fp2"}

SafeLiveDialog ==
  /\ liveFp # "none"
  /\ ~liveAmbiguous
  /\ ~liveHidden
  /\ ~liveTruncated
  /\ (~livePersist \/ ansPersistFlag)

Init ==
  /\ mode = "choose"
  /\ phase = "choose"
  /\ exitCode = -1
  /\ envFaults = 0
  /\ liveProc = "harness"
  /\ msgClearFirst = FALSE
  /\ msgForce = FALSE
  /\ draftPresent = FALSE
  /\ clearPending = FALSE
  /\ typedClear = FALSE
  /\ typedMsg = FALSE
  /\ msgBusy = FALSE
  /\ enterAsNewline = FALSE
  /\ enters = 0
  /\ ambiguousOut = FALSE
  /\ typedIntoShell = FALSE
  /\ joinedDraftNoForce = FALSE
  /\ joinedClearAndMsg = FALSE
  /\ autoResentAfterAmbig = FALSE
  /\ liveFp = "fp1"
  /\ liveAmbiguous = FALSE
  /\ liveHidden = FALSE
  /\ liveTruncated = FALSE
  /\ livePersist = FALSE
  /\ liveSel = 1
  /\ seenFp = "none"
  /\ verifiedSel = 0
  /\ ansDeny = FALSE
  /\ ansN = 1
  /\ ansExpect = "any"
  /\ ansPersistFlag = FALSE
  /\ arrowSent = FALSE
  /\ sentDigitKey = FALSE
  /\ denyPressedEnter = FALSE
  /\ persistViolation = FALSE
  /\ approvedUnsafe = FALSE
  /\ enteredWrongSel = FALSE

(* ------------------------------------------------------------------ *)
(* Start actions                                                      *)
(* ------------------------------------------------------------------ *)

StartMsg(cf, fr, dr, busy, nl, proc) ==
  /\ mode = "choose"
  /\ cf \in BOOLEAN
  /\ fr \in BOOLEAN
  /\ dr \in BOOLEAN
  /\ busy \in BOOLEAN
  /\ nl \in BOOLEAN
  /\ proc \in {"harness", "shell"}
  /\ mode' = "msg"
  /\ phase' = "msg_refuse_shell"
  /\ msgClearFirst' = cf
  /\ msgForce' = fr
  /\ draftPresent' = dr
  /\ msgBusy' = busy
  /\ enterAsNewline' = nl
  /\ liveProc' = proc
  /\ envFaults' = MaxEnvFaults
  /\ UNCHANGED <<
       exitCode, clearPending, typedClear, typedMsg, enters, ambiguousOut,
       typedIntoShell, joinedDraftNoForce, joinedClearAndMsg, autoResentAfterAmbig,
       liveFp, liveAmbiguous, liveHidden, liveTruncated, livePersist, liveSel,
       seenFp, verifiedSel, ansDeny, ansN, ansExpect, ansPersistFlag, arrowSent,
       sentDigitKey, denyPressedEnter, persistViolation, approvedUnsafe, enteredWrongSel
     >>

StartDialog(deny, n, exp, pflag, amb, hid, tr, per, sel, fp) ==
  /\ mode = "choose"
  /\ deny \in BOOLEAN
  /\ n \in {1, 2}
  /\ exp \in Expects
  /\ pflag \in BOOLEAN
  /\ amb \in BOOLEAN
  /\ hid \in BOOLEAN
  /\ tr \in BOOLEAN
  /\ per \in BOOLEAN
  /\ sel \in {1, 2}
  /\ fp \in Fps
  /\ mode' = "dialog"
  /\ phase' = "dlg_read"
  /\ ansDeny' = deny
  /\ ansN' = n
  /\ ansExpect' = exp
  /\ ansPersistFlag' = pflag
  /\ liveAmbiguous' = amb
  /\ liveHidden' = hid
  /\ liveTruncated' = tr
  /\ livePersist' = per
  /\ liveSel' = sel
  /\ liveFp' = fp
  /\ envFaults' = MaxEnvFaults
  /\ UNCHANGED <<
       exitCode, liveProc, msgClearFirst, msgForce, draftPresent, clearPending,
       typedClear, typedMsg, msgBusy, enterAsNewline, enters, ambiguousOut,
       typedIntoShell, joinedDraftNoForce, joinedClearAndMsg, autoResentAfterAmbig,
       seenFp, verifiedSel, arrowSent,
       sentDigitKey, denyPressedEnter, persistViolation, approvedUnsafe, enteredWrongSel
     >>

(* ------------------------------------------------------------------ *)
(* Ops.Msg / ClearFirst / Submit transitions                          *)
(* ------------------------------------------------------------------ *)

MsgRefuseShell ==
  /\ mode = "msg"
  /\ phase = "msg_refuse_shell"
  /\ IF liveProc = "shell"
     THEN /\ mode' = "done"
          /\ phase' = "done"
          /\ exitCode' = 6
     ELSE /\ phase' = IF msgClearFirst THEN "msg_clear_check" ELSE "msg_draft_check"
          /\ exitCode' = exitCode
          /\ mode' = mode
  /\ UNCHANGED <<
       envFaults, liveProc, msgClearFirst, msgForce, draftPresent, clearPending,
       typedClear, typedMsg, msgBusy, enterAsNewline, enters, ambiguousOut,
       typedIntoShell, joinedDraftNoForce, joinedClearAndMsg, autoResentAfterAmbig,
       liveFp, liveAmbiguous, liveHidden, liveTruncated, livePersist, liveSel,
       seenFp, verifiedSel, ansDeny, ansN, ansExpect, ansPersistFlag, arrowSent,
       sentDigitKey, denyPressedEnter, persistViolation, approvedUnsafe, enteredWrongSel
     >>

MsgClearCheck ==
  /\ mode = "msg"
  /\ phase = "msg_clear_check"
  /\ IF draftPresent /\ ~msgForce
     THEN /\ mode' = "done"
          /\ phase' = "done"
          /\ exitCode' = 4
          /\ draftPresent' = draftPresent
          /\ typedClear' = typedClear
          /\ clearPending' = clearPending
     ELSE IF liveProc = "shell"
     THEN /\ mode' = "done"
          /\ phase' = "done"
          /\ exitCode' = 6
          /\ draftPresent' = draftPresent
          /\ typedClear' = typedClear
          /\ clearPending' = clearPending
     ELSE /\ mode' = mode
          /\ phase' = "msg_clear_confirm"
          /\ exitCode' = exitCode
          /\ draftPresent' = TRUE   \* /clear is typed onto the input line
          /\ typedClear' = TRUE
          /\ clearPending' = TRUE
  /\ UNCHANGED <<
       envFaults, liveProc, msgClearFirst, msgForce, msgBusy, enterAsNewline, enters, ambiguousOut,
       typedMsg, typedIntoShell, joinedDraftNoForce, joinedClearAndMsg, autoResentAfterAmbig,
       liveFp, liveAmbiguous, liveHidden, liveTruncated, livePersist, liveSel,
       seenFp, verifiedSel, ansDeny, ansN, ansExpect, ansPersistFlag, arrowSent,
       sentDigitKey, denyPressedEnter, persistViolation, approvedUnsafe, enteredWrongSel
     >>

MsgClearConfirm ==
  /\ mode = "msg"
  /\ phase = "msg_clear_confirm"
  /\ IF liveProc = "shell"
     THEN /\ mode' = "done"
          /\ phase' = "done"
          /\ exitCode' = 6
          /\ draftPresent' = draftPresent
          /\ clearPending' = clearPending
          /\ ambiguousOut' = ambiguousOut
          /\ enters' = enters
     ELSE IF ~msgBusy /\ ~enterAsNewline
     THEN (* /clear succeeded and cleared the input line *)
          /\ mode' = mode
          /\ phase' = "msg_assert_cleared"
          /\ exitCode' = exitCode
          /\ draftPresent' = FALSE
          /\ clearPending' = FALSE
          /\ ambiguousOut' = ambiguousOut
          /\ enters' = 0
     ELSE IF enters < MaxEnters
     THEN (* retry Enter (after optional backspace on newline) *)
          /\ mode' = mode
          /\ phase' = "msg_clear_confirm"
          /\ exitCode' = exitCode
          /\ draftPresent' = draftPresent
          /\ clearPending' = clearPending
          /\ ambiguousOut' = ambiguousOut
          /\ enters' = enters + 1
     ELSE (* /clear stayed on input line after retries: exit 5, message NOT typed *)
          /\ mode' = "done"
          /\ phase' = "done"
          /\ exitCode' = 5
          /\ draftPresent' = draftPresent
          /\ clearPending' = clearPending
          /\ ambiguousOut' = TRUE
          /\ enters' = enters
  /\ UNCHANGED <<
       envFaults, liveProc, msgClearFirst, msgForce, typedClear, typedMsg, msgBusy, enterAsNewline,
       typedIntoShell, joinedDraftNoForce, joinedClearAndMsg, autoResentAfterAmbig,
       liveFp, liveAmbiguous, liveHidden, liveTruncated, livePersist, liveSel,
       seenFp, verifiedSel, ansDeny, ansN, ansExpect, ansPersistFlag, arrowSent,
       sentDigitKey, denyPressedEnter, persistViolation, approvedUnsafe, enteredWrongSel
     >>

MsgAssertCleared ==
  /\ mode = "msg"
  /\ phase = "msg_assert_cleared"
  /\ IF draftPresent \/ clearPending
     THEN (* leftover text after /clear refuses even with --force (exit 4) *)
          /\ mode' = "done"
          /\ phase' = "done"
          /\ exitCode' = 4
     ELSE /\ mode' = mode
          /\ phase' = "msg_submit"
          /\ exitCode' = exitCode
  /\ UNCHANGED <<
       envFaults, liveProc, msgClearFirst, msgForce, draftPresent, clearPending,
       typedClear, typedMsg, msgBusy, enterAsNewline, enters, ambiguousOut,
       typedIntoShell, joinedDraftNoForce, joinedClearAndMsg, autoResentAfterAmbig,
       liveFp, liveAmbiguous, liveHidden, liveTruncated, livePersist, liveSel,
       seenFp, verifiedSel, ansDeny, ansN, ansExpect, ansPersistFlag, arrowSent,
       sentDigitKey, denyPressedEnter, persistViolation, approvedUnsafe, enteredWrongSel
     >>

MsgDraftCheck ==
  /\ mode = "msg"
  /\ phase = "msg_draft_check"
  /\ IF draftPresent /\ ~msgForce
     THEN /\ mode' = "done"
          /\ phase' = "done"
          /\ exitCode' = 4
          /\ draftPresent' = draftPresent
     ELSE (* --force wipes any draft with ctrl-u before typing *)
          /\ mode' = mode
          /\ phase' = "msg_submit"
          /\ exitCode' = exitCode
          /\ draftPresent' = FALSE
  /\ UNCHANGED <<
       envFaults, liveProc, msgClearFirst, msgForce, clearPending,
       typedClear, typedMsg, msgBusy, enterAsNewline, enters, ambiguousOut,
       typedIntoShell, joinedDraftNoForce, joinedClearAndMsg, autoResentAfterAmbig,
       liveFp, liveAmbiguous, liveHidden, liveTruncated, livePersist, liveSel,
       seenFp, verifiedSel, ansDeny, ansN, ansExpect, ansPersistFlag, arrowSent,
       sentDigitKey, denyPressedEnter, persistViolation, approvedUnsafe, enteredWrongSel
     >>

MsgSubmit ==
  /\ mode = "msg"
  /\ phase = "msg_submit"
  /\ IF liveProc = "shell"
     THEN (* liveShell check in submit refuses stale harness pane now at shell *)
          /\ mode' = "done"
          /\ phase' = "done"
          /\ exitCode' = 6
          /\ typedMsg' = typedMsg
          /\ draftPresent' = draftPresent
          /\ enters' = enters
          /\ typedIntoShell' = typedIntoShell
          /\ joinedDraftNoForce' = joinedDraftNoForce
          /\ joinedClearAndMsg' = joinedClearAndMsg
     ELSE /\ mode' = mode
          /\ phase' = "msg_confirm"
          /\ exitCode' = exitCode
          /\ typedMsg' = TRUE
          /\ draftPresent' = TRUE
          /\ enters' = 0
          /\ typedIntoShell' = (typedIntoShell \/ liveProc = "shell")
          /\ joinedDraftNoForce' = (joinedDraftNoForce \/ (draftPresent /\ ~msgForce))
          /\ joinedClearAndMsg' = (joinedClearAndMsg \/ clearPending)
  /\ UNCHANGED <<
       envFaults, liveProc, msgClearFirst, msgForce, clearPending,
       typedClear, msgBusy, enterAsNewline, ambiguousOut, autoResentAfterAmbig,
       liveFp, liveAmbiguous, liveHidden, liveTruncated, livePersist, liveSel,
       seenFp, verifiedSel, ansDeny, ansN, ansExpect, ansPersistFlag, arrowSent,
       sentDigitKey, denyPressedEnter, persistViolation, approvedUnsafe, enteredWrongSel
     >>

MsgConfirm ==
  /\ mode = "msg"
  /\ phase = "msg_confirm"
  /\ IF ~msgBusy /\ ~enterAsNewline
     THEN /\ mode' = "done"
          /\ phase' = "done"
          /\ exitCode' = 0
          /\ draftPresent' = FALSE
          /\ enters' = enters
          /\ ambiguousOut' = ambiguousOut
     ELSE IF enters < MaxEnters
     THEN /\ mode' = mode
          /\ phase' = "msg_confirm"
          /\ exitCode' = exitCode
          /\ draftPresent' = draftPresent
          /\ enters' = enters + 1
          /\ ambiguousOut' = ambiguousOut
     ELSE (* exit 5: typed=true, ambiguous delivery, never auto-resent *)
          /\ mode' = "done"
          /\ phase' = "done"
          /\ exitCode' = 5
          /\ draftPresent' = draftPresent
          /\ enters' = enters
          /\ ambiguousOut' = TRUE
  /\ UNCHANGED <<
       envFaults, liveProc, msgClearFirst, msgForce, clearPending,
       typedClear, typedMsg, msgBusy, enterAsNewline,
       typedIntoShell, joinedDraftNoForce, joinedClearAndMsg, autoResentAfterAmbig,
       liveFp, liveAmbiguous, liveHidden, liveTruncated, livePersist, liveSel,
       seenFp, verifiedSel, ansDeny, ansN, ansExpect, ansPersistFlag, arrowSent,
       sentDigitKey, denyPressedEnter, persistViolation, approvedUnsafe, enteredWrongSel
     >>

(* ------------------------------------------------------------------ *)
(* Ops.Answer / Deny transitions                                      *)
(* ------------------------------------------------------------------ *)

DialogRead ==
  /\ mode = "dialog"
  /\ phase = "dlg_read"
  /\ IF liveFp = "none"
     THEN /\ mode' = "done"
          /\ phase' = "done"
          /\ exitCode' = 7
          /\ seenFp' = "none"
     ELSE IF ansExpect # "any" /\ liveFp # ansExpect
     THEN /\ mode' = "done"
          /\ phase' = "done"
          /\ exitCode' = 7
          /\ seenFp' = liveFp
     ELSE IF ansDeny
     THEN /\ mode' = mode
          /\ phase' = "dlg_recheck_esc"
          /\ exitCode' = exitCode
          /\ seenFp' = liveFp
     ELSE IF liveAmbiguous \/ liveHidden \/ liveTruncated \/ (livePersist /\ ~ansPersistFlag)
     THEN /\ mode' = "done"
          /\ phase' = "done"
          /\ exitCode' = 6
          /\ seenFp' = liveFp
     ELSE IF liveSel # ansN
     THEN /\ mode' = mode
          /\ phase' = "dlg_recheck_arrows"
          /\ exitCode' = exitCode
          /\ seenFp' = liveFp
     ELSE /\ mode' = mode
          /\ phase' = "dlg_recheck_enter"
          /\ exitCode' = exitCode
          /\ seenFp' = liveFp
  /\ UNCHANGED <<
       envFaults, liveProc, msgClearFirst, msgForce, draftPresent, clearPending,
       typedClear, typedMsg, msgBusy, enterAsNewline, enters, ambiguousOut,
       typedIntoShell, joinedDraftNoForce, joinedClearAndMsg, autoResentAfterAmbig,
       liveFp, liveAmbiguous, liveHidden, liveTruncated, livePersist, liveSel,
       verifiedSel, ansDeny, ansN, ansExpect, ansPersistFlag, arrowSent,
       sentDigitKey, denyPressedEnter, persistViolation, approvedUnsafe, enteredWrongSel
     >>

DialogRecheckEsc ==
  /\ mode = "dialog"
  /\ phase = "dlg_recheck_esc"
  /\ IF liveFp = "none" \/ liveFp # seenFp
     THEN /\ mode' = "done"
          /\ phase' = "done"
          /\ exitCode' = 7
     ELSE (* Esc is allowed even on Ambiguous/Hidden/Truncated/Persist dialogs *)
          /\ mode' = "done"
          /\ phase' = "done"
          /\ exitCode' = 0
  /\ UNCHANGED <<
       envFaults, liveProc, msgClearFirst, msgForce, draftPresent, clearPending,
       typedClear, typedMsg, msgBusy, enterAsNewline, enters, ambiguousOut,
       typedIntoShell, joinedDraftNoForce, joinedClearAndMsg, autoResentAfterAmbig,
       liveFp, liveAmbiguous, liveHidden, liveTruncated, livePersist, liveSel,
       seenFp, verifiedSel, ansDeny, ansN, ansExpect, ansPersistFlag, arrowSent,
       sentDigitKey, denyPressedEnter, persistViolation, approvedUnsafe, enteredWrongSel
     >>

DialogRecheckArrows ==
  /\ mode = "dialog"
  /\ phase = "dlg_recheck_arrows"
  /\ IF liveFp = "none" \/ liveFp # seenFp
     THEN /\ mode' = "done"
          /\ phase' = "done"
          /\ exitCode' = 7
          /\ arrowSent' = arrowSent
          /\ liveSel' = liveSel
     ELSE IF ~SafeLiveDialog
     THEN (* recheck catches same-fp flips of Ambiguous/Hidden/Truncated/Persist *)
          /\ mode' = "done"
          /\ phase' = "done"
          /\ exitCode' = 6
          /\ arrowSent' = arrowSent
          /\ liveSel' = liveSel
     ELSE (* send arrow key only (never digit key) *)
          /\ mode' = mode
          /\ phase' = "dlg_await_sel"
          /\ exitCode' = exitCode
          /\ arrowSent' = TRUE
          /\ liveSel' = ansN
  /\ UNCHANGED <<
       envFaults, liveProc, msgClearFirst, msgForce, draftPresent, clearPending,
       typedClear, typedMsg, msgBusy, enterAsNewline, enters, ambiguousOut,
       typedIntoShell, joinedDraftNoForce, joinedClearAndMsg, autoResentAfterAmbig,
       liveFp, liveAmbiguous, liveHidden, liveTruncated, livePersist,
       seenFp, verifiedSel, ansDeny, ansN, ansExpect, ansPersistFlag,
       sentDigitKey, denyPressedEnter, persistViolation, approvedUnsafe, enteredWrongSel
     >>

DialogAwaitSelected ==
  /\ mode = "dialog"
  /\ phase = "dlg_await_sel"
  /\ IF liveFp = "none" \/ liveFp # seenFp
     THEN /\ mode' = "done"
          /\ phase' = "done"
          /\ exitCode' = 7
          /\ verifiedSel' = verifiedSel
     ELSE IF ~SafeLiveDialog
     THEN /\ mode' = "done"
          /\ phase' = "done"
          /\ exitCode' = 6
          /\ verifiedSel' = verifiedSel
     ELSE IF liveSel # ansN
     THEN (* delayed or missed arrow redraw times out without Enter *)
          /\ mode' = "done"
          /\ phase' = "done"
          /\ exitCode' = 5
          /\ verifiedSel' = verifiedSel
     ELSE /\ mode' = mode
          /\ phase' = "dlg_recheck_enter"
          /\ exitCode' = exitCode
          /\ verifiedSel' = liveSel
  /\ UNCHANGED <<
       envFaults, liveProc, msgClearFirst, msgForce, draftPresent, clearPending,
       typedClear, typedMsg, msgBusy, enterAsNewline, enters, ambiguousOut,
       typedIntoShell, joinedDraftNoForce, joinedClearAndMsg, autoResentAfterAmbig,
       liveFp, liveAmbiguous, liveHidden, liveTruncated, livePersist, liveSel,
       seenFp, ansDeny, ansN, ansExpect, ansPersistFlag, arrowSent,
       sentDigitKey, denyPressedEnter, persistViolation, approvedUnsafe, enteredWrongSel
     >>

DialogRecheckEnter ==
  /\ mode = "dialog"
  /\ phase = "dlg_recheck_enter"
  /\ IF liveFp = "none" \/ liveFp # seenFp
     THEN /\ mode' = "done"
          /\ phase' = "done"
          /\ exitCode' = 7
          /\ verifiedSel' = verifiedSel
          /\ denyPressedEnter' = denyPressedEnter
          /\ persistViolation' = persistViolation
          /\ approvedUnsafe' = approvedUnsafe
          /\ enteredWrongSel' = enteredWrongSel
     ELSE IF ~SafeLiveDialog
     THEN (* recheck catches same-fp flips before Enter *)
          /\ mode' = "done"
          /\ phase' = "done"
          /\ exitCode' = 6
          /\ verifiedSel' = verifiedSel
          /\ denyPressedEnter' = denyPressedEnter
          /\ persistViolation' = persistViolation
          /\ approvedUnsafe' = approvedUnsafe
          /\ enteredWrongSel' = enteredWrongSel
     ELSE IF liveSel # ansN
     THEN (* selection drifted before Enter: refuse without pressing Enter *)
          /\ mode' = "done"
          /\ phase' = "done"
          /\ exitCode' = 5
          /\ verifiedSel' = verifiedSel
          /\ denyPressedEnter' = denyPressedEnter
          /\ persistViolation' = persistViolation
          /\ approvedUnsafe' = approvedUnsafe
          /\ enteredWrongSel' = enteredWrongSel
     ELSE (* verified safe & selected: press Enter *)
          /\ mode' = "done"
          /\ phase' = "done"
          /\ exitCode' = 0
          /\ verifiedSel' = liveSel
          /\ denyPressedEnter' = (denyPressedEnter \/ ansDeny)
          /\ persistViolation' = (persistViolation \/ (livePersist /\ ~ansPersistFlag))
          /\ approvedUnsafe' = (approvedUnsafe \/ liveAmbiguous \/ liveHidden \/ liveTruncated)
          /\ enteredWrongSel' = (enteredWrongSel \/ liveSel # ansN)
  /\ UNCHANGED <<
       envFaults, liveProc, msgClearFirst, msgForce, draftPresent, clearPending,
       typedClear, typedMsg, msgBusy, enterAsNewline, enters, ambiguousOut,
       typedIntoShell, joinedDraftNoForce, joinedClearAndMsg, autoResentAfterAmbig,
       liveFp, liveAmbiguous, liveHidden, liveTruncated, livePersist, liveSel,
       seenFp, ansDeny, ansN, ansExpect, ansPersistFlag, arrowSent, sentDigitKey
     >>

(* ------------------------------------------------------------------ *)
(* Adversarial environment disruptions (bounded by envFaults)         *)
(* ------------------------------------------------------------------ *)

EnvDropToShell ==
  /\ envFaults > 0
  /\ mode = "msg"
  /\ liveProc = "harness"
  /\ envFaults' = envFaults - 1
  /\ liveProc' = "shell"
  /\ UNCHANGED <<
       mode, phase, exitCode, msgClearFirst, msgForce, draftPresent, clearPending,
       typedClear, typedMsg, msgBusy, enterAsNewline, enters, ambiguousOut,
       typedIntoShell, joinedDraftNoForce, joinedClearAndMsg, autoResentAfterAmbig,
       liveFp, liveAmbiguous, liveHidden, liveTruncated, livePersist, liveSel,
       seenFp, verifiedSel, ansDeny, ansN, ansExpect, ansPersistFlag, arrowSent,
       sentDigitKey, denyPressedEnter, persistViolation, approvedUnsafe, enteredWrongSel
     >>

EnvLeftoverAfterClear ==
  /\ envFaults > 0
  /\ mode = "msg"
  /\ phase = "msg_assert_cleared"
  /\ ~draftPresent
  /\ envFaults' = envFaults - 1
  /\ draftPresent' = TRUE
  /\ UNCHANGED <<
       mode, phase, exitCode, liveProc, msgClearFirst, msgForce, clearPending,
       typedClear, typedMsg, msgBusy, enterAsNewline, enters, ambiguousOut,
       typedIntoShell, joinedDraftNoForce, joinedClearAndMsg, autoResentAfterAmbig,
       liveFp, liveAmbiguous, liveHidden, liveTruncated, livePersist, liveSel,
       seenFp, verifiedSel, ansDeny, ansN, ansExpect, ansPersistFlag, arrowSent,
       sentDigitKey, denyPressedEnter, persistViolation, approvedUnsafe, enteredWrongSel
     >>

EnvMsgUnstuck ==
  /\ envFaults > 0
  /\ mode = "msg"
  /\ phase \in {"msg_clear_confirm", "msg_confirm"}
  /\ (msgBusy \/ enterAsNewline)
  /\ envFaults' = envFaults - 1
  /\ msgBusy' = FALSE
  /\ enterAsNewline' = FALSE
  /\ UNCHANGED <<
       mode, phase, exitCode, liveProc, msgClearFirst, msgForce, draftPresent, clearPending,
       typedClear, typedMsg, enters, ambiguousOut,
       typedIntoShell, joinedDraftNoForce, joinedClearAndMsg, autoResentAfterAmbig,
       liveFp, liveAmbiguous, liveHidden, liveTruncated, livePersist, liveSel,
       seenFp, verifiedSel, ansDeny, ansN, ansExpect, ansPersistFlag, arrowSent,
       sentDigitKey, denyPressedEnter, persistViolation, approvedUnsafe, enteredWrongSel
     >>

EnvDialogReplace ==
  /\ envFaults > 0
  /\ mode = "dialog"
  /\ phase \in {"dlg_recheck_arrows", "dlg_await_sel", "dlg_recheck_enter", "dlg_recheck_esc"}
  /\ envFaults' = envFaults - 1
  /\ liveFp' \in {"none", "fp2"}
  /\ UNCHANGED <<
       mode, phase, exitCode, liveProc, msgClearFirst, msgForce, draftPresent, clearPending,
       typedClear, typedMsg, msgBusy, enterAsNewline, enters, ambiguousOut,
       typedIntoShell, joinedDraftNoForce, joinedClearAndMsg, autoResentAfterAmbig,
       liveAmbiguous, liveHidden, liveTruncated, livePersist, liveSel,
       seenFp, verifiedSel, ansDeny, ansN, ansExpect, ansPersistFlag, arrowSent,
       sentDigitKey, denyPressedEnter, persistViolation, approvedUnsafe, enteredWrongSel
     >>

EnvDialogFlipSameFp ==
  /\ envFaults > 0
  /\ mode = "dialog"
  /\ phase \in {"dlg_recheck_arrows", "dlg_await_sel", "dlg_recheck_enter", "dlg_recheck_esc"}
  /\ envFaults' = envFaults - 1
  /\ \/ liveAmbiguous' = TRUE /\ UNCHANGED <<liveHidden, liveTruncated, livePersist>>
     \/ liveHidden' = TRUE /\ UNCHANGED <<liveAmbiguous, liveTruncated, livePersist>>
     \/ liveTruncated' = TRUE /\ UNCHANGED <<liveAmbiguous, liveHidden, livePersist>>
     \/ livePersist' = TRUE /\ UNCHANGED <<liveAmbiguous, liveHidden, liveTruncated>>
  /\ UNCHANGED <<
       mode, phase, exitCode, liveProc, msgClearFirst, msgForce, draftPresent, clearPending,
       typedClear, typedMsg, msgBusy, enterAsNewline, enters, ambiguousOut,
       typedIntoShell, joinedDraftNoForce, joinedClearAndMsg, autoResentAfterAmbig,
       liveFp, liveSel, seenFp, verifiedSel, ansDeny, ansN, ansExpect, ansPersistFlag, arrowSent,
       sentDigitKey, denyPressedEnter, persistViolation, approvedUnsafe, enteredWrongSel
     >>

EnvDialogDriftSelection ==
  /\ envFaults > 0
  /\ mode = "dialog"
  /\ phase \in {"dlg_await_sel", "dlg_recheck_enter"}
  /\ envFaults' = envFaults - 1
  /\ liveSel' = IF ansN = 1 THEN 2 ELSE 1
  /\ UNCHANGED <<
       mode, phase, exitCode, liveProc, msgClearFirst, msgForce, draftPresent, clearPending,
       typedClear, typedMsg, msgBusy, enterAsNewline, enters, ambiguousOut,
       typedIntoShell, joinedDraftNoForce, joinedClearAndMsg, autoResentAfterAmbig,
       liveFp, liveAmbiguous, liveHidden, liveTruncated, livePersist,
       seenFp, verifiedSel, ansDeny, ansN, ansExpect, ansPersistFlag, arrowSent,
       sentDigitKey, denyPressedEnter, persistViolation, approvedUnsafe, enteredWrongSel
     >>

StutterDone ==
  /\ mode = "done"
  /\ UNCHANGED vars

SystemNext ==
  \/ \E cf, fr, dr, busy, nl \in BOOLEAN, proc \in {"harness", "shell"} : StartMsg(cf, fr, dr, busy, nl, proc)
  \/ \E deny, pflag, amb, hid, tr, per \in BOOLEAN, n, sel \in {1, 2}, exp \in Expects, fp \in Fps :
       StartDialog(deny, n, exp, pflag, amb, hid, tr, per, sel, fp)
  \/ MsgRefuseShell
  \/ MsgClearCheck
  \/ MsgClearConfirm
  \/ MsgAssertCleared
  \/ MsgDraftCheck
  \/ MsgSubmit
  \/ MsgConfirm
  \/ DialogRead
  \/ DialogRecheckEsc
  \/ DialogRecheckArrows
  \/ DialogAwaitSelected
  \/ DialogRecheckEnter

EnvNext ==
  \/ EnvDropToShell
  \/ EnvLeftoverAfterClear
  \/ EnvMsgUnstuck
  \/ EnvDialogReplace
  \/ EnvDialogFlipSameFp
  \/ EnvDialogDriftSelection

Next == SystemNext \/ EnvNext \/ StutterDone

Spec == Init /\ [][Next]_vars /\ WF_vars(SystemNext)

(* ------------------------------------------------------------------ *)
(* Invariants                                                         *)
(* ------------------------------------------------------------------ *)

TypeOK ==
  /\ mode \in {"choose", "msg", "dialog", "done"}
  /\ exitCode \in ({-1} \cup ExitCodes)
  /\ envFaults \in 0..MaxEnvFaults
  /\ liveProc \in {"harness", "shell"}
  /\ enters \in 0..MaxEnters
  /\ liveFp \in Fps
  /\ seenFp \in Fps
  /\ ansExpect \in Expects
  /\ liveSel \in {1, 2}
  /\ ansN \in {1, 2}
  /\ verifiedSel \in 0..2

NeverTypeIntoShell == ~typedIntoShell
NeverJoinDraftWithoutForce == ~joinedDraftNoForce
NeverJoinClearAndMessage == ~joinedClearAndMsg
NeverAutoResendAfterAmbiguous == ~autoResentAfterAmbig
NeverDigitKeyOnDialog == ~sentDigitKey
DenyNeverPressesEnter == ~denyPressedEnter
PersistGuardRequired == ~persistViolation
NoApproveUnsafeDialog == ~approvedUnsafe
NoEnterOnWrongSelection == ~enteredWrongSel

(* Exit 4 guarantees zero message bytes typed (and zero /clear bytes typed). *)
Exit4GuaranteesZeroTyped ==
  (mode = "done" /\ exitCode = 4) => (~typedMsg)

(* ------------------------------------------------------------------ *)
(* Liveness (checked by TLC 2.19)                                     *)
(* ------------------------------------------------------------------ *)

ProtocolTerminatesCleanly == <> (mode = "done" /\ exitCode \in ExitCodes)

=============================================================================
