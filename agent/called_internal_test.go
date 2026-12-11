package agent

import (
	"testing"

	"github.com/kiff/agents/run"
)

// A pause with nothing in it isn't an events-only one: the owner's note stays
// the default whenever the run can't show it only waited for an app's event.
func TestEventsOnlyNeedsAtLeastOneEventAndNothingElse(t *testing.T) {
	for _, c := range []struct {
		name string
		qs   []run.Requirement
		want bool
	}{
		{"none", nil, false},
		{"one event", []run.Requirement{{Kind: run.KindEvent}}, true},
		{"two events", []run.Requirement{{Kind: run.KindEvent}, {Kind: run.KindEvent}}, true},
		{"an event and a hold", []run.Requirement{{Kind: run.KindEvent}, {}}, false},
		{"a card", []run.Requirement{{Kind: run.KindCard}}, false},
		{"a resume", []run.Requirement{{Kind: run.KindResume}}, false},
	} {
		if got := eventsOnly(c.qs); got != c.want {
			t.Errorf("%s: eventsOnly = %v, want %v", c.name, got, c.want)
		}
	}
}
