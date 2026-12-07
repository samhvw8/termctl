//go:build linux

package term

import (
	"bytes"
	"os"
	"path/filepath"
	"sort"
	"strconv"
	"strings"
	"syscall"
)

func parseLinuxCmdlineArgv0(data []byte) string {
	if i := bytes.IndexByte(data, 0); i >= 0 {
		data = data[:i]
	}
	s := strings.TrimSpace(string(data))
	if s == "" {
		return ""
	}
	return filepath.Base(s)
}

// parseLinuxProcStat parses "/proc/<pid>/stat":
// `<pid> (<comm>) <state> <ppid> <pgrp> <session> <tty_nr> <tpgid> ...`
// comm can hold spaces and parentheses, so we locate the first '(' and last ')'.
func parseLinuxProcStat(data []byte) (pid int, comm string, state byte, pgrp int, ttyNr int64, tpgid int, ok bool) {
	l := bytes.IndexByte(data, '(')
	r := bytes.LastIndexByte(data, ')')
	if l <= 0 || r <= l {
		return 0, "", 0, 0, 0, 0, false
	}
	pid, err := strconv.Atoi(string(bytes.TrimSpace(data[:l])))
	if err != nil {
		return 0, "", 0, 0, 0, 0, false
	}
	comm = string(data[l+1 : r])
	fields := bytes.Fields(data[r+1:])
	if len(fields) < 6 {
		return 0, "", 0, 0, 0, 0, false
	}
	state = fields[0][0]
	pgrp, err1 := strconv.Atoi(string(fields[2]))
	ttyNr, err2 := strconv.ParseInt(string(fields[4]), 10, 64)
	tpgid, err3 := strconv.Atoi(string(fields[5]))
	if err1 != nil || err2 != nil || err3 != nil {
		return 0, "", 0, 0, 0, 0, false
	}
	return pid, comm, state, pgrp, ttyNr, tpgid, true
}

// processesByTTYFor reads foreground/process metadata for the given ttys directly from /proc/<pid>/stat,
// avoiding spawning /bin/ps on Linux while preserving fallback parity with processesByTTY.
func processesByTTYFor(ttys []string) (map[string][]proc, error) {
	by := map[string][]proc{}
	if len(ttys) == 0 {
		return by, nil
	}
	devToTTY := make(map[int64]string, len(ttys))
	for _, tty := range ttys {
		if tty == "" || tty == "??" {
			continue
		}
		st, err := os.Stat("/dev/" + tty)
		if err != nil {
			continue
		}
		if sys, ok := st.Sys().(*syscall.Stat_t); ok && sys.Rdev > 0 {
			devToTTY[int64(sys.Rdev)] = tty
		}
	}
	if len(devToTTY) == 0 {
		return by, nil
	}
	entries, err := os.ReadDir("/proc")
	if err != nil {
		return processesByTTY()
	}
	for _, e := range entries {
		name := e.Name()
		if name == "" || name[0] < '0' || name[0] > '9' {
			continue
		}
		data, err := os.ReadFile("/proc/" + name + "/stat")
		if err != nil {
			continue
		}
		pid, comm, state, pgrp, ttyNr, tpgid, ok := parseLinuxProcStat(data)
		if !ok || state == 'Z' || ttyNr <= 0 {
			continue
		}
		tty, matched := devToTTY[ttyNr]
		if !matched || comm == "" {
			continue
		}
		if !hasMain(comm) {
			if cmdRaw, cerr := os.ReadFile("/proc/" + name + "/cmdline"); cerr == nil {
				if argv0 := parseLinuxCmdlineArgv0(cmdRaw); hasMain(argv0) {
					comm = argv0
				}
			}
		}
		by[tty] = append(by[tty], proc{
			pid:  pid,
			name: comm,
			fg:   tpgid > 0 && pgrp == tpgid,
		})
	}
	for tty := range by {
		ps := by[tty]
		sort.Slice(ps, func(i, j int) bool { return ps[i].pid < ps[j].pid })
	}
	return by, nil
}
