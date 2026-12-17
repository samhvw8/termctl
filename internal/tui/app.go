package tui

import (
	"fmt"
	"io"
	"os"
	"os/signal"
	"syscall"
	"time"

	"github.com/samhvw8/termctl/internal/term"
)

// Run enters alternate-screen raw mode and runs the interactive TUI loop until exit.
func Run(p Provider, tab Tab, project string, interval time.Duration) error {
	if interval <= 0 {
		interval = 1500 * time.Millisecond
	}
	fd := int(os.Stdin.Fd())
	orig, err := enableRawMode(fd)
	if err != nil {
		return term.UsageErr("ui needs an interactive terminal (tty): %v", err)
	}
	defer restoreTermios(fd, orig)

	out := os.Stdout
	fmt.Fprint(out, "\x1b[?1049h\x1b[?25l")
	defer fmt.Fprint(out, "\x1b[?25h\x1b[?1049l")

	m := NewModel(p, tab, project)

	sigCh := make(chan os.Signal, 4)
	signal.Notify(sigCh, syscall.SIGWINCH, syscall.SIGINT, syscall.SIGTERM)
	defer signal.Stop(sigCh)

	keyCh := make(chan KeyEvent, 64)
	errCh := make(chan error, 1)
	go readInputLoop(os.Stdin, keyCh, errCh)

	ticker := time.NewTicker(interval)
	defer ticker.Stop()

	redraw := func() {
		w, h := windowSize(fd)
		frame := Render(m, w, h)
		fmt.Fprint(out, "\x1b[H\x1b[2J", frame)
	}
	redraw()

	for !m.Quit {
		select {
		case sig := <-sigCh:
			if sig == syscall.SIGINT || sig == syscall.SIGTERM {
				return nil
			}
			redraw()
		case k := <-keyCh:
			m.HandleKey(k)
			if m.Quit {
				return nil
			}
			redraw()
		case <-ticker.C:
			if m.PromptKind == promptNone {
				m.Refresh()
				redraw()
			}
		case err := <-errCh:
			if err == io.EOF {
				return nil
			}
			return err
		}
	}
	return nil
}

func readInputLoop(r io.Reader, out chan<- KeyEvent, errCh chan<- error) {
	buf := make([]byte, 128)
	for {
		n, err := r.Read(buf)
		if n > 0 {
			for _, ev := range ParseKeys(buf[:n]) {
				out <- ev
			}
		}
		if err != nil {
			errCh <- err
			return
		}
	}
}
