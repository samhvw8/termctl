package harness

import (
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/samhvw8/termctl/internal/term"
)

func TestCoordinatorLifecycleAndUnknownFields(t *testing.T) {
	t.Parallel()
	r := newRig(t)
	note := filepath.Join(r.reg.Root, "meta-coordinator.md")

	// Initially off.
	list, err := r.tasks.CoordinatorStatus(false)
	if err != nil || len(list) != 0 {
		t.Fatalf("initial status: %v, err=%v", list, err)
	}

	// Turn on with note and context.
	c1, err := r.tasks.CoordinatorOn(CoordinatorOpts{Note: note, Context: "mixed build+research"})
	if err != nil {
		t.Fatal(err)
	}
	if c1.Pane != r.owner.ID || c1.Note != note || c1.Context != "mixed build+research" || c1.Started <= 0 {
		t.Fatalf("unexpected coordinator: %+v", c1)
	}

	// Re-running on same pane preserves Started.
	r.clock.T += 45
	c2, err := r.tasks.CoordinatorOn(CoordinatorOpts{Note: note + ".v2", Context: "updated"})
	if err != nil {
		t.Fatal(err)
	}
	if c2.Started != c1.Started || c2.Note != note+".v2" || c2.Context != "updated" {
		t.Fatalf("re-run did not preserve Started or update fields: c1=%+v c2=%+v", c1, c2)
	}

	// Unknown field in coordinators JSON survives rewrite.
	raw, err := os.ReadFile(r.reg.Path)
	if err != nil {
		t.Fatal(err)
	}
	var doc map[string]any
	if err := json.Unmarshal(raw, &doc); err != nil {
		t.Fatal(err)
	}
	coords := doc["coordinators"].(map[string]any)
	entry := coords[r.owner.ID].(map[string]any)
	entry["future_field"] = "keep-me"
	patched, err := json.Marshal(doc)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(r.reg.Path, patched, 0o600); err != nil {
		t.Fatal(err)
	}
	if err := r.reg.Update(func(d *Data) error { return nil }); err != nil {
		t.Fatal(err)
	}
	after, err := os.ReadFile(r.reg.Path)
	if err != nil || !strings.Contains(string(after), `"future_field": "keep-me"`) {
		t.Fatalf("unknown coordinator field dropped: %s (err=%v)", after, err)
	}

	// Status all returns it.
	all, err := r.tasks.CoordinatorStatus(true)
	if err != nil || len(all) != 1 || all[0].Pane != r.owner.ID {
		t.Fatalf("status --all: %+v err=%v", all, err)
	}

	// Turn off twice: first true, second false.
	was, err := r.tasks.CoordinatorOff()
	if err != nil || !was {
		t.Fatalf("first off: was=%v err=%v", was, err)
	}
	was, err = r.tasks.CoordinatorOff()
	if err != nil || was {
		t.Fatalf("second off: was=%v err=%v", was, err)
	}
	list, err = r.tasks.CoordinatorStatus(true)
	if err != nil || len(list) != 0 {
		t.Fatalf("after off status: %+v err=%v", list, err)
	}
}

func TestCountAgyCheckpoints(t *testing.T) {
	t.Parallel()
	dir := t.TempDir()
	path := filepath.Join(dir, "transcript.jsonl")

	// Include:
	// - escaped "CHECKPOINT" inside a GENERIC tool output (>100 KB line)
	// - 2 genuine top-level "type":"CHECKPOINT" records
	huge := strings.Repeat("x", 120*1024)
	lines := []string{
		`{"step_index":0,"source":"USER","type":"USER_INPUT","content":"hi"}`,
		`{"step_index":1,"source":"MODEL","type":"GENERIC","content":"saw \"type\":\"CHECKPOINT\" ` + huge + `"}`,
		`{"step_index":2,"source":"SYSTEM","type":"CHECKPOINT","status":"DONE","content":"# Resuming from a compaction"}`,
		`{"step_index":3,"source":"MODEL","type":"PLANNER_RESPONSE","content":"ok"}`,
		`{"step_index":4,"source":"SYSTEM","type":"CHECKPOINT","status":"DONE","content":"# Resuming again"}`,
	}
	if err := os.WriteFile(path, []byte(strings.Join(lines, "\n")+"\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	n, ok := countAgyCheckpoints(path)
	if !ok || n != 2 {
		t.Fatalf("countAgyCheckpoints = (%d, %v), want (2, true)", n, ok)
	}
	if n, ok := countAgyCheckpoints(filepath.Join(dir, "missing.jsonl")); ok || n != 0 {
		t.Fatalf("missing file = (%d, %v), want (0, false)", n, ok)
	}
}

func TestRunHookOptionAStateMachine(t *testing.T) {
	t.Parallel()
	r := newRig(t)
	root := r.reg.Root
	tx := filepath.Join(t.TempDir(), "transcript.jsonl")
	if err := os.WriteFile(tx, []byte(`{"step_index":0,"type":"USER_INPUT","content":"start"}`+"\n"), 0o600); err != nil {
		t.Fatal(err)
	}

	envFor := func(pane string) func(string) string {
		// r.owner.ID is fake:<n>; use ITERM_SESSION_ID for zero-IPC env match.
		_, native, _ := strings.Cut(pane, ":")
		return func(k string) string {
			if k == "ITERM_SESSION_ID" {
				return "w0t0p0:" + native
			}
			return ""
		}
	}
	// Seed a coordinator and area lead using iterm2:<native> IDs so EnvPaneID matches cleanly.
	coordPane := "iterm2:COORD1"
	leadPane := "iterm2:LEAD1"
	leafPane := "iterm2:LEAF1"
	envCoord := envFor(coordPane)
	envLead := envFor(leadPane)
	envLeaf := envFor(leafPane)

	// 1. Normal pane -> silent.
	out, err := RunHook("prompt", []byte(`{"session_id":"s-normal","harness":"agy"}`), HookOpts{Root: root, Getenv: envCoord})
	if err != nil || out != "" {
		t.Fatalf("normal pane should be silent: out=%q err=%v", out, err)
	}

	// Seed explicit coordinator + active area lead scope + leaf task.
	notePath := "/tmp/meta-coordinator.md"
	leadNote := "/tmp/backend.md"
	if err := r.reg.Update(func(d *Data) error {
		d.Coordinators[coordPane] = &Coordinator{Pane: coordPane, Note: notePath, Project: "/repo", Started: 100}
		d.Leases["l-lead"] = &Lease{ID: "l-lead", Owner: coordPane, Pane: leadPane, Scope: "s-be", State: "active", SubDepth: 1, Started: 101}
		d.Scopes["s-be"] = &Scope{ID: "s-be", Name: "backend", About: "note: " + leadNote + "; worktype: build", Project: "/repo", Lease: "l-lead", Created: 101}
		d.Leases["l-leaf"] = &Lease{ID: "l-leaf", Owner: leadPane, Pane: leafPane, Job: "t-leaf", State: "active", SubDepth: 0, Started: 102}
		d.Jobs["t-leaf"] = &Job{ID: "t-leaf", Lease: "l-leaf", Title: "fix tests", Status: "running", Started: 102}
		return nil
	}); err != nil {
		t.Fatal(err)
	}

	// 2. Leaf task (SubDepth == 0) -> silent.
	if out, err := RunHook("prompt", []byte(`{"session_id":"s-leaf","harness":"agy"}`), HookOpts{Root: root, Getenv: envLeaf}); err != nil || out != "" {
		t.Fatalf("leaf worker should be silent: out=%q err=%v", out, err)
	}

	// 3. Explicit meta-coordinator prompt before any checkpoint -> compact anchor.
	promptJSON := []byte(`{"session_id":"s-coord","harness":"agy","agy_transcript_path":"` + tx + `"}`)
	out, err = RunHook("prompt", promptJSON, HookOpts{Root: root, Getenv: envCoord})
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(out, "[meta-coordinator]") || !strings.Contains(out, "SwarmWait") || !strings.Contains(out, "backend") || strings.Contains(out, "<meta-coordinator-restore>") {
		t.Fatalf("expected compact meta-coordinator anchor, got: %s", out)
	}

	// 4. Append CHECKPOINT -> next prompt emits FULL restore ONCE.
	f, err := os.OpenFile(tx, os.O_APPEND|os.O_WRONLY, 0o600)
	if err != nil {
		t.Fatal(err)
	}
	_, _ = f.WriteString(`{"step_index":1,"type":"CHECKPOINT","content":"# Resuming from a compaction"}` + "\n")
	f.Close()

	out, err = RunHook("prompt", promptJSON, HookOpts{Root: root, Getenv: envCoord})
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(out, "<meta-coordinator-restore>") || !strings.Contains(out, notePath) || !strings.Contains(out, "native swarm") || !strings.Contains(out, "backend") || !strings.Contains(out, "load skill meta-coordinator") || strings.Contains(out, "skills/agent-ops/meta-coordinator.md") {
		t.Fatalf("expected full restore after CHECKPOINT, got: %s", out)
	}

	// 5. Following prompt with no new CHECKPOINT -> back to compact anchor.
	out, err = RunHook("prompt", promptJSON, HookOpts{Root: root, Getenv: envCoord})
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(out, "<meta-coordinator-restore>") || !strings.Contains(out, "[meta-coordinator]") {
		t.Fatalf("expected single-fire restore then compact anchor, got: %s", out)
	}

	// 6. post-compact with --format agy returns injectSteps shape.
	out, err = RunHook("post-compact", promptJSON, HookOpts{Root: root, Format: "agy", Getenv: envCoord})
	if err != nil {
		t.Fatal(err)
	}
	var agyOut struct {
		InjectSteps []struct {
			SystemMessage struct {
				SystemMessage string `json:"systemMessage"`
			} `json:"systemMessage"`
		} `json:"injectSteps"`
	}
	if err := json.Unmarshal([]byte(out), &agyOut); err != nil || len(agyOut.InjectSteps) != 1 || !strings.Contains(agyOut.InjectSteps[0].SystemMessage.SystemMessage, "<meta-coordinator-restore>") {
		t.Fatalf("bad agy format output: %s (err=%v)", out, err)
	}

	// 6b. post-compact with default claude format emits top-level systemMessage (for Codex + Claude).
	out, err = RunHook("post-compact", promptJSON, HookOpts{Root: root, Getenv: envCoord})
	if err != nil {
		t.Fatal(err)
	}
	var pcOut map[string]any
	if err := json.Unmarshal([]byte(out), &pcOut); err != nil {
		t.Fatalf("bad post-compact JSON: %s (err=%v)", out, err)
	}
	if sm, ok := pcOut["systemMessage"].(string); !ok || !strings.Contains(sm, "<meta-coordinator-restore>") {
		t.Fatalf("post-compact missing top-level systemMessage: %s", out)
	}
	if _, hasHSO := pcOut["hookSpecificOutput"]; hasHSO {
		t.Fatalf("post-compact should not emit hookSpecificOutput: %s", out)
	}

	// 7. Area lead prompt (agy) + session-start full restore (claude format).
	out, err = RunHook("prompt", []byte(`{"session_id":"s-lead","harness":"agy"}`), HookOpts{Root: root, Getenv: envLead})
	if err != nil || !strings.Contains(out, "[area-lead:backend]") || !strings.Contains(out, "SwarmWait") {
		t.Fatalf("area lead compact anchor mismatch: %s (err=%v)", out, err)
	}
	out, err = RunHook("session-start", []byte(`{"session_id":"s-lead","harness":"claude"}`), HookOpts{Root: root, Getenv: envLead})
	if err != nil || !strings.Contains(out, "<area-lead-restore>") || !strings.Contains(out, leadNote) || !strings.Contains(out, "t-leaf: fix tests") || strings.Contains(out, "SwarmWait") {
		t.Fatalf("area lead claude restore mismatch: %s (err=%v)", out, err)
	}

	// 8. Implicit meta-coordinator: delete explicit coordinator entry; pane still owns active SubDepth>=1 scope.
	if err := r.reg.Update(func(d *Data) error {
		delete(d.Coordinators, coordPane)
		return nil
	}); err != nil {
		t.Fatal(err)
	}
	out, err = RunHook("prompt", []byte(`{"session_id":"s-imp","harness":"claude"}`), HookOpts{Root: root, Getenv: envCoord})
	if err != nil || !strings.Contains(out, "[meta-coordinator]") || strings.Contains(out, "SwarmWait") {
		t.Fatalf("implicit meta-coordinator anchor mismatch: %s (err=%v)", out, err)
	}

	// 9. Drop the scope -> pane goes silent again.
	if err := r.reg.Update(func(d *Data) error {
		d.Scopes["s-be"].Dropped = true
		return nil
	}); err != nil {
		t.Fatal(err)
	}
	out, err = RunHook("prompt", []byte(`{"session_id":"s-imp","harness":"claude"}`), HookOpts{Root: root, Getenv: envCoord})
	if err != nil || out != "" {
		t.Fatalf("after dropping scope pane should be silent: out=%q err=%v", out, err)
	}
}

func TestCoordinatorLeadHierarchyAndCycles(t *testing.T) {
	t.Parallel()
	r := newRig(t)

	// Make owner Lead Router.
	leadTrue := true
	leadFalse := false
	cLead, err := r.tasks.CoordinatorOn(CoordinatorOpts{Name: "router", Lead: &leadTrue, Project: "/ws"})
	if err != nil {
		t.Fatal(err)
	}
	if !cLead.Lead || cLead.Name != "router" || cLead.Parent != "" {
		t.Fatalf("unexpected lead coordinator: %+v", cLead)
	}

	// Add a second coordinator via ControlPlane under the lead router.
	cp := NewControlPlane(r.reg.Root, "", r.clock)
	parentLead := cLead.Pane
	subPane := "iterm2:SUB1"
	cSub, existed, err := cp.SetCoordinatorWithOpts(SetCoordinatorOpts{
		Pane:    subPane,
		Active:  true,
		Name:    "growtrics",
		Parent:  &parentLead,
		Project: "/ws/growtrics",
	})
	if err != nil || existed {
		t.Fatalf("create sub-coord: c=%+v existed=%v err=%v", cSub, existed, err)
	}
	if cSub.Lead || cSub.Parent != cLead.Pane || cSub.Name != "growtrics" {
		t.Fatalf("unexpected sub-coord: %+v", cSub)
	}

	// Lead: nil preserves Lead status on update.
	cLeadUpd, err := r.tasks.CoordinatorOn(CoordinatorOpts{Context: "updated ctx"})
	if err != nil || !cLeadUpd.Lead || cLeadUpd.Context != "updated ctx" {
		t.Fatalf("Lead:nil did not preserve Lead: %+v err=%v", cLeadUpd, err)
	}

	// Reject explicit Lead: true + non-empty Parent.
	if _, _, err := cp.SetCoordinatorWithOpts(SetCoordinatorOpts{
		Pane:   subPane,
		Active: true,
		Lead:   &leadTrue,
		Parent: &parentLead,
	}); err == nil {
		t.Fatal("expected error when setting both Lead:true and non-empty Parent")
	}

	// Reject self-parent cycle.
	selfParent := subPane
	if _, _, err := cp.SetCoordinatorWithOpts(SetCoordinatorOpts{
		Pane:   subPane,
		Active: true,
		Parent: &selfParent,
	}); err == nil {
		t.Fatal("expected error for self-parent cycle")
	}

	// Reject 2-node parent cycle (create SUB2 parented to SUB1, then try SUB1 parented to SUB2).
	sub2Pane := "iterm2:SUB2"
	if _, _, err := cp.SetCoordinatorWithOpts(SetCoordinatorOpts{
		Pane:   sub2Pane,
		Active: true,
		Name:   "sub2",
		Parent: &selfParent,
	}); err != nil {
		t.Fatal(err)
	}
	pSub2 := sub2Pane
	if _, _, err := cp.SetCoordinatorWithOpts(SetCoordinatorOpts{
		Pane:   subPane,
		Active: true,
		Parent: &pSub2,
	}); err == nil {
		t.Fatal("expected error for 2-node parent cycle")
	}

	// Promote SUB1 to Lead -> clears Lead on owner and clears SUB1's Parent.
	promoted, _, err := cp.SetCoordinatorWithOpts(SetCoordinatorOpts{
		Pane:   subPane,
		Active: true,
		Lead:   &leadTrue,
	})
	if err != nil || !promoted.Lead || promoted.Parent != "" {
		t.Fatalf("promote SUB1: %+v err=%v", promoted, err)
	}
	all, err := r.tasks.CoordinatorStatus(true)
	if err != nil || len(all) != 3 {
		t.Fatalf("status all: %+v err=%v", all, err)
	}
	if all[0].Pane != subPane || !all[0].Lead {
		t.Fatalf("expected Lead Router sorted first, got: %+v", all)
	}
	for _, c := range all[1:] {
		if c.Lead {
			t.Fatalf("expected only one Lead globally, got duplicate lead: %+v", all)
		}
	}

	// Turning off SUB1 clears SUB2's dangling Parent.
	if _, was, err := cp.SetCoordinatorWithOpts(SetCoordinatorOpts{Pane: subPane, Active: false}); err != nil || !was {
		t.Fatalf("turn off SUB1: was=%v err=%v", was, err)
	}
	d, err := r.reg.Read()
	if err != nil {
		t.Fatal(err)
	}
	if d.Coordinators[sub2Pane].Parent != "" {
		t.Fatalf("expected dangling parent cleared, got: %+v", d.Coordinators[sub2Pane])
	}

	// Lead: false demotes explicitly.
	if _, _, err := cp.SetCoordinatorWithOpts(SetCoordinatorOpts{Pane: cLead.Pane, Active: true, Lead: &leadTrue}); err != nil {
		t.Fatal(err)
	}
	demoted, _, err := cp.SetCoordinatorWithOpts(SetCoordinatorOpts{Pane: cLead.Pane, Active: true, Lead: &leadFalse})
	if err != nil || demoted.Lead {
		t.Fatalf("demote lead: %+v err=%v", demoted, err)
	}
}

func TestDetectHookHarness(t *testing.T) {
	t.Parallel()
	noEnv := func(string) string { return "" }
	envH := func(val string) func(string) string {
		return func(k string) string {
			if k == "HORDO_HARNESS" {
				return val
			}
			return ""
		}
	}
	cases := []struct {
		name   string
		format string
		raw    string
		getenv func(string) string
		want   string
	}{
		{"explicit agy format wins", "agy", `{"harness":"claude"}`, envH("codex"), "agy"},
		{"HORDO_HARNESS agy", "", `{}`, envH("agy"), "agy"},
		{"HORDO_HARNESS codex", "claude", `{}`, envH("CODEX"), "codex"},
		{"payload harness", "", `{"harness":"agy"}`, noEnv, "agy"},
		{"agy_transcript_path", "", `{"agy_transcript_path":"/tmp/x.jsonl"}`, noEnv, "agy"},
		{"transcriptPath without transcript_path", "", `{"transcriptPath":"/tmp/x.jsonl"}`, noEnv, "agy"},
		{"default claude", "", `{}`, noEnv, "claude"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			if got := DetectHookHarness(tc.format, []byte(tc.raw), tc.getenv); got != tc.want {
				t.Fatalf("DetectHookHarness(%q, %q) = %q, want %q", tc.format, tc.raw, got, tc.want)
			}
		})
	}
}

func TestRunHookFiveTierMatrix(t *testing.T) {
	t.Parallel()
	r := newRig(t)
	root := r.reg.Root
	txWorker := filepath.Join(t.TempDir(), "worker.jsonl")
	if err := os.WriteFile(txWorker, []byte(`{"step_index":0,"type":"USER_INPUT","content":"start"}`+"\n"), 0o600); err != nil {
		t.Fatal(err)
	}

	envFor := func(pane string) func(string) string {
		_, native, _ := strings.Cut(pane, ":")
		return func(k string) string {
			if k == "ITERM_SESSION_ID" {
				return "w0t0p0:" + native
			}
			return ""
		}
	}

	routerPane := "iterm2:ROUTER"
	subPane := "iterm2:GROW"
	leadPane := "iterm2:MOBILE"
	workerPane := "iterm2:WORK1"
	normalPane := "iterm2:NORM1"

	if err := r.reg.Update(func(d *Data) error {
		d.Coordinators[routerPane] = &Coordinator{Pane: routerPane, Name: "router", Lead: true, Project: "/ws", Note: "/tmp/router.md", Started: 10}
		d.Coordinators[subPane] = &Coordinator{Pane: subPane, Name: "growtrics", Parent: routerPane, Project: "/ws/growtrics", Note: "/tmp/grow.md", Started: 20}
		// Seed 9 more sub-coordinators so Lead Router truncation (+N more) is exercised.
		for i := 0; i < 9; i++ {
			id := "iterm2:EXTRA" + string(rune('0'+i))
			d.Coordinators[id] = &Coordinator{Pane: id, Name: "proj-" + string(rune('a'+i)), Parent: routerPane, Project: "/ws/p" + string(rune('a'+i)), Started: float64(30 + i)}
		}
		d.Leases["l-mob"] = &Lease{ID: "l-mob", Owner: subPane, Pane: leadPane, Scope: "s-mob", State: "active", SubDepth: 1, Started: 50}
		d.Scopes["s-mob"] = &Scope{ID: "s-mob", Name: "mobile-bench", Project: "/ws/growtrics", About: "note: /tmp/mob.md", Lease: "l-mob", Created: 50}
		d.Leases["l-work"] = &Lease{ID: "l-work", Owner: leadPane, Pane: workerPane, Job: "t-fix", State: "active", SubDepth: 0, Started: 60}
		d.Jobs["t-fix"] = &Job{ID: "t-fix", Lease: "l-work", Title: "fix exit 4", Status: "running", Started: 60}
		return nil
	}); err != nil {
		t.Fatal(err)
	}

	// 1. Lead Router: compact anchor and full restore list sub-coordinators + leads + truncation.
	out, err := RunHook("prompt", []byte(`{"session_id":"s-r","harness":"agy"}`), HookOpts{Root: root, Getenv: envFor(routerPane)})
	if err != nil || !strings.Contains(out, "[lead-router]") || !strings.Contains(out, "growtrics") || !strings.Contains(out, "mobile-bench") || !strings.Contains(out, "(+2 more)") || !strings.Contains(out, "skill: meta-coordinator") {
		t.Fatalf("lead router compact anchor mismatch: %s (err=%v)", out, err)
	}
	out, err = RunHook("session-start", []byte(`{"session_id":"s-r","harness":"agy"}`), HookOpts{Root: root, Getenv: envFor(routerPane)})
	if err != nil || !strings.Contains(out, "<lead-router-restore>") || !strings.Contains(out, "coordinator status --all") || !strings.Contains(out, "/tmp/router.md") || !strings.Contains(out, "load skill meta-coordinator") || strings.Contains(out, "skills/agent-ops/meta-coordinator.md") {
		t.Fatalf("lead router restore mismatch: %s (err=%v)", out, err)
	}

	// 2. Sub-Coordinator: includes own name, child lead, and report-up target (Lead Router).
	out, err = RunHook("prompt", []byte(`{"session_id":"s-sub","harness":"claude"}`), HookOpts{Root: root, Getenv: envFor(subPane)})
	if err != nil || !strings.Contains(out, "[meta-coordinator:growtrics]") || !strings.Contains(out, "mobile-bench") || !strings.Contains(out, "lead router ("+routerPane+")") || !strings.Contains(out, "skill: meta-coordinator") {
		t.Fatalf("sub-coordinator anchor mismatch: %s (err=%v)", out, err)
	}
	out, err = RunHook("session-start", []byte(`{"session_id":"s-sub","harness":"claude"}`), HookOpts{Root: root, Getenv: envFor(subPane)})
	if err != nil || !strings.Contains(out, "<meta-coordinator-restore>") || !strings.Contains(out, "Reports to: lead router ("+routerPane+")") || !strings.Contains(out, "load skill meta-coordinator") || strings.Contains(out, "skills/agent-ops/meta-coordinator.md") {
		t.Fatalf("sub-coordinator restore mismatch: %s (err=%v)", out, err)
	}

	// 3. Area Lead: includes owner label (growtrics) and delegation / no-task-wait guidance.
	out, err = RunHook("prompt", []byte(`{"session_id":"s-al","harness":"claude"}`), HookOpts{Root: root, Getenv: envFor(leadPane)})
	if err != nil || !strings.Contains(out, "[area-lead:mobile-bench]") || !strings.Contains(out, "growtrics ("+subPane+")") || !strings.Contains(out, "never task wait") || !strings.Contains(out, "Stay free for incoming msgs") || !strings.Contains(out, "skill: meta-coordinator") {
		t.Fatalf("area lead anchor mismatch: %s (err=%v)", out, err)
	}
	// Area Lead under HORDO_HARNESS=agy (without --format agy) emits SwarmWait warning.
	agyEnv := func(k string) string {
		if k == "HORDO_HARNESS" {
			return "agy"
		}
		return envFor(leadPane)(k)
	}
	out, err = RunHook("prompt", []byte(`{"session_id":"s-al-agy"}`), HookOpts{Root: root, Getenv: agyEnv})
	if err != nil || !strings.Contains(out, "SwarmWait") || !strings.Contains(out, "blocks msgs") {
		t.Fatalf("area lead agy SwarmWait warning missing: %s (err=%v)", out, err)
	}
	out, err = RunHook("session-start", []byte(`{"session_id":"s-al-agy"}`), HookOpts{Root: root, Getenv: agyEnv})
	if err != nil || !strings.Contains(out, "<area-lead-restore>") || !strings.Contains(out, "SwarmWait") || !strings.Contains(out, "NEVER execute builds, edits, tests, reviews") {
		t.Fatalf("area lead agy restore mismatch: %s (err=%v)", out, err)
	}

	// 4. Managed Worker: silent on ordinary prompt, restores on session-start, post-compact, and CHECKPOINT.
	workerPrompt := []byte(`{"session_id":"s-w","harness":"agy","agy_transcript_path":"` + txWorker + `"}`)
	out, err = RunHook("prompt", workerPrompt, HookOpts{Root: root, Getenv: envFor(workerPane)})
	if err != nil || out != "" {
		t.Fatalf("managed worker ordinary prompt must be silent: out=%q err=%v", out, err)
	}
	out, err = RunHook("session-start", workerPrompt, HookOpts{Root: root, Getenv: envFor(workerPane)})
	if err != nil || !strings.Contains(out, "<managed-worker-restore>") || !strings.Contains(out, "t-fix") || !strings.Contains(out, "mobile-bench ("+leadPane+")") || !strings.Contains(out, "task progress t-fix --summary") || !strings.Contains(out, "task done t-fix --status ok|failed|blocked --summary") || !strings.Contains(out, "load agent-ops") {
		t.Fatalf("managed worker session-start restore mismatch: %s (err=%v)", out, err)
	}
	out, err = RunHook("post-compact", workerPrompt, HookOpts{Root: root, Getenv: envFor(workerPane)})
	if err != nil || !strings.Contains(out, "<managed-worker-restore>") {
		t.Fatalf("managed worker post-compact restore mismatch: %s (err=%v)", out, err)
	}
	f, err := os.OpenFile(txWorker, os.O_APPEND|os.O_WRONLY, 0o600)
	if err != nil {
		t.Fatal(err)
	}
	_, _ = f.WriteString(`{"step_index":1,"type":"CHECKPOINT","content":"# Compaction"}` + "\n")
	f.Close()
	out, err = RunHook("prompt", workerPrompt, HookOpts{Root: root, Getenv: envFor(workerPane)})
	if err != nil || !strings.Contains(out, "<managed-worker-restore>") {
		t.Fatalf("managed worker should restore on new CHECKPOINT: %s (err=%v)", out, err)
	}
	out, err = RunHook("prompt", workerPrompt, HookOpts{Root: root, Getenv: envFor(workerPane)})
	if err != nil || out != "" {
		t.Fatalf("managed worker next prompt after restore should be silent: out=%q err=%v", out, err)
	}

	// 5. Normal pane: silent on all events.
	for _, ev := range []string{"session-start", "prompt", "post-compact"} {
		out, err = RunHook(ev, []byte(`{"session_id":"s-n","harness":"claude"}`), HookOpts{Root: root, Getenv: envFor(normalPane)})
		if err != nil || out != "" {
			t.Fatalf("normal pane %s should be silent: out=%q err=%v", ev, out, err)
		}
	}
}

func TestDeliverInboundChannelFallsBackToLeadRouter(t *testing.T) {
	t.Parallel()
	r := newRig(t)
	cp := NewControlPlane(r.reg.Root, "", r.clock)
	cp.Factory = func(_ string, _ map[string]string) (term.Backend, error) {
		return r.b, nil
	}
	leadTrue := true
	if _, _, err := cp.SetCoordinatorWithOpts(SetCoordinatorOpts{
		Pane:   r.owner.ID,
		Active: true,
		Lead:   &leadTrue,
		Name:   "router",
	}); err != nil {
		t.Fatal(err)
	}

	_, dedup, err := cp.DeliverInboundChannel(InboundEvent{
		Adapter:      "telegram",
		ExternalChat: "chat-1",
		SenderID:     "user-1",
		EventID:      "ev-1",
		Text:         "route this task",
		Policy:       &ChannelRoute{Adapter: "telegram", AllowedUsers: []string{"user-1"}},
	})
	if err != nil || dedup {
		t.Fatalf("DeliverInboundChannel: dedup=%v err=%v", dedup, err)
	}
	d, err := r.reg.Read()
	if err != nil {
		t.Fatal(err)
	}
	found := false
	for _, n := range d.Notices {
		if n != nil && n.Owner == r.owner.ID && strings.Contains(n.Text, "route this task") {
			found = true
		}
	}
	if !found {
		for _, ev := range r.b.Events {
			if ev.Kind == "text" && ev.Pane == r.owner.ID && strings.Contains(ev.Text, "route this task") {
				found = true
				break
			}
		}
	}
	if !found {
		t.Fatalf("expected queued or delivered message for lead router %s, notices=%+v events=%+v", r.owner.ID, d.Notices, r.b.Events)
	}
}

func TestRunHookFactoryWorkerAndClaimOverlay(t *testing.T) {
	t.Parallel()
	r := newRig(t)
	root := r.reg.Root
	now := 1000.0
	clock := funcClock{now: func() float64 { return now }}
	board := NewBoardStore(root, clock)

	envFor := func(pane string) func(string) string {
		_, native, _ := strings.Cut(pane, ":")
		return func(k string) string {
			if k == "ITERM_SESSION_ID" {
				return "w0t0p0:" + native
			}
			return ""
		}
	}

	soloPane := "iterm2:SOLO1"
	leadPane := "iterm2:LEAD2"
	workerPane := "iterm2:WORK2"

	// 1. Standalone pane holding an active claim -> factory-worker restore & prompt anchor.
	item, err := board.Post(BoardPostOpts{
		Title:   "Fix claim expiry",
		Project: "/repo",
		Oracle:  "go test ./internal/harness -run TestBoardClaimExpiry",
		Paths:   []string{"internal/harness/board.go"},
		Risk:    "low",
	})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := board.Claim(item.ID, BoardClaimOpts{Owner: soloPane, TTL: 30 * time.Minute}); err != nil {
		t.Fatal(err)
	}

	hookOpts := HookOpts{Root: root, Getenv: envFor(soloPane), Now: func() float64 { return now }}
	for _, ev := range []string{"session-start", "post-compact"} {
		out, err := RunHook(ev, []byte(`{"session_id":"s-solo","harness":"claude"}`), hookOpts)
		if err != nil || !strings.Contains(out, "<factory-worker-restore>") || !strings.Contains(out, item.ID) || !strings.Contains(out, "TestBoardClaimExpiry") || !strings.Contains(out, "internal/harness/board.go") || !strings.Contains(out, "load skill software-factory") {
			t.Fatalf("factory %s mismatch: out=%q err=%v", ev, out, err)
		}
	}
	out, err := RunHook("prompt", []byte(`{"session_id":"s-solo","harness":"claude"}`), hookOpts)
	if err != nil || !strings.Contains(out, "[factory:"+item.ID+"]") || !strings.Contains(out, "internal/harness/board.go") || !strings.Contains(out, "skill: software-factory") {
		t.Fatalf("factory prompt mismatch: out=%q err=%v", out, err)
	}

	// Advancing past TTL expiry clears the claim in memory and silences the hook.
	now += (31 * time.Minute).Seconds()
	for _, ev := range []string{"prompt", "session-start"} {
		out, err = RunHook(ev, []byte(`{"session_id":"s-solo","harness":"claude"}`), hookOpts)
		if err != nil || out != "" {
			t.Fatalf("expired factory claim %s should be silent: out=%q err=%v", ev, out, err)
		}
	}

	// 2. Managed leaf worker holding a claim matched via TaskID -> overlay on restore & prompt.
	if err := r.reg.Update(func(d *Data) error {
		d.Leases["l-work2"] = &Lease{ID: "l-work2", Owner: leadPane, Pane: workerPane, Job: "t-fact", State: "active", SubDepth: 0, Started: now}
		d.Jobs["t-fact"] = &Job{ID: "t-fact", Lease: "l-work2", Title: "board fix", Status: "running", Started: now}
		return nil
	}); err != nil {
		t.Fatal(err)
	}
	item2, err := board.Post(BoardPostOpts{
		Title:   "Guard path lease overlap",
		Project: "/repo",
		Oracle:  "go test ./internal/harness -run TestBoardPathOverlap",
		Paths:   []string{"internal/harness/hook.go"},
		Risk:    "medium",
	})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := board.Claim(item2.ID, BoardClaimOpts{Owner: "other-label", TaskID: "t-fact", TTL: 30 * time.Minute}); err != nil {
		t.Fatal(err)
	}

	wOpts := HookOpts{Root: root, Getenv: envFor(workerPane), Now: func() float64 { return now }}
	out, err = RunHook("session-start", []byte(`{"session_id":"s-wf","harness":"claude"}`), wOpts)
	if err != nil || !strings.Contains(out, "<managed-worker-restore>") || !strings.Contains(out, item2.ID) || !strings.Contains(out, "load skill software-factory") || !strings.Contains(out, "load agent-ops") {
		t.Fatalf("managed worker overlay restore mismatch: out=%q err=%v", out, err)
	}
	out, err = RunHook("prompt", []byte(`{"session_id":"s-wf","harness":"claude"}`), wOpts)
	if err != nil || !strings.Contains(out, "[factory:"+item2.ID+"]") || !strings.Contains(out, "skill: software-factory") {
		t.Fatalf("managed worker overlay prompt mismatch: out=%q err=%v", out, err)
	}

	// After releasing the claim to verify, ordinary leaf worker prompt returns silent again.
	if _, err := board.Release(item2.ID, BoardReleaseOpts{Owner: "other-label", Status: "verify", Summary: "oracle passes"}); err != nil {
		t.Fatal(err)
	}
	out, err = RunHook("prompt", []byte(`{"session_id":"s-wf","harness":"claude"}`), wOpts)
	if err != nil || out != "" {
		t.Fatalf("released worker prompt should be silent: out=%q err=%v", out, err)
	}
}
