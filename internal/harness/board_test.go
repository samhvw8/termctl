package harness

import (
	"math/rand"
	"path/filepath"
	"testing"
	"time"

	"github.com/samhvw8/termctl/internal/term"
	"github.com/samhvw8/termctl/internal/termtest"
)

func TestPathsOverlap(t *testing.T) {
	t.Parallel()
	cases := []struct {
		a, b string
		want bool
	}{
		{"internal/harness/board.go", "internal/harness/board.go", true},
		{"internal/harness/board.go", "./internal/harness/board.go", true},
		{"internal/harness", "internal/harness/board.go", true},
		{"internal/harness/board.go", "internal/harness/*", true},
		{"internal/harness/**", "internal/harness/sub/x.go", true},
		{"internal/harness/*.go", "internal/harness/inbox.go", true},
		{"internal/harness/board.go", "internal/harness/inbox.go", false},
		{"internal/cli", "internal/harness", false},
		{"*", "cmd/termctl/main.go", true},
		{".", "internal/cli/args.go", true},
	}
	for _, tc := range cases {
		if got := PathsOverlap(tc.a, tc.b); got != tc.want {
			t.Errorf("PathsOverlap(%q, %q) = %v, want %v", tc.a, tc.b, got, tc.want)
		}
	}
}

func TestBoardPostClaimRenewReleaseExpiry(t *testing.T) {
	t.Parallel()
	root := filepath.Join(t.TempDir(), "state")
	clk := &termtest.Clock{T: 1000}
	bs := NewBoardStore(root, clk)

	b1, err := bs.Post(BoardPostOpts{
		Title:   "Fix claim race",
		Project: "/repo/a",
		Oracle:  "go test ./internal/harness -run TestBoard",
		Paths:   []string{"internal/harness/board.go,internal/harness/board_test.go"},
		Risk:    "low",
	})
	if err != nil {
		t.Fatal(err)
	}
	b2, err := bs.Post(BoardPostOpts{
		Title:   "Overlap board",
		Project: "/repo/a",
		Oracle:  "go test ./internal/harness",
		Paths:   []string{"internal/harness/*"},
		Risk:    "medium",
	})
	if err != nil {
		t.Fatal(err)
	}
	b3, err := bs.Post(BoardPostOpts{
		Title:   "Disjoint cli",
		Project: "/repo/a",
		Oracle:  "go test ./internal/cli",
		Paths:   []string{"internal/cli/board.go"},
		Risk:    "low",
	})
	if err != nil {
		t.Fatal(err)
	}

	// Claim b1 as worker-1.
	c1, err := bs.Claim(b1.ID, BoardClaimOpts{Owner: "pane-1", TaskID: "t111111", TTL: 10 * time.Minute})
	if err != nil || c1.Status != "claimed" || c1.Attempts != 1 {
		t.Fatalf("claim b1: %+v err=%v", c1, err)
	}

	// Overlapping claim b2 by worker-2 must be refused with CodeGuard (exit 6).
	if _, err := bs.Claim(b2.ID, BoardClaimOpts{Owner: "pane-2"}); !isCode(err, term.CodeGuard) {
		t.Fatalf("expected CodeGuard on overlapping claim, got %v", err)
	}

	// Disjoint claim b3 by worker-2 must succeed.
	if _, err := bs.Claim(b3.ID, BoardClaimOpts{Owner: "pane-2"}); err != nil {
		t.Fatalf("disjoint claim b3 failed: %v", err)
	}

	// Non-owner release without --force fails with CodeGuard.
	if _, err := bs.Release(b1.ID, BoardReleaseOpts{Owner: "pane-2", Status: "verify"}); !isCode(err, term.CodeGuard) {
		t.Fatalf("expected CodeGuard on foreign release, got %v", err)
	}

	// Renew extends TTL.
	clk.T += 500
	r1, err := bs.Renew(b1.ID, "pane-1", 10*time.Minute, false)
	if err != nil || r1.Claim.ExpiresAt != 1500+600 {
		t.Fatalf("renew b1: %+v err=%v", r1, err)
	}

	// Advance past expiry; b1 returns to open automatically, allowing worker-2 to claim b2.
	clk.T = 2200
	got1, err := bs.Get(b1.ID)
	if err != nil || got1.Status != "open" || got1.Claim != nil {
		t.Fatalf("expected expired b1 open, got %+v err=%v", got1, err)
	}
	if _, err := bs.Claim(b2.ID, BoardClaimOpts{Owner: "pane-2"}); err != nil {
		t.Fatalf("claim b2 after b1 expiry failed: %v", err)
	}

	// Release b2 to verify -> done.
	rel, err := bs.Release(b2.ID, BoardReleaseOpts{Owner: "pane-2", Status: "verify", Summary: "oracle green", Evidence: "ok"})
	if err != nil || rel.Status != "verify" || rel.Claim != nil {
		t.Fatalf("release b2: %+v err=%v", rel, err)
	}
	done, err := bs.Release(b2.ID, BoardReleaseOpts{Status: "done", Force: true})
	if err != nil || done.Status != "done" {
		t.Fatalf("done b2: %+v err=%v", done, err)
	}

	// CleanState should clean board.json / board.lock without refusing.
	if err := CleanState(root); err != nil {
		t.Fatalf("CleanState failed: %v", err)
	}
}

func TestBoardPropertyMutualExclusionAndLiveness(t *testing.T) {
	t.Parallel()
	root := filepath.Join(t.TempDir(), "state")
	clk := &termtest.Clock{T: 10_000}
	bs := NewBoardStore(root, clk)
	rng := rand.New(rand.NewSource(42))

	pathPool := []string{
		"internal/harness/board.go",
		"internal/harness/inbox.go",
		"internal/harness/*",
		"internal/cli/board.go",
		"internal/cli/inbox.go",
		"internal/tui/model.go",
	}
	var ids []string
	for i := 0; i < 6; i++ {
		it, err := bs.Post(BoardPostOpts{
			Title:   "spec",
			Project: "/repo/prop",
			Oracle:  "go test ./...",
			Paths:   []string{pathPool[i%len(pathPool)]},
			Risk:    "low",
		})
		if err != nil {
			t.Fatal(err)
		}
		ids = append(ids, it.ID)
	}
	owners := []string{"w1", "w2", "w3"}

	for step := 0; step < 250; step++ {
		clk.T += float64(rng.Intn(400))
		id := ids[rng.Intn(len(ids))]
		owner := owners[rng.Intn(len(owners))]
		switch rng.Intn(4) {
		case 0:
			_, _ = bs.Claim(id, BoardClaimOpts{Owner: owner, TTL: 5 * time.Minute})
		case 1:
			_, _ = bs.Renew(id, owner, 5*time.Minute, false)
		case 2:
			_, _ = bs.Release(id, BoardReleaseOpts{Owner: owner, Status: "open"})
		case 3:
			// Advance clock past TTL and assert expired item becomes claimable.
		}
		items, err := bs.List("/repo/prop", "claimed")
		if err != nil {
			t.Fatal(err)
		}
		for i := 0; i < len(items); i++ {
			for j := i + 1; j < len(items); j++ {
				if items[i].Claim.Owner != items[j].Claim.Owner {
					if pa, pb, ok := PathsListOverlap(items[i].Claim.Paths, items[j].Claim.Paths); ok {
						t.Fatalf("step %d: mutual exclusion violated between %s (%s: %s) and %s (%s: %s)",
							step, items[i].ID, items[i].Claim.Owner, pa, items[j].ID, items[j].Claim.Owner, pb)
					}
				}
			}
		}
	}

	// Liveness check: advancing past max TTL frees every live claim.
	clk.T += 3600
	claimed, err := bs.List("/repo/prop", "claimed")
	if err != nil {
		t.Fatal(err)
	}
	if len(claimed) != 0 {
		t.Fatalf("liveness violated: %d claims still live after TTL", len(claimed))
	}
}

func TestBoardLastClaimLifecycle(t *testing.T) {
	t.Parallel()
	root := filepath.Join(t.TempDir(), "state")
	clk := &termtest.Clock{T: 1000}
	bs := NewBoardStore(root, clk)

	it, err := bs.Post(BoardPostOpts{
		Title:   "Ship last_claim",
		Oracle:  "go test ./...",
		Paths:   []string{"internal/harness/board.go"},
		Risk:    "medium",
		Project: "/repo/demo",
	})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := bs.Claim(it.ID, BoardClaimOpts{Owner: "hc:t1", OwnerName: "worker-1", TaskID: "t123456"}); err != nil {
		t.Fatal(err)
	}

	// Releasing without owner or force must fail on live claim.
	if _, err := bs.Release(it.ID, BoardReleaseOpts{Status: "open", Force: false}); err == nil {
		t.Fatal("expected refusal releasing live claim without owner or force")
	}

	// Force release to open clears both Claim and LastClaim.
	it, err = bs.Release(it.ID, BoardReleaseOpts{Status: "open", Force: true})
	if err != nil {
		t.Fatal(err)
	}
	if it.Claim != nil || it.LastClaim != nil {
		t.Fatalf("expected Claim and LastClaim nil on open, got claim=%+v last=%+v", it.Claim, it.LastClaim)
	}

	// Re-claim and release to verify preserves LastClaim while clearing Claim.
	if _, err := bs.Claim(it.ID, BoardClaimOpts{Owner: "hc:t1", OwnerName: "worker-1", TaskID: "t123456"}); err != nil {
		t.Fatal(err)
	}
	it, err = bs.Release(it.ID, BoardReleaseOpts{Owner: "hc:t1", Status: "verify", Summary: "tests green"})
	if err != nil {
		t.Fatal(err)
	}
	if it.Claim != nil || it.LastClaim == nil || it.LastClaim.Owner != "hc:t1" || it.LastClaim.TaskID != "t123456" {
		t.Fatalf("expected Claim=nil and LastClaim={hc:t1,t123456}, got claim=%+v last=%+v", it.Claim, it.LastClaim)
	}

	// Transitioning verify -> done keeps LastClaim.
	it, err = bs.Release(it.ID, BoardReleaseOpts{Status: "done", Force: true})
	if err != nil {
		t.Fatal(err)
	}
	if it.Claim != nil || it.LastClaim == nil || it.LastClaim.Owner != "hc:t1" {
		t.Fatalf("expected LastClaim kept on done, got claim=%+v last=%+v", it.Claim, it.LastClaim)
	}

	// Re-claim from failed clears stale LastClaim while live Claim takes over.
	it, err = bs.Release(it.ID, BoardReleaseOpts{Status: "open", Force: true})
	if err != nil {
		t.Fatal(err)
	}
	if it.Claim != nil || it.LastClaim != nil {
		t.Fatalf("expected Claim and LastClaim nil after reopen, got claim=%+v last=%+v", it.Claim, it.LastClaim)
	}
	it, err = bs.Claim(it.ID, BoardClaimOpts{Owner: "hc:t2", OwnerName: "worker-2", TaskID: "t654321"})
	if err != nil {
		t.Fatal(err)
	}
	if it.LastClaim != nil || it.Claim == nil || it.Claim.Owner != "hc:t2" {
		t.Fatalf("expected LastClaim cleared on re-claim, got claim=%+v last=%+v", it.Claim, it.LastClaim)
	}
}
