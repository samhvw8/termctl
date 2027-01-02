package term

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"syscall"
	"testing"

	"google.golang.org/protobuf/proto"

	api "github.com/samhvw8/termctl/internal/iterm2api"
)

type fakeConn struct {
	fail   error
	closed bool
	calls  int
	handle func(*api.ClientOriginatedMessage) *api.ServerOriginatedMessage
}

func (c *fakeConn) Call(_ context.Context, req *api.ClientOriginatedMessage) (*api.ServerOriginatedMessage, error) {
	c.calls++
	if c.fail != nil {
		return nil, c.fail
	}
	if c.handle != nil {
		return c.handle(req), nil
	}
	return &api.ServerOriginatedMessage{}, nil
}

func (c *fakeConn) Close() error { c.closed = true; return nil }

// One broken call (a dropped websocket, a read timeout) must not break every later call: the next call
// connects again. An error iTerm2 answered with keeps the connection (review F11).
func TestITerm2ReconnectsAfterABrokenCall(t *testing.T) {
	var conns []*fakeConn
	b := &ITerm2Backend{connect: func(context.Context) (itermConn, error) {
		c := &fakeConn{}
		conns = append(conns, c)
		return c, nil
	}}
	if _, err := b.call(&api.ClientOriginatedMessage{}); err != nil {
		t.Fatal(err)
	}
	conns[0].fail = errors.New("failed to read frame header: EOF")
	if _, err := b.call(&api.ClientOriginatedMessage{}); err == nil {
		t.Fatal("the broken call succeeded")
	}
	if _, err := b.call(&api.ClientOriginatedMessage{}); err != nil || len(conns) != 2 || !conns[0].closed {
		t.Fatalf("after a broken call: err=%v connections=%d closed=%v", err, len(conns), conns[0].closed)
	}
	conns[1].fail = &api.ServerError{Msg: "no such session"}
	b.call(&api.ClientOriginatedMessage{})
	if len(conns) != 2 || conns[1].closed {
		t.Fatal("an answered error dropped a working connection")
	}
}

// A status read that fails for a session still alive (an iTerm2 older than 3.7.6) is an error, with
// the hint; one for a session that ended since the list is not (review F24).
func TestITerm2StatusErrorsOnlyForLiveSessions(t *testing.T) {
	failed := api.InvokeFunctionResponse_FAILED
	conn := &fakeConn{handle: func(r *api.ClientOriginatedMessage) *api.ServerOriginatedMessage {
		if r.ListSessionsRequest != nil {
			link := &api.SplitTreeNode_SplitTreeLink{Session: &api.SessionSummary{UniqueIdentifier: proto.String("ALIVE")}}
			return &api.ServerOriginatedMessage{ListSessionsResponse: &api.ListSessionsResponse{Windows: []*api.ListSessionsResponse_Window{{
				Tabs: []*api.ListSessionsResponse_Tab{{Root: &api.SplitTreeNode{Links: []*api.SplitTreeNode_SplitTreeLink{link}}}}}}}}
		}
		return &api.ServerOriginatedMessage{InvokeFunctionResponse: &api.InvokeFunctionResponse{
			Error: &api.InvokeFunctionResponse_Error{Status: &failed, ErrorReason: proto.String("no such function")}}}
	}}
	b := &ITerm2Backend{connect: func(context.Context) (itermConn, error) { return conn, nil }}
	gone := &Pane{ID: "iterm2:GONE", Native: "GONE"}
	if _, err := b.ProgramStatuses([]*Pane{gone}); err != nil {
		t.Fatal("an ended session is no error:", err)
	}
	_, err := b.ProgramStatuses([]*Pane{gone, {ID: "iterm2:ALIVE", Native: "ALIVE"}})
	if err == nil || !strings.Contains(err.Error(), "3.7.6") {
		t.Fatalf("a live session's failure was swallowed: %v", err)
	}
}

func TestITerm2SpawnAtSetsTitleComponents(t *testing.T) {
	var created *api.CreateTabRequest
	var invoked []*api.InvokeFunctionRequest
	conn := &fakeConn{handle: func(r *api.ClientOriginatedMessage) *api.ServerOriginatedMessage {
		switch {
		case r.CreateTabRequest != nil:
			created = r.CreateTabRequest
			return &api.ServerOriginatedMessage{CreateTabResponse: &api.CreateTabResponse{
				Status: api.CreateTabResponse_OK.Enum(), SessionId: proto.String("S1"),
			}}
		case r.InvokeFunctionRequest != nil:
			invoked = append(invoked, r.InvokeFunctionRequest)
			return &api.ServerOriginatedMessage{InvokeFunctionResponse: &api.InvokeFunctionResponse{
				Success: &api.InvokeFunctionResponse_Success{JsonResult: proto.String("null")},
			}}
		}
		return &api.ServerOriginatedMessage{}
	}}
	b := &ITerm2Backend{connect: func(context.Context) (itermConn, error) { return conn, nil }}
	p, err := b.SpawnAt(nil, "window", "", "", "LEAD · t1 · work")
	if err != nil || p.Native != "S1" {
		t.Fatalf("SpawnAt: %+v %v", p, err)
	}
	got := map[string]string{}
	for _, prop := range created.GetCustomProfileProperties() {
		got[prop.GetKey()] = prop.GetJsonValue()
	}
	if got["Name"] != `"LEAD · t1 · work"` || got["Badge Text"] != `"LEAD · t1"` || got["Title Components"] != "1" {
		t.Fatalf("custom profile properties = %v", got)
	}
	if len(invoked) != 1 || invoked[0].GetMethod().GetReceiver() != "S1" || !strings.Contains(invoked[0].GetInvocation(), `iterm2.set_name(name: "LEAD · t1 · work")`) {
		t.Fatalf("set_name not invoked: %+v", invoked)
	}
}

func TestITerm2SetTitleSendsProfilePropertiesAndSetName(t *testing.T) {
	var setReq *api.SetProfilePropertyRequest
	var invoked *api.InvokeFunctionRequest
	status := api.SetProfilePropertyResponse_OK
	conn := &fakeConn{handle: func(r *api.ClientOriginatedMessage) *api.ServerOriginatedMessage {
		switch {
		case r.SetProfilePropertyRequest != nil:
			setReq = r.SetProfilePropertyRequest
			return &api.ServerOriginatedMessage{SetProfilePropertyResponse: &api.SetProfilePropertyResponse{Status: &status}}
		case r.InvokeFunctionRequest != nil:
			invoked = r.InvokeFunctionRequest
			return &api.ServerOriginatedMessage{InvokeFunctionResponse: &api.InvokeFunctionResponse{
				Success: &api.InvokeFunctionResponse_Success{JsonResult: proto.String("null")},
			}}
		}
		return &api.ServerOriginatedMessage{}
	}}
	b := &ITerm2Backend{connect: func(context.Context) (itermConn, error) { return conn, nil }}
	var backend Backend = b
	titler, ok := backend.(Titler)
	if !ok {
		t.Fatal("ITerm2Backend does not implement Titler")
	}
	if err := titler.SetTitle(&Pane{ID: "iterm2:S1", Native: "S1"}, "WORKER · t1 · port"); err != nil {
		t.Fatal(err)
	}
	if setReq == nil || setReq.GetSession() != "S1" {
		t.Fatalf("SetProfilePropertyRequest = %+v", setReq)
	}
	got := map[string]string{}
	for _, a := range setReq.GetAssignments() {
		got[a.GetKey()] = a.GetJsonValue()
	}
	if got["Name"] != `"WORKER · t1 · port"` || got["Badge Text"] != `"WORKER · t1"` || got["Title Components"] != "1" {
		t.Fatalf("assignments = %v", got)
	}
	if invoked == nil || invoked.GetMethod().GetReceiver() != "S1" || !strings.Contains(invoked.GetInvocation(), `iterm2.set_name(name: "WORKER · t1 · port")`) {
		t.Fatalf("set_name not invoked: %+v", invoked)
	}
	status = api.SetProfilePropertyResponse_SESSION_NOT_FOUND
	if err := titler.SetTitle(&Pane{ID: "iterm2:S1", Native: "S1"}, "x"); err == nil {
		t.Fatal("expected error on SESSION_NOT_FOUND")
	}
}

func TestITerm2DecorateSetsSubtitleBadgeColorTabColorAndName(t *testing.T) {
	var setReqs []*api.SetProfilePropertyRequest
	var invoked []*api.InvokeFunctionRequest
	status := api.SetProfilePropertyResponse_OK
	conn := &fakeConn{handle: func(r *api.ClientOriginatedMessage) *api.ServerOriginatedMessage {
		switch {
		case r.SetProfilePropertyRequest != nil:
			setReqs = append(setReqs, r.SetProfilePropertyRequest)
			return &api.ServerOriginatedMessage{SetProfilePropertyResponse: &api.SetProfilePropertyResponse{Status: &status}}
		case r.InvokeFunctionRequest != nil:
			invoked = append(invoked, r.InvokeFunctionRequest)
			return &api.ServerOriginatedMessage{InvokeFunctionResponse: &api.InvokeFunctionResponse{
				Success: &api.InvokeFunctionResponse_Success{JsonResult: proto.String("null")},
			}}
		}
		return &api.ServerOriginatedMessage{}
	}}
	b := &ITerm2Backend{connect: func(context.Context) (itermConn, error) { return conn, nil }}
	var dec Decorator = b
	p := &Pane{ID: "iterm2:S1", Native: "S1", Folder: "~/workspace/tools/termctl"}

	if err := dec.Decorate(p, PaneDecor{Job: "QA", Role: "LEAD", ID: "t1", Title: "auth fix", Folder: "/tmp/proj/api"}); err != nil {
		t.Fatal(err)
	}
	if err := dec.Decorate(p, PaneDecor{Role: "WORKER", ID: "t2", Title: "tests"}); err != nil {
		t.Fatal(err)
	}
	if err := dec.Decorate(p, PaneDecor{}); err != nil {
		t.Fatal(err)
	}

	props := func(req *api.SetProfilePropertyRequest) map[string]string {
		got := map[string]string{}
		for _, a := range req.GetAssignments() {
			got[a.GetKey()] = a.GetJsonValue()
		}
		return got
	}
	lead := props(setReqs[0])
	if lead["Name"] != `"QA LEAD · proj/api"` || lead["Subtitle"] != `"t1 · auth fix"` || lead["Badge Text"] != `"QA LEAD · t1"` || lead["Title Components"] != "1" || lead["Use Tab Color"] != "true" {
		t.Fatalf("lead props = %v", lead)
	}
	if !strings.Contains(lead["Badge Color"], `"Color Space":"sRGB"`) || !strings.Contains(lead["Tab Color"], `"Color Space":"sRGB"`) {
		t.Fatalf("lead colors missing: %v", lead)
	}
	worker := props(setReqs[1])
	if worker["Name"] != `"WORKER · tools/termctl"` || worker["Subtitle"] != `"t2 · tests"` || worker["Badge Text"] != `"WORKER · t2"` || worker["Use Tab Color"] != "false" {
		t.Fatalf("worker props = %v", worker)
	}
	cleared := props(setReqs[2])
	if cleared["Name"] != `""` || cleared["Subtitle"] != `""` || cleared["Badge Text"] != `""` || cleared["Use Tab Color"] != "false" {
		t.Fatalf("cleared props = %v", cleared)
	}
	if len(invoked) != 3 || !strings.Contains(invoked[0].GetInvocation(), `iterm2.set_name(name: "QA LEAD · proj/api")`) || !strings.Contains(invoked[2].GetInvocation(), `iterm2.set_name(name: "")`) {
		t.Fatalf("set_name calls = %+v", invoked)
	}
}

func TestShortFolder(t *testing.T) {
	home, err := os.UserHomeDir()
	if err != nil {
		t.Skip(err)
	}
	cases := []struct {
		in   string
		want string
	}{
		{"", ""},
		{" - ", ""},
		{"~", "~"},
		{"/", "/"},
		{"/tmp", "/tmp"},
		{"/tmp/", "/tmp"},
		{"~/.dotfiles", "~/.dotfiles"},
		{"~/workspace/tools/termctl", "tools/termctl"},
		{"~/workspace/tools/termctl/", "tools/termctl"},
		{home, "~"},
		{filepath.Join(home, ".dotfiles"), "~/.dotfiles"},
		{filepath.Join(home, "workspace", "tools", "termctl"), "tools/termctl"},
	}
	for _, c := range cases {
		if got := ShortFolder(c.in); got != c.want {
			t.Errorf("ShortFolder(%q) = %q, want %q", c.in, got, c.want)
		}
	}
}

func TestITerm2ConnectErrorHints(t *testing.T) {
	cases := []struct {
		name     string
		err      error
		want     []string
		notWant  []string
	}{
		{
			name:    "codex sandbox -2740",
			err:     errors.New("osascript: 29:43: syntax error: A identifier can’t go after this identifier. (-2740)"),
			want:    []string{"sandbox", "LaunchServices"},
			notWant: []string{"Enable Python API"},
		},
		{
			name:    "launchservices -1728",
			err:     errors.New(`osascript: 5:43: syntax error: Can’t get application "iTerm2". (-1728)`),
			want:    []string{"sandbox"},
			notWant: []string{"Enable Python API"},
		},
		{
			name:    "launchservices -10810",
			err:     errors.New("osascript: execution error: (-10810)"),
			want:    []string{"sandbox"},
			notWant: []string{"Enable Python API"},
		},
		{
			name:    "launchservices -10814",
			err:     errors.New("osascript: execution error: (-10814)"),
			want:    []string{"sandbox"},
			notWant: []string{"Enable Python API"},
		},
		{
			name:    "launchservices -10827",
			err:     errors.New("osascript: execution error: (-10827)"),
			want:    []string{"sandbox"},
			notWant: []string{"Enable Python API"},
		},
		{
			name:    "appleevents -600",
			err:     errors.New("osascript: 29:79: execution error: iTerm got an error: Application isn’t running. (-600)"),
			want:    []string{"not running", "sandbox"},
			notWant: []string{"Enable Python API"},
		},
		{
			name:    "automation -1743",
			err:     errors.New("osascript: execution error: Not authorized to send Apple events to iTerm2. (-1743)"),
			want:    []string{"Automation", "sandbox"},
			notWant: []string{"Enable Python API"},
		},
		{
			name:    "socket syscall EPERM",
			err:     fmt.Errorf("dial unix /tmp/s: %w", syscall.EPERM),
			want:    []string{"denied", "sandbox"},
			notWant: []string{"Enable Python API"},
		},
		{
			name:    "socket os ErrPermission",
			err:     fmt.Errorf("dial unix /tmp/s: %w", os.ErrPermission),
			want:    []string{"denied", "sandbox"},
			notWant: []string{"Enable Python API"},
		},
		{
			name:    "timeout",
			err:     fmt.Errorf("osascript: %w", context.DeadlineExceeded),
			want:    []string{"modal dialog"},
			notWant: []string{"Enable Python API"},
		},
		{
			name: "missing socket ENOENT",
			err:  fmt.Errorf("dial unix /tmp/s: %w", syscall.ENOENT),
			want: []string{"Enable Python API"},
		},
		{
			name: "unauthorized cookie",
			err:  api.ErrUnauthorized,
			want: []string{"Enable Python API"},
		},
		{
			name: "python api disabled",
			err:  errors.New("osascript: execution error: iTerm got an error: The Python API is not enabled."),
			want: []string{"Enable Python API"},
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			b := &ITerm2Backend{connect: func(context.Context) (itermConn, error) { return nil, tc.err }}
			_, err := b.call(&api.ClientOriginatedMessage{})
			if err == nil {
				t.Fatal("expected error, got nil")
			}
			var te *Error
			if !errors.As(err, &te) || te.Code != CodeBackend {
				t.Fatalf("err = %T (%v), want *Error with CodeBackend (%d)", err, err, CodeBackend)
			}
			msg := err.Error()
			for _, w := range tc.want {
				if !strings.Contains(msg, w) {
					t.Errorf("err %q missing %q", msg, w)
				}
			}
			for _, nw := range tc.notWant {
				if strings.Contains(msg, nw) {
					t.Errorf("err %q unexpectedly contains %q", msg, nw)
				}
			}
		})
	}
}

func TestITerm2AvailableAndConfirmedStopped(t *testing.T) {
	t.Parallel()

	// Available respects probe and connect overrides without touching host iTerm2.
	if !(&ITerm2Backend{probe: func() bool { return true }}).Available() {
		t.Fatal("expected Available()=true when probe returns true")
	}
	if (&ITerm2Backend{probe: func() bool { return false }}).Available() {
		t.Fatal("expected Available()=false when probe returns false")
	}
	if !(&ITerm2Backend{connect: func(context.Context) (itermConn, error) { return nil, nil }}).Available() {
		t.Fatal("expected Available()=true when connect override is set")
	}

	// Case 1: socket listening -> never confirmed stopped, even if procRunning says false.
	b := &ITerm2Backend{
		probe:       func() bool { return true },
		procRunning: func() (bool, bool) { return false, true },
	}
	if stopped, _ := b.ConfirmedStopped(); stopped {
		t.Fatal("expected ConfirmedStopped()=false while socket is listening")
	}

	// Case 2: socket closed + process confirmed absent -> confirmed stopped with empty ref.
	b = &ITerm2Backend{
		probe:       func() bool { return false },
		procRunning: func() (bool, bool) { return false, true },
	}
	stopped, ref := b.ConfirmedStopped()
	if !stopped || ref == nil || len(ref) != 0 {
		t.Fatalf("ConfirmedStopped() = (%v, %v), want (true, map[])", stopped, ref)
	}

	// Case 3: socket closed + process still running -> not confirmed stopped.
	b = &ITerm2Backend{
		probe:       func() bool { return false },
		procRunning: func() (bool, bool) { return true, true },
	}
	if stopped, _ := b.ConfirmedStopped(); stopped {
		t.Fatal("expected ConfirmedStopped()=false while iTerm2 process is running")
	}

	// Case 4: socket closed + process state unknown (e.g. sandboxed pgrep) -> safe-skip.
	b = &ITerm2Backend{
		probe:       func() bool { return false },
		procRunning: func() (bool, bool) { return false, false },
	}
	if stopped, _ := b.ConfirmedStopped(); stopped {
		t.Fatal("expected ConfirmedStopped()=false when process state is unknown")
	}

	// Connect override never claims stopped.
	b = &ITerm2Backend{
		connect:     func(context.Context) (itermConn, error) { return nil, nil },
		probe:       func() bool { return false },
		procRunning: func() (bool, bool) { return false, true },
	}
	if stopped, _ := b.ConfirmedStopped(); stopped {
		t.Fatal("expected ConfirmedStopped()=false when connect override is set")
	}
}
