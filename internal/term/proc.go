package term

import (
	"context"
	"errors"
	"fmt"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"time"
)

const (
	// CallTimeout bounds one backend call that reads or types: a run of a terminal's CLI (tmux, hc,
	// Rex) or an iTerm2 API call. Such a call answers in milliseconds (a Rex CLI call about 180 ms, a
	// rex do script that walks every block well under a second), so 30 s fits a machine under heavy
	// load and still ends a call that hangs, so a watcher round or task wait goes on.
	CallTimeout = 30 * time.Second
	// SendTimeout bounds hc send, which waits until nobody has typed in the pane for about 3 s.
	SendTimeout = 60 * time.Second
	// cliWaitDelay is how long a killed CLI's output pipes may stay open, held by a child it forked,
	// before they are closed: the deadline must end the call even then.
	cliWaitDelay = time.Second
)

// cliTimeout is CallTimeout for a CLI run; tests shorten it.
var cliTimeout = CallTimeout

// errNoAnswer is a CLI run that hit its deadline.
var errNoAnswer = errors.New("no answer")

// cliCommand is exec.Command under cliTimeout. A CLI that has not answered by then is killed, and finish
// turns the error of its run into errNoAnswer, so a hung terminal fails the call instead of hanging its
// caller. Call finish once the run is over.
func cliCommand(name string, args ...string) (cmd *exec.Cmd, finish func(error) error) {
	ctx, cancel := context.WithTimeout(context.Background(), cliTimeout)
	cmd = exec.CommandContext(ctx, name, args...)
	cmd.WaitDelay = cliWaitDelay
	return cmd, func(err error) error {
		defer cancel()
		if err != nil && errors.Is(ctx.Err(), context.DeadlineExceeded) {
			return fmt.Errorf("%w after %v", errNoAnswer, cliTimeout)
		}
		return err
	}
}

// MainProcesses are programs that own a pane: a pane running one of these is that program,
// even when it has child shells. Layer 2 profiles must cover every name here.
var MainProcesses = []string{"claude", "omp", "opencode", "codex", "gemini", "agy", "aider", "pi"}

// Launchers are programs that run an agent as their child and stay its parent (ccp run -- claude).
// Only a pane whose foreground is a launcher is named after an agent found in its argv after "--"
// (hc) or below its pid (Rex). Any other foreground keeps its own name: an idle shell with a
// backgrounded or stopped claude below it is a shell, and harness-ops must never type into it as an
// agent. env, npx and uv are not here: env execs the agent (the foreground is then the agent
// itself), and npx and uv run it through node or python, which is not a MainProcesses name.
var Launchers = []string{"ccp"}

// Interpreters run an agent's script: "bun /y/omp", "node /x/claude". Only under one of these is
// argv[1] the program (hc); "vim pi" and "cat claude" are vim and cat. A version suffix is ignored
// (python3.12, node22).
var Interpreters = []string{"node", "bun", "deno", "python", "python3"}

func isInterpreter(name string) bool {
	if name == "" {
		return false
	}
	for _, n := range Interpreters {
		if n == name || n == strings.TrimRight(name, "0123456789.") {
			return true
		}
	}
	return false
}

func isLauncher(name string) bool {
	for _, n := range Launchers {
		if n == name {
			return true
		}
	}
	return false
}

// psFields splits a ps line of "a= b= comm=" by position: the first two fields, then the rest as
// comm (a path may hold spaces). Searching for the second field's text instead finds it inside the
// first ("10023 100 claude").
func psFields(line string) (a, b, comm string, ok bool) {
	s := strings.TrimLeft(line, " \t")
	i := strings.IndexAny(s, " \t")
	if i < 0 {
		return "", "", "", false
	}
	a, s = s[:i], strings.TrimLeft(s[i:], " \t")
	i = strings.IndexAny(s, " \t")
	if i < 0 {
		return "", "", "", false
	}
	b, comm = s[:i], strings.TrimSpace(s[i:])
	return a, b, comm, comm != ""
}

type proc struct {
	pid  int
	name string
}

func processesByTTY() (map[string][]proc, error) {
	cmd, finish := cliCommand("ps", "-axo", "pid=,tty=,comm=")
	out, err := cmd.Output()
	if err = finish(err); err != nil {
		return nil, BackendErr("ps: %v", err)
	}
	return parseByTTY(string(out)), nil
}

func parseByTTY(out string) map[string][]proc {
	by := map[string][]proc{}
	for _, line := range strings.Split(out, "\n") {
		f0, tty, comm, ok := psFields(line)
		if !ok || tty == "??" {
			continue
		}
		pid, err := strconv.Atoi(f0)
		if err != nil {
			continue
		}
		by[tty] = append(by[tty], proc{pid, filepath.Base(comm)})
	}
	return by
}

func mainProcess(procs []proc) proc {
	for i := len(procs) - 1; i >= 0; i-- {
		for _, n := range MainProcesses {
			if procs[i].name == n {
				return procs[i]
			}
		}
	}
	if len(procs) > 0 {
		return procs[len(procs)-1]
	}
	return proc{}
}

func cwdOf(pids []int) map[int]string {
	res := map[int]string{}
	if len(pids) == 0 {
		return res
	}
	list := make([]string, len(pids))
	for i, p := range pids {
		list[i] = strconv.Itoa(p)
	}
	cmd, finish := cliCommand("lsof", "-a", "-d", "cwd", "-Fpn", "-p", strings.Join(list, ","))
	out, err := cmd.Output()
	finish(err) // lsof fails when one pid is gone, and still prints the others: parse what came
	pid := 0
	for _, line := range strings.Split(string(out), "\n") {
		if strings.HasPrefix(line, "p") {
			pid, _ = strconv.Atoi(line[1:])
		} else if strings.HasPrefix(line, "n") && pid != 0 {
			res[pid] = line[1:]
		}
	}
	return res
}

// agentsBelow finds, for each pid, a known agent (MainProcesses) among its descendants, with one ps
// call. A launcher that runs the agent as a child (ccp run -- claude, 2026-11-28) is then named after
// the agent. Pids with no agent below them are left out. Callers pass only launcher pids (Launchers).
func agentsBelow(pids []int) map[int]string {
	out := map[int]string{}
	if len(pids) == 0 {
		return out
	}
	cmd, finish := cliCommand("ps", "-axo", "pid=,ppid=,comm=")
	raw, err := cmd.Output()
	if finish(err) != nil {
		return out
	}
	kids := parseKids(string(raw))
	for _, root := range pids {
		seen := map[int]bool{root: true}
		queue := []int{root}
	walk:
		for len(queue) > 0 {
			p := queue[0]
			queue = queue[1:]
			for _, c := range kids[p] {
				if seen[c.pid] {
					continue
				}
				seen[c.pid] = true
				if hasMain(c.name) {
					out[root] = c.name
					break walk
				}
				queue = append(queue, c.pid)
			}
		}
	}
	return out
}

// parseKids reads "pid= ppid= comm=" lines into the children of each ppid.
func parseKids(raw string) map[int][]proc {
	kids := map[int][]proc{}
	for _, line := range strings.Split(raw, "\n") {
		f0, f1, comm, ok := psFields(line)
		if !ok {
			continue
		}
		pid, err1 := strconv.Atoi(f0)
		ppid, err2 := strconv.Atoi(f1)
		if err1 != nil || err2 != nil {
			continue
		}
		kids[ppid] = append(kids[ppid], proc{pid, filepath.Base(comm)})
	}
	return kids
}
