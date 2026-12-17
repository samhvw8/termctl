package cli

import (
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/samhvw8/termctl/internal/harness"
	"github.com/samhvw8/termctl/internal/term"
)

func TestBoardCLIRoundTrip(t *testing.T) {
	e := newEnv(t)
	code, out, stderr := e.run("board", "post",
		"--title", "Fix parser edge",
		"--oracle", "go test ./internal/cli",
		"--paths", "internal/cli/args.go,internal/cli/board.go",
		"--risk", "low",
		"--spec", "Handle repeated flags",
		"--json",
	)
	if code != 0 {
		t.Fatalf("board post: %d out=%q err=%q", code, out, stderr)
	}
	var item harness.BoardItem
	if err := json.Unmarshal([]byte(out), &item); err != nil {
		t.Fatal(err, out)
	}
	if item.ID == "" || item.Risk != "low" || len(item.Paths) != 2 {
		t.Fatalf("unexpected posted item: %+v", item)
	}

	// Overlapping post & claim refusal.
	code, out2, stderr := e.run("board", "post", "--title", "Overlap", "--oracle", "true", "--paths", "internal/cli/*")
	if code != 0 {
		t.Fatalf("board post 2: %d err=%q", code, stderr)
	}
	id2 := strings.TrimSpace(out2)

	if code, _, stderr := e.run("board", "claim", item.ID, "--owner", "worker-a", "--ttl", "15m"); code != 0 {
		t.Fatalf("claim 1: %d err=%q", code, stderr)
	}
	if code, _, _ := e.run("board", "claim", id2, "--owner", "worker-b"); code != term.CodeGuard {
		t.Fatalf("expected exit 6 on overlapping claim, got %d", code)
	}
	if code, _, stderr := e.run("board", "renew", item.ID, "--owner", "worker-a", "--ttl", "20m"); code != 0 {
		t.Fatalf("renew: %d err=%q", code, stderr)
	}
	if code, _, stderr := e.run("board", "release", item.ID, "--owner", "worker-a", "--status", "verify", "--summary", "green"); code != 0 {
		t.Fatalf("release: %d err=%q", code, stderr)
	}
	code, out, stderr = e.run("board", "show", item.ID, "--json")
	if code != 0 {
		t.Fatalf("show: %d err=%q", code, stderr)
	}
	var got harness.BoardItem
	if err := json.Unmarshal([]byte(out), &got); err != nil || got.Status != "verify" || got.Summary != "green" {
		t.Fatalf("unexpected show: %+v err=%v", got, err)
	}
}

func TestAskAndInboxReplyDeliversToAskingPane(t *testing.T) {
	e := newEnv(t)
	e.app.Factory = func(string, map[string]string) (term.Backend, error) { return e.b, nil }
	askingPane := e.b.Panes[0]
	mePane := e.b.Panes[len(e.b.Panes)-1]

	// Target pane asks a question (simulate running from askingPane).
	e.app.OpenSender = func(o *Options, b term.Backend) (*term.Pane, error) { return askingPane, nil }
	code, out, stderr := e.run("ask",
		"--title", "Pick rollout mode",
		"--summary", "Canary or full?",
		"--risk", "high",
		"--kind", "decision",
		"--option", "*Canary:10% first",
		"--option", "Full:100% now",
		"--json",
	)
	if code != 0 {
		t.Fatalf("ask: %d out=%q err=%q", code, out, stderr)
	}
	var asked harness.AskItem
	if err := json.Unmarshal([]byte(out), &asked); err != nil {
		t.Fatal(err, out)
	}
	if asked.Pane != askingPane.ID || len(asked.Options) != 2 || !asked.Options[0].Recommended {
		t.Fatalf("unexpected asked: %+v", asked)
	}

	// Human replies from outside (or from mePane), delivering notice to askingPane.
	e.app.OpenSender = func(o *Options, b term.Backend) (*term.Pane, error) { return mePane, nil }
	if code, out, stderr := e.run("inbox", "ls", "--json"); code != 0 || !strings.Contains(out, asked.ID) {
		t.Fatalf("inbox ls: %d out=%q err=%q", code, out, stderr)
	}
	if code, out, stderr := e.run("inbox", "reply", asked.ID, "--pick", "1", "--note", "watch errors", "--by", "sam"); code != 0 {
		t.Fatalf("inbox reply: %d out=%q err=%q", code, out, stderr)
	}
	typed := strings.Join(e.b.Texts(askingPane.ID), "\n")
	if !strings.Contains(typed, asked.ID) || !strings.Contains(typed, "Canary") || !strings.Contains(typed, "watch errors") {
		t.Fatalf("expected reply notice typed to asking pane, got %q", typed)
	}
}

func TestAskWaitAndNotifyCmdConfig(t *testing.T) {
	e := newEnv(t)
	e.app.Clock = harness.RealClock{}
	e.app.Factory = func(string, map[string]string) (term.Backend, error) { return e.b, nil }
	marker := filepath.Join(t.TempDir(), "notified.txt")
	withConfig(t, "web-url = https://ops.3cxo.work\nnotify-cmd = printf '%s|%s' \"$TERMCTL_ASK_ID\" \"$TERMCTL_WEB_URL\" > "+marker+"\n")

	// Start ask --wait in a goroutine, then reply from store.
	done := make(chan int, 1)
	var outBuf string
	go func() {
		code, out, _ := e.run("ask", "--title", "Wait test", "--option", "Yes", "--wait", "--timeout", "5", "--json")
		outBuf = out
		done <- code
	}()

	is := harness.NewInboxStore(harness.DefaultRoot(), e.app.Clock)
	var askID string
	for i := 0; i < 40; i++ {
		items, _ := is.List(false, "")
		if len(items) == 1 {
			askID = items[0].ID
			break
		}
		time.Sleep(25 * time.Millisecond)
	}
	if askID == "" {
		t.Fatal("ask did not appear in inbox")
	}
	if _, err := is.Reply(askID, harness.ReplyOpts{Pick: "1", By: "sam"}); err != nil {
		t.Fatal(err)
	}
	if code := <-done; code != 0 {
		t.Fatalf("ask --wait exit %d out=%q", code, outBuf)
	}
	var got harness.AskItem
	if err := json.Unmarshal([]byte(outBuf), &got); err != nil || got.Status != "answered" || got.Answer.Pick != "1" {
		t.Fatalf("ask --wait json: %+v err=%v", got, err)
	}

	// notify-cmd should have executed asynchronously.
	for i := 0; i < 40; i++ {
		if raw, err := os.ReadFile(marker); err == nil {
			if string(raw) != askID+"|https://ops.3cxo.work" {
				t.Fatalf("notify-cmd wrote %q", string(raw))
			}
			return
		}
		time.Sleep(25 * time.Millisecond)
	}
	t.Fatal("notify-cmd marker was not written")
}
