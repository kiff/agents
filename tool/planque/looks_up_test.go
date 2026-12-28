package planque_test

import (
	"strings"
	"testing"

	"github.com/kiff/agents/tool/planque"
)

// The owner gives a name and the app wants an id: Coach offers to look it up,
// and the look waits for their yes, reads that alone and shows what it found.
func TestCoachLooksUpWhatTheOwnerNamed(t *testing.T) {
	d := planque.New("http://planque.invalid", "tnt_1", "k_setup", nil).Spec().Description
	at := strings.Index(d, "Where the app wants an id or an address and the owner gave a name")
	if at < strings.Index(d, "setup_reads are the read-only tools you use yourself, once the owner approved them") || at < 0 {
		t.Fatal("the look-up isn't said with the setup reads it's made of")
	}
	for _, want := range []string{"never send them to find it", "what you'd look at and what for", "on their yes read only that", "show them every match to choose from", "or they'd rather not, ask them for it"} {
		if !strings.Contains(d[at:], want) {
			t.Errorf("the look-up lost %q", want)
		}
	}
	for _, want := range []string{"They never do the owner's job", "you give it to the taf that does it, or offer to set one up"} {
		if !strings.Contains(d, want) {
			t.Errorf("a setup read lost %q", want)
		}
	}
}
