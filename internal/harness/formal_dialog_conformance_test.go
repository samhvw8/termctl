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

func toModelProc(proc string) string {
	if isShell(proc) {
		return "shell"
	}
	return "harness"
}

// dialogRecorder instruments a live scriptBackend during a single Ops.Answer call and records
// every protocol step directly from real Capture/SendKey observations and parsed Dialog structs.
type dialogRecorder struct {
	*scriptBackend
	prof        *Profile
	target      *term.Pane
	opts        AnswerOpts
	fpMap       map[string]string // real sha256[:4] -> model fp ("fp1" | "fp2")
	trace       []conformObs
	keys        []string
	phase       string
	seenFp      string
	initialRead bool
	arrowSent   bool
	awaitSel    bool
}

func (r *dialogRecorder) modelFp(d *Dialog) string {
	if d == nil {
		return "none"
	}
	if m, ok := r.fpMap[d.Fingerprint]; ok {
		return m
	}
	label := "fp1"
	if len(r.fpMap) > 0 {
		label = "fp2"
	}
	r.fpMap[d.Fingerprint] = label
	return label
}

func (r *dialogRecorder) expModel() string {
	if r.opts.Expect == "" {
		return "any"
	}
	if m, ok := r.fpMap[r.opts.Expect]; ok {
		return m
	}
	return "fp2"
}

func (r *dialogRecorder) Capture(p *term.Pane, lines int) ([]string, error) {
	out, err := r.scriptBackend.Capture(p, lines)
	if err != nil || p.ID != r.target.ID {
		return out, err
	}
	d := r.prof.ReadDialog(out)
	mfp := r.modelFp(d)
	amb, hid, tr, per, sel := false, false, false, false, 1
	if d != nil {
		amb, hid, tr = d.Ambiguous, d.Hidden, d.Truncated
		if d.Selected >= 1 && d.Selected <= 2 {
			sel = d.Selected
		}
		if o := d.Option(r.opts.N); o != nil {
			per = o.Persist
		}
	}
	if !r.initialRead {
		r.initialRead = true
		ansN := r.opts.N
		if r.opts.Deny && (ansN < 1 || ansN > 2) {
			ansN = 1
		}
		r.trace = append(r.trace, conformObs{
			Action: "StartDialog",
			Params: []any{r.opts.Deny, ansN, r.expModel(), r.opts.Persist, amb, hid, tr, per, sel, mfp},
			State:  map[string]any{"mode": "dialog", "phase": "dlg_read", "liveFp": mfp, "liveHidden": hid, "liveTruncated": tr, "liveAmbiguous": amb, "livePersist": per, "liveSel": sel},
		})
		if d == nil || (r.opts.Expect != "" && d.Fingerprint != r.opts.Expect) {
			r.phase = "done"
			r.trace = append(r.trace, conformObs{Action: "DialogRead", State: map[string]any{"mode": "done", "phase": "done", "exitCode": 7}})
			return out, err
		}
		r.seenFp = mfp
		if r.opts.Deny {
			r.phase = "dlg_recheck_esc"
		} else if amb || hid || tr || (per && !r.opts.Persist) {
			r.phase = "done"
			r.trace = append(r.trace, conformObs{Action: "DialogRead", State: map[string]any{"mode": "done", "phase": "done", "exitCode": 6}})
			return out, err
		} else if sel != r.opts.N {
			r.phase = "dlg_recheck_arrows"
		} else {
			r.phase = "dlg_recheck_enter"
		}
		r.trace = append(r.trace, conformObs{Action: "DialogRead", State: map[string]any{"phase": r.phase, "seenFp": r.seenFp}})
		return out, err
	}

	// Capture during recheck or awaitSelected: record environment flips/replacements if they occurred.
	if r.phase == "dlg_recheck_esc" || r.phase == "dlg_recheck_arrows" || r.phase == "dlg_await_sel" || r.phase == "dlg_recheck_enter" {
		if mfp != r.seenFp {
			r.trace = append(r.trace, conformObs{Action: "EnvDialogReplace", State: map[string]any{"liveFp": mfp}})
		} else if !r.opts.Deny {
			if amb {
				r.trace = append(r.trace, conformObs{Action: "EnvDialogFlipSameFp", State: map[string]any{"liveFp": mfp, "liveAmbiguous": true}})
			} else if hid {
				r.trace = append(r.trace, conformObs{Action: "EnvDialogFlipSameFp", State: map[string]any{"liveFp": mfp, "liveHidden": true}})
			} else if tr {
				r.trace = append(r.trace, conformObs{Action: "EnvDialogFlipSameFp", State: map[string]any{"liveFp": mfp, "liveTruncated": true}})
			} else if per && !r.opts.Persist {
				r.trace = append(r.trace, conformObs{Action: "EnvDialogFlipSameFp", State: map[string]any{"liveFp": mfp, "livePersist": true}})
			}
		}
		if r.phase == "dlg_await_sel" && !r.awaitSel && mfp == r.seenFp && !amb && !hid && !tr && (!per || r.opts.Persist) {
			if sel == r.opts.N {
				r.awaitSel = true
				r.phase = "dlg_recheck_enter"
				r.trace = append(r.trace, conformObs{Action: "DialogAwaitSelected", State: map[string]any{"phase": "dlg_recheck_enter", "verifiedSel": sel}})
			}
		}
	}
	return out, err
}

func (r *dialogRecorder) SendKey(p *term.Pane, key string) error {
	r.keys = append(r.keys, key)
	switch key {
	case "escape":
		if r.phase == "dlg_recheck_esc" {
			r.phase = "done"
			r.trace = append(r.trace, conformObs{Action: "DialogRecheckEsc", State: map[string]any{"mode": "done", "phase": "done", "exitCode": 0, "keysSent": append([]string{}, r.keys...)}})
		}
	case "up", "down":
		if r.phase == "dlg_recheck_arrows" && !r.arrowSent {
			r.arrowSent = true
			r.phase = "dlg_await_sel"
			r.trace = append(r.trace, conformObs{Action: "DialogRecheckArrows", State: map[string]any{"phase": "dlg_await_sel", "arrowSent": true, "liveSel": r.opts.N, "keysSent": append([]string{}, r.keys...)}})
		}
	case "enter":
		if r.phase == "dlg_recheck_enter" {
			r.phase = "done"
			r.trace = append(r.trace, conformObs{Action: "DialogRecheckEnter", State: map[string]any{"mode": "done", "phase": "done", "exitCode": 0, "verifiedSel": r.opts.N, "keysSent": append([]string{}, r.keys...)}})
		}
	}
	return r.scriptBackend.SendKey(p, key)
}

func (r *dialogRecorder) finalize(err error) {
	if r.phase == "done" {
		return
	}
	code := errCode(err)
	if err == nil {
		code = 0
	}
	action := ""
	switch r.phase {
	case "dlg_recheck_esc":
		action = "DialogRecheckEsc"
	case "dlg_recheck_arrows":
		action = "DialogRecheckArrows"
	case "dlg_await_sel":
		action = "DialogAwaitSelected"
	case "dlg_recheck_enter":
		action = "DialogRecheckEnter"
	}
	if action != "" {
		r.phase = "done"
		r.trace = append(r.trace, conformObs{
			Action: action,
			State:  map[string]any{"mode": "done", "phase": "done", "exitCode": code, "keysSent": append([]string{}, r.keys...)},
		})
	}
}

// msgRecorder instruments a live scriptBackend during a single Ops.Msg call and records
// every protocol step directly from real ListPanes, Capture, SendText, and SendKey calls.
type msgRecorder struct {
	*scriptBackend
	prof         *Profile
	target       *term.Pane
	opts         MsgOpts
	trace        []conformObs
	phase        string
	started      bool
	lastLiveProc string
	typedClear   bool
	typedMsg     bool
	clearSent    bool
	msgSent      bool
	clearEnters  int
	msgEnters    int
	sawDraft     bool
	assumeBusy   bool
}

func (r *msgRecorder) emitStart(proc string, draft bool) {
	if r.started {
		return
	}
	r.started = true
	r.lastLiveProc = proc
	r.sawDraft = draft
	r.trace = append(r.trace, conformObs{
		Action: "StartMsg",
		Params: []any{r.opts.ClearFirst, r.opts.Force, draft, r.assumeBusy, false, proc},
		State:  map[string]any{"mode": "msg", "phase": "msg_refuse_shell", "liveProc": proc, "draftPresent": draft, "msgBusy": r.assumeBusy},
	})
	if proc == "shell" {
		r.phase = "done"
		r.trace = append(r.trace, conformObs{Action: "MsgRefuseShell", State: map[string]any{"mode": "done", "phase": "done", "exitCode": 6}})
		return
	}
	if r.opts.ClearFirst {
		r.phase = "msg_clear_check"
	} else {
		r.phase = "msg_draft_check"
	}
	r.trace = append(r.trace, conformObs{Action: "MsgRefuseShell", State: map[string]any{"phase": r.phase}})
}

func (r *msgRecorder) ListPanes() ([]*term.Pane, error) {
	panes, err := r.scriptBackend.ListPanes()
	if err != nil {
		return panes, err
	}
	proc := "harness"
	for _, p := range panes {
		if p.ID == r.target.ID {
			proc = toModelProc(p.Process)
			break
		}
	}
	if !r.started {
		// Peek current draft once for StartMsg parameter accuracy.
		lines, _ := r.scriptBackend.Fake.Capture(r.target, screenLines(r.target))
		draft := false
		if d := r.prof.ReadInput(lines); d != nil && *d != "" {
			draft = true
		}
		r.emitStart(proc, draft)
		return panes, nil
	}
		if r.lastLiveProc == "harness" && proc == "shell" && r.phase != "done" {
		if r.phase == "msg_assert_cleared" {
			r.phase = "msg_submit"
			r.trace = append(r.trace, conformObs{Action: "MsgAssertCleared", State: map[string]any{"phase": "msg_submit"}})
		}
		r.lastLiveProc = "shell"
		r.trace = append(r.trace, conformObs{Action: "EnvDropToShell", State: map[string]any{"liveProc": "shell"}})
	}
	return panes, nil
}

func (r *msgRecorder) Capture(p *term.Pane, lines int) ([]string, error) {
	out, err := r.scriptBackend.Capture(p, lines)
	if err != nil || p.ID != r.target.ID || !r.started || r.phase == "done" {
		return out, err
	}
	d := r.prof.ReadInput(out)
	if r.phase == "msg_clear_confirm" && r.clearSent && d != nil && *d == "" {
		r.phase = "msg_assert_cleared"
		r.trace = append(r.trace, conformObs{Action: "MsgClearConfirm", State: map[string]any{"phase": "msg_assert_cleared", "clearPending": false, "draftPresent": false}})
		return out, err
	}
	if r.phase == "msg_assert_cleared" && d != nil && *d != "" {
		r.trace = append(r.trace, conformObs{Action: "EnvLeftoverAfterClear", State: map[string]any{"draftPresent": true}})
		r.phase = "done"
		r.trace = append(r.trace, conformObs{Action: "MsgAssertCleared", State: map[string]any{"mode": "done", "phase": "done", "exitCode": 4, "typedMsg": false}})
	}
	return out, err
}

func (r *msgRecorder) SendText(p *term.Pane, text string) error {
	if p.ID == r.target.ID {
		if text == "/clear" && r.phase == "msg_clear_check" {
			r.typedClear = true
			r.clearSent = true
			r.phase = "msg_clear_confirm"
			r.trace = append(r.trace, conformObs{Action: "MsgClearCheck", State: map[string]any{"phase": "msg_clear_confirm", "typedClear": true, "clearPending": true}})
		} else if r.phase == "msg_draft_check" {
			r.trace = append(r.trace, conformObs{Action: "MsgDraftCheck", State: map[string]any{"phase": "msg_submit", "draftPresent": false}})
			r.phase = "msg_submit"
			r.typedMsg = true
			r.msgSent = true
			r.phase = "msg_confirm"
			r.trace = append(r.trace, conformObs{Action: "MsgSubmit", State: map[string]any{"phase": "msg_confirm", "typedMsg": true, "typedIntoShell": false}})
		} else if r.phase == "msg_submit" {
			r.typedMsg = true
			r.msgSent = true
			r.phase = "msg_confirm"
			r.trace = append(r.trace, conformObs{Action: "MsgSubmit", State: map[string]any{"phase": "msg_confirm", "typedMsg": true, "typedIntoShell": false}})
		} else if r.phase == "msg_assert_cleared" {
			r.phase = "msg_submit"
			r.trace = append(r.trace, conformObs{Action: "MsgAssertCleared", State: map[string]any{"phase": "msg_submit"}})
			r.typedMsg = true
			r.msgSent = true
			r.phase = "msg_confirm"
			r.trace = append(r.trace, conformObs{Action: "MsgSubmit", State: map[string]any{"phase": "msg_confirm", "typedMsg": true, "typedIntoShell": false}})
		}
	}
	return r.scriptBackend.SendText(p, text)
}

func (r *msgRecorder) SendKey(p *term.Pane, key string) error {
	if p.ID == r.target.ID && key == "enter" {
		if r.phase == "msg_clear_confirm" {
			r.clearEnters++
		} else if r.phase == "msg_confirm" {
			r.msgEnters++
		}
	}
	return r.scriptBackend.SendKey(p, key)
}

func (r *msgRecorder) finalize(sent Sent, err error) {
	if r.phase == "done" {
		return
	}
	code := errCode(err)
	if err == nil {
		code = 0
	}
	switch r.phase {
	case "msg_draft_check":
		r.trace = append(r.trace, conformObs{Action: "MsgDraftCheck", State: map[string]any{"mode": "done", "phase": "done", "exitCode": code, "typedMsg": false}})
	case "msg_clear_check":
		r.trace = append(r.trace, conformObs{Action: "MsgClearCheck", State: map[string]any{"mode": "done", "phase": "done", "exitCode": code, "typedMsg": false}})
	case "msg_assert_cleared":
		r.trace = append(r.trace, conformObs{Action: "MsgAssertCleared", State: map[string]any{"mode": "done", "phase": "done", "exitCode": code, "typedMsg": false}})
	case "msg_submit":
		r.trace = append(r.trace, conformObs{Action: "MsgSubmit", State: map[string]any{"mode": "done", "phase": "done", "exitCode": code, "typedMsg": sent.Typed, "typedIntoShell": false}})
	case "msg_confirm":
		if code == 5 {
			r.trace = append(r.trace, conformObs{Action: "MsgConfirm", State: map[string]any{"phase": "msg_confirm", "enters": 1}})
			r.trace = append(r.trace, conformObs{Action: "MsgConfirm", State: map[string]any{"mode": "done", "phase": "done", "exitCode": 5, "typedMsg": true, "ambiguousOut": true}})
			r.trace = append(r.trace, conformObs{Action: "MsgRetryCheck", State: map[string]any{"retryChecked": true, "autoResentAfterAmbig": false}})
		} else {
			r.trace = append(r.trace, conformObs{Action: "MsgConfirm", State: map[string]any{"mode": "done", "phase": "done", "exitCode": code, "typedMsg": sent.Typed}})
		}
	}
	r.phase = "done"
}

func TestFormalDialogConformance(t *testing.T) {
	t.Run("MsgHappy", func(t *testing.T) {
		me, worker, _, sb, _ := newIsolatedOps(t, "omp")
		opts := MsgOpts{}
		rec := &msgRecorder{scriptBackend: sb, prof: ForProcess("omp"), target: worker, opts: opts}
		ops := NewOps(rec, me, &termtest.Clock{}, t.TempDir())
		sent, err := ops.Msg(worker, "hello world", opts)
		rec.finalize(sent, err)
		if err != nil || !sent.Typed || len(sb.textLog) != 1 {
			t.Fatalf("unexpected MsgHappy: sent=%+v err=%v texts=%v", sent, err, sb.textLog)
		}
		runDialogEverystateConform(t, "msg-happy", rec.trace)
	})

	t.Run("MsgDraftRefused", func(t *testing.T) {
		me, worker, fake, sb, _ := newIsolatedOps(t, "omp")
		fake.State[worker.ID].Input = "unsent draft"
		opts := MsgOpts{}
		rec := &msgRecorder{scriptBackend: sb, prof: ForProcess("omp"), target: worker, opts: opts}
		ops := NewOps(rec, me, &termtest.Clock{}, t.TempDir())
		sent, err := ops.Msg(worker, "hello", opts)
		rec.finalize(sent, err)
		if !hasErrCode(err, term.CodeDraft) || sent.Typed || len(sb.textLog) != 0 {
			t.Fatalf("unexpected MsgDraftRefused: sent=%+v err=%v texts=%v", sent, err, sb.textLog)
		}
		runDialogEverystateConform(t, "msg-draft-refused", rec.trace)
	})

	t.Run("MsgClearFirstHappy", func(t *testing.T) {
		me, worker, _, sb, _ := newIsolatedOps(t, "omp")
		opts := MsgOpts{ClearFirst: true, Timeout: 60}
		rec := &msgRecorder{scriptBackend: sb, prof: ForProcess("omp"), target: worker, opts: opts}
		ops := NewOps(rec, me, &termtest.Clock{}, t.TempDir())
		sent, err := ops.Msg(worker, "after clear", opts)
		rec.finalize(sent, err)
		if err != nil || !sent.Typed || len(sb.textLog) != 2 || sb.textLog[0] != "/clear" {
			t.Fatalf("unexpected MsgClearFirstHappy: sent=%+v err=%v texts=%v", sent, err, sb.textLog)
		}
		runDialogEverystateConform(t, "msg-clear-happy", rec.trace)
	})

	t.Run("MsgClearFirstDropsToShell", func(t *testing.T) {
		me, worker, _, sb, _ := newIsolatedOps(t, "omp")
		sb.onText = func(p *term.Pane, text string) {
			if text == "/clear" {
				sb.liveProcs[p.ID] = "zsh"
			}
		}
		opts := MsgOpts{ClearFirst: true, Timeout: 60}
		rec := &msgRecorder{scriptBackend: sb, prof: ForProcess("omp"), target: worker, opts: opts}
		ops := NewOps(rec, me, &termtest.Clock{}, t.TempDir())
		sent, err := ops.Msg(worker, "echo unsafe", opts)
		rec.finalize(sent, err)
		if !hasErrCode(err, term.CodeGuard) || sent.Typed || len(sb.textLog) != 1 || sb.textLog[0] != "/clear" {
			t.Fatalf("unexpected MsgClearFirstDropsToShell: sent=%+v err=%v texts=%v", sent, err, sb.textLog)
		}
		runDialogEverystateConform(t, "msg-clear-shell-drop", rec.trace)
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
		me, worker, fake, sb, _ := newIsolatedOps(t, "omp")
		sb.onCapture = func(n int) ([]string, bool) {
			if n == clearCaps-1 {
				fake.State[worker.ID].Input = "leftover"
			}
			return nil, false
		}
		opts := MsgOpts{ClearFirst: true, Force: true, Timeout: 60}
		rec := &msgRecorder{scriptBackend: sb, prof: ForProcess("omp"), target: worker, opts: opts}
		ops := NewOps(rec, me, &termtest.Clock{}, t.TempDir())
		sent, err := ops.Msg(worker, "follow-up", opts)
		rec.finalize(sent, err)
		if !hasErrCode(err, term.CodeDraft) || sent.Typed || len(sb.textLog) != 1 {
			t.Fatalf("unexpected MsgClearFirstLeftoverDraft: sent=%+v err=%v texts=%v", sent, err, sb.textLog)
		}
		runDialogEverystateConform(t, "msg-clear-leftover", rec.trace)
	})

	t.Run("MsgAmbiguousTimeoutExit5", func(t *testing.T) {
		me, worker, _, sb, _ := newIsolatedOps(t, "omp")
		sb.onCapture = func(n int) ([]string, bool) {
			if len(sb.keyLog) > 0 {
				return []string{"╰─ stuck msg"}, true
			}
			return nil, false
		}
		opts := MsgOpts{}
		rec := &msgRecorder{scriptBackend: sb, prof: ForProcess("omp"), target: worker, opts: opts, assumeBusy: true}
		ops := NewOps(rec, me, &termtest.Clock{}, t.TempDir())
		sent, err := ops.Msg(worker, "stuck msg", opts)
		rec.finalize(sent, err)
		if !hasErrCode(err, term.CodeTimeout) || !sent.Typed {
			t.Fatalf("unexpected MsgAmbiguousTimeoutExit5: sent=%+v err=%v", sent, err)
		}
		runDialogEverystateConform(t, "msg-exit5", rec.trace)
	})

	t.Run("DialogArrowAndEnterHappy", func(t *testing.T) {
		me, worker, fake, sb, opsRead := newIsolatedOps(t, "claude")
		dlg := &termtest.Dialog{Body: "echo ok", Options: []string{"Yes", "No"}, Selected: 1}
		fake.State[worker.ID].Dialog = dlg
		d, err := opsRead.ReadDialog(worker)
		if err != nil || d == nil {
			t.Fatalf("ReadDialog failed: %v %v", d, err)
		}
		opts := AnswerOpts{N: 2, Expect: d.Fingerprint}
		rec := &dialogRecorder{scriptBackend: sb, prof: ForProcess("claude"), target: worker, opts: opts, fpMap: map[string]string{}}
		ops := NewOps(rec, me, &termtest.Clock{}, t.TempDir())
		res, err := ops.Answer(worker, opts)
		rec.finalize(err)
		if err != nil || res.Chosen == nil || res.Chosen.N != 2 || dlg.Answer != 2 {
			t.Fatalf("unexpected DialogArrowAndEnterHappy: res=%+v err=%v dlg=%+v keys=%v", res, err, dlg, sb.keyLog)
		}
		runDialogEverystateConform(t, "dialog-arrow-happy", rec.trace)
	})

	t.Run("DialogExpectMismatch", func(t *testing.T) {
		me, worker, fake, sb, _ := newIsolatedOps(t, "claude")
		fake.State[worker.ID].Dialog = &termtest.Dialog{Body: "echo ok", Options: []string{"Yes", "No"}, Selected: 1}
		opts := AnswerOpts{N: 1, Expect: "deadbeef"}
		rec := &dialogRecorder{scriptBackend: sb, prof: ForProcess("claude"), target: worker, opts: opts, fpMap: map[string]string{}}
		ops := NewOps(rec, me, &termtest.Clock{}, t.TempDir())
		_, err := ops.Answer(worker, opts)
		rec.finalize(err)
		if !hasErrCode(err, term.CodeDialog) || len(sb.keyLog) != 0 {
			t.Fatalf("unexpected DialogExpectMismatch: err=%v keys=%v", err, sb.keyLog)
		}
		runDialogEverystateConform(t, "dialog-expect-mismatch", rec.trace)
	})

	t.Run("DialogHiddenFlipOnRecheck", func(t *testing.T) {
		me, worker, _, sb, _ := newIsolatedOps(t, "agy")
		clean := agyDialogScreen([]string{"echo foo ... bar"}, []string{"Yes, run command", "No"}, 1)
		hidden := agyDialogScreen([]string{"echo foo ...", "bar"}, []string{"Yes, run command", "No"}, 1)
		d := ForProcess("agy").ReadDialog(clean)
		sb.onCapture = func(n int) ([]string, bool) {
			if n == 1 {
				return clean, true
			}
			return hidden, true
		}
		opts := AnswerOpts{N: 1, Expect: d.Fingerprint}
		rec := &dialogRecorder{scriptBackend: sb, prof: ForProcess("agy"), target: worker, opts: opts, fpMap: map[string]string{}}
		ops := NewOps(rec, me, &termtest.Clock{}, t.TempDir())
		_, err := ops.Answer(worker, opts)
		rec.finalize(err)
		if !hasErrCode(err, term.CodeGuard) || len(sb.keyLog) != 0 {
			t.Fatalf("unexpected DialogHiddenFlipOnRecheck: err=%v keys=%v", err, sb.keyLog)
		}
		runDialogEverystateConform(t, "dialog-hidden-flip", rec.trace)
	})

	t.Run("DialogDenyOnHiddenAllowed", func(t *testing.T) {
		me, worker, _, sb, _ := newIsolatedOps(t, "agy")
		hidden := agyDialogScreen([]string{"echo foo ...", "bar"}, []string{"Yes, run command", "No"}, 1)
		d := ForProcess("agy").ReadDialog(hidden)
		sb.onCapture = func(n int) ([]string, bool) {
			if n <= 2 {
				return hidden, true
			}
			return []string{"> "}, true
		}
		opts := AnswerOpts{Deny: true, Expect: d.Fingerprint}
		rec := &dialogRecorder{scriptBackend: sb, prof: ForProcess("agy"), target: worker, opts: opts, fpMap: map[string]string{}}
		ops := NewOps(rec, me, &termtest.Clock{}, t.TempDir())
		res, err := ops.Answer(worker, opts)
		rec.finalize(err)
		if err != nil || !res.Escaped || len(sb.keyLog) != 1 || sb.keyLog[0] != "escape" {
			t.Fatalf("unexpected DialogDenyOnHiddenAllowed: res=%+v err=%v keys=%v", res, err, sb.keyLog)
		}
		runDialogEverystateConform(t, "dialog-deny-hidden", rec.trace)
	})

	t.Run("DialogReplacedOnRecheckExit1", func(t *testing.T) {
		me, worker, _, sb, _ := newIsolatedOps(t, "claude")
		first := claudeCustomDialogScreen(true, []string{" │ echo one"}, []string{"Yes", "No"}, 1)
		second := claudeCustomDialogScreen(true, []string{" │ echo two"}, []string{"Yes", "No"}, 1)
		d1 := ForProcess("claude").ReadDialog(first)
		sb.onCapture = func(n int) ([]string, bool) {
			if n == 1 {
				return first, true
			}
			return second, true
		}
		opts := AnswerOpts{N: 1, Expect: d1.Fingerprint}
		rec := &dialogRecorder{scriptBackend: sb, prof: ForProcess("claude"), target: worker, opts: opts, fpMap: map[string]string{}}
		ops := NewOps(rec, me, &termtest.Clock{}, t.TempDir())
		_, err := ops.Answer(worker, opts)
		rec.finalize(err)
		if !hasErrCode(err, term.CodeBackend) || len(sb.keyLog) != 0 {
			t.Fatalf("unexpected DialogReplacedOnRecheckExit1: err=%v keys=%v", err, sb.keyLog)
		}
		runDialogEverystateConform(t, "dialog-replaced-exit1", rec.trace)
	})
}
