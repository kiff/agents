package agent

import (
	"encoding/json"
	"testing"

	"github.com/kiff/agents/session"
)

// The notice a draft is made from is the newest one the owner sees, with its rules as they were last shown under its id. One
// whose last show was refused is none: they'd be rules the agent no longer means.
func TestTheNoticeThatStandsIsTheNewestTheOwnerSees(t *testing.T) {
	shown := func(body string) session.Event {
		return session.Event{Kind: session.Component, Body: json.RawMessage(body)}
	}
	a := shown(`{"type":"notice","id":"a","rules":[{"tool":"x","each_call":"runs"}]}`)
	b := shown(`{"type":"notice","id":"b","rules":[{"tool":"y","each_call":"runs"}]}`)
	b2 := shown(`{"type":"notice","id":"b","rules":[{"tool":"y","each_call":"asks"}]}`)
	refused, _ := json.Marshal(OwnRefusedBody{ID: "b", Error: "too long"})
	for name, c := range map[string]struct {
		events   []session.Event
		id, rule string
	}{
		"none":                  {nil, "", ""},
		"the newest":            {[]session.Event{a, b, shown(`{"type":"notice","id":"c","text":"no rules"}`)}, "b", `{"tool":"y","each_call":"runs"}`},
		"as last shown":         {[]session.Event{b, a, b2}, "b", `{"tool":"y","each_call":"asks"}`},
		"its last show refused": {[]session.Event{a, b, {Kind: session.OwnRefused, Body: refused}}, "", ""},
		"taken back by its id":  {[]session.Event{b, shown(`{"type":"notice","id":"b","text":"gone"}`)}, "", ""},
		"a taf with no app":     {[]session.Event{shown(`{"type":"notice","id":"n","rules":[]}`)}, "n", ""},
	} {
		n := noticeStanding(c.events)
		rule := ""
		if len(n.Rules) > 0 {
			rule = string(n.Rules[0])
		}
		if n.ID != c.id || rule != c.rule {
			t.Errorf("%s: %q %s, want %q %s", name, n.ID, rule, c.id, c.rule)
		}
	}
}
