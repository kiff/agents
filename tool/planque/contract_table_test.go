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
	d := string(planque.New("http://planque.invalid", "tnt_1", "k_setup", nil).Spec().InputSchema) + planque.Choosing
	for _, want := range []string{
		"the read that says a call's unit, always named for a tool that moves money",
		"They sit at parameters.<field>, each named as that read lists it",
	} {
		if !strings.Contains(d, want) {
			t.Errorf("the connect tool doesn't say: %q", want)
		}
	}
}
