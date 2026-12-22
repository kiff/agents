package show

import (
	"strings"
	"testing"
)

// One approval agrees to the rules and their Cards: the tool asks for no
// confirm of the rules before it, with or without the kept endings.
func TestTheRulesAreAgreedByTheApprovalOfTheirCards(t *testing.T) {
	for name, words := range map[string]KeptWords{"text": nil, "kept": {"en": {}}} {
		said := rulesNoticeSpec(Tool{keptWords: words})
		if !strings.Contains(said, "the approval of the Cards comes after it and agrees to both in one tap, so no confirm asks for the rules") {
			t.Errorf("%s: the rules notice doesn't say one approval agrees to it: %q", name, said)
		}
	}
}
