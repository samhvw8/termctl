package termtest

import (
	"context"
	"errors"
	"testing"

	"github.com/samhvw8/termctl/internal/term"
)

// The fake stream sends only real events, every one naming a pane or an end (council review O7), and
// Push and End return only once the reader has called Handled.
func TestStreamSendsOnlyRealEventsAndWaitsForHandled(t *testing.T) {
	s := &Stream{}
	ch, err := s.StreamStatus(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	var got []term.StatusEvent
	done := make(chan struct{})
	go func() {
		defer close(done)
		for ev := range ch {
			got = append(got, ev)
			s.Handled(ev)
		}
	}()
	s.Push("rex:a", term.ProgramStatus{State: "working"})
	s.Push("rex:a", term.ProgramStatus{})
	s.End(errors.New("gone"))
	<-done
	if len(got) != 3 || got[0].PaneID != "rex:a" || got[1].PaneID != "rex:a" || got[2].Err == nil {
		t.Fatalf("events: %+v", got)
	}
	for _, ev := range got {
		if ev.PaneID == "" && ev.Err == nil {
			t.Fatalf("an event that carries nothing: %+v", got)
		}
	}
}
