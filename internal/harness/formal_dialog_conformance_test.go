package harness

import (
	"encoding/json"
	"os"
	"os/exec"
	"path/filepath"
	"testing"

	"github.com/samhvw8/termctl/internal/term"
	"github.com/samhvw8/termctl/internal/termtest"
)

type conformObs struct {
	Action string         `json:"action,omitempty"`
	Params []any          `json:"params,omitempty"`
	State  map[string]any `json:"state,omitempty"`
}

func runDialogEverystateConform(t *testing.T, name string, trace []conformObs) {
	t.Helper()
	bin, err := exec.LookPath("everystate")
	if err != nil {
		if os.Getenv("TERMCTL_FORMAL_STRICT") == "1" {
			t.Fatalf("TERMCTL_FORMAL_STRICT=1 but everystate not found in PATH: %v", err)
		}
		t.Skipf("everystate not installed: %v", err)
	}
	tracePath := filepath.Join(t.TempDir(), name+".jsonl")
	f, err := os.Create(tracePath)
	if err != nil {
		t.Fatal(err)
	}
	enc := json.NewEncoder(f)
	for _, obs := range trace {
		if err := enc.Encode(obs); err != nil {
			_ = f.Close()
			t.Fatal(err)
		}
	}
	if err := f.Close(); err != nil {
		t.Fatal(err)
	}
	cfg := filepath.Join("..", "..", "formal", "tla", "SubmitAndDialogProtocol.cfg")
	spec := filepath.Join("..", "..", "formal", "tla", "SubmitAndDialogProtocol.tla")
	cmd := exec.Command(bin, "conform", "-config", cfg, "-trace", tracePath, spec)
	out, err := cmd.CombinedOutput()
	if err != nil {
		t.Fatalf("everystate conform %s failed: %v\n%s", name, err, string(out))
	}
}

func TestFormalDialogConformance(t *testing.T) {
	t.Run("MsgHappy", func(t *testing.T) {
		_, worker, _, sb, ops := newIsolatedOps(t, "omp")
		sent, err := ops.Msg(worker, "hello world", MsgOpts{})
		if err != nil || !sent.Typed || len(sb.textLog) != 1 {
			t.Fatalf("unexpected MsgHappy: sent=%+v err=%v texts=%v", sent, err, sb.textLog)
		}
		runDialogEverystateConform(t, "msg-happy", []conformObs{
			{Action: "StartMsg", Params: []any{false, false, false, false, false, "harness"}, State: map[string]any{"mode": "msg", "phase": "msg_refuse_shell", "exitCode": -1}},
			{Action: "MsgRefuseShell", State: map[string]any{"phase": "msg_draft_check"}},
			{Action: "MsgDraftCheck", State: map[string]any{"phase": "msg_submit"}},
			{Action: "MsgSubmit", State: map[string]any{"phase": "msg_confirm", "typedMsg": true}},
			{Action: "MsgConfirm", State: map[string]any{"mode": "done", "phase": "done", "exitCode": 0, "typedMsg": true}},
		})
	})

	t.Run("MsgDraftRefused", func(t *testing.T) {
		_, worker, fake, sb, ops := newIsolatedOps(t, "omp")
		fake.State[worker.ID].Input = "unsent draft"
		sent, err := ops.Msg(worker, "hello", MsgOpts{})
		if !hasErrCode(err, term.CodeDraft) || sent.Typed || len(sb.textLog) != 0 {
			t.Fatalf("unexpected MsgDraftRefused: sent=%+v err=%v texts=%v", sent, err, sb.textLog)
		}
		runDialogEverystateConform(t, "msg-draft-refused", []conformObs{
			{Action: "StartMsg", Params: []any{false, false, true, false, false, "harness"}, State: map[string]any{"mode": "msg", "phase": "msg_refuse_shell", "draftPresent": true}},
			{Action: "MsgRefuseShell", State: map[string]any{"phase": "msg_draft_check"}},
			{Action: "MsgDraftCheck", State: map[string]any{"mode": "done", "phase": "done", "exitCode": 4, "typedMsg": false}},
		})
	})

	t.Run("MsgClearFirstHappy", func(t *testing.T) {
		_, worker, _, sb, ops := newIsolatedOps(t, "omp")
		sent, err := ops.Msg(worker, "after clear", MsgOpts{ClearFirst: true, Timeout: 60})
		if err != nil || !sent.Typed || len(sb.textLog) != 2 || sb.textLog[0] != "/clear" {
			t.Fatalf("unexpected MsgClearFirstHappy: sent=%+v err=%v texts=%v", sent, err, sb.textLog)
		}
		runDialogEverystateConform(t, "msg-clear-happy", []conformObs{
			{Action: "StartMsg", Params: []any{true, false, false, false, false, "harness"}, State: map[string]any{"mode": "msg", "phase": "msg_refuse_shell"}},
			{Action: "MsgRefuseShell", State: map[string]any{"phase": "msg_clear_check"}},
			{Action: "MsgClearCheck", State: map[string]any{"phase": "msg_clear_confirm", "typedClear": true}},
			{Action: "MsgClearConfirm", State: map[string]any{"phase": "msg_assert_cleared", "clearPending": false}},
			{Action: "MsgAssertCleared", State: map[string]any{"phase": "msg_submit"}},
			{Action: "MsgSubmit", State: map[string]any{"phase": "msg_confirm", "typedMsg": true}},
			{Action: "MsgConfirm", State: map[string]any{"mode": "done", "phase": "done", "exitCode": 0, "typedMsg": true}},
		})
	})

	t.Run("MsgClearFirstDropsToShell", func(t *testing.T) {
		_, worker, _, sb, ops := newIsolatedOps(t, "omp")
		sb.onText = func(p *term.Pane, text string) {
			if text == "/clear" {
				sb.liveProcs[p.ID] = "zsh"
			}
		}
		sent, err := ops.Msg(worker, "echo unsafe", MsgOpts{ClearFirst: true, Timeout: 60})
		if !hasErrCode(err, term.CodeGuard) || sent.Typed || len(sb.textLog) != 1 || sb.textLog[0] != "/clear" {
			t.Fatalf("unexpected MsgClearFirstDropsToShell: sent=%+v err=%v texts=%v", sent, err, sb.textLog)
		}
		runDialogEverystateConform(t, "msg-clear-shell-drop", []conformObs{
			{Action: "StartMsg", Params: []any{true, false, false, false, false, "harness"}, State: map[string]any{"mode": "msg", "phase": "msg_refuse_shell"}},
			{Action: "MsgRefuseShell", State: map[string]any{"phase": "msg_clear_check"}},
			{Action: "MsgClearCheck", State: map[string]any{"phase": "msg_clear_confirm", "typedClear": true}},
			{Action: "MsgClearConfirm", State: map[string]any{"phase": "msg_assert_cleared"}},
			{Action: "MsgAssertCleared", State: map[string]any{"phase": "msg_submit"}},
			{Action: "EnvDropToShell", State: map[string]any{"liveProc": "shell"}},
			{Action: "MsgSubmit", State: map[string]any{"mode": "done", "phase": "done", "exitCode": 6, "typedMsg": false, "typedIntoShell": false}},
		})
	})

	t.Run("MsgClearFirstLeftoverDraft", func(t *testing.T) {
		_, wProbe, _, sbProbe, opsProbe := newIsolatedOps(t, "omp")
		clearCaps := 0
		sbProbe.onText = func(p *term.Pane, text string) {
			if text == "follow-up — fake:1 via harness-ops" {
				clearCaps = sbProbe.capCount
			}
		}
		if _, err := opsProbe.Msg(wProbe, "follow-up", MsgOpts{ClearFirst: true, Force: true, Timeout: 60}); err != nil {
			t.Fatal(err)
		}
		_, worker, fake, sb, ops := newIsolatedOps(t, "omp")
		sb.onCapture = func(n int) ([]string, bool) {
			if n == clearCaps-1 {
				fake.State[worker.ID].Input = "leftover"
			}
			return nil, false
		}
		sent, err := ops.Msg(worker, "follow-up", MsgOpts{ClearFirst: true, Force: true, Timeout: 60})
		if !hasErrCode(err, term.CodeDraft) || sent.Typed || len(sb.textLog) != 1 {
			t.Fatalf("unexpected MsgClearFirstLeftoverDraft: sent=%+v err=%v texts=%v", sent, err, sb.textLog)
		}
		runDialogEverystateConform(t, "msg-clear-leftover", []conformObs{
			{Action: "StartMsg", Params: []any{true, true, false, false, false, "harness"}, State: map[string]any{"mode": "msg", "phase": "msg_refuse_shell"}},
			{Action: "MsgRefuseShell", State: map[string]any{"phase": "msg_clear_check"}},
			{Action: "MsgClearCheck", State: map[string]any{"phase": "msg_clear_confirm", "typedClear": true}},
			{Action: "MsgClearConfirm", State: map[string]any{"phase": "msg_assert_cleared"}},
			{Action: "EnvLeftoverAfterClear", State: map[string]any{"draftPresent": true}},
			{Action: "MsgAssertCleared", State: map[string]any{"mode": "done", "phase": "done", "exitCode": 4, "typedMsg": false}},
		})
	})

	t.Run("MsgAmbiguousTimeoutExit5", func(t *testing.T) {
		_, worker, _, sb, ops := newIsolatedOps(t, "omp")
		// Leave typed text on input line across all Enter retries.
		sb.onCapture = func(n int) ([]string, bool) {
			if len(sb.keyLog) > 0 {
				return []string{"╰─ stuck msg"}, true
			}
			return nil, false
		}
		sent, err := ops.Msg(worker, "stuck msg", MsgOpts{})
		if !hasErrCode(err, term.CodeTimeout) || !sent.Typed {
			t.Fatalf("unexpected MsgAmbiguousTimeoutExit5: sent=%+v err=%v", sent, err)
		}
		runDialogEverystateConform(t, "msg-exit5", []conformObs{
			{Action: "StartMsg", Params: []any{false, false, false, true, false, "harness"}, State: map[string]any{"mode": "msg", "phase": "msg_refuse_shell", "msgBusy": true}},
			{Action: "MsgRefuseShell", State: map[string]any{"phase": "msg_draft_check"}},
			{Action: "MsgDraftCheck", State: map[string]any{"phase": "msg_submit"}},
			{Action: "MsgSubmit", State: map[string]any{"phase": "msg_confirm", "typedMsg": true, "enters": 0}},
			{Action: "MsgConfirm", State: map[string]any{"phase": "msg_confirm", "enters": 1}},
			{Action: "MsgConfirm", State: map[string]any{"mode": "done", "phase": "done", "exitCode": 5, "typedMsg": true, "ambiguousOut": true}},
		})
	})

	t.Run("DialogArrowAndEnterHappy", func(t *testing.T) {
		_, worker, fake, sb, ops := newIsolatedOps(t, "claude")
		dlg := &termtest.Dialog{Body: "echo ok", Options: []string{"Yes", "No"}, Selected: 1}
		fake.State[worker.ID].Dialog = dlg
		d, err := ops.ReadDialog(worker)
		if err != nil || d == nil {
			t.Fatalf("ReadDialog failed: %v %v", d, err)
		}
		res, err := ops.Answer(worker, AnswerOpts{N: 2, Expect: d.Fingerprint})
		if err != nil || res.Chosen == nil || res.Chosen.N != 2 || dlg.Answer != 2 {
			t.Fatalf("unexpected DialogArrowAndEnterHappy: res=%+v err=%v dlg=%+v keys=%v", res, err, dlg, sb.keyLog)
		}
		runDialogEverystateConform(t, "dialog-arrow-happy", []conformObs{
			{Action: "StartDialog", Params: []any{false, 2, "fp1", false, false, false, false, false, 1, "fp1"}, State: map[string]any{"mode": "dialog", "phase": "dlg_read"}},
			{Action: "DialogRead", State: map[string]any{"phase": "dlg_recheck_arrows", "seenFp": "fp1"}},
			{Action: "DialogRecheckArrows", State: map[string]any{"phase": "dlg_await_sel", "arrowSent": true, "liveSel": 2}},
			{Action: "DialogAwaitSelected", State: map[string]any{"phase": "dlg_recheck_enter", "verifiedSel": 2}},
			{Action: "DialogRecheckEnter", State: map[string]any{"mode": "done", "phase": "done", "exitCode": 0, "verifiedSel": 2, "enteredWrongSel": false}},
		})
	})

	t.Run("DialogExpectMismatch", func(t *testing.T) {
		_, worker, fake, sb, ops := newIsolatedOps(t, "claude")
		fake.State[worker.ID].Dialog = &termtest.Dialog{Body: "echo ok", Options: []string{"Yes", "No"}, Selected: 1}
		_, err := ops.Answer(worker, AnswerOpts{N: 1, Expect: "deadbeef"})
		if !hasErrCode(err, term.CodeDialog) || len(sb.keyLog) != 0 {
			t.Fatalf("unexpected DialogExpectMismatch: err=%v keys=%v", err, sb.keyLog)
		}
		runDialogEverystateConform(t, "dialog-expect-mismatch", []conformObs{
			{Action: "StartDialog", Params: []any{false, 1, "fp2", false, false, false, false, false, 1, "fp1"}, State: map[string]any{"mode": "dialog", "phase": "dlg_read"}},
			{Action: "DialogRead", State: map[string]any{"mode": "done", "phase": "done", "exitCode": 7}},
		})
	})

	t.Run("DialogHiddenFlipOnRecheck", func(t *testing.T) {
		_, worker, _, sb, ops := newIsolatedOps(t, "agy")
		clean := agyDialogScreen([]string{"echo foo ... bar"}, []string{"Yes, run command", "No"}, 1)
		hidden := agyDialogScreen([]string{"echo foo ...", "bar"}, []string{"Yes, run command", "No"}, 1)
		d := ForProcess("agy").ReadDialog(clean)
		sb.onCapture = func(n int) ([]string, bool) {
			if n == 1 {
				return clean, true
			}
			return hidden, true
		}
		_, err := ops.Answer(worker, AnswerOpts{N: 1, Expect: d.Fingerprint})
		if !hasErrCode(err, term.CodeGuard) || len(sb.keyLog) != 0 {
			t.Fatalf("unexpected DialogHiddenFlipOnRecheck: err=%v keys=%v", err, sb.keyLog)
		}
		runDialogEverystateConform(t, "dialog-hidden-flip", []conformObs{
			{Action: "StartDialog", Params: []any{false, 1, "fp1", false, false, false, false, false, 1, "fp1"}, State: map[string]any{"mode": "dialog", "phase": "dlg_read"}},
			{Action: "DialogRead", State: map[string]any{"phase": "dlg_recheck_enter", "seenFp": "fp1"}},
			{Action: "EnvDialogFlipSameFp", State: map[string]any{"liveHidden": true, "liveFp": "fp1"}},
			{Action: "DialogRecheckEnter", State: map[string]any{"mode": "done", "phase": "done", "exitCode": 6, "approvedUnsafe": false}},
		})
	})

	t.Run("DialogDenyOnHiddenAllowed", func(t *testing.T) {
		_, worker, _, sb, ops := newIsolatedOps(t, "agy")
		hidden := agyDialogScreen([]string{"echo foo ...", "bar"}, []string{"Yes, run command", "No"}, 1)
		d := ForProcess("agy").ReadDialog(hidden)
		sb.onCapture = func(n int) ([]string, bool) {
			if n <= 2 {
				return hidden, true
			}
			return []string{"> "}, true
		}
		res, err := ops.Answer(worker, AnswerOpts{Deny: true, Expect: d.Fingerprint})
		if err != nil || !res.Escaped || len(sb.keyLog) != 1 || sb.keyLog[0] != "escape" {
			t.Fatalf("unexpected DialogDenyOnHiddenAllowed: res=%+v err=%v keys=%v", res, err, sb.keyLog)
		}
		runDialogEverystateConform(t, "dialog-deny-hidden", []conformObs{
			{Action: "StartDialog", Params: []any{true, 1, "fp1", false, false, true, false, false, 1, "fp1"}, State: map[string]any{"mode": "dialog", "phase": "dlg_read", "liveHidden": true}},
			{Action: "DialogRead", State: map[string]any{"phase": "dlg_recheck_esc", "seenFp": "fp1"}},
			{Action: "DialogRecheckEsc", State: map[string]any{"mode": "done", "phase": "done", "exitCode": 0, "denyPressedEnter": false}},
		})
	})
}
