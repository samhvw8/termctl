package harness

import (
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"
)

func FuzzPathsOverlap(f *testing.F) {
	seeds := [][2]string{
		{"internal/web", "internal/web/server.go"},
		{"internal/web/*.go", "internal/web/api.go"},
		{"./internal/../internal/tui", "internal/tui/render.go"},
		{"", "a/b"},
		{"/", "a/b"},
		{"a/**", "a/b/c/d.go"},
		{"a/*/c", "a/b/c"},
		{"internal/a", "internal/b"},
		{"../escape", "internal/web"},
	}
	for _, s := range seeds {
		f.Add(s[0], s[1])
	}
	f.Fuzz(func(t *testing.T, a, b string) {
		ab := PathsOverlap(a, b)
		ba := PathsOverlap(b, a)
		if ab != ba {
			t.Fatalf("PathsOverlap asymmetric for %q vs %q: %v != %v", a, b, ab, ba)
		}
		if strings.TrimSpace(a) != "" && normalizeBoardPath(a) != "" {
			if !PathsOverlap(a, a) {
				t.Fatalf("PathsOverlap(%q, %q) not reflexive", a, a)
			}
		}
	})
}

func TestBoardConcurrentContentionRace(t *testing.T) {
	t.Parallel()
	root := t.TempDir()
	store := NewBoardStore(root, RealClock{})

	// Post 4 items sharing two conflicting path groups and two disjoint groups.
	var items []*BoardItem
	pathGroups := [][]string{
		{"internal/web/server.go"},
		{"internal/web/*.go"},
		{"internal/tui/render.go"},
		{"cmd/harness-ops/main.go"},
	}
	for i, paths := range pathGroups {
		it, err := store.Post(BoardPostOpts{
			Title:   fmt.Sprintf("Spec %d", i),
			Project: "/tmp/proj-race",
			Oracle:  "go test ./...",
			Paths:   paths,
			Risk:    "medium",
			Actor:   "coord",
		})
		if err != nil {
			t.Fatalf("post %d: %v", i, err)
		}
		items = append(items, it)
	}

	const workers = 12
	var wg sync.WaitGroup
	var claimOK atomic.Int64
	for w := 0; w < workers; w++ {
		wg.Add(1)
		go func(w int) {
			defer wg.Done()
			owner := fmt.Sprintf("worker-%d", w)
			for step := 0; step < 8; step++ {
				target := items[(w+step)%len(items)]
				c, err := store.Claim(target.ID, BoardClaimOpts{
					Owner:     owner,
					OwnerName: owner,
					TaskID:    fmt.Sprintf("tsk-%d-%d", w, step),
					TTL:       10 * time.Second,
				})
				if err == nil && c != nil {
					claimOK.Add(1)
					_, _ = store.Renew(target.ID, owner, 10*time.Second, false)
					_, _ = store.List("/tmp/proj-race", "")
					if step%2 == 0 {
						_, _ = store.Release(target.ID, BoardReleaseOpts{Owner: owner, Status: "open"})
					} else {
						_, _ = store.Release(target.ID, BoardReleaseOpts{Owner: owner, Status: "verify", Summary: "checked"})
					}
				}
			}
		}(w)
	}
	wg.Wait()

	if claimOK.Load() == 0 {
		t.Fatal("expected at least one successful claim under contention")
	}
	listed, err := store.List("/tmp/proj-race", "")
	if err != nil {
		t.Fatalf("final list failed: %v", err)
	}
	if len(listed) != len(items) {
		t.Fatalf("expected %d board items preserved, got %d", len(items), len(listed))
	}
}

func TestBoardCorruptFileFailsLoud(t *testing.T) {
	t.Parallel()
	root := t.TempDir()
	store := NewBoardStore(root, RealClock{})
	if err := os.WriteFile(filepath.Join(root, "board.json"), []byte("{corrupt"), 0o644); err != nil {
		t.Fatal(err)
	}
	if _, err := store.Read(); err == nil {
		t.Fatal("expected error reading corrupt board.json")
	}
	if _, err := store.List("", ""); err == nil {
		t.Fatal("expected error listing corrupt board.json")
	}
}
