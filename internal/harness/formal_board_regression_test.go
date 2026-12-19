package harness

import (
	"fmt"
	"math/rand"
	"path/filepath"
	"sync"
	"testing"
	"time"

	"github.com/samhvw8/termctl/internal/term"
	"github.com/samhvw8/termctl/internal/termtest"
)

func TestPathsOverlapSoundnessWitnesses(t *testing.T) {
	t.Parallel()
	overlapCases := []struct {
		a, b    string
		witness string
	}{
		{"a/x*b", "a/xy*", "a/xyb"},
		{"a/x?b", "a/xy*", "a/xyb"},
		{"a/f[oo]o", "a/fo*", "a/foo"},
		{"a/x*b/c", "a/xy*/c", "a/xyb/c"},
		{"a/foo*bar", "a/foobar*", "a/foobar"},
		{"a/x\\y", "a/xy", "a/xy"},
		{"x*b", "xy*", "xyb"},
		{"a/*/b", "a/c/b", "a/c/b"},
		{"a/x*/**", "a/xy/z.go", ""},
		{"a/**/b", "a/c/b", ""},
	}
	for _, tc := range overlapCases {
		if tc.witness != "" {
			m1, e1 := filepath.Match(tc.a, tc.witness)
			m2, e2 := filepath.Match(tc.b, tc.witness)
			if e1 != nil || e2 != nil || !m1 || !m2 {
				t.Fatalf("bad witness %q for (%q, %q): m1=%v(%v) m2=%v(%v)", tc.witness, tc.a, tc.b, m1, e1, m2, e2)
			}
		}
		if !PathsOverlap(tc.a, tc.b) {
			t.Errorf("PathsOverlap(%q, %q) = false, want true (witness=%q)", tc.a, tc.b, tc.witness)
		}
		if !PathsOverlap(tc.b, tc.a) {
			t.Errorf("PathsOverlap(%q, %q) = false, want true (symmetric, witness=%q)", tc.b, tc.a, tc.witness)
		}
	}

	disjointCases := []struct {
		a, b string
	}{
		{"a/foo/*.go", "a/bar/*.go"},
		{"a/foo.go", "a/bar.go"},
		{"a/foo/**", "a/foobar/x.go"},
		{"a/**", "b/**"},
		{"a/x/y/*.go", "a/x/z/*.go"},
		{"a/b", "a/bc"},
	}
	for _, tc := range disjointCases {
		if PathsOverlap(tc.a, tc.b) {
			t.Errorf("PathsOverlap(%q, %q) = true, want false", tc.a, tc.b)
		}
		if PathsOverlap(tc.b, tc.a) {
			t.Errorf("PathsOverlap(%q, %q) = true, want false (symmetric)", tc.b, tc.a)
		}
	}
}

func TestPathsOverlapRandomizedSoundness(t *testing.T) {
	t.Parallel()
	rng := rand.New(rand.NewSource(20261219))
	segAlphabet := []string{"a", "b", "c", "x", "xy", "xb", "xyb", "x*b", "xy*", "x?b", "x[yz]", "*b", "x*", "a*", "b*", "*", "foo.go", "bar.go", "*.go", "f?o.go", "x\\y", "xy"}
	dirAlphabet := []string{"", "a", "a/b", "a/c", "p/q", "a/*"}
	fileAlphabet := []string{
		"a", "b", "c", "x", "xy", "xb", "xyb", "foo.go", "bar.go",
		"a/x", "a/xy", "a/xb", "a/xyb", "a/foo.go", "a/bar.go",
		"a/b/x", "a/b/xy", "a/b/xb", "a/b/xyb", "a/b/foo.go", "a/b/bar.go",
		"a/c/x", "a/c/xy", "a/c/xyb", "a/c/foo.go",
		"p/q/x", "p/q/xyb", "p/q/bar.go",
	}

	makePat := func() string {
		d := dirAlphabet[rng.Intn(len(dirAlphabet))]
		s := segAlphabet[rng.Intn(len(segAlphabet))]
		if d == "" {
			return s
		}
		return d + "/" + s
	}

	witnessHits := 0
	for i := 0; i < 4000; i++ {
		pa := makePat()
		pb := makePat()
		if PathsOverlap(pa, pb) != PathsOverlap(pb, pa) {
			t.Fatalf("asymmetry: %q vs %q", pa, pb)
		}
		if !PathsOverlap(pa, pa) {
			t.Fatalf("not reflexive: %q", pa)
		}
		na, nb := normalizeBoardPath(pa), normalizeBoardPath(pb)
		for _, f := range fileAlphabet {
			m1, e1 := filepath.Match(na, f)
			m2, e2 := filepath.Match(nb, f)
			if e1 == nil && e2 == nil && m1 && m2 {
				witnessHits++
				if !PathsOverlap(pa, pb) {
					t.Fatalf("soundness violation: PathsOverlap(%q, %q) = false, but concrete file %q matches both (normalized %q, %q)", pa, pb, f, na, nb)
				}
				break
			}
		}
	}
	if witnessHits == 0 {
		t.Fatal("property test generated zero matching witnesses")
	}
}

func TestBoardEmptyOwnerBypassRefused(t *testing.T) {
	t.Parallel()
	root := filepath.Join(t.TempDir(), "state")
	clk := &termtest.Clock{T: 1000}
	bs := NewBoardStore(root, clk)

	it, err := bs.Post(BoardPostOpts{
		Title:   "Owned task",
		Project: "/repo/a",
		Oracle:  "go test ./...",
		Paths:   []string{"a/x.go"},
		Risk:    "medium",
	})
	if err != nil {
		t.Fatal(err)
	}
	claimed, err := bs.Claim(it.ID, BoardClaimOpts{Owner: "agent-1", TTL: 10 * time.Minute})
	if err != nil {
		t.Fatal(err)
	}
	origExpires := claimed.Claim.ExpiresAt

	clk.T = 1300
	if _, err := bs.Renew(it.ID, "", 30*time.Minute, false); !isCode(err, term.CodeGuard) {
		t.Errorf("Renew(owner=\"\", force=false) = %v, want CodeGuard", err)
	}
	if _, err := bs.Renew(it.ID, "   ", 30*time.Minute, false); !isCode(err, term.CodeGuard) {
		t.Errorf("Renew(owner=\"   \", force=false) = %v, want CodeGuard", err)
	}
	if _, err := bs.Release(it.ID, BoardReleaseOpts{Owner: "", Status: "open", Force: false}); !isCode(err, term.CodeGuard) {
		t.Errorf("Release(owner=\"\", force=false) = %v, want CodeGuard", err)
	}
	if _, err := bs.Release(it.ID, BoardReleaseOpts{Owner: "   ", Status: "done", Force: false}); !isCode(err, term.CodeGuard) {
		t.Errorf("Release(owner=\"   \", force=false) = %v, want CodeGuard", err)
	}

	got, err := bs.Get(it.ID)
	if err != nil {
		t.Fatal(err)
	}
	if got.Status != "claimed" || got.Claim == nil || got.Claim.Owner != "agent-1" || got.Claim.ExpiresAt != origExpires {
		t.Fatalf("item mutated by unattributed non-force caller: status=%s claim=%+v (want expires=%.0f)", got.Status, got.Claim, origExpires)
	}

	// Valid owner renew works.
	if ren, err := bs.Renew(it.ID, "agent-1", 10*time.Minute, false); err != nil || ren.Claim.ExpiresAt != 1300+600 {
		t.Fatalf("valid owner Renew failed: %+v err=%v", ren, err)
	}
	// Force renew with empty owner works for operators.
	if ren, err := bs.Renew(it.ID, "", 20*time.Minute, true); err != nil || ren.Claim.ExpiresAt != 1300+1200 {
		t.Fatalf("force Renew failed: %+v err=%v", ren, err)
	}
	// Force release with empty owner works for operators.
	if rel, err := bs.Release(it.ID, BoardReleaseOpts{Owner: "", Status: "done", Force: true}); err != nil || rel.Status != "done" || rel.Claim != nil {
		t.Fatalf("force Release failed: %+v err=%v", rel, err)
	}
}

func TestInboxDismissCannotOverwriteResolved(t *testing.T) {
	t.Parallel()
	root := filepath.Join(t.TempDir(), "state")
	clk := &termtest.Clock{T: 2000}
	is := NewInboxStore(root, clk)

	ask, err := is.Ask(AskOpts{
		Title:   "Deploy production?",
		Kind:    "approval",
		Risk:    "high",
		Options: []AskOption{{Key: "1", Label: "Approve"}, {Key: "2", Label: "Hold"}},
	})
	if err != nil {
		t.Fatal(err)
	}
	clk.T = 2010
	ans, err := is.Reply(ask.ID, ReplyOpts{Pick: "1", By: "web"})
	if err != nil || ans.Status != "answered" || ans.Answer.Action != "Approve" {
		t.Fatalf("Reply failed: %+v err=%v", ans, err)
	}

	clk.T = 2020
	if _, err := is.Dismiss(ask.ID, "tui"); !isCode(err, term.CodeGuard) {
		t.Errorf("Dismiss on answered item returned err=%v, want CodeGuard", err)
	}
	got, err := is.Get(ask.ID)
	if err != nil {
		t.Fatal(err)
	}
	if got.Status != "answered" || got.Answer == nil || got.Answer.Action != "Approve" || got.UpdatedAt != 2010 {
		t.Fatalf("answered item corrupted by Dismiss: status=%s answer=%+v updatedAt=%.0f", got.Status, got.Answer, got.UpdatedAt)
	}

	// Dismissing a pending item succeeds once (trimming actor and overwriting any stale Answer), and a second Dismiss is refused.
	ask2, err := is.Ask(AskOpts{Title: "Cleanup?", Kind: "info", Risk: "low"})
	if err != nil {
		t.Fatal(err)
	}
	if err := is.Update(func(d *InboxData, _ float64) error {
		d.Items[ask2.ID].Answer = &AskAnswer{Action: "stale", By: "corrupt", At: 1}
		return nil
	}); err != nil {
		t.Fatal(err)
	}
	clk.T = 2030
	if dis, err := is.Dismiss(ask2.ID, "  cli  "); err != nil || dis.Status != "dismissed" || dis.Answer == nil || dis.Answer.Action != "dismissed" || dis.Answer.By != "cli" {
		t.Fatalf("first Dismiss failed: %+v err=%v", dis, err)
	}
	clk.T = 2040
	if _, err := is.Dismiss(ask2.ID, "web"); !isCode(err, term.CodeGuard) {
		t.Errorf("second Dismiss on dismissed item returned err=%v, want CodeGuard", err)
	}
	got2, err := is.Get(ask2.ID)
	if err != nil {
		t.Fatal(err)
	}
	if got2.Status != "dismissed" || got2.UpdatedAt != 2030 {
		t.Fatalf("dismissed item mutated by second Dismiss: status=%s updatedAt=%.0f", got2.Status, got2.UpdatedAt)
	}

	// Concurrent Reply vs Dismiss across surfaces: exactly one wins and resolution stays consistent.
	for round := 0; round < 20; round++ {
		item, err := is.Ask(AskOpts{
			Title:   fmt.Sprintf("Race %d", round),
			Kind:    "approval",
			Risk:    "medium",
			Options: []AskOption{{Key: "1", Label: "Yes"}},
		})
		if err != nil {
			t.Fatal(err)
		}
		var wg sync.WaitGroup
		var replyErr, dismissErr error
		wg.Add(2)
		go func() {
			defer wg.Done()
			_, replyErr = is.Reply(item.ID, ReplyOpts{Pick: "1", By: "web"})
		}()
		go func() {
			defer wg.Done()
			_, dismissErr = is.Dismiss(item.ID, "tui")
		}()
		wg.Wait()

		okReply := replyErr == nil
		okDismiss := dismissErr == nil
		if okReply == okDismiss {
			t.Fatalf("round %d: expected exactly one winner, got replyErr=%v dismissErr=%v", round, replyErr, dismissErr)
		}
		final, err := is.Get(item.ID)
		if err != nil {
			t.Fatal(err)
		}
		if final.Status == "answered" && (final.Answer == nil || final.Answer.Action != "Yes") {
			t.Fatalf("round %d: answered state inconsistent: %+v", round, final)
		}
		if final.Status == "dismissed" && (final.Answer == nil || final.Answer.Action != "dismissed") {
			t.Fatalf("round %d: dismissed state inconsistent: %+v", round, final)
		}
	}
}
