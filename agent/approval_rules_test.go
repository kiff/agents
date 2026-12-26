package agent_test

import (
	"context"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/kiff/agents/agent"
	"github.com/kiff/agents/model"
	"github.com/kiff/agents/session"
	"github.com/kiff/agents/store/memory"
)

const (
	approveCards   = `{"type":"approval","id":"a1","grant":"grt_1","draft":"drf_1"}`
	approveAgain   = `{"type":"approval","id":"a2","grant":"grt_1","draft":"drf_2"}`
	approveConnect = `{"type":"approval","id":"a1","grant":"grt_1"}`
	approveNoApp   = `{"type":"approval","id":"a1","draft":"drf_1"}`
	refusedOther   = `{"type":"notice","id":"n2","tone":"loud","text":"Up to 90 a call","rules":[{"tool":"take_payment","each_call":"asks"}]}`
)

// An approval of a taf's Cards is drawn only where tafs cloud would take its
// tap: below the rules it's for, and none newer. Somebody asked for "ask me
// before each one", tapped Approve on the first card and was told Coach hadn't
// shown them the rules (22 Dec); the check was at the tap alone.
func TestAnApprovalOfCardsIsShownOnlyBelowItsRules(t *testing.T) {
	for name, tc := range map[string]struct {
		turns []model.Reply // one a run: an approval ends its turn, waiting for the owner
		want  string
		why   string // "" when the approval is shown
	}{
		"no rules in the conversation":              {[]model.Reply{calls(approveCards)}, "", agent.UnshownRules},
		"the rules after it, in the same batch":     {[]model.Reply{calls(approveCards, rulesNotice)}, "notice:n1", agent.UnshownRules},
		"a notice with no rules":                    {[]model.Reply{calls(plainNotice), calls(approveCards)}, "notice:n1", agent.UnshownRules},
		"the rules taken back":                      {[]model.Reply{calls(rulesNotice), calls(plainNotice), calls(approveCards)}, "notice:n1,notice:n1", agent.UnshownRules},
		"the rules' next show refused":              {[]model.Reply{calls(rulesNotice), calls(refusedRules), calls(approveCards)}, "notice:n1", agent.UnshownRules + "; its last show was refused ("},
		"the same approval, its rules changed":      {[]model.Reply{calls(rulesNotice, approveCards), calls(otherNotice, approveCards)}, "notice:n1,approval:a1,notice:n2", agent.StaleApproval},
		"a taf with no app, its rules changed":      {[]model.Reply{calls(noToolsRules, approveNoApp), calls(noToolsRules, approveNoApp)}, "notice:n1,approval:a1,notice:n1", agent.StaleApproval},
		"the rules before it":                       {[]model.Reply{calls(rulesNotice), calls(approveCards)}, "notice:n1,approval:a1", ""},
		"the rules before it, in the same batch":    {[]model.Reply{calls(rulesNotice, approveCards)}, "notice:n1,approval:a1", ""},
		"a new approval, below the changed rules":   {[]model.Reply{calls(rulesNotice, approveCards), calls(otherNotice, approveAgain)}, "notice:n1,approval:a1,notice:n2,approval:a2", ""},
		"the same approval again, its rules as is":  {[]model.Reply{calls(rulesNotice, approveCards), calls(approveCards)}, "notice:n1,approval:a1,approval:a1", ""},
		"another notice refused since":              {[]model.Reply{calls(rulesNotice), calls(refusedOther), calls(approveCards)}, "notice:n1,approval:a1", ""},
		"a connection's approval alone, no draft":   {[]model.Reply{calls(approveConnect)}, "approval:a1", ""},
		"a taf with no app, which signs no Card":    {[]model.Reply{calls(approveNoApp)}, "approval:a1", ""},
		"its connection's, then the rules and Card": {[]model.Reply{calls(approveConnect), calls(rulesNotice, approveAgain)}, "approval:a1,notice:n1,approval:a2", ""},
	} {
		t.Run(name, func(t *testing.T) {
			store := memory.New()
			rec, err := session.NewRecorder(store, session.DefaultPolicy(30*24*time.Hour))
			if err != nil {
				t.Fatal(err)
			}
			chat, err := rec.Open(context.Background(), "t1", "rae", session.KindChat)
			if err != nil {
				t.Fatal(err)
			}
			var shown, answers, refused []string
			for i, turn := range tc.turns {
				r, err := rec.Start(context.Background(), chat, "r"+string(rune('1'+i)), time.Now())
				if err != nil {
					t.Fatal(err)
				}
				shown, answers, _, refused = shownAndMade(t, store, r, turn)
			}
			if got := strings.Join(shown, ","); got != tc.want {
				t.Fatalf("shown %q, want %q (%q)", got, tc.want, answers)
			}
			told := tc.why == "" || slices.ContainsFunc(answers, func(a string) bool { return strings.HasPrefix(a, tc.why) })
			if notMade := slices.Contains(refused, "not_made"); notMade != (tc.why != "") || !told {
				t.Fatalf("left unmade %v, told %q; want %q", notMade, answers, tc.why)
			}
		})
	}
}
