package term

import "testing"

// Lines as rex events --all --json printed them on a private server (Rex 0.1.0-preview.19, 2026-11-28).
const (
	rexEvSession  = `{"type":"session_created","payload":{"session":{"session_id":"session:01a222cc-9ffe-78d5-afd3-5da43a02d8d8","label":"probe"}}}`
	rexEvProcess  = `{"type":"session_event","payload":{"session_id":"session:01a222cc-9ffe-78d5-afd3-5da43a02d8d8","event":{"type":"block_event","payload":{"block_id":"block:01a222cc-9ffe-7b46-9306-ae86da59f3de","creator_name":"com.superlogical.terminal","name":"process_changed","payload":{"generation":2,"foreground":{"pid":45150,"user_id":501,"user":"samhv","name":"bash","path":"/bin/bash","invoked_path":"/bin/bash","argv0":"/bin/sh","cwd":"/Users/samhv"}}}}}}`
	rexEvWorking  = `{"type":"session_event","payload":{"session_id":"session:01a222cc-9ffe-78d5-afd3-5da43a02d8d8","event":{"type":"block_event","payload":{"block_id":"block:01a222cc-9ffe-7b46-9306-ae86da59f3de","creator_name":"com.superlogical.terminal","name":"program_status_changed","payload":{"id":"","record":{"state":"working","updated_at":"2026-11-28T22:36:06.407066+07:00","owner":{"pid":45150,"name":"bash"}},"reason":"report"}}}}}`
	rexEvBlocked  = `{"type":"session_event","payload":{"session_id":"session:01a222cc-9ffe-78d5-afd3-5da43a02d8d8","event":{"type":"block_event","payload":{"block_id":"block:01a222cc-9ffe-7b46-9306-ae86da59f3de","creator_name":"com.superlogical.terminal","name":"program_status_changed","payload":{"id":"","record":{"state":"blocked","kind":"permission","msg":"Run x?","updated_at":"2026-11-28T22:36:06.914481+07:00","owner":{"pid":45150,"name":"bash"}},"reason":"report"}}}}}`
	rexEvIdleTwo  = `{"type":"session_event","payload":{"session_id":"session:01a222cc-9ffe-78d5-afd3-5da43a02d8d8","event":{"type":"block_event","payload":{"block_id":"block:01a222cc-9ffe-7b46-9306-ae86da59f3de","creator_name":"com.superlogical.terminal","name":"program_status_changed","payload":{"id":"two","record":{"id":"two","state":"idle","updated_at":"2026-11-28T22:36:07.422504+07:00","owner":{"pid":45150,"name":"bash"}},"reason":"report"}}}}}`
	rexEvOldTwo   = `{"type":"session_event","payload":{"session_id":"session:01a222cc-9ffe-78d5-afd3-5da43a02d8d8","event":{"type":"block_event","payload":{"block_id":"block:01a222cc-9ffe-7b46-9306-ae86da59f3de","creator_name":"com.superlogical.terminal","name":"program_status_changed","payload":{"id":"two","record":{"id":"two","state":"idle","updated_at":"2026-11-28T22:36:05.000000+07:00","owner":{"pid":45150,"name":"bash"}},"reason":"report"}}}}}`
	rexEvRemoved  = `{"type":"session_event","payload":{"session_id":"session:01a222cc-9ffe-78d5-afd3-5da43a02d8d8","event":{"type":"block_event","payload":{"block_id":"block:01a222cc-9ffe-7b46-9306-ae86da59f3de","creator_name":"com.superlogical.terminal","name":"program_status_removed","payload":{"ids":["","two"],"reason":"clear"}}}}}`
	rexEvOtherBlk = `{"type":"session_event","payload":{"session_id":"session:01a222cc-9ffe-78d5-afd3-5da43a02d8d8","event":{"type":"block_event","payload":{"block_id":"block:01a222cc-0000-7b46-9306-ae86da59f3de","creator_name":"com.superlogical.terminal","name":"title_changed","payload":{"title":"x"}}}}}`
	rexEvBrief    = `{"type":"session_event","payload":{"session_id":"session:01a1","event":{"type":"block_event","payload":{"block_id":"block:01a1-b","creator_name":"com.superlogical.terminal","name":"program_status_changed","payload":{"id":"","record":{"state":"blocked","kind":"permission","msg":"Run x?","updated_at":"2026-11-28T10:00:00Z","owner":{"pid":80407,"name":"bash"}},"reason":"report"}}}}}`
)

func TestRexStatusStreamParsesEvents(t *testing.T) {
	const pane = "rex:01a222cc-9ffe-7b46-9306-ae86da59f3de"
	s := newRexStatusStream()
	type want struct {
		ok bool
		st ProgramStatus
	}
	steps := []struct {
		name, line string
		want       want
	}{
		{"session events are not status", rexEvSession, want{}},
		{"process_changed is not status", rexEvProcess, want{}},
		{"other block events are not status", rexEvOtherBlk, want{}},
		{"not JSON", "Error: server went away", want{}},
		{"working", rexEvWorking, want{true, ProgramStatus{State: "working"}}},
		{"the same again gives nothing", rexEvWorking, want{}},
		{"blocked with its reason", rexEvBlocked, want{true, ProgramStatus{State: "blocked", Kind: "permission", Msg: "Run x?"}}},
		{"a newer record under another id wins", rexEvIdleTwo, want{true, ProgramStatus{State: "idle"}}},
		{"an older report of that id gives the newest record again", rexEvOldTwo, want{true, ProgramStatus{State: "blocked", Kind: "permission", Msg: "Run x?"}}},
		{"state=clear removes every record: no status", rexEvRemoved, want{true, ProgramStatus{}}},
	}
	for _, st := range steps {
		ev, ok := s.line([]byte(st.line))
		if ok != st.want.ok || (ok && (ev.PaneID != pane || ev.Status != st.want.st || ev.Err != nil)) {
			t.Fatalf("%s: got %+v %v, want %+v", st.name, ev, ok, st.want)
		}
	}
	ev, ok := newRexStatusStream().line([]byte(rexEvBrief))
	if !ok || ev.PaneID != "rex:01a1-b" || !ev.Status.Blocked() || ev.Status.Msg != "Run x?" {
		t.Fatalf("the brief's line: %+v %v", ev, ok)
	}
}
