//go:build darwin

package term

import (
	"os"
	"sort"
	"syscall"

	"golang.org/x/sys/unix"
)

// processesByTTYFor reads foreground/process metadata for the given ttys directly via sysctl(kern.proc.all),
// avoiding /bin/ps overhead on macOS while keeping fallback parity with processesByTTY.
func processesByTTYFor(ttys []string) (map[string][]proc, error) {
	by := map[string][]proc{}
	if len(ttys) == 0 {
		return by, nil
	}
	devToTTY := make(map[int32]string, len(ttys))
	for _, tty := range ttys {
		if tty == "" || tty == "??" {
			continue
		}
		st, err := os.Stat("/dev/" + tty)
		if err != nil {
			continue
		}
		if sys, ok := st.Sys().(*syscall.Stat_t); ok && sys.Rdev > 0 {
			devToTTY[int32(sys.Rdev)] = tty
		}
	}
	if len(devToTTY) == 0 {
		return by, nil
	}
	kps, err := unix.SysctlKinfoProcSlice("kern.proc.all")
	if err != nil {
		return processesByTTY()
	}
	const szomb = 5
	for i := range kps {
		kp := &kps[i]
		if kp.Proc.P_stat == szomb || kp.Eproc.Tdev <= 0 {
			continue
		}
		tty, ok := devToTTY[kp.Eproc.Tdev]
		if !ok {
			continue
		}
		name := unix.ByteSliceToString(kp.Proc.P_comm[:])
		if name == "" {
			continue
		}
		by[tty] = append(by[tty], proc{
			pid:  int(kp.Proc.P_pid),
			name: name,
			fg:   kp.Eproc.Tpgid > 0 && kp.Eproc.Pgid == kp.Eproc.Tpgid,
		})
	}
	for tty := range by {
		ps := by[tty]
		sort.Slice(ps, func(i, j int) bool { return ps[i].pid < ps[j].pid })
	}
	return by, nil
}
