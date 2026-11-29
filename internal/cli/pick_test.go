package cli

import (
	"strings"
	"testing"

	"github.com/samhvw8/termctl/internal/term"
	"github.com/samhvw8/termctl/internal/termtest"
)

// A worker opened on the spawn backend by label stays reachable by that label from the lead's terminal.
func TestBareTargetAlsoResolvesOnTheSpawnBackend(t *testing.T) {
	t.Setenv("TMUX", "/tmp/x,1,0")
	t.Setenv("HC_TERMINAL_ID", "")
	t.Setenv("REX_SESSION", "")
	withConfig(t, "spawn-backend = hc\n")
	home := termtest.New([]*term.Pane{termtest.MakePane(1, "lead-a", "", "/w", "zsh"), termtest.MakePane(2, "dup", "", "/w", "zsh")}, nil)
	home.BackendName = "tmux"
	other := termtest.New([]*term.Pane{termtest.MakePane(7, "w1", "", "/w", "claude"), termtest.MakePane(8, "dup", "", "/w", "claude")}, nil)
	other.BackendName = "hc"
	var opened []string
	open := func(name string) (term.Backend, error) {
		opened = append(opened, name)
		if name == "hc" {
			return other, nil
		}
		return home, nil
	}
	for target, want := range map[string]string{"w1": "hc", "lead-a": "tmux", "nothing-here": "tmux", "hc:t7": "hc"} {
		b, err := pickBackend(&Options{}, target, open)
		if err != nil || b.Name() != want {
			t.Errorf("%s: got %v %v, want %s", target, b, err, want)
		}
	}
	if _, err := pickBackend(&Options{}, "dup", open); err == nil || !strings.Contains(err.Error(), "matches 2 panes") {
		t.Errorf("a label on both backends must be refused: %v", err)
	}
	opened = nil
	if b, err := pickBackend(&Options{Backend: "tmux"}, "w1", open); err != nil || b.Name() != "tmux" || len(opened) != 1 {
		t.Errorf("--backend looks nowhere else: %v %v %v", b, err, opened)
	}
	withConfig(t, "")
	opened = nil
	if b, _ := pickBackend(&Options{}, "w1", open); b.Name() != "tmux" || len(opened) != 1 {
		t.Errorf("without spawn-backend only your terminal is opened: %v", opened)
	}
}
