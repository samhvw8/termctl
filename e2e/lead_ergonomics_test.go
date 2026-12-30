package e2e

import (
	"bytes"
	"encoding/json"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func TestLeadDelegationErgonomicsAndStateGCE2E(t *testing.T) {
	r := newRig(t)
	r.extraEnv = []string{"TERMCTL_TELEMETRY="}
	coord, _ := r.lead()
	stateDir := filepath.Join(r.tmp, "state")

	// Start an area-lead pane running the fake harness as omp (calibrated input box so draft refusal works).
	leadLog := filepath.Join(r.tmp, "mob-lead.log")
	lead := r.tmux("new-window", "-d", "-P", "-F", "#{pane_id}", "-n", "mob-lead", "--", ompCmd(leadLog))
	r.tmux("set-option", "-p", "-t", lead, "@termctl_label", "mob-lead")
	waitFor(t, "mob-lead prompt", func() bool { return strings.Contains(r.tmux("capture-pane", "-p", "-t", lead), "╰─") })

	runHookEnv := func(pane, event, stdin string, extra ...string) (int, string, string) {
		t.Helper()
		cmd := exec.Command(filepath.Join(binDir, "harness-ops"), "hook", event)
		cmd.Stdin = strings.NewReader(stdin)
		var out, errb bytes.Buffer
		cmd.Stdout, cmd.Stderr = &out, &errb
		for _, kv := range os.Environ() {
			if !strings.HasPrefix(kv, "ITERM_SESSION_ID=") && !strings.HasPrefix(kv, "REX_") && (!strings.HasPrefix(kv, "TMUX") || strings.HasPrefix(kv, "TMUX_TMPDIR=")) {
				cmd.Env = append(cmd.Env, kv)
			}
		}
		pid := strings.TrimSpace(r.tmux("display-message", "-p", "#{pid}"))
		cmd.Env = append(cmd.Env, fmt.Sprintf("TMUX=%s,%s,0", r.socketPath, pid), "TMUX_PANE="+pane, "TERMCTL_STATE_DIR="+stateDir, "TERMCTL_TELEMETRY=")
		cmd.Env = append(cmd.Env, extra...)
		err := cmd.Run()
		code := 0
		if ee, ok := err.(*exec.ExitError); ok {
			code = ee.ExitCode()
		} else if err != nil {
			t.Fatal(err)
		}
		return code, out.String(), errb.String()
	}

	// 1. Attach area lead (--sub-depth 1 --notify): verify delegation prompt and ActiveWorkers == 0.
	code, out, stderr := r.ops(coord, "attach", "tmux:"+lead, "--name", "mob-lead", "--sub-depth", "1", "--notify")
	if code != 0 || !strings.Contains(out, "mob-lead (s") {
		t.Fatalf("attach mob-lead: code=%d out=%q stderr=%q", code, out, stderr)
	}
	waitFor(t, "area-lead attach prompt delivered", func() bool {
		joined := strings.Join(readLog(leadLog), "\n")
		return strings.Contains(joined, "as area lead (--sub-depth 1)") && strings.Contains(joined, "never block on task wait")
	})
	code, out, stderr = r.ops(coord, "scope", "ls", "--json")
	if code != 0 {
		t.Fatalf("scope ls --json: code=%d out=%q stderr=%q", code, out, stderr)
	}
	var scopes []map[string]any
	if err := json.Unmarshal([]byte(out), &scopes); err != nil {
		t.Fatalf("decode scope ls --json: %v (%s)", err, out)
	}
	if len(scopes) != 1 {
		t.Fatalf("expected 1 scope, got %v", scopes)
	}
	if aw, _ := scopes[0]["active_workers"].(float64); aw != 0 {
		t.Fatalf("expected active_workers=0, got %v", scopes[0])
	}
	if code, lsTxt, _ := r.ops(coord, "scope", "ls"); code != 0 || !strings.Contains(lsTxt, "[0w]") {
		t.Fatalf("expected [0w] in scope ls: code=%d out=%q", code, lsTxt)
	}

	// 2. HORDO_HARNESS=agy hook prompt on area lead emits SwarmWait warning and records agy harness.
	code, hookOut, hookErr := runHookEnv(lead, "prompt", `{"session_id":"e2e-lead"}`, "HORDO_HARNESS=agy")
	if code != 0 || !strings.Contains(hookOut, "[area-lead:mob-lead]") || !strings.Contains(hookOut, "SwarmWait") || !strings.Contains(hookOut, "blocks msgs") {
		t.Fatalf("HORDO_HARNESS=agy hook prompt: code=%d out=%q err=%q", code, hookOut, hookErr)
	}

	// 3. Lead spawns a child worker -> ActiveWorkers becomes 1, [1w] in scope ls, workers: 1 in scope show.
	workerLog := filepath.Join(r.tmp, "child-worker.log")
	code, out, stderr = r.ops(lead, "task", "new", "generic", "--title", "sub-fix", "--brief", "fix it", "--cwd", r.tmp, "--command", fakeCmd(workerLog), "--timeout", "60")
	if code != 0 {
		t.Fatalf("task new: code=%d out=%q stderr=%q", code, out, stderr)
	}
	tid := strings.Fields(out)[0]
	code, showOut, stderr := r.ops(lead, "task", "show", "--json", tid)
	if code != 0 {
		t.Fatalf("task show --json: code=%d out=%q stderr=%q", code, showOut, stderr)
	}
	var tv map[string]any
	if err := json.Unmarshal([]byte(showOut), &tv); err != nil {
		t.Fatalf("decode task show: %v", err)
	}
	workerPane, _ := tv["pane"].(string)
	workerPane = strings.TrimPrefix(workerPane, "tmux:")
	if workerPane == "" {
		t.Fatalf("missing worker pane in task view: %v", tv)
	}
	if code, lsTxt, _ := r.ops(coord, "scope", "ls"); code != 0 || !strings.Contains(lsTxt, "[1w]") {
		t.Fatalf("expected [1w] in scope ls after spawn: code=%d out=%q", code, lsTxt)
	}
	if code, ssTxt, _ := r.ops(coord, "scope", "show", "mob-lead"); code != 0 || !strings.Contains(ssTxt, "workers:") || !strings.Contains(ssTxt, "1") {
		t.Fatalf("expected workers: 1 in scope show: code=%d out=%q", code, ssTxt)
	}

	// 4. Managed worker restore prints valid --summary / --status flags.
	code, wHookOut, wHookErr := runHookEnv(workerPane, "session-start", `{"session_id":"e2e-worker"}`)
	if code != 0 || !strings.Contains(wHookOut, "task progress "+tid+" --summary") || !strings.Contains(wHookOut, "task done "+tid+" --status ok|failed|blocked --summary") {
		t.Fatalf("managed worker restore: code=%d out=%q err=%q", code, wHookOut, wHookErr)
	}

	// 5. Positional task progress & task done work end-to-end.
	if code, out, stderr := r.ops(workerPane, "task", "progress", tid, "halfway", "done"); code != 0 || !strings.Contains(out, "progress noted") {
		t.Fatalf("positional task progress: code=%d out=%q stderr=%q", code, out, stderr)
	}
	if code, out, _ := r.ops(lead, "task", "show", tid); code != 0 || !strings.Contains(out, "halfway done") {
		t.Fatalf("task show missing progress text: code=%d out=%q", code, out)
	}
	if code, out, stderr := r.ops(workerPane, "task", "done", tid, "all", "green"); code != 0 || !strings.Contains(out, "ready") {
		t.Fatalf("positional task done: code=%d out=%q stderr=%q", code, out, stderr)
	}
	if code, out, _ := r.ops(lead, "task", "show", tid); code != 0 || !strings.Contains(out, "ready") || !strings.Contains(out, "all green") {
		t.Fatalf("task show missing ready/all green: code=%d out=%q", code, out)
	}

	// 6. task wait warns on area-lead pane; --force silences it.
	code, _, waitErr := r.ops(lead, "task", "wait", tid, "--timeout", "5")
	if code != 0 || !strings.Contains(waitErr, "task wait blocks incoming messages") {
		t.Fatalf("expected task wait warning on lead: code=%d stderr=%q", code, waitErr)
	}
	code, _, waitForceErr := r.ops(lead, "task", "wait", tid, "--timeout", "5", "--force")
	if code != 0 || strings.Contains(waitForceErr, "task wait blocks incoming messages") {
		t.Fatalf("expected --force to silence task wait warning: code=%d stderr=%q", code, waitForceErr)
	}

	// Accept and close child task so mob-lead is back to 0 active workers.
	if code, out, stderr := r.ops(lead, "task", "accept", "--close", tid); code != 0 {
		t.Fatalf("task accept --close: code=%d out=%q stderr=%q", code, out, stderr)
	}

	// 7. Unknown command suggestions.
	suggestCases := []struct {
		args []string
		want string
	}{
		{[]string{"list"}, "did you mean 'ls'?"},
		{[]string{"version"}, "did you mean '--version'?"},
		{[]string{"screen"}, "did you mean 'read'?"},
		{[]string{"task", "status"}, "did you mean 'task show <id>' or 'task ls'?"},
		{[]string{"scope", "attach"}, "did you mean 'harness-ops attach <pane>'?"},
	}
	for _, tc := range suggestCases {
		code, _, stderr := r.ops(coord, tc.args...)
		if code != 2 || !strings.Contains(stderr, tc.want) {
			t.Errorf("%v: code=%d stderr=%q, want %q", tc.args, code, stderr, tc.want)
		}
	}

	// 8. Busy-lead hint + lead.busy_no_workers telemetry when mob-lead has a draft and 0 active workers.
	r.tmux("send-keys", "-t", lead, "-l", "unfinished draft")
	waitFor(t, "mob-lead draft shown", func() bool {
		return strings.Contains(r.tmux("capture-pane", "-p", "-t", lead), "unfinished draft")
	})
	code, _, sendErr := r.ops(coord, "send", "--no-queue", "tmux:"+lead, "ping")
	if code != 4 || !strings.Contains(sendErr, "busy with 0 active harness-ops workers") {
		t.Fatalf("expected exit 4 + busy-lead hint: code=%d stderr=%q", code, sendErr)
	}
	code, telOut, telErr := r.ops(coord, "telemetry", "--json")
	if code != 0 {
		t.Fatalf("telemetry --json: code=%d out=%q err=%q", code, telOut, telErr)
	}
	var tel map[string]any
	if err := json.Unmarshal([]byte(telOut), &tel); err != nil {
		t.Fatalf("decode telemetry: %v (%s)", err, telOut)
	}
	byHarness, _ := tel["by_harness"].(map[string]any)
	if agyN, _ := byHarness["agy"].(float64); agyN < 1 {
		t.Fatalf("expected by_harness.agy >= 1, got %v", tel)
	}
	if busyN, _ := tel["lead_busy_no_workers"].(float64); busyN < 1 {
		t.Fatalf("expected lead_busy_no_workers >= 1, got %v", tel)
	}

	// 9. state gc --dry-run and real state gc on injected stale active lease (>60s old, dead pane).
	regPath := filepath.Join(stateDir, "registry.json")
	rawReg, err := os.ReadFile(regPath)
	if err != nil {
		t.Fatalf("read registry.json: %v", err)
	}
	var regDoc map[string]any
	if err := json.Unmarshal(rawReg, &regDoc); err != nil {
		t.Fatalf("decode registry.json: %v", err)
	}
	pid := strings.TrimSpace(r.tmux("display-message", "-p", "#{pid}"))
	staleStarted := float64(time.Now().Unix() - 300)
	leases := regDoc["leases"].(map[string]any)
	jobs := regDoc["jobs"].(map[string]any)
	leases["lstale"] = map[string]any{
		"id":      "lstale",
		"owner":   "tmux:" + coord,
		"pane":    "tmux:%999",
		"ref":     map[string]any{"pid": pid},
		"job":     "tstale",
		"state":   "active",
		"started": staleStarted,
	}
	jobs["tstale"] = map[string]any{
		"id":      "tstale",
		"lease":   "lstale",
		"title":   "stale-e2e",
		"status":  "running",
		"started": staleStarted,
	}
	patched, err := json.Marshal(regDoc)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(regPath, patched, 0o600); err != nil {
		t.Fatal(err)
	}

	code, dryOut, dryErr := r.ops(coord, "state", "gc", "--dry-run", "--json")
	if code != 0 {
		t.Fatalf("state gc --dry-run: code=%d out=%q err=%q", code, dryOut, dryErr)
	}
	var dryRes map[string]any
	if err := json.Unmarshal([]byte(dryOut), &dryRes); err != nil {
		t.Fatalf("decode dry gc: %v (%s)", err, dryOut)
	}
	if dryRes["dry_run"] != true || dryRes["pruned_leases"].(float64) != 1 || dryRes["pruned_jobs"].(float64) != 1 {
		t.Fatalf("unexpected dry-run gc result: %v", dryRes)
	}
	// Confirm dry-run did not mutate registry.
	afterDry, _ := os.ReadFile(regPath)
	var afterDryDoc map[string]any
	_ = json.Unmarshal(afterDry, &afterDryDoc)
	if afterDryDoc["leases"].(map[string]any)["lstale"].(map[string]any)["state"] != "active" {
		t.Fatalf("dry-run mutated lstale state")
	}

	code, gcOut, gcErr := r.ops(coord, "state", "gc", "--json")
	if code != 0 {
		t.Fatalf("state gc: code=%d out=%q err=%q", code, gcOut, gcErr)
	}
	var gcRes map[string]any
	if err := json.Unmarshal([]byte(gcOut), &gcRes); err != nil {
		t.Fatalf("decode gc: %v (%s)", err, gcOut)
	}
	if gcRes["dry_run"] != false || gcRes["pruned_leases"].(float64) != 1 || gcRes["pruned_jobs"].(float64) != 1 {
		t.Fatalf("unexpected gc result: %v", gcRes)
	}
	afterGC, _ := os.ReadFile(regPath)
	var afterGCDoc map[string]any
	_ = json.Unmarshal(afterGC, &afterGCDoc)
	if afterGCDoc["leases"].(map[string]any)["lstale"].(map[string]any)["state"] != "lost" {
		t.Fatalf("expected lstale lost after gc")
	}
	if afterGCDoc["jobs"].(map[string]any)["tstale"].(map[string]any)["status"] != "lost" {
		t.Fatalf("expected tstale lost after gc")
	}
	// Live mob-lead lease must stay active.
	liveLeases := afterGCDoc["leases"].(map[string]any)
	foundLive := false
	for _, v := range liveLeases {
		lm := v.(map[string]any)
		if lm["pane"] == "tmux:"+lead && lm["state"] == "active" {
			foundLive = true
		}
	}
	if !foundLive {
		t.Fatalf("expected live mob-lead lease to stay active after gc")
	}
}
