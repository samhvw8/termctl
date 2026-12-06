package term

import (
	"context"
	"errors"
	"fmt"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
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
)

// cliWaitDelay is how long a killed CLI's output pipes may stay open, held by a child it forked,
// before they are closed: the deadline must end the call even then.
var cliWaitDelay = time.Second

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

var (
	mainMu  sync.RWMutex
	mainSet = func() map[string]bool {
		m := make(map[string]bool, len(MainProcesses))
		for _, n := range MainProcesses {
			m[n] = true
		}
		return m
	}()
)

// RegisterMainProcesses registers additional process names that own a pane.
// Empty names are ignored and duplicates are deduplicated.
func RegisterMainProcesses(names ...string) {
	mainMu.Lock()
	defer mainMu.Unlock()
	for _, n := range names {
		if n == "" || mainSet[n] {
			continue
		}
		mainSet[n] = true
		MainProcesses = append(MainProcesses, n)
	}
}

// ResetMainProcesses replaces the registered main process names with names.
func ResetMainProcesses(names []string) {
	mainMu.Lock()
	defer mainMu.Unlock()
	nextSet := make(map[string]bool, len(names))
	nextList := make([]string, 0, len(names))
	for _, n := range names {
		if n == "" || nextSet[n] {
			continue
		}
		nextSet[n] = true
		nextList = append(nextList, n)
	}
	mainSet = nextSet
	MainProcesses = nextList
}

// IsMainProcess reports whether name is a registered main process.
func IsMainProcess(name string) bool {
	if name == "" {
		return false
	}
	mainMu.RLock()
	defer mainMu.RUnlock()
	return mainSet[name]
}

// ListMainProcesses returns a snapshot copy of registered main process names.
func ListMainProcesses() []string {
	mainMu.RLock()
	defer mainMu.RUnlock()
	out := make([]string, len(MainProcesses))
	copy(out, MainProcesses)
	return out
}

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
	// fg: the process is in its tty's foreground process group (pgid == tpgid), so it is the one
	// that reads what is typed. Only parseByTTY sets it.
	fg bool
}

func processesByTTY() (map[string][]proc, error) {
	cmd, finish := cliCommand("ps", "-axo", "pid=,pgid=,tpgid=,tty=,comm=")
	out, err := cmd.Output()
	if err = finish(err); err != nil {
		return nil, BackendErr("ps: %v", err)
	}
	return parseByTTY(string(out)), nil
}

// parseByTTY reads "pid= pgid= tpgid= tty= comm=" lines into the processes of each tty. tpgid is the
// tty's foreground process group, so a process with pgid == tpgid is in the foreground.
func parseByTTY(out string) map[string][]proc {
	by := map[string][]proc{}
	for _, line := range strings.Split(out, "\n") {
		f0, f1, rest, ok := psFields(line)
		if !ok {
			continue
		}
		tpgidS, rest, ok2 := psField(rest)
		tty, comm, ok3 := psField(rest)
		if !ok2 || !ok3 || tty == "??" {
			continue
		}
		pid, err1 := strconv.Atoi(f0)
		pgid, err2 := strconv.Atoi(f1)
		tpgid, err3 := strconv.Atoi(tpgidS)
		if err1 != nil || err2 != nil || err3 != nil {
			continue
		}
		by[tty] = append(by[tty], proc{pid: pid, name: filepath.Base(comm), fg: tpgid > 0 && pgid == tpgid})
	}
	return by
}

// psField splits the first field off s; the rest keeps its inner spaces.
func psField(s string) (field, rest string, ok bool) {
	s = strings.TrimLeft(s, " \t")
	i := strings.IndexAny(s, " \t")
	if i < 0 {
		return "", "", false
	}
	return s[:i], strings.TrimSpace(s[i:]), true
}

// mainProcess names a tty after its foreground process group, the group that reads what is typed.
// An agent (MainProcesses) in that group wins: its tool shells and MCP servers run in its group,
// and a launcher (ccp run -- claude) shares its group with the agent it runs, so both name the
// agent. Without one the group's last process names it (a pipeline's last command). A stopped
// (Ctrl-Z) or backgrounded agent is in another group, so the shell in the foreground keeps its
// name and harness-ops never types into it as an agent. No foreground process at all (ps gave no
// tpgid) gives the tty's first process, never an agent.
func mainProcess(procs []proc) proc {
	var fg []proc
	for _, p := range procs {
		if p.fg {
			fg = append(fg, p)
		}
	}
	for i := len(fg) - 1; i >= 0; i-- {
		if hasMain(fg[i].name) {
			return fg[i]
		}
	}
	if len(fg) > 0 {
		return fg[len(fg)-1]
	}
	for _, p := range procs {
		if !hasMain(p.name) {
			return p
		}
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
		kids[ppid] = append(kids[ppid], proc{pid: pid, name: filepath.Base(comm)})
	}
	return kids
}
