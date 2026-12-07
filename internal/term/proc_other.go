//go:build !darwin && !linux

package term

func processesByTTYFor(ttys []string) (map[string][]proc, error) {
	if len(ttys) == 0 {
		return map[string][]proc{}, nil
	}
	return processesByTTY()
}
