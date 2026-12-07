//go:build termctl_fast_e2e

package harness

import "os"

// Shorten real-clock waits when compiled into the e2e test binary. Default untagged builds keep production timings.
func init() {
	syncFile = func(*os.File) error { return nil }

	enterDelay = 0.08
	settle = 0.08
	submitSettle = 0.12
	submitConfirm = 0.15
	typedLook = 0.50
	startStable = 0.20
	startAsk = 0.30
	interruptLook = 0.25
	poll = 0.04
	shellCheck = 0.12

	WatchInterval = 0.25
	IdleWatchInterval = 2.5
	StatusEvery = 0.10
	blockedLook = 0.08
	minGap = 0.05
	workGrace = 1.0
	maxStableSeconds = 0.20

	for _, p := range Profiles {
		if p.StableSeconds > 0.20 {
			p.StableSeconds = 0.20
		}
	}
}
