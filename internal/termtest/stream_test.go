package termtest

import (
	"context"
	"errors"
	"testing"
	"time"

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

// Push on a stream whose context ended returns, neither blocking nor panicking: with no reader at
// all, and with a reader that took the event and stopped before Handled (round 2 of the review).
func TestPushAfterTheStreamEndedReturns(t *testing.T) {
	returns := func(what string, f func()) {
		t.Helper()
		done := make(chan struct{})
		go func() { defer close(done); f() }()
		select {
		case <-done:
		case <-time.After(3 * time.Second):
			t.Fatalf("%s: Push did not return", what)
		}
	}
	s := &Stream{}
	ctx, cancel := context.WithCancel(context.Background())
	if _, err := s.StreamStatus(ctx); err != nil {
		t.Fatal(err)
	}
	cancel()
	returns("no reader", func() { s.Push("rex:a", term.ProgramStatus{State: "working"}) })

	s = &Stream{}
	ctx, cancel = context.WithCancel(context.Background())
	ch, err := s.StreamStatus(ctx)
	if err != nil {
		t.Fatal(err)
	}
	go func() { <-ch; cancel() }() // takes the event, never calls Handled, ends the stream
	returns("a reader that stopped", func() { s.Push("rex:a", term.ProgramStatus{State: "working"}) })
	returns("Handled after the end", func() { s.Handled(term.StatusEvent{}) })
	for i := 0; s.Up(); i++ { // the closer runs once Push let go of the lock
		if i == 100 {
			t.Fatal("the stream is still up after its context ended")
		}
		time.Sleep(20 * time.Millisecond)
	}
}
