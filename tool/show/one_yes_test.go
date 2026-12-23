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
// confirm of the rules before it, and offers none.
func TestTheRulesAreAgreedByTheApprovalOfTheirCards(t *testing.T) {
	spec := New().Spec()
	if !strings.Contains(spec.Description, "that approval agrees to both in one tap, so no confirm asks for the rules") {
		t.Errorf("the rules notice doesn't say one approval agrees to it: %q", spec.Description)
	}
	if strings.Contains(string(spec.InputSchema), `"agrees"`) {
		t.Error("show still offers a confirm that agrees to rules")
	}
}
