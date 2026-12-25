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
		if n.ID != c.id || rule != c.rule || n.Delivers {
			t.Errorf("%s: %q %s, want %q %s", name, n.ID, rule, c.id, c.rule)
		}
	}
}

// It hears what the taf is for too, as the notice was last shown.
func TestTheNoticeThatStandsSaysTheJob(t *testing.T) {
	shown := func(job string) session.Event {
		return session.Event{Kind: session.Component, Body: json.RawMessage(`{"type":"notice","id":"a","rules":[{"tool":"x"}]` + job + `}`)}
	}
	with := shown(`,"job":"late deliveries"`)
	for name, c := range map[string]struct {
		events []session.Event
		want   string
	}{
		"said":            {[]session.Event{shown(""), with}, "late deliveries"},
		"said otherwise":  {[]session.Event{with, shown(`,"job":"refunds"`)}, "refunds"},
		"taken out again": {[]session.Event{with, shown("")}, ""},
	} {
		if n := noticeStanding(c.events); n.Job != c.want {
			t.Errorf("%s: %+v", name, n)
		}
	}
}

// A tool that drafts from the notice hears whether it says where the taf's purchases go, as it was last shown.
func TestTheNoticeThatStandsSaysWhetherItDelivers(t *testing.T) {
	shown := func(to string) session.Event {
		return session.Event{Kind: session.Component, Body: json.RawMessage(`{"type":"notice","id":"a","rules":[{"tool":"x"}]` + to + `}`)}
	}
	with := shown(`,"deliver_to":{"line1":"1 rue de la Paix"}`)
	for name, c := range map[string]struct {
		events []session.Event
		want   bool
	}{
		"with one":          {[]session.Event{shown(""), with}, true},
		"without":           {[]session.Event{shown("")}, false},
		"taken out again":   {[]session.Event{with, shown("")}, false},
		"with an empty one": {[]session.Event{shown(`,"deliver_to":null`)}, false},
	} {
		if n := noticeStanding(c.events); n.ID != "a" || n.Delivers != c.want {
			t.Errorf("%s: %+v", name, n)
		}
	}
}
