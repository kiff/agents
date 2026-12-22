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
	at := strings.Index(d, "Use it too when an argument or an event's filter wants an id or an address")
	if at < strings.Index(d, "setup_reads: true, on a read-only tool") || at < 0 {
		t.Fatal("the look-up isn't said with the setup reads it's made of")
	}
	for _, want := range []string{"never send them to find it", "what you'd look at and what for", "on their yes read only that", "every match when there's more than one", "or they'd rather not, ask them for it", "never does the owner's job", "give it to the taf that does it, or offer to set one up"} {
		if !strings.Contains(d[at:], want) {
			t.Errorf("the look-up lost %q", want)
		}
	}
}
