//go:build darwin

package term

import (
	"encoding/binary"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"syscall"

	"golang.org/x/sys/unix"
)

// parseDarwinProcArgs2 extracts filepath.Base(argv[0]) from a Darwin KERN_PROCARGS2 buffer:
// [4-byte little-endian argc][exec_path\0][\0 padding...][argv[0]\0]...
func parseDarwinProcArgs2(raw []byte) (string, bool) {
	if len(raw) < 4 {
		return "", false
	}
	argc := int(binary.LittleEndian.Uint32(raw[:4]))
	if argc <= 0 {
		return "", false
	}
	i := 4
	for i < len(raw) && raw[i] != 0 {
		i++
	}
	for i < len(raw) && raw[i] == 0 {
		i++
	}
	if i >= len(raw) {
		return "", false
	}
	end := i
	for end < len(raw) && raw[end] != 0 {
		end++
	}
	argv0 := strings.TrimSpace(string(raw[i:end]))
	if argv0 == "" {
		return "", false
	}
	return filepath.Base(argv0), true
}

func darwinProcName(pid int, fallback string) string {
	raw, err := unix.SysctlRaw("kern.procargs2", pid)
	if err == nil {
		if name, ok := parseDarwinProcArgs2(raw); ok {
			return name
		}
	}
	return fallback
}

// processesByTTYFor reads foreground/process metadata for the given ttys directly via sysctl(kern.proc.all),
// resolving each matching tty process's argv[0] via KERN_PROCARGS2 to match `ps -o comm=` without /bin/ps.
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
		name := darwinProcName(int(kp.Proc.P_pid), unix.ByteSliceToString(kp.Proc.P_comm[:]))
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
