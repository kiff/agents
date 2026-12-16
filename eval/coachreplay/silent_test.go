package coachreplay_test

import (
	"encoding/json"
	"testing"

	"github.com/kiff/agents/eval/coachreplay"
	"github.com/kiff/agents/session"
)

func ev(seq int64, kind session.EventKind, body any) session.Event {
	b, _ := json.Marshal(body)
	return session.Event{Seq: seq, Kind: kind, Body: b}
}

// I1: every message the person writes gets words, a card, a result or an
// error they can see before their next one. The 16 Dec improve that ended
// on a tool's result, with no words and no card, is the red case.
func TestSilentNamesEachMessageNothingVisibleAnswered(t *testing.T) {
	say := func(seq int64, text string) session.Event {
		return ev(seq, session.AgentMessage, map[string]any{"text": text})
	}
	owner := func(seq int64, text string) session.Event {
		return ev(seq, session.OwnerMessage, map[string]any{"text": text})
	}
	call := ev(0, session.ToolCall, map[string]any{"call_id": "c1", "tool": "tafs_state"})
	result := ev(0, session.ToolResult, map[string]any{"call_id": "c1", "text": "{}"})
	for _, c := range []struct {
		name   string
		events []session.Event
		want   []int64
	}{
		{"answered in words", []session.Event{owner(1, "hi"), call, result, say(4, "Hello.")}, nil},
		{"answered by a card", []session.Event{owner(1, "set it up"), ev(2, session.Component, map[string]any{"type": "approval"})}, nil},
		{"a failure the chat shows", []session.Event{owner(1, "go"), ev(2, session.Error, map[string]any{"error": "x"})}, nil},
		{"ends on a tool's result", []session.Event{owner(1, "improve it"), call, result}, []int64{1}},
		{"an aside isn't an answer", []session.Event{owner(1, "go"), ev(2, session.AgentMessage, map[string]any{"text": "…", "aside": true})}, []int64{1}},
		{"asked again before any answer", []session.Event{owner(1, "go"), owner(2, "hello?"), say(3, "Here.")}, []int64{1}},
		{"several turns, the middle one silent", []session.Event{owner(1, "a"), say(2, "A."), owner(3, "b"), call, result, owner(6, "c"), say(7, "C.")}, []int64{3}},
	} {
		got := coachreplay.Silent(c.events)
		if len(got) != len(c.want) {
			t.Errorf("%s: %v, want %v", c.name, got, c.want)
			continue
		}
		for i := range got {
			if got[i] != c.want[i] {
				t.Errorf("%s: %v, want %v", c.name, got, c.want)
			}
		}
	}
}
