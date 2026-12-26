package agent_test

import (
	"strings"
	"testing"

	"github.com/kiff/agents/model"
	"github.com/kiff/agents/session"
)

// A refused show of a notice's id after it was shown leaves it unshown: the
// owner saw the earlier rules, Coach meant the refused ones, so a confirm
// agreeing to that id would agree to rules nobody means (Setup Eval
// 50259639093: the rules notice refused round after round). The latest record
// of the id wins, shown or refused; a refused card whose id can't be read
// unshows every notice, since which it was can't be told.
func TestARefusedReshowUnshowsTheNotice(t *testing.T) {
	// Its id after the 512 bytes the refusal's kept input is cut to.
	longRefused := `{"type":"notice","tone":"loud","text":"` + strings.Repeat("Refunds up to 50 a call. ", 30) + `","rules":[{"tool":"refund_charge","each_call":"asks"}],"id":"n1"}`
	refusedN2 := `{"type":"notice","id":"n2","tone":"loud","text":"Refunds up to 50 a call","rules":[{"tool":"refund_charge","each_call":"asks"}]}`
	longRefusedN2 := strings.Replace(longRefused, `"id":"n1"`, `"id":"n2"`, 1)
	noID := `{"type":"notice","tone":"info","text":"Refunds up to 50 a call","rules":[{"tool":"refund_charge","each_call":"asks"}]}`
	for name, tc := range map[string]struct {
		replies []model.Reply
		want    []string
		refused bool
	}{
		"shown, then its reshow refused":                   {[]model.Reply{calls(rulesNotice), calls(refusedRules), calls(approveCards)}, []string{"notice:n1"}, true},
		"shown, then its reshow refused, in one batch":     {[]model.Reply{calls(rulesNotice), calls(refusedRules, approveCards)}, []string{"notice:n1"}, true},
		"shown, then refused with its id past the cut":     {[]model.Reply{calls(rulesNotice), calls(longRefused), calls(approveCards)}, []string{"notice:n1"}, true},
		"refused, then shown":                              {[]model.Reply{calls(refusedRules), calls(rulesNotice), calls(approveCards)}, []string{"notice:n1", "approval:a1"}, false},
		"shown, refused, shown again":                      {[]model.Reply{calls(rulesNotice), calls(refusedRules), calls(rulesNotice, approveCards)}, []string{"notice:n1", "notice:n1", "approval:a1"}, false},
		"another id's show refused, its id past the cut":   {[]model.Reply{calls(rulesNotice), calls(longRefusedN2), calls(approveCards)}, []string{"notice:n1", "approval:a1"}, false},
		"another id's show refused":                        {[]model.Reply{calls(rulesNotice), calls(refusedN2), calls(approveCards)}, []string{"notice:n1", "approval:a1"}, false},
		"a refused card with no id":                        {[]model.Reply{calls(rulesNotice), calls(noID), calls(approveCards)}, []string{"notice:n1"}, true},
		"a refused card that isn't an object":              {[]model.Reply{calls(rulesNotice), calls(`["n1"]`), calls(approveCards)}, []string{"notice:n1"}, true},
		"a refused card with no id, then the notice again": {[]model.Reply{calls(rulesNotice), calls(noID), calls(rulesNotice), calls(approveCards)}, []string{"notice:n1", "notice:n1", "approval:a1"}, false},
	} {
		t.Run(name, func(t *testing.T) {
			store, r := start(t, session.KindChat)
			shown, answers, unshown := shownIn(t, store, r, tc.replies...)
			if strings.Join(shown, ",") != strings.Join(tc.want, ",") {
				t.Fatalf("shown %v, want %v", shown, tc.want)
			}
			if refusedUnshown(answers) != tc.refused || (unshown == 1) != tc.refused {
				t.Fatalf("refused %v (%d records), want %v: %q", refusedUnshown(answers), unshown, tc.refused, answers)
			}
		})
	}
}
