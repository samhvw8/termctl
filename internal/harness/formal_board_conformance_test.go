package harness

import (
	"encoding/json"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/samhvw8/termctl/internal/term"
	"github.com/samhvw8/termctl/internal/termtest"
)

type formalBoardEntry struct {
	Status      string `json:"status"`
	Path        string `json:"path"`
	Owner       string `json:"owner"`
	LastOwner   string `json:"lastOwner"`
	TTLLeft     int    `json:"ttlLeft"`
	Attempts    int    `json:"attempts"`
	ClaimActive bool   `json:"claimActive"`
}

type formalAskEntry struct {
	Status string `json:"status"`
	Answer string `json:"answer"`
	By     string `json:"by"`
}

type formalBoardTraceRow struct {
	Action string `json:"action,omitempty"`
	State  struct {
		Board              map[string]formalBoardEntry `json:"board"`
		Ask                map[string]formalAskEntry   `json:"ask"`
		OwnershipViolation bool                        `json:"ownershipViolation"`
	} `json:"state"`
}

func snapshotBoardEntry(it *BoardItem, now float64, ttlSec float64) formalBoardEntry {
	if it == nil {
		return formalBoardEntry{Status: "absent"}
	}
	e := formalBoardEntry{
		Status:      it.Status,
		Path:        "",
		Owner:       "",
		TTLLeft:     0,
		Attempts:    it.Attempts,
		ClaimActive: it.Claim != nil,
	}
	if len(it.Paths) > 0 {
		e.Path = it.Paths[0]
	}
	if it.LastClaim != nil {
		e.LastOwner = it.LastClaim.Owner
	}
	if it.Claim != nil {
		e.Owner = it.Claim.Owner
		rem := it.Claim.ExpiresAt - now
		switch {
		case rem <= 0:
			e.TTLLeft = 0
		case rem <= ttlSec/2:
			e.TTLLeft = 1
		default:
			e.TTLLeft = 2
		}
	}
	return e
}

func snapshotAskEntry(it *AskItem) formalAskEntry {
	if it == nil {
		return formalAskEntry{Status: "absent", Answer: "none", By: ""}
	}
	e := formalAskEntry{
		Status: it.Status,
		Answer: "none",
		By:     "",
	}
	if it.Answer != nil {
		e.Answer = strings.ToLower(it.Answer.Action)
		e.By = it.Answer.By
	}
	return e
}

func writeTraceJSONL(t *testing.T, path string, rows []formalBoardTraceRow) {
	t.Helper()
	var buf strings.Builder
	for _, r := range rows {
		raw, err := json.Marshal(r)
		if err != nil {
			t.Fatalf("marshal trace row: %v", err)
		}
		buf.Write(raw)
		buf.WriteByte('\n')
	}
	if err := os.WriteFile(path, []byte(buf.String()), 0o600); err != nil {
		t.Fatalf("write trace %s: %v", path, err)
	}
}

func runBoardEverystateConform(t *testing.T, tracePath string) {
	t.Helper()
	bin, err := exec.LookPath("everystate")
	if err != nil {
		if os.Getenv("TERMCTL_FORMAL_STRICT") == "1" {
			t.Fatalf("everystate not found in PATH with TERMCTL_FORMAL_STRICT=1: %v", err)
		}
		t.Skipf("everystate not found in PATH: %v", err)
	}
	cfgPath := filepath.Join("..", "..", "formal", "tla", "BoardAndInboxProtocol.cfg")
	tlaPath := filepath.Join("..", "..", "formal", "tla", "BoardAndInboxProtocol.tla")
	cmd := exec.Command(bin, "conform", "-config", cfgPath, "-trace", tracePath, tlaPath)
	out, err := cmd.CombinedOutput()
	if err != nil {
		t.Fatalf("everystate conform failed: %v\ntrace=%s\noutput:\n%s", err, tracePath, string(out))
	}
}

func TestFormalBoardAndInboxConformance(t *testing.T) {
	root := t.TempDir()
	stateDir := filepath.Join(root, "state")
	cfgFile := filepath.Join(root, "config")
	if err := os.WriteFile(cfgFile, nil, 0o600); err != nil {
		t.Fatal(err)
	}
	t.Setenv("TERMCTL_STATE_DIR", stateDir)
	t.Setenv("TERMCTL_CONFIG", cfgFile)

	const ttl = 10 * time.Minute
	ttlSec := ttl.Seconds()
	clk := &termtest.Clock{T: 1000}
	bs := NewBoardStore(stateDir, clk)
	is := NewInboxStore(stateDir, clk)

	var (
		b1, b2 *BoardItem
		a1     *AskItem
		rows   []formalBoardTraceRow
	)

	record := func(action string) {
		t.Helper()
		var r formalBoardTraceRow
		r.Action = action
		r.State.Board = map[string]formalBoardEntry{
			"b1": snapshotBoardEntry(b1, clk.T, ttlSec),
			"b2": snapshotBoardEntry(b2, clk.T, ttlSec),
		}
		r.State.Ask = map[string]formalAskEntry{
			"a1": snapshotAskEntry(a1),
		}
		r.State.OwnershipViolation = false
		rows = append(rows, r)
	}

	mustGetBoard := func(id string) *BoardItem {
		t.Helper()
		it, err := bs.Get(id)
		if err != nil {
			t.Fatalf("Get(%s): %v", id, err)
		}
		return it
	}

	// Trace 1: overlapping board items, refused foreign/empty-owner ops, renew, expire, reclaim, release, ask reply, refused stale dismiss.
	record("")

	var err error
	b1, err = bs.Post(BoardPostOpts{
		Title: "Partial glob 1", Project: "/repo/a", Oracle: "true", Paths: []string{"a/x*b"}, Risk: "low",
	})
	if err != nil {
		t.Fatal(err)
	}
	record("Post")

	b2, err = bs.Post(BoardPostOpts{
		Title: "Partial glob 2", Project: "/repo/a", Oracle: "true", Paths: []string{"a/xy*"}, Risk: "low",
	})
	if err != nil {
		t.Fatal(err)
	}
	record("Post")

	// w1 claims b1.
	b1, err = bs.Claim(b1.ID, BoardClaimOpts{Owner: "w1", TTL: ttl})
	if err != nil {
		t.Fatal(err)
	}
	record("Claim")

	// w2 cannot claim overlapping b2.
	if _, err := bs.Claim(b2.ID, BoardClaimOpts{Owner: "w2", TTL: ttl}); !isCode(err, term.CodeGuard) {
		t.Fatalf("expected CodeGuard on overlapping claim, got %v", err)
	}
	// Empty-owner non-force renew/release must be refused.
	if _, err := bs.Renew(b1.ID, "", ttl, false); !isCode(err, term.CodeGuard) {
		t.Fatalf("expected CodeGuard on empty-owner Renew, got %v", err)
	}
	if _, err := bs.Release(b1.ID, BoardReleaseOpts{Owner: "", Status: "open"}); !isCode(err, term.CodeGuard) {
		t.Fatalf("expected CodeGuard on empty-owner Release, got %v", err)
	}

	// Advance half TTL and renew b1.
	clk.T += ttlSec / 2
	record("ClockTick")

	b1, err = bs.Renew(b1.ID, "w1", ttl, false)
	if err != nil {
		t.Fatal(err)
	}
	record("Renew")

	// Advance to expiry: two half-TTL ticks, then real expireClaims on read.
	clk.T += ttlSec / 2
	record("ClockTick")
	clk.T += ttlSec / 2
	// Snapshot pre-expiry state (ttlLeft=0 while still claimed) before expireClaims runs.
	b1Pre := *b1
	cPre := *b1.Claim
	b1Pre.Claim = &cPre
	b1 = &b1Pre
	record("ClockTick")

	b1 = mustGetBoard(b1.ID)
	if b1.Status != "open" || b1.Claim != nil {
		t.Fatalf("expected b1 expired to open, got %+v", b1)
	}
	record("Expire")

	// Now w2 can claim b2, release to verify, and operator force-releases to done.
	b2, err = bs.Claim(b2.ID, BoardClaimOpts{Owner: "w2", TTL: ttl})
	if err != nil {
		t.Fatal(err)
	}
	record("Claim")

	b2, err = bs.Release(b2.ID, BoardReleaseOpts{Owner: "w2", Status: "verify"})
	if err != nil {
		t.Fatal(err)
	}
	record("Release")

	b2, err = bs.Release(b2.ID, BoardReleaseOpts{Status: "done", Force: true})
	if err != nil {
		t.Fatal(err)
	}
	record("Release")

	// Reclaim b1 as w2 (attempts becomes 2) and finish it.
	b1, err = bs.Claim(b1.ID, BoardClaimOpts{Owner: "w2", TTL: ttl})
	if err != nil {
		t.Fatal(err)
	}
	record("Claim")

	b1, err = bs.Release(b1.ID, BoardReleaseOpts{Owner: "w2", Status: "done"})
	if err != nil {
		t.Fatal(err)
	}
	record("Release")

	// Inbox AskCreate -> AskReply("web") -> stale Dismiss("tui") refused.
	a1, err = is.Ask(AskOpts{
		Title:   "Approve deploy?",
		Kind:    "approval",
		Risk:    "high",
		Options: []AskOption{{Key: "1", Label: "Approve"}},
	})
	if err != nil {
		t.Fatal(err)
	}
	record("AskCreate")

	a1, err = is.Reply(a1.ID, ReplyOpts{Pick: "1", By: "web"})
	if err != nil {
		t.Fatal(err)
	}
	record("AskReply")

	if _, err := is.Dismiss(a1.ID, "tui"); !isCode(err, term.CodeGuard) {
		t.Fatalf("expected CodeGuard on stale Dismiss after Reply, got %v", err)
	}

	trace1 := filepath.Join(root, "board_inbox_trace1.jsonl")
	writeTraceJSONL(t, trace1, rows)
	runBoardEverystateConform(t, trace1)

	// Trace 2: disjoint path pair ("a/x*b" vs "b/bar/*.go") claimed concurrently + AskDismiss.
	stateDir2 := filepath.Join(root, "state2")
	clk2 := &termtest.Clock{T: 5000}
	bs2 := NewBoardStore(stateDir2, clk2)
	is2 := NewInboxStore(stateDir2, clk2)
	var rows2 []formalBoardTraceRow
	b1, b2, a1 = nil, nil, nil
	rec2 := func(action string) {
		var r formalBoardTraceRow
		r.Action = action
		r.State.Board = map[string]formalBoardEntry{
			"b1": snapshotBoardEntry(b1, clk2.T, ttlSec),
			"b2": snapshotBoardEntry(b2, clk2.T, ttlSec),
		}
		r.State.Ask = map[string]formalAskEntry{
			"a1": snapshotAskEntry(a1),
		}
		r.State.OwnershipViolation = false
		rows2 = append(rows2, r)
	}

	rec2("")
	b1, err = bs2.Post(BoardPostOpts{Title: "b1", Project: "/repo/a", Oracle: "true", Paths: []string{"a/x*b"}, Risk: "low"})
	if err != nil {
		t.Fatal(err)
	}
	rec2("Post")
	b2, err = bs2.Post(BoardPostOpts{Title: "b2", Project: "/repo/a", Oracle: "true", Paths: []string{"b/bar/*.go"}, Risk: "low"})
	if err != nil {
		t.Fatal(err)
	}
	rec2("Post")
	b1, err = bs2.Claim(b1.ID, BoardClaimOpts{Owner: "w1", TTL: ttl})
	if err != nil {
		t.Fatal(err)
	}
	rec2("Claim")
	b2, err = bs2.Claim(b2.ID, BoardClaimOpts{Owner: "w2", TTL: ttl})
	if err != nil {
		t.Fatal(err)
	}
	rec2("Claim")
	b1, err = bs2.Release(b1.ID, BoardReleaseOpts{Owner: "w1", Status: "done"})
	if err != nil {
		t.Fatal(err)
	}
	rec2("Release")
	b2, err = bs2.Release(b2.ID, BoardReleaseOpts{Owner: "w2", Status: "done"})
	if err != nil {
		t.Fatal(err)
	}
	rec2("Release")
	a1, err = is2.Ask(AskOpts{Title: "Cleanup?", Kind: "info", Risk: "low"})
	if err != nil {
		t.Fatal(err)
	}
	rec2("AskCreate")
	a1, err = is2.Dismiss(a1.ID, "tui")
	if err != nil {
		t.Fatal(err)
	}
	rec2("AskDismiss")

	trace2 := filepath.Join(root, "board_inbox_trace2.jsonl")
	writeTraceJSONL(t, trace2, rows2)
	runBoardEverystateConform(t, trace2)

	// Trace 3: LastClaim lifecycle + failed -> open (Reopen) + verify -> done preserving lastOwner.
	stateDir3 := filepath.Join(root, "state3")
	clk3 := &termtest.Clock{T: 9000}
	bs3 := NewBoardStore(stateDir3, clk3)
	var rows3 []formalBoardTraceRow
	b1, b2, a1 = nil, nil, nil
	rec3 := func(action string) {
		var r formalBoardTraceRow
		r.Action = action
		r.State.Board = map[string]formalBoardEntry{
			"b1": snapshotBoardEntry(b1, clk3.T, ttlSec),
			"b2": snapshotBoardEntry(b2, clk3.T, ttlSec),
		}
		r.State.Ask = map[string]formalAskEntry{
			"a1": snapshotAskEntry(a1),
		}
		r.State.OwnershipViolation = false
		rows3 = append(rows3, r)
	}

	rec3("")
	b1, err = bs3.Post(BoardPostOpts{Title: "b1-lastclaim", Project: "/repo/a", Oracle: "true", Paths: []string{"a/x*b"}, Risk: "medium"})
	if err != nil {
		t.Fatal(err)
	}
	rec3("Post")
	b1, err = bs3.Claim(b1.ID, BoardClaimOpts{Owner: "w1", TTL: ttl})
	if err != nil {
		t.Fatal(err)
	}
	rec3("Claim")
	b1, err = bs3.Release(b1.ID, BoardReleaseOpts{Owner: "w1", Status: "failed"})
	if err != nil {
		t.Fatal(err)
	}
	if b1.Claim != nil || b1.LastClaim == nil || b1.LastClaim.Owner != "w1" {
		t.Fatalf("expected failed item to keep LastClaim w1, got claim=%+v last=%+v", b1.Claim, b1.LastClaim)
	}
	rec3("Release")
	b1, err = bs3.Release(b1.ID, BoardReleaseOpts{Status: "open", Force: true})
	if err != nil {
		t.Fatal(err)
	}
	if b1.LastClaim != nil {
		t.Fatalf("expected reopened item to clear LastClaim, got %+v", b1.LastClaim)
	}
	rec3("Release")
	b1, err = bs3.Claim(b1.ID, BoardClaimOpts{Owner: "w2", TTL: ttl})
	if err != nil {
		t.Fatal(err)
	}
	rec3("Claim")
	b1, err = bs3.Release(b1.ID, BoardReleaseOpts{Owner: "w2", Status: "verify"})
	if err != nil {
		t.Fatal(err)
	}
	if b1.Claim != nil || b1.LastClaim == nil || b1.LastClaim.Owner != "w2" {
		t.Fatalf("expected verify item to keep LastClaim w2, got claim=%+v last=%+v", b1.Claim, b1.LastClaim)
	}
	rec3("Release")
	b1, err = bs3.Release(b1.ID, BoardReleaseOpts{Status: "done", Force: true})
	if err != nil {
		t.Fatal(err)
	}
	if b1.Claim != nil || b1.LastClaim == nil || b1.LastClaim.Owner != "w2" {
		t.Fatalf("expected done item to preserve LastClaim w2, got claim=%+v last=%+v", b1.Claim, b1.LastClaim)
	}
	rec3("Release")

	trace3 := filepath.Join(root, "board_inbox_trace3.jsonl")
	writeTraceJSONL(t, trace3, rows3)
	runBoardEverystateConform(t, trace3)
}
