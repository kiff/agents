package main

import (
	"context"
	"errors"
	"io"
	"strings"
	"testing"
)

// failingChat is a chat whose run ended as raw says.
type failingChat struct {
	weeklyChat
	raw string
}

func (c failingChat) Start(context.Context, string) (string, error) { return "s1", nil }
func (c failingChat) Thread(context.Context, string) (weeklyThread, error) {
	return threadOf([]byte(c.raw))
}

// A chat whose run ended in an error keeps the notes of its work, which read like an answer. The run that waited for it
// is red all the same, and the public log has the code of that end and none of the chat's words.
func TestARunThatEndedInAnErrorIsNoAnswer(t *testing.T) {
	const notes = `"messages":[{"id":"o1","from":"owner","text":"Which came in?"},{"id":"r1.2","from":"taf","text":"Notes so far: 40."}]`
	noWait := func(context.Context) error { return nil }
	for name, c := range map[string]struct{ raw, ended string }{
		"answered":               {`{` + notes + `,"failed":null}`, ""},
		"an older tafs cloud":    {`{` + notes + `}`, ""},
		"it failed":              {`{` + notes + `,"failed":{"run":"r1","code":"failed","words":"This stopped on an error."}}`, "failed"},
		"out of time":            {`{` + notes + `,"failed":{"run":"r1","code":"timeout"}}`, "timeout"},
		"a code that's no code":  {`{` + notes + `,"failed":{"run":"r1","code":"See Ana's list"}}`, "failed"},
		"a failure with no code": {`{` + notes + `,"failed":{"run":"r1"}}`, "failed"},
	} {
		th, waiting, err := askTaf(context.Background(), failingChat{raw: c.raw}, "Which came in?", 1e9, noWait)
		if err != nil || waiting || th.Ended != c.ended {
			t.Fatalf("%s: ended %q (%v, waiting %v), want %q", name, th.Ended, err, waiting, c.ended)
		}
		var public strings.Builder
		err = sayToCoach(context.Background(), failingChat{raw: c.raw}, []string{"Which came in?"}, 100, noWait, &public, io.Discard)
		if errors.Is(err, errRunFailed) != (c.ended != "") {
			t.Errorf("%s: %v", name, err)
		}
		if said := strings.Contains(public.String(), "ENDED IN AN ERROR ("+c.ended+")"); said != (c.ended != "") {
			t.Errorf("%s: the public log says %q", name, public.String())
		}
		if strings.Contains(public.String(), "Ana") || strings.Contains(public.String(), "Notes") {
			t.Errorf("%s: the public log holds words of the chat: %q", name, public.String())
		}
	}
}
