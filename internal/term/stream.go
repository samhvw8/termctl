package term

import (
	"bufio"
	"context"
	"io"
)

// pumpStatus is the plumbing a StatusStreamer shares: it calls start with a context that ends with
// parent, reads what start gives line by line in its own goroutine, and sends the StatusEvents each
// line gives (line) on the returned channel. Reading stops at the end of the input, at a read error
// or a line longer than maxLine, at a line that line cannot apply (an error), or when parent ends.
// Then the context ends, end is called with the read error (nil at the end of the input) to clean up
// (wait for a command, close a socket) and say why the stream ended, and that reason is the last event,
// unless the caller ended the stream itself. The channel then closes. A start error is returned as is.
func pumpStatus(parent context.Context, maxLine int,
	start func(ctx context.Context) (r io.Reader, end func(readErr error) error, err error),
	line func([]byte) ([]StatusEvent, error)) (<-chan StatusEvent, error) {
	ctx, cancel := context.WithCancel(parent)
	r, end, err := start(ctx)
	if err != nil {
		cancel()
		return nil, err
	}
	ch := make(chan StatusEvent, 64)
	go func() {
		defer close(ch)
		defer cancel()
		sc := bufio.NewScanner(r)
		sc.Buffer(make([]byte, 0, 64<<10), maxLine)
		var bad error
	read:
		for sc.Scan() {
			evs, err := line(sc.Bytes())
			if err != nil {
				bad = err
				break
			}
			for _, ev := range evs {
				select {
				case ch <- ev:
				case <-ctx.Done():
					break read
				}
			}
		}
		readErr := sc.Err()
		if bad != nil {
			readErr = bad
		}
		cancel() // stop the source: do not leave it writing to no one
		why := end(readErr)
		if parent.Err() != nil {
			return // the caller ended the stream: no reason to give
		}
		select {
		case ch <- StatusEvent{Err: why}:
		case <-parent.Done():
		}
	}()
	return ch, nil
}
