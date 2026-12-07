//go:build linux

package term

import (
	"reflect"
	"testing"
)

func TestParseLinuxProcStat(t *testing.T) {
	t.Parallel()
	cases := []struct {
		name   string
		line   string
		ok     bool
		pid    int
		comm   string
		state  byte
		pgrp   int
		ttyNr  int64
		tpgid  int
	}{
		{
			name:  "normal foreground process",
			line:  "1234 (sleep) S 1000 1234 1000 34817 1234 4194304 10 0 0 0",
			ok:    true,
			pid:   1234,
			comm:  "sleep",
			state: 'S',
			pgrp:  1234,
			ttyNr: 34817,
			tpgid: 1234,
		},
		{
			name:  "comm with spaces and nested parens",
			line:  "4242 (my (app) 1) R 1 4200 1 34820 4200 0 0",
			ok:    true,
			pid:   4242,
			comm:  "my (app) 1",
			state: 'R',
			pgrp:  4200,
			ttyNr: 34820,
			tpgid: 4200,
		},
		{
			name:  "zombie non-foreground",
			line:  "999 (defunct) Z 100 100 100 34817 200 0",
			ok:    true,
			pid:   999,
			comm:  "defunct",
			state: 'Z',
			pgrp:  100,
			ttyNr: 34817,
			tpgid: 200,
		},
		{
			name: "malformed",
			line: "bad line",
			ok:   false,
		},
	}
	for _, tc := range cases {
		pid, comm, state, pgrp, ttyNr, tpgid, ok := parseLinuxProcStat([]byte(tc.line))
		if ok != tc.ok {
			t.Fatalf("%s: ok=%v want %v", tc.name, ok, tc.ok)
		}
		if !ok {
			continue
		}
		if pid != tc.pid || comm != tc.comm || state != tc.state || pgrp != tc.pgrp || ttyNr != tc.ttyNr || tpgid != tc.tpgid {
			t.Fatalf("%s: got (%d, %q, %c, %d, %d, %d)", tc.name, pid, comm, state, pgrp, ttyNr, tpgid)
		}
	}
}

func TestParseLinuxCmdlineArgv0(t *testing.T) {
	t.Parallel()
	cases := []struct {
		name string
		raw  []byte
		want string
	}{
		{name: "symlink path", raw: []byte("/usr/local/bin/agy\x00--flag\x00"), want: "agy"},
		{name: "bare name without nul", raw: []byte("claude"), want: "claude"},
		{name: "empty", raw: []byte("\x00\x00"), want: ""},
	}
	for _, tc := range cases {
		if got := parseLinuxCmdlineArgv0(tc.raw); got != tc.want {
			t.Errorf("%s: got %q, want %q", tc.name, got, tc.want)
		}
	}
}

func TestProcessesByTTYForMatchesPsLinux(t *testing.T) {
	b := tmuxRig(t)
	p, err := b.Spawn("window", "sleep 30", "", "proc-check")
	if err != nil {
		t.Fatal(err)
	}
	defer b.Close(p)
	got, err := processesByTTYFor([]string{p.TTY})
	if err != nil {
		t.Fatal(err)
	}
	want, err := processesByTTY()
	if err != nil {
		t.Fatal(err)
	}
	if !reflect.DeepEqual(mainProcess(got[p.TTY]), mainProcess(want[p.TTY])) {
		t.Fatalf("tty %s: /proc main=%+v vs ps main=%+v (got=%+v want=%+v)",
			p.TTY, mainProcess(got[p.TTY]), mainProcess(want[p.TTY]), got[p.TTY], want[p.TTY])
	}
}
