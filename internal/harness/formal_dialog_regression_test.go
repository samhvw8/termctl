package harness

import (
	"errors"
	"strings"
	"testing"

	"github.com/samhvw8/termctl/internal/term"
	"github.com/samhvw8/termctl/internal/termtest"
)

type scriptBackend struct {
	*termtest.Fake
	onCapture func(n int) ([]string, bool)
	onSendKey func(p *term.Pane, key string)
	onText    func(p *term.Pane, text string)
	capCount  int
	keyLog    []string
	textLog   []string
	liveProcs map[string]string
	listErr   error
	omitPane  string
}

func (s *scriptBackend) Capture(p *term.Pane, lines int) ([]string, error) {
	s.capCount++
	if s.onCapture != nil {
		if out, ok := s.onCapture(s.capCount); ok {
			return out, nil
		}
	}
	return s.Fake.Capture(p, lines)
}

func (s *scriptBackend) SendKey(p *term.Pane, key string) error {
	s.keyLog = append(s.keyLog, key)
	if s.onSendKey != nil {
		s.onSendKey(p, key)
	}
	return s.Fake.SendKey(p, key)
}

func (s *scriptBackend) SendText(p *term.Pane, text string) error {
	s.textLog = append(s.textLog, text)
	if s.onText != nil {
		s.onText(p, text)
	}
	return s.Fake.SendText(p, text)
}

func (s *scriptBackend) ListPanes() ([]*term.Pane, error) {
	if s.listErr != nil {
		return nil, s.listErr
	}
	panes, err := s.Fake.ListPanes()
	if err != nil {
		return nil, err
	}
	if len(s.liveProcs) == 0 && s.omitPane == "" {
		return panes, nil
	}
	out := make([]*term.Pane, 0, len(panes))
	for _, p := range panes {
		if p.ID == s.omitPane {
			continue
		}
		cp := *p
		if proc, ok := s.liveProcs[p.ID]; ok {
			cp.Process = proc
		}
		out = append(out, &cp)
	}
	return out, nil
}

func hasErrCode(err error, want int) bool {
	var te *term.Error
	return errors.As(err, &te) && te.Code == want
}

func agyDialogScreen(body []string, opts []string, selected int) []string {
	lines := []string{strings.Repeat("─", 40)}
	lines = append(lines, body...)
	lines = append(lines, "", "Run this command?")
	for i, opt := range opts {
		mark := "  "
		if i+1 == selected {
			mark = "> "
		}
		lines = append(lines, mark+string(rune('1'+i))+". "+opt)
	}
	lines = append(lines, "↑/↓ Navigate · enter Confirm · esc Cancel")
	return lines
}

func claudeCustomDialogScreen(withRule bool, body []string, opts []string, selected int) []string {
	var lines []string
	if withRule {
		lines = append(lines, strings.Repeat("─", 40))
	}
	lines = append(lines, " Bash command")
	lines = append(lines, body...)
	lines = append(lines, "", " Do you want to proceed?")
	for i, opt := range opts {
		mark := "  "
		if i+1 == selected {
			mark = "❯ "
		}
		lines = append(lines, mark+string(rune('1'+i))+". "+opt)
	}
	lines = append(lines, "Esc to cancel")
	return lines
}

func newIsolatedOps(t *testing.T, proc string) (*term.Pane, *term.Pane, *termtest.Fake, *scriptBackend, *Ops) {
	t.Helper()
	t.Setenv("TERMCTL_STATE_DIR", t.TempDir())
	me := termtest.MakePane(1, "lead", "Lead", "/w", "claude")
	me.IsSelf = true
	worker := termtest.MakePane(2, "worker", "Worker", "/w", proc)
	fake := termtest.New([]*term.Pane{me, worker}, me)
	sb := &scriptBackend{Fake: fake, liveProcs: map[string]string{}}
	ops := NewOps(sb, me, &termtest.Clock{}, t.TempDir())
	return me, worker, fake, sb, ops
}

func TestFormalReg_RecheckCatchesHiddenFlipSameFingerprint(t *testing.T) {
	_, worker, _, sb, ops := newIsolatedOps(t, "agy")
	screenClean := agyDialogScreen([]string{"echo foo ... bar"}, []string{"Yes, run command", "No"}, 1)
	screenHidden := agyDialogScreen([]string{"echo foo ...", "bar"}, []string{"Yes, run command", "No"}, 1)

	prof := ForProcess("agy")
	d1 := prof.ReadDialog(screenClean)
	d2 := prof.ReadDialog(screenHidden)
	if d1 == nil || d2 == nil {
		t.Fatalf("expected parsed agy dialogs, got d1=%v d2=%v", d1, d2)
	}
	if d1.Fingerprint != d2.Fingerprint {
		t.Fatalf("test precondition failed: expected same fingerprint, got %s vs %s", d1.Fingerprint, d2.Fingerprint)
	}
	if d1.Hidden || !d2.Hidden {
		t.Fatalf("test precondition failed: expected hidden false->true, got %v->%v", d1.Hidden, d2.Hidden)
	}

	sb.onCapture = func(n int) ([]string, bool) {
		if n == 1 {
			return screenClean, true
		}
		return screenHidden, true
	}
	_, err := ops.Answer(worker, AnswerOpts{N: 1, Expect: d1.Fingerprint})
	if !hasErrCode(err, term.CodeGuard) {
		t.Fatalf("expected CodeGuard (6) when Hidden flipped on recheck, got err=%v keys=%v", err, sb.keyLog)
	}
	if len(sb.keyLog) != 0 {
		t.Fatalf("expected no keys sent when Hidden flipped on recheck, got %v", sb.keyLog)
	}

	// Deny (Esc) must still succeed on the hidden dialog with matching fingerprint.
	sb.capCount = 0
	sb.keyLog = nil
	sb.onCapture = func(n int) ([]string, bool) {
		if n == 1 {
			return screenClean, true
		}
		if n == 2 {
			return screenHidden, true
		}
		return []string{"> "}, true
	}
	res, err := ops.Answer(worker, AnswerOpts{Deny: true, Expect: d1.Fingerprint})
	if err != nil || !res.Escaped {
		t.Fatalf("expected deny to succeed on hidden dialog, got res=%+v err=%v", res, err)
	}
	if len(sb.keyLog) != 1 || sb.keyLog[0] != "escape" {
		t.Fatalf("expected only escape key for deny, got %v", sb.keyLog)
	}
}

func TestFormalReg_RecheckCatchesHiddenFlipBeforeArrows(t *testing.T) {
	_, worker, _, sb, ops := newIsolatedOps(t, "agy")
	screenClean := agyDialogScreen([]string{"echo foo ... bar"}, []string{"Yes, run command", "Yes, proceed", "No"}, 1)
	screenHidden := agyDialogScreen([]string{"echo foo ...", "bar"}, []string{"Yes, run command", "Yes, proceed", "No"}, 1)

	prof := ForProcess("agy")
	d1 := prof.ReadDialog(screenClean)
	d2 := prof.ReadDialog(screenHidden)
	if d1 == nil || d2 == nil || d1.Fingerprint != d2.Fingerprint || d1.Hidden || !d2.Hidden {
		t.Fatalf("precondition failed: d1=%+v d2=%+v", d1, d2)
	}

	sb.onCapture = func(n int) ([]string, bool) {
		if n == 1 {
			return screenClean, true
		}
		return screenHidden, true
	}
	_, err := ops.Answer(worker, AnswerOpts{N: 2, Expect: d1.Fingerprint})
	if !hasErrCode(err, term.CodeGuard) {
		t.Fatalf("expected CodeGuard (6) before arrows when Hidden flipped, got err=%v keys=%v", err, sb.keyLog)
	}
	if len(sb.keyLog) != 0 {
		t.Fatalf("expected 0 arrow keys when Hidden flipped before arrows, got %v", sb.keyLog)
	}
}

func TestFormalReg_RecheckCatchesTruncatedFlipSameFingerprint(t *testing.T) {
	_, worker, _, sb, ops := newIsolatedOps(t, "claude")
	screenFull := claudeCustomDialogScreen(true, []string{" │ echo hi"}, []string{"Yes", "No"}, 1)
	screenTrunc := claudeCustomDialogScreen(false, []string{" │ echo hi"}, []string{"Yes", "No"}, 1)

	prof := ForProcess("claude")
	d1 := prof.ReadDialog(screenFull)
	d2 := prof.ReadDialog(screenTrunc)
	if d1 == nil || d2 == nil {
		t.Fatalf("precondition failed: d1=%+v d2=%+v", d1, d2)
	}
	if d1.Fingerprint != d2.Fingerprint {
		t.Fatalf("precondition failed: expected same fingerprint, got %s vs %s", d1.Fingerprint, d2.Fingerprint)
	}
	if d1.Truncated || !d2.Truncated {
		t.Fatalf("precondition failed: expected truncated false->true, got %v->%v", d1.Truncated, d2.Truncated)
	}

	sb.onCapture = func(n int) ([]string, bool) {
		if n == 1 {
			return screenFull, true
		}
		return screenTrunc, true
	}
	_, err := ops.Answer(worker, AnswerOpts{N: 1, Expect: d1.Fingerprint})
	if !hasErrCode(err, term.CodeGuard) {
		t.Fatalf("expected CodeGuard (6) when Truncated flipped on recheck, got err=%v keys=%v", err, sb.keyLog)
	}
	if len(sb.keyLog) != 0 {
		t.Fatalf("expected no keys sent when Truncated flipped on recheck, got %v", sb.keyLog)
	}
}

func TestFormalReg_RecheckCatchesPersistFlipSameFingerprint(t *testing.T) {
	_, worker, _, sb, ops := newIsolatedOps(t, "claude")
	screenOneShot := claudeCustomDialogScreen(true, []string{" │ echo hi"}, []string{"Yes, proceed", "No"}, 1)
	screenPersist := claudeCustomDialogScreen(true, []string{" │ echo hi"}, []string{"Yes,proceed", "No"}, 1)

	prof := ForProcess("claude")
	d1 := prof.ReadDialog(screenOneShot)
	d2 := prof.ReadDialog(screenPersist)
	if d1 == nil || d2 == nil {
		t.Fatalf("precondition failed: d1=%+v d2=%+v", d1, d2)
	}
	if d1.Fingerprint != d2.Fingerprint {
		t.Fatalf("precondition failed: expected same fingerprint, got %s vs %s", d1.Fingerprint, d2.Fingerprint)
	}
	if d1.Option(1).Persist || !d2.Option(1).Persist {
		t.Fatalf("precondition failed: expected persist false->true, got %v->%v", d1.Option(1).Persist, d2.Option(1).Persist)
	}

	sb.onCapture = func(n int) ([]string, bool) {
		if n == 1 {
			return screenOneShot, true
		}
		return screenPersist, true
	}
	_, err := ops.Answer(worker, AnswerOpts{N: 1, Expect: d1.Fingerprint, Persist: false})
	if !hasErrCode(err, term.CodeGuard) {
		t.Fatalf("expected CodeGuard (6) when Persist flipped on recheck without --persist, got err=%v keys=%v", err, sb.keyLog)
	}
	if len(sb.keyLog) != 0 {
		t.Fatalf("expected no keys sent when Persist flipped without --persist, got %v", sb.keyLog)
	}
}

func TestFormalReg_MsgClearFirstRefusesShellAfterClear(t *testing.T) {
	_, worker, _, sb, ops := newIsolatedOps(t, "claude")
	// Worker snapshot claims "claude", but the harness exits to "zsh" right after /clear is sent.
	sb.onText = func(p *term.Pane, text string) {
		if text == "/clear" {
			sb.liveProcs[p.ID] = "zsh"
		}
	}
	sent, err := ops.Msg(worker, "echo pwned", MsgOpts{ClearFirst: true, Timeout: 60})
	if !hasErrCode(err, term.CodeGuard) {
		t.Fatalf("expected CodeGuard (6) when harness dropped to shell after /clear, got sent=%+v err=%v texts=%v", sent, err, sb.textLog)
	}
	if sent.Typed {
		t.Fatalf("expected Typed=false when shell guard fired, got sent=%+v", sent)
	}
	for _, txt := range sb.textLog {
		if strings.Contains(txt, "echo pwned") {
			t.Fatalf("message was typed into shell after /clear: %v", sb.textLog)
		}
	}
}

func TestFormalReg_MsgForceRefusesStalePaneShell(t *testing.T) {
	_, worker, _, sb, ops := newIsolatedOps(t, "claude")
	// Caller holds a stale *term.Pane with Process="claude", while live ListPanes() reports "zsh".
	sb.liveProcs[worker.ID] = "zsh"
	sent, err := ops.Msg(worker, "echo pwned", MsgOpts{Force: true})
	if !hasErrCode(err, term.CodeGuard) {
		t.Fatalf("expected CodeGuard (6) for stale pane now at shell, got sent=%+v err=%v texts=%v keys=%v", sent, err, sb.textLog, sb.keyLog)
	}
	if sent.Typed || len(sb.textLog) != 0 || len(sb.keyLog) != 0 {
		t.Fatalf("expected nothing sent to shell, got sent=%+v texts=%v keys=%v", sent, sb.textLog, sb.keyLog)
	}
}

func TestFormalReg_MsgClearFirstLeftoverDraftExitCode4(t *testing.T) {
	// Even with --force, if leftover text appears on the input line right after /clear finishes WaitIdle
	// (when AssertCleared reads it), Msg must return exit 4 (CodeDraft) and never type the message.
	_, worker, fake, sb, ops := newIsolatedOps(t, "omp")
	// Count captures for a clean omp ClearFirst WaitIdle so we inject leftover text at AssertCleared.
	_, wProbe, _, sbProbe, opsProbe := newIsolatedOps(t, "omp")
	clearCaps := 0
	sbProbe.onText = func(p *term.Pane, text string) {
		if text == "follow-up — fake:1 via harness-ops" {
			clearCaps = sbProbe.capCount
		}
	}
	if _, err := opsProbe.Msg(wProbe, "follow-up", MsgOpts{ClearFirst: true, Force: true, Timeout: 60}); err != nil {
		t.Fatalf("probe ClearFirst failed: %v", err)
	}
	if clearCaps == 0 {
		t.Fatalf("probe did not observe follow-up text")
	}

	sb.onCapture = func(n int) ([]string, bool) {
		if n == clearCaps-1 {
			fake.State[worker.ID].Input = "leftover draft"
		}
		return nil, false
	}
	sent, err := ops.Msg(worker, "follow-up", MsgOpts{ClearFirst: true, Force: true, Timeout: 60})
	if !hasErrCode(err, term.CodeDraft) {
		t.Fatalf("expected CodeDraft (4) when leftover text remained after /clear with --force, got sent=%+v err=%v texts=%v", sent, err, sb.textLog)
	}
	if sent.Typed {
		t.Fatalf("expected Typed=false when AssertCleared refused, got sent=%+v", sent)
	}
	for _, txt := range sb.textLog {
		if strings.Contains(txt, "follow-up") {
			t.Fatalf("message was typed despite leftover draft after /clear: %v", sb.textLog)
		}
	}
}

func TestFormalReg_ResolveRefusesEmptyAndWhitespace(t *testing.T) {
	unlabeled := []*term.Pane{
		{ID: "fake:1", Backend: "fake", Native: "1", Label: "", Title: "Worker"},
	}
	labeled := []*term.Pane{
		{ID: "fake:1", Backend: "fake", Native: "1", Label: "alpha", Title: "Worker"},
	}
	for _, panes := range [][]*term.Pane{unlabeled, labeled} {
		for _, target := range []string{"", "   ", "\t\n"} {
			got, err := term.Resolve(panes, target)
			if !hasErrCode(err, term.CodeUsage) || got != nil {
				t.Fatalf("Resolve(panes, %q): expected CodeUsage (2) and nil pane, got pane=%+v err=%v", target, got, err)
			}
		}
	}
}

func TestFormalReg_RefuseShellLiveFailsClosedOnListError(t *testing.T) {
	_, worker, _, sb, ops := newIsolatedOps(t, "claude")
	sb.listErr = errors.New("socket hung")
	sent, err := ops.Msg(worker, "echo unsafe", MsgOpts{})
	if !hasErrCode(err, term.CodeBackend) || sent.Typed || len(sb.textLog) != 0 {
		t.Fatalf("expected CodeBackend (1) fail-closed on ListPanes error, got sent=%+v err=%v texts=%v", sent, err, sb.textLog)
	}
}

func TestFormalReg_RefuseShellLiveFailsClosedOnMissingPane(t *testing.T) {
	_, worker, _, sb, ops := newIsolatedOps(t, "claude")
	sb.omitPane = worker.ID
	sent, err := ops.Msg(worker, "echo unsafe", MsgOpts{})
	if !hasErrCode(err, term.CodeGuard) || sent.Typed || len(sb.textLog) != 0 {
		t.Fatalf("expected CodeGuard (6) fail-closed when pane missing from ListPanes, got sent=%+v err=%v texts=%v", sent, err, sb.textLog)
	}
}

func TestFormalReg_ClearInsideMsgChecksLiveShell(t *testing.T) {
	_, worker, _, sb, ops := newIsolatedOps(t, "omp")
	// Flip foreground process to zsh on the capture immediately before /clear submits (during assertAlone),
	// after Msg's initial refuseShellLive check already passed.
	sb.onCapture = func(n int) ([]string, bool) {
		if n == 1 {
			sb.liveProcs[worker.ID] = "zsh"
		}
		return nil, false
	}
	sent, err := ops.Msg(worker, "echo unsafe", MsgOpts{ClearFirst: true, Timeout: 60})
	if !hasErrCode(err, term.CodeGuard) || sent.Typed || len(sb.textLog) != 0 {
		t.Fatalf("expected CodeGuard (6) when shell appeared before /clear submit, got sent=%+v err=%v texts=%v", sent, err, sb.textLog)
	}
}
