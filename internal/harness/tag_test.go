package harness

import "testing"

func TestSenderTagIsTheShortPaneIDAndTheTool(t *testing.T) {
	t.Parallel()
	for addr, want := range map[string]string{
		"6F2A91C0-1111-2222-3333-444455556666":     "6F2A91C0 via harness-ops",
		"tmux:%12":                                 "tmux:%12 via harness-ops",
		"hc:devbox/t7":                             "hc:devbox/t7 via harness-ops",
		"rex:6F2A91C0-1111-2222-3333-444455556666": "rex:6F2A91C0-1111-2222-3333-444455556666 via harness-ops",
	} {
		if got := SenderTag(addr); got != want {
			t.Errorf("%s: got %q, want %q", addr, got, want)
		}
	}
}
