package harness

import (
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/samhvw8/termctl/internal/term"
	"github.com/samhvw8/termctl/internal/termtest"
)

func TestInboxAskReplyDismissAndWait(t *testing.T) {
	t.Parallel()
	root := filepath.Join(t.TempDir(), "state")
	clk := &termtest.Clock{T: 2000}
	is := NewInboxStore(root, clk)

	o1, err := ParseAskOption("*Ship it:Merge and deploy", 1)
	if err != nil || !o1.Recommended || o1.Key != "1" || o1.Label != "Ship it" {
		t.Fatalf("ParseAskOption: %+v err=%v", o1, err)
	}
	o2, err := ParseAskOption("Hold:Wait for metrics", 2)
	if err != nil || o2.Recommended || o2.Key != "2" {
		t.Fatalf("ParseAskOption 2: %+v err=%v", o2, err)
	}

	a, err := is.Ask(AskOpts{
		Kind:     "decision",
		Risk:     "high",
		Title:    "Deploy v0.25?",
		Summary:  "All checks green.",
		Options:  []AskOption{o1, o2},
		Project:  "/repo/app",
		Pane:     "iterm2/11112222",
		Backend:  "iterm2",
		Harness:  "agy",
		Artifact: "reports/deploy/index.html",
	})
	if err != nil || a.Status != "pending" {
		t.Fatalf("Ask: %+v err=%v", a, err)
	}

	// Bad option pick returns CodeUsage.
	if _, err := is.Reply(a.ID, ReplyOpts{Pick: "9"}); !isCode(err, term.CodeUsage) {
		t.Fatalf("expected CodeUsage for invalid pick, got %v", err)
	}

	// Valid reply resolves item and produces clean wake-up notice.
	clk.T += 10
	ans, err := is.Reply(a.ID, ReplyOpts{Pick: "1", Text: "go ahead", By: "sam"})
	if err != nil || ans.Status != "answered" || ans.Answer.Action != "Ship it" {
		t.Fatalf("Reply: %+v err=%v", ans, err)
	}
	if notice := FormatReplyNotice(ans); !strings.Contains(notice, a.ID) || !strings.Contains(notice, "Ship it") || !strings.Contains(notice, "go ahead") {
		t.Fatalf("unexpected notice: %q", notice)
	}

	// Double-reply without force is refused.
	if _, err := is.Reply(a.ID, ReplyOpts{Pick: "2"}); !isCode(err, term.CodeGuard) {
		t.Fatalf("expected CodeGuard on double reply, got %v", err)
	}

	// Dismiss + WaitForAnswer timeout check.
	b, err := is.Ask(AskOpts{Kind: "approval", Risk: "low", Title: "Clean cache?"})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := is.WaitForAnswer(b.ID, 0.2); !isCode(err, term.CodeTimeout) {
		t.Fatalf("expected CodeTimeout, got %v", err)
	}
	dis, err := is.Dismiss(b.ID, "sam")
	if err != nil || dis.Status != "dismissed" {
		t.Fatalf("Dismiss: %+v err=%v", dis, err)
	}

	// CleanState removes inbox.json and inbox.lock cleanly.
	if err := CleanState(root); err != nil {
		t.Fatalf("CleanState: %v", err)
	}
}

func TestUnifiedInboxMergesAsksAndDialogs(t *testing.T) {
	t.Parallel()
	r := newRig(t)
	x := r.mustNew(t, nil, NewOpts{Title: "run migrations"})
	pane := r.b.Panes[len(r.b.Panes)-1]
	pane.Process = "claude"
	r.b.State[x.Pane].Dialog = &termtest.Dialog{
		Body:     "Run rm -rf build/?",
		Options:  []string{"Yes", "No"},
		Selected: 1,
	}
	lines, err := r.b.Capture(pane, 40)
	if err != nil {
		t.Fatal(err)
	}
	dlg := ForProcess("claude").ReadDialog(lines)
	if dlg == nil {
		t.Fatal("expected claude dialog on fake pane")
	}
	if err := r.reg.Update(func(d *Data) error {
		l := d.Leases[d.Jobs[x.ID].Lease]
		l.Dialog = &DialogMark{
			Fingerprint: dlg.Fingerprint,
			Question:    "Run rm -rf build/?",
			Since:       r.clock.Now(),
		}
		return nil
	}); err != nil {
		t.Fatal(err)
	}

	is := NewInboxStore(r.reg.Root, r.clock)
	lowAsk, err := is.Ask(AskOpts{Kind: "info", Risk: "low", Title: "FYI report ready", Project: r.owner.Folder})
	if err != nil {
		t.Fatal(err)
	}
	highAsk, err := is.Ask(AskOpts{Kind: "approval", Risk: "high", Title: "Publish release?", Project: r.owner.Folder})
	if err != nil {
		t.Fatal(err)
	}

	items, err := is.UnifiedInbox(r.reg, false, "")
	if err != nil {
		t.Fatal(err)
	}
	if len(items) != 3 {
		t.Fatalf("got %d items, want 3: %+v", len(items), items)
	}
	// Pending dialogs come first, then high-risk asks, then low-risk asks.
	if items[0].Source != "dialog" || items[0].Dialog.Target != x.ID {
		t.Fatalf("item[0] = %+v, want dialog for %s", items[0], x.ID)
	}
	if items[1].ID != highAsk.ID || items[2].ID != lowAsk.ID {
		t.Fatalf("unexpected ask order: %s, %s", items[1].ID, items[2].ID)
	}

	// Operator dialog resolution clears the registry dialog mark.
	res, _, err := ResolveDialogOperator(
		r.reg,
		func(string, map[string]string) (term.Backend, error) { return r.b, nil },
		x.ID,
		AnswerOpts{Deny: true, Expect: dlg.Fingerprint},
		r.clock,
	)
	if err != nil || res == nil || !res.Escaped {
		t.Fatalf("ResolveDialogOperator: res=%+v err=%v", res, err)
	}
	after, err := is.UnifiedInbox(r.reg, false, "")
	if err != nil {
		t.Fatal(err)
	}
	for _, it := range after {
		if it.Source == "dialog" {
			t.Fatalf("dialog was not cleared after operator deny: %+v", it)
		}
	}
}

func TestWaitForAnswerUnblocksWhenReplied(t *testing.T) {
	t.Parallel()
	root := filepath.Join(t.TempDir(), "state")
	is := NewInboxStore(root, RealClock{})
	a, err := is.Ask(AskOpts{Title: "Choose DB", Options: []AskOption{{Key: "1", Label: "SQLite"}}})
	if err != nil {
		t.Fatal(err)
	}
	go func() {
		time.Sleep(80 * time.Millisecond)
		_, _ = is.Reply(a.ID, ReplyOpts{Pick: "1", By: "sam"})
	}()
	ans, err := is.WaitForAnswer(a.ID, 5)
	if err != nil || ans.Status != "answered" || ans.Answer.Pick != "1" {
		t.Fatalf("WaitForAnswer: %+v err=%v", ans, err)
	}
}

func TestControlPlaneDeliverAndSendWithoutSender(t *testing.T) {
	t.Parallel()
	r := newRig(t)
	cp := NewControlPlane(r.reg.Root, "", r.clock)
	cp.Factory = func(string, map[string]string) (term.Backend, error) { return r.b, nil }

	asked, err := cp.Inbox().Ask(AskOpts{
		Title:   "Ship?",
		Pane:    r.other.ID,
		Backend: r.b.Name(),
		Options: []AskOption{{Key: "1", Label: "Yes"}},
	})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := cp.ReplyAsk(asked.ID, ReplyOpts{Pick: "1", By: "web"}, true); err != nil {
		t.Fatalf("ReplyAsk without sender: %v", err)
	}
	got, err := cp.Inbox().Get(asked.ID)
	if err != nil || got.DeliverError != "" {
		t.Fatalf("expected clean delivery without sender, deliver_error=%q err=%v", got.DeliverError, err)
	}
	if texts := r.b.Texts(r.other.ID); len(texts) == 0 || !strings.Contains(texts[len(texts)-1], "inbox via harness-ops") {
		t.Fatalf("expected inbox tag on delivered notice, got %v", texts)
	}

	if err := cp.SendPane(r.other.ID, r.b.Name(), nil, "operator check"); err != nil {
		t.Fatalf("SendPane without sender: %v", err)
	}
	if texts := r.b.Texts(r.other.ID); !strings.Contains(texts[len(texts)-1], "operator via harness-ops") {
		t.Fatalf("expected operator tag on SendPane, got %v", texts)
	}
}

func TestUnifiedInboxClearsPassedDialogOnOperatorAnswerAndOrphanedTaskAsk(t *testing.T) {
	t.Parallel()
	r := newRig(t)
	x := r.mustNew(t, nil, NewOpts{Title: "passed dialog task"})
	pane := r.b.Panes[len(r.b.Panes)-1]
	pane.Process = "claude"
	// Lease carries a stale DialogMark, but the dialog already passed on screen.
	if err := r.reg.Update(func(d *Data) error {
		l := d.Leases[d.Jobs[x.ID].Lease]
		l.Dialog = &DialogMark{
			Fingerprint: "fp-old",
			Question:    "Run rm -rf build/?",
			Since:       r.clock.Now(),
		}
		return nil
	}); err != nil {
		t.Fatal(err)
	}
	r.b.State[x.Pane].Dialog = nil
	r.b.State[x.Pane].Input = ""

	res, _, err := ResolveDialogOperator(
		r.reg,
		func(string, map[string]string) (term.Backend, error) { return r.b, nil },
		x.ID,
		AnswerOpts{Deny: true, Expect: "fp-old"},
		r.clock,
	)
	if res != nil || !hasCode(err, term.CodeDialog) {
		t.Fatalf("expected CodeDialog when dialog already passed, got res=%+v err=%v", res, err)
	}
	is := NewInboxStore(r.reg.Root, r.clock)
	afterDeny, err := is.UnifiedInbox(r.reg, false, "")
	if err != nil {
		t.Fatal(err)
	}
	if afterDeny == nil || len(afterDeny) != 0 {
		t.Fatalf("expected empty non-nil inbox after stale dialog cleared, got %#v", afterDeny)
	}

	// Case B: Pending AskItem tied to a finished/done task is auto-dismissed on UnifiedInbox.
	if err := r.reg.Update(func(d *Data) error {
		d.Jobs[x.ID].Status = "done"
		return nil
	}); err != nil {
		t.Fatal(err)
	}
	orphaned, err := is.Ask(AskOpts{
		Title:   "Old task question",
		TaskID:  x.ID,
		Project: r.owner.Folder,
	})
	if err != nil {
		t.Fatal(err)
	}
	items, err := is.UnifiedInbox(r.reg, false, "")
	if err != nil {
		t.Fatal(err)
	}
	if items == nil || len(items) != 0 {
		t.Fatalf("expected orphaned ask to be auto-dismissed, got %#v", items)
	}
	gotAsk, err := is.Get(orphaned.ID)
	if err != nil {
		t.Fatal(err)
	}
	if gotAsk.Status != "dismissed" {
		t.Fatalf("expected orphaned ask status=dismissed, got %q", gotAsk.Status)
	}
}
