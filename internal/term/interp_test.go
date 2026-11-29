package term

import "testing"

func TestIsInterpreter(t *testing.T) {
	for name, want := range map[string]bool{"node": true, "bun": true, "deno": true, "python": true, "python3": true,
		"python3.12": true, "node22": true, "vim": false, "cat": false, "": false, "3": false} {
		if isInterpreter(name) != want {
			t.Errorf("%q: %v", name, !want)
		}
	}
}
