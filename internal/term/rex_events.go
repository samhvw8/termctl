package term

import (
	"bufio"
	"context"
	"encoding/json"
	"strings"
)

// StreamStatus makes RexBackend a StatusStreamer: it runs "rex events --all --json" on the server the
// other calls use (-S, --autostart=false, the same environment), and turns each block's
// program_status_changed and program_status_removed events into a StatusEvent. The command runs
// until ctx ends or the server goes away (it exits 4 then); its last event carries the reason. It
// runs under guardedCommand, so a watcher killed with SIGKILL does not leave it running.
// Checked against Rex 0.1.0-preview.19: a printf of OSC 7501 reaches the stream in milliseconds
// (e2e TestRexStatusStream), where a ProgramStatuses read costs a rex do process, about 180 ms.
func (b *RexBackend) StreamStatus(ctx context.Context) (<-chan StatusEvent, error) {
	addr := b.server()
	if addr == "" {
		return nil, BackendErr("no Rex server is running (looked in %s); open Rex, or set REX_SERVER", strings.Join(rexSockets(b.env), ", "))
	}
	bin := rexBin(b.env)
	if bin == "" {
		return nil, BackendErr("rex CLI not found: install Rex, or set REX_BIN_DIR to the folder that holds it")
	}
	parent := ctx
	ctx, cancel := context.WithCancel(parent)
	cmd, err := guardedCommand(ctx, bin, "-S", addr, "--autostart=false", "events", "--all", "--json") // dies with this process
	if err != nil {
		cancel()
		return nil, BackendErr("rex events: %v", err)
	}
	cmd.Env = rexCallEnv()
	cmd.WaitDelay = cliWaitDelay
	var stderr strings.Builder
	cmd.Stderr = &stderr
	out, err := cmd.StdoutPipe()
	if err != nil {
		cancel()
		return nil, BackendErr("rex events: %v", err)
	}
	if err := cmd.Start(); err != nil {
		cancel()
		return nil, BackendErr("rex events: %v", err)
	}
	ch := make(chan StatusEvent, 64)
	go func() {
		defer close(ch)
		defer cancel()
		s := newRexStatusStream()
		sc := bufio.NewScanner(out)
		sc.Buffer(make([]byte, 0, 64<<10), 8<<20) // a line is one event; process_changed carries argv
		for sc.Scan() {
			if ev, ok := s.line(sc.Bytes()); ok {
				select {
				case ch <- ev:
				case <-ctx.Done():
				}
			}
		}
		scanErr := sc.Err()
		cancel() // a line too long, or a read error: stop the command, do not leave it writing to no one
		err := cmd.Wait()
		if parent.Err() != nil {
			return // the caller ended the stream: no reason to give
		}
		msg := strings.TrimPrefix(strings.TrimSpace(stderr.String()), "Error: ")
		var end error
		switch {
		case scanErr != nil:
			end = BackendErr("rex events: %v", scanErr)
		case msg != "":
			end = BackendErr("rex events: %s", msg)
		case err != nil:
			end = BackendErr("rex events: %v", err)
		default:
			end = BackendErr("rex events: the stream ended")
		}
		select {
		case ch <- StatusEvent{Err: end}:
		case <-parent.Done():
		}
	}()
	return ch, nil
}

// rexStatusStream keeps each block's status records as the stream reports them, so that a block's
// status follows the same rule as ProgramStatuses (rexProgramStatus: newest wins, urgency breaks a
// tie), and says when that status changes. It knows only records reported since the stream opened.
type rexStatusStream struct {
	records map[string]map[string]rexStatusRecord // block ID -> record id -> record
	last    map[string]ProgramStatus              // block ID -> the status last given
}

func newRexStatusStream() *rexStatusStream {
	return &rexStatusStream{records: map[string]map[string]rexStatusRecord{}, last: map[string]ProgramStatus{}}
}

// rexEvent is the part of a rex events --json line that program status uses. Other events (sessions,
// clients, process_changed, other blocks' events) leave these fields empty or are skipped by name.
type rexEvent struct {
	Type    string `json:"type"`
	Payload struct {
		Event struct {
			Type    string `json:"type"`
			Payload struct {
				BlockID string          `json:"block_id"`
				Name    string          `json:"name"`
				Payload json.RawMessage `json:"payload"`
			} `json:"payload"`
		} `json:"event"`
	} `json:"payload"`
}

// line reads one event line, and gives the block's status when it changed. Lines that are not JSON,
// not a block's status event, or that leave the status as it was give nothing.
func (s *rexStatusStream) line(raw []byte) (StatusEvent, bool) {
	var ev rexEvent
	if json.Unmarshal(raw, &ev) != nil || ev.Type != "session_event" || ev.Payload.Event.Type != "block_event" {
		return StatusEvent{}, false
	}
	be := ev.Payload.Event.Payload
	if be.BlockID == "" {
		return StatusEvent{}, false
	}
	switch be.Name {
	case "program_status_changed":
		var p struct {
			ID     string          `json:"id"`
			Record rexStatusRecord `json:"record"`
		}
		if json.Unmarshal(be.Payload, &p) != nil {
			return StatusEvent{}, false
		}
		if s.records[be.BlockID] == nil {
			s.records[be.BlockID] = map[string]rexStatusRecord{}
		}
		s.records[be.BlockID][p.ID] = p.Record
	case "program_status_removed": // an OSC 7501 state=clear: every id the block reported, or the ones named
		var p struct {
			IDs []string `json:"ids"`
		}
		if json.Unmarshal(be.Payload, &p) != nil {
			return StatusEvent{}, false
		}
		for _, id := range p.IDs {
			delete(s.records[be.BlockID], id)
		}
	default:
		return StatusEvent{}, false
	}
	var recs []rexStatusRecord
	for _, r := range s.records[be.BlockID] {
		recs = append(recs, r)
	}
	st, _ := rexProgramStatus(recs)
	if prev, seen := s.last[be.BlockID]; seen && prev == st {
		return StatusEvent{}, false
	}
	s.last[be.BlockID] = st
	return StatusEvent{PaneID: "rex:" + rexID(be.BlockID), Status: st}, true
}
