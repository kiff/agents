package show_test

import (
	"strings"
	"testing"

	"github.com/kiff/agents/tool/show"
)

// A taf with no hour may start at its owner's yes. Nothing that Coach reads of it says that it waits for a request, or its rules
// say so above a card that says it works as soon as it's set up.
func TestATafWithNoHourIsNotSaidToWait(t *testing.T) {
	r := call(t, `{"type":"approval","id":"a","draft":"d1","once":"2027-01-14T09:00"}`)
	if !r.IsError {
		t.Fatal("a time with nobody's name on it was taken")
	}
	if says := "it starts at their yes where at_setup says so"; !strings.Contains(r.Text, says) {
		t.Errorf("of a time that nobody gave: %s, want %q", r.Text, says)
	}
	spec := string(show.New().Spec().InputSchema)
	if says := "One whose approval says that it works at setup starts there, and nothing you write of it says that it waits for a request"; !strings.Contains(spec, says) {
		t.Errorf("an unscheduled taf isn't said to start at its yes: want %q", says)
	}
	for _, old := range []string{"hands it work in its chat", "waits for their request"} {
		if strings.Contains(spec+r.Text, old) {
			t.Errorf("a taf with no hour is still said to wait: %q", old)
		}
	}
}
