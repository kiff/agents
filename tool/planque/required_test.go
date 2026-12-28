package planque_test

import (
	"strings"
	"testing"

	"github.com/kiff/agents/tool/planque"
)

// A field that Coach marks as required is one its taf stops for. With nothing said of when, one that only holds words, which
// the app lets a call leave out, could be made one that nobody may leave out.
func TestCoachIsToldWhichFieldsNoCallGoesWithout(t *testing.T) {
	said := string(planque.New("http://planque.invalid", "tnt_1", "k_setup", nil).Spec().InputSchema)
	for _, line := range []string{
		"Set it where the app requires the field, and where leaving it out does more than the job asks (how much, to whom, which one).",
		"A field of words that the app lets a call leave out stays so",
	} {
		if !strings.Contains(said, line) {
			t.Errorf("Coach isn't told: %q", line)
		}
	}
}
