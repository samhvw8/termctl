package term

import (
	"fmt"
	"testing"

	api "github.com/samhvw8/termctl/internal/iterm2api"
	"google.golang.org/protobuf/proto"
)

func panesOf(ids ...string) []*Pane {
	var out []*Pane
	for _, id := range ids {
		out = append(out, &Pane{ID: id, Native: id, Tab: "T"})
	}
	return out
}

// The order is by ID, not by place in the layout, so taking a pane (which moves it first) does
// not make the next press bounce back; tmux:%10 sorts after tmux:%9.
func TestNextPaneSteps(t *testing.T) {
	in := panesOf("tmux:%10", "tmux:%2", "tmux:%9", "tmux:%3")
	byID := map[string]*Pane{}
	for _, p := range in {
		byID[p.ID] = p
	}
	cur := byID["tmux:%2"]
	var seen []string
	for i := 0; i < 4; i++ {
		cur = NextPane(in, cur, nil)
		seen = append(seen, cur.ID)
	}
	if got := fmt.Sprint(seen); got != "[tmux:%3 tmux:%9 tmux:%10 tmux:%2]" {
		t.Fatal(got)
	}
}

func TestNextPanePrefersAWaitingPane(t *testing.T) {
	in := panesOf("a1", "a2", "a3", "a4", "a5", "a6", "a7", "a8")
	var asked []string
	got := NextPane(in, in[1], func(p *Pane) bool {
		asked = append(asked, p.ID)
		return p.ID == "a7" || p.ID == "a1"
	})
	if got.ID != "a7" || fmt.Sprint(asked) != "[a3 a4 a5 a6 a7]" {
		t.Fatal(got.ID, asked)
	}
	// wraps around, and never offers the current pane
	if got := NextPane(in, in[7], func(p *Pane) bool { return p.ID == "a8" || p.ID == "a2" }); got.ID != "a2" {
		t.Fatal(got.ID)
	}
	if got := NextPane(in, in[7], func(*Pane) bool { return false }); got.ID != "a1" {
		t.Fatal(got.ID)
	}
}

func TestFocusedSessionIsTheActivePaneOfTheKeyWindowsSelectedTab(t *testing.T) {
	win := func(id string, st api.FocusChangedNotification_Window_WindowStatus) *api.FocusChangedNotification {
		return &api.FocusChangedNotification{Event: &api.FocusChangedNotification_Window_{Window: &api.FocusChangedNotification_Window{WindowId: proto.String(id), WindowStatus: st.Enum()}}}
	}
	sess := func(id string) *api.FocusChangedNotification {
		return &api.FocusChangedNotification{Event: &api.FocusChangedNotification_Session{Session: id}}
	}
	ss := []itermSession{
		{id: "s1", window: "w1", tab: "t1", selectedTab: "t2"},
		{id: "s2", window: "w1", tab: "t2", selectedTab: "t2"},
		{id: "s3", window: "w1", tab: "t2", selectedTab: "t2"},
		{id: "s4", window: "w2", tab: "t3", selectedTab: "t3"},
	}
	r := &api.FocusResponse{Notifications: []*api.FocusChangedNotification{
		win("w2", api.FocusChangedNotification_Window_TERMINAL_WINDOW_RESIGNED_KEY),
		win("w1", api.FocusChangedNotification_Window_TERMINAL_WINDOW_IS_CURRENT),
		sess("s1"), sess("s3"), sess("s4"),
	}}
	if got, err := focusedSession(r, ss); err != nil || got != "s3" {
		t.Fatal(got, err)
	}
	r.Notifications = r.Notifications[:1]
	if _, err := focusedSession(r, ss); err == nil {
		t.Fatal("no key window must be an error")
	}
}
