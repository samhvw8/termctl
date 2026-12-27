package cli

import (
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"testing"
)

func TestSkillCommandsMatchCLI(t *testing.T) {
	specs := []struct {
		name string
		min  int
	}{
		{name: "agent-ops", min: 18},
		{name: "meta-coordinator", min: 8},
		{name: "software-factory", min: 6},
	}

	lineRe := regexp.MustCompile(`(?m)^harness-ops\s+([a-z][a-z0-9-]*)`)
	union := map[string]bool{}
	e := newEnv(t)

	for _, spec := range specs {
		t.Run(spec.name, func(t *testing.T) {
			raw, err := os.ReadFile(filepath.Join("..", "..", "skills", spec.name, "SKILL.md"))
			if err != nil {
				t.Fatal(err)
			}
			text := string(raw)
			start := strings.Index(text, "```bash")
			if start < 0 {
				t.Fatalf("%s SKILL.md missing command bash block", spec.name)
			}
			rest := text[start+len("```bash"):]
			end := strings.Index(rest, "```")
			if end < 0 {
				t.Fatalf("%s SKILL.md bash block unterminated", spec.name)
			}
			block := rest[:end]

			seen := map[string]bool{}
			var cmds []string
			for _, m := range lineRe.FindAllStringSubmatch(block, -1) {
				cmd := m[1]
				if !seen[cmd] {
					seen[cmd] = true
					union[cmd] = true
					cmds = append(cmds, cmd)
				}
			}
			if len(cmds) < spec.min {
				t.Fatalf("parsed too few commands (%d < %d) from %s SKILL.md", len(cmds), spec.min, spec.name)
			}

			for _, cmd := range cmds {
				if !strings.Contains(harnessUsage, cmd) {
					t.Errorf("%s SKILL.md command %q missing from harnessUsage", spec.name, cmd)
				}
				_, _, stderr := e.run(cmd, "--help")
				if strings.Contains(stderr, "unknown command") {
					t.Errorf("%s SKILL.md command %q is not dispatched by RunHarness: stderr=%q", spec.name, cmd, stderr)
				}
			}
		})
	}
	if len(union) < 25 {
		t.Fatalf("parsed too few unique commands (%d < 25) across split skills", len(union))
	}
}
