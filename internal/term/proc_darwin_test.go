//go:build darwin

package term

import (
	"encoding/binary"
	"reflect"
	"testing"
	"time"
)

func TestParseDarwinProcArgs2(t *testing.T) {
	t.Parallel()
	makeBuf := func(argc uint32, body string) []byte {
		b := make([]byte, 4+len(body))
		binary.LittleEndian.PutUint32(b[:4], argc)
		copy(b[4:], body)
		return b
	}
	cases := []struct {
		name string
		raw  []byte
		want string
		ok   bool
	}{
		{
			name: "symlinked binary with padding",
			raw:  makeBuf(2, "/Applications/Antigravity.app/Contents/MacOS/antigravity\x00\x00\x00agy\x00--flag\x00"),
			want: "agy",
			ok:   true,
		},
		{
			name: "login shell dash prefix",
			raw:  makeBuf(1, "/bin/zsh\x00-zsh\x00"),
			want: "-zsh",
			ok:   true,
		},
		{
			name: "full path argv0",
			raw:  makeBuf(1, "/usr/bin/env\x00/opt/homebrew/bin/custom-long-agent-name\x00"),
			want: "custom-long-agent-name",
			ok:   true,
		},
		{
			name: "zero argc",
			raw:  makeBuf(0, "/bin/sleep\x00sleep\x00"),
			ok:   false,
		},
		{
			name: "truncated header",
			raw:  []byte{1, 0},
			ok:   false,
		},
		{
			name: "missing argv0 after padding",
			raw:  makeBuf(1, "/bin/sleep\x00\x00\x00"),
			ok:   false,
		},
	}
	for _, tc := range cases {
		got, ok := parseDarwinProcArgs2(tc.raw)
		if ok != tc.ok || got != tc.want {
			t.Errorf("%s: got (%q, %v), want (%q, %v)", tc.name, got, ok, tc.want, tc.ok)
		}
	}
}

func TestProcessesByTTYForMatchesPsOnArgv0(t *testing.T) {
	b := tmuxRig(t)
	p, err := b.Spawn("window", "/bin/zsh -c 'exec -a custom-argv0 sleep 30'", "", "argv0-check")
	if err != nil {
		t.Fatal(err)
	}
	defer b.Close(p)
	var gotMain proc
	deadline := time.Now().Add(2 * time.Second)
	for {
		got, err := processesByTTYFor([]string{p.TTY})
		if err != nil {
			t.Fatal(err)
		}
		gotMain = mainProcess(got[p.TTY])
		if gotMain.name == "custom-argv0" || time.Now().After(deadline) {
			break
		}
		time.Sleep(25 * time.Millisecond)
	}
	want, err := processesByTTY()
	if err != nil {
		t.Fatal(err)
	}
	wantMain := mainProcess(want[p.TTY])
	if gotMain.name != "custom-argv0" || !reflect.DeepEqual(gotMain, wantMain) {
		t.Fatalf("tty %s: sysctl+procargs2 main=%+v vs ps main=%+v", p.TTY, gotMain, wantMain)
	}
}

func TestProcessesByTTYForMatchesPs(t *testing.T) {
	b := tmuxRig(t)
	p, err := b.Spawn("window", "sleep 30", "", "sysctl-check")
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
		t.Fatalf("tty %s: sysctl main=%+v vs ps main=%+v (got=%+v want=%+v)",
			p.TTY, mainProcess(got[p.TTY]), mainProcess(want[p.TTY]), got[p.TTY], want[p.TTY])
	}
}
