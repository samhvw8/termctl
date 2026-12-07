//go:build darwin

package term

import (
	"reflect"
	"testing"
)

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
