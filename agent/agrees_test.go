package agent_test

import (
	"context"
	"encoding/json"
	"strings"
	"testing"
	"time"

	"github.com/kiff/agents/agent"
	"github.com/kiff/agents/model"
	"github.com/kiff/agents/session"
	"github.com/kiff/agents/store/memory"
	"github.com/kiff/agents/tool/show"
)

const (
	rulesNotice  = `{"type":"notice","id":"n1","tone":"info","text":"Refunds up to 50 a call","rules":[{"tool":"refund_charge","each_call":"asks"}]}`
	refusedRules = `{"type":"notice","id":"n1","tone":"loud","text":"Refunds up to 50 a call","rules":[{"tool":"refund_charge","each_call":"asks"}]}`
	otherNotice  = `{"type":"notice","id":"n2","tone":"info","text":"Refunds up to 50 a call","rules":[{"tool":"refund_charge","each_call":"asks"}]}`
	plainNotice  = `{"type":"notice","id":"n1","tone":"info","text":"Asking planque."}`
	noToolsRules = `{"type":"notice","id":"n1","tone":"info","text":"It answers each new mail by itself.","rules":[]}`
	agreeToN1    = `{"type":"confirm","id":"c1","text":"Agree to these rules?","options":[{"value":"agree","label":"Agree"},{"value":"change","label":"Change something"}],"agrees":"n1"}`
	plainConfirm = `{"type":"confirm","id":"c2","text":"Go on?","options":[{"value":"yes","label":"Yes"},{"value":"no","label":"No"}]}`
)

// calls is one reply that calls show once per input, in that order: one batch.
func calls(inputs ...string) model.Reply {
	var blocks []model.Block
	for i, in := range inputs {
		blocks = append(blocks, model.Block{Kind: model.ToolUse, CallID: "s" + string(rune('a'+i)), Tool: "show", Input: json.RawMessage(in)})
	}
	return model.Reply{Blocks: blocks, Stop: model.CallTools, Usage: model.Usage{InputTokens: 1000, OutputTokens: 100}}
}

// shownIn is what one run, from replies, left shown in the session (each
// component's id and type), what each show call answered, and the own_refused
// records the session kept for an approval refused as unshown.
func shownIn(t *testing.T, store *memory.Store, r *session.Recording, replies ...model.Reply) (shown []string, answers []string, unshown int) {
	shown, answers, unshown, _ = shownAndMade(t, store, r, replies...)
	return shown, answers, unshown
}

// shownAndMade is shownIn, with how each refused call streamed: "not_made"
// for one refused back unmade, "failed" for any other error.
func shownAndMade(t *testing.T, store *memory.Store, r *session.Recording, replies ...model.Reply) (shown []string, answers []string, unshown int, refused []string) {
	t.Helper()
	m := &script{replies: append(replies, say("Done."))}
	var streamed []agent.Event
	if _, _, err := agent.Run(context.Background(), newAgent(m, show.New()), r, nil, "Set it up.", func(e agent.Event) { streamed = append(streamed, e) }); err != nil {
		t.Fatal(err)
	}
	if err := r.End(context.Background()); err != nil {
		t.Fatal(err)
	}
	_, events, err := store.Read(context.Background(), "t1", r.Session().ID)
	if err != nil {
		t.Fatal(err)
	}
	for _, e := range events {
		if e.Kind == session.Component {
			var c struct{ ID, Type string }
			_ = json.Unmarshal(e.Body, &c)
			shown = append(shown, c.Type+":"+c.ID)
		}
		if e.Kind == session.OwnRefused {
			var b agent.OwnRefusedBody
			if json.Unmarshal(e.Body, &b) == nil && strings.HasPrefix(b.Error, agent.UnshownRules) {
				unshown++
			}
		}
	}
	for _, e := range streamed {
		if e.Kind == agent.CallResult && e.Result != nil {
			answers = append(answers, e.Result.Text)
			switch {
			case e.NotMade:
				refused = append(refused, "not_made")
			case e.Result.IsError:
				refused = append(refused, "failed")
			}
		}
	}
	return shown, answers, unshown, refused
}

func refusedUnshown(answers []string) bool {
	for _, a := range answers {
		if strings.HasPrefix(a, agent.UnshownRules) {
			return true
		}
	}
	return false
}

// Rules are agreed on the approval of their Cards alone, where KIFF's lines say them. A confirm that asks for that yes is
// never shown, below its notice or anywhere: the notice says the job, so its Agree would be for rules nobody can read (5
// Dec: an Agree under a card with no rules drawn). The approval after it, and any other question, are shown.
func TestNoConfirmAgreesToRules(t *testing.T) {
	for name, tc := range map[string]struct {
		replies []model.Reply
		want    string
	}{
		"below its notice":                 {[]model.Reply{calls(rulesNotice), calls(agreeToN1)}, "notice:n1"},
		"in one batch, then the approval":  {[]model.Reply{calls(rulesNotice, agreeToN1, approveCards)}, "notice:n1,approval:a1"},
		"for the rules of a taf with none": {[]model.Reply{calls(noToolsRules), calls(agreeToN1)}, "notice:n1"},
		"for a notice that isn't there":    {[]model.Reply{calls(agreeToN1)}, ""},
	} {
		store, r := start(t, session.KindChat)
		shown, answers, _ := shownIn(t, store, r, tc.replies...)
		if strings.Join(shown, ",") != tc.want {
			t.Errorf("%s: shown %v, want %s", name, shown, tc.want)
		}
		if !strings.Contains(strings.Join(answers, "\n"), "a confirm agrees to no rules: show the approval of their Cards") {
			t.Errorf("%s: it isn't told what to show in its place: %q", name, answers)
		}
	}
	store, r := start(t, session.KindChat)
	if shown, _, _ := shownIn(t, store, r, calls(plainConfirm)); strings.Join(shown, ",") != "confirm:c2" {
		t.Errorf("a question that agrees to nothing: %v", shown)
	}
}

// The notice shown in an earlier run of the same conversation counts, for an
// approval of the taf's Cards.
func TestAnApprovalStandsOnANoticeAnEarlierRunShowed(t *testing.T) {
	store := memory.New()
	rec, err := session.NewRecorder(store, session.DefaultPolicy(30*24*time.Hour))
	if err != nil {
		t.Fatal(err)
	}
	s, err := rec.Open(context.Background(), "t1", "rae", session.KindChat)
	if err != nil {
		t.Fatal(err)
	}
	r1, err := rec.Start(context.Background(), s, "r1", time.Now())
	if err != nil {
		t.Fatal(err)
	}
	if shown, _, _ := shownIn(t, store, r1, calls(rulesNotice)); len(shown) != 1 {
		t.Fatalf("first run shown %v", shown)
	}
	r2, err := rec.Start(context.Background(), s, "r2", time.Now())
	if err != nil {
		t.Fatal(err)
	}
	shown, answers, _ := shownIn(t, store, r2, calls(approveCards))
	if strings.Join(shown, ",") != "notice:n1,approval:a1" || refusedUnshown(answers) {
		t.Fatalf("second run: shown %v, answers %q", shown, answers)
	}
	// Another conversation's notice never counts.
	other, err := rec.Open(context.Background(), "t1", "rae", session.KindChat)
	if err != nil {
		t.Fatal(err)
	}
	r3, err := rec.Start(context.Background(), other, "r3", time.Now())
	if err != nil {
		t.Fatal(err)
	}
	if shown, answers, unshown := shownIn(t, store, r3, calls(approveCards)); len(shown) != 0 || !refusedUnshown(answers) || unshown != 1 {
		t.Fatalf("another conversation: shown %v, answers %q", shown, answers)
	}
}

// An approval refused because its notice wasn't shown was never shown either:
// it streams as not made, so the owner's work line counts one failed step
// (the notice), not two (the demo of 18 Nov: "2 steps, 2 failed").
func TestAnApprovalForAnUnshownNoticeIsNotMadeNotFailed(t *testing.T) {
	store, r := start(t, session.KindChat)
	_, _, unshown, refused := shownAndMade(t, store, r, calls(refusedRules, approveCards))
	if strings.Join(refused, ",") != "failed,not_made" || unshown != 1 {
		t.Fatalf("refused calls streamed as %v (%d unshown records), want the notice failed and its approval not made", refused, unshown)
	}
	// Its notice shown, the approval is made and shows.
	store, r = start(t, session.KindChat)
	shown, _, _, refused := shownAndMade(t, store, r, calls(rulesNotice, approveCards))
	if len(refused) != 0 || strings.Join(shown, ",") != "notice:n1,approval:a1" {
		t.Fatalf("shown %v, refused %v", shown, refused)
	}
}
