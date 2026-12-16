package main

import (
	"strings"
	"testing"
	"time"
)

func TestHandoverVerdict(t *testing.T) {
	for _, c := range []struct {
		name           string
		before, during int
		waited         bool
		want           handoverVerdict
	}{
		{"a version came with no read", 3, 4, false, versionHandedOver},
		{"a version came, and a result still shows as waiting", 3, 4, true, versionHandedOver},
		// The legal desk's v4 on 16 Dec: Coach's result waited 11 minutes, until a computer drew the chat.
		{"the result waited and no version came", 3, 3, true, resultWaitedOnRead},
		{"Coach asked instead of showing a result", 3, 3, false, noResultShown},
	} {
		if got := verdictOf(c.before, c.during, c.waited); got != c.want {
			t.Errorf("%s: %v, want %v", c.name, got, c.want)
		}
	}
	if !strings.HasPrefix(resultWaitedOnRead.String(), "FAILED") {
		t.Errorf("a result that waited reads %q", resultWaitedOnRead)
	}
}

func TestResultWaitsIn(t *testing.T) {
	for _, c := range []struct {
		name, thread string
		want         bool
	}{
		{"an unanswered result", `{"components":[{"component":{"type":"result"}}]}`, true},
		{"a result answered null", `{"components":[{"component":{"type":"result"},"answer":null}]}`, true},
		{"an answered result", `{"components":[{"component":{"type":"result"},"answer":{"outcome":{"version":4}}}]}`, false},
		{"only a question", `{"components":[{"component":{"type":"questions"}}]}`, false},
		{"no cards", `{"components":[]}`, false},
	} {
		got, err := resultWaitsIn([]byte(c.thread))
		if err != nil || got != c.want {
			t.Errorf("%s: %v (%v), want %v", c.name, got, err, c.want)
		}
	}
	if _, err := resultWaitsIn([]byte("not json")); err == nil {
		t.Error("a thread that isn't JSON was read")
	}
}

func TestHandoverAskAsksNothingBack(t *testing.T) {
	ask := handoverAsk(time.Date(2026, 12, 16, 1, 1, 0, 0, time.UTC))
	for _, want := range []string{"only its summary line", "Change nothing else", "ask me nothing", "01:01 UTC"} {
		if !strings.Contains(ask, want) {
			t.Errorf("the ask %q lacks %q", ask, want)
		}
	}
}
