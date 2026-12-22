package show

import (
	"strings"
	"testing"
)

// The approval belongs to the rules it was shown with, so one shown after new
// rules is another card: tafs cloud refuses the old one's id.
func TestAnApprovalAfterNewRulesTakesANewID(t *testing.T) {
	if s := string(New().Spec().InputSchema); !strings.Contains(s, "An approval shown after a new rules notice takes a new id") {
		t.Error("the id's description doesn't say an approval after new rules takes a new one")
	}
}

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
