package cli

import (
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"testing"
)

func TestAgentOpsSkillCommandsMatchCLI(t *testing.T) {
	raw, err := os.ReadFile(filepath.Join("..", "..", "skills", "agent-ops", "SKILL.md"))
	if err != nil {
		t.Fatal(err)
	}
	text := string(raw)
	start := strings.Index(text, "```bash")
	if start < 0 {
		t.Fatal("SKILL.md missing command bash block")
	}
	rest := text[start+len("```bash"):]
	end := strings.Index(rest, "```")
	if end < 0 {
		t.Fatal("SKILL.md bash block unterminated")
	}
	block := rest[:end]

	lineRe := regexp.MustCompile(`(?m)^harness-ops\s+([a-z][a-z0-9-]*)`)
	seen := map[string]bool{}
	var cmds []string
	for _, m := range lineRe.FindAllStringSubmatch(block, -1) {
		cmd := m[1]
		if !seen[cmd] {
			seen[cmd] = true
			cmds = append(cmds, cmd)
		}
	}
	if len(cmds) < 20 {
		t.Fatalf("parsed too few commands (%d) from SKILL.md", len(cmds))
	}

	e := newEnv(t)
	for _, cmd := range cmds {
		if !strings.Contains(harnessUsage, cmd) {
			t.Errorf("SKILL.md command %q missing from harnessUsage", cmd)
		}
		_, _, stderr := e.run(cmd, "--help")
		if strings.Contains(stderr, "unknown command") {
			t.Errorf("SKILL.md command %q is not dispatched by RunHarness: stderr=%q", cmd, stderr)
		}
	}
}
