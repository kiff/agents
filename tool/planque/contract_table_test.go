package planque_test

import (
	"strings"
	"testing"

	"github.com/kiff/agents/tool/planque"
)

// Table A, A6: the connect tool says up front the two things planque refuses a
// request for, so a first request is right (Setup Eval run 21: create_refund with
// no unit_lookup, then GetChargesCharge named by the path's own word, one retry
// each). planque's own refusals stay the check; this is what Coach reads first.
func TestA6TheConnectToolSaysWhatPlanqueRefuses(t *testing.T) {
	d := planque.New("http://planque.invalid", "tnt_1", "k_setup", nil).Spec().Description
	for _, want := range []string{
		"A tool that moves money always names its unit_lookup: planque refuses it without one.",
		"takes its fields at parameters.<field>, each named as that API's details read lists it",
	} {
		if !strings.Contains(d, want) {
			t.Errorf("the connect tool doesn't say: %q", want)
		}
	}
}
