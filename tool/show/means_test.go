package show_test

import (
	"encoding/json"
	"strings"
	"testing"

	"github.com/kiff/agents/model"
	"github.com/kiff/agents/tool/show"
)

// Every answer kiff/agents takes to a card whose answer is a word says what it
// means, or is a plain yes: the list is the one tafs cloud keeps too
// (testdata/card-answers.json), so an answer added to it has to say so here.
func TestEveryAnswerSaysWhatItMeans(t *testing.T) {
	yes := map[string]bool{"approval approved": true, "sign_in signed in": true, "drive approved: the drive is on": true}
	no := map[string]string{
		"approval declined": "The owner said no to this approval: it set nothing up, gave nothing and paid nothing.",
		"sign_in not now":   "The owner isn't signing in now: nothing was connected by it, and they refused nothing else.",
		"drive declined":    "The owner said no to this drive: nothing was done on their phone for it.",
	}
	types, _ := cardAnswers(t)
	seen := 0
	for typ, a := range types {
		for _, s := range a.Alone {
			seen++
			answer, _ := json.Marshal(s)
			means, about := show.Means(typ, answer), typ+" "+s
			switch {
			case yes[about]:
				if means != "" {
					t.Errorf("%s: %q; a plain yes says it all", about, means)
				}
			case no[about] == "" || !strings.HasPrefix(means, no[about]) ||
				!strings.HasSuffix(means, " What comes next is theirs to say, and it isn't asked again unless they ask for it."):
				t.Errorf("%s means %q", about, means)
			}
		}
		for _, s := range a.WithWhy {
			seen++
			answer, _ := json.Marshal(s + " the reason")
			means := show.Means(typ, answer)
			want := "isn't the owner's no"
			if s == "already approved:" {
				want = "approved it before"
			}
			if !strings.Contains(means, want) {
				t.Errorf("%s %s means %q; want %q in it", typ, s, means, want)
			}
		}
	}
	if seen == 0 {
		t.Fatal("no answer was read")
	}
	for typ, answer := range map[string]string{"confirm": `"declined"`, "questions": `{"a":{"own":"declined"}}`, "result": `{"failed":"the name is taken"}`, "ask_owner": `"declined"`} {
		if means := show.Means(typ, json.RawMessage(answer)); means != "" {
			t.Errorf("a %s's own choice was given the meaning %q", typ, means)
		}
	}
}

// What an answer means goes beside it, for the model alone: the answer and its
// words are as they were kept, an approval still reads as one, and a card whose
// answer says it all is given back as it was.
func TestAMeaningStandsBesideTheAnswer(t *testing.T) {
	input := json.RawMessage(`{"type":"approval","id":"a","draft":"drf_1"}`)
	got := show.WithMeans(input, json.RawMessage(`{"answer":"already approved: it's connected","words":"Already approved"}`))
	var a struct {
		show.Answered
		Means string `json:"means"`
	}
	if err := json.Unmarshal([]byte(got), &a); err != nil || string(a.Answer) != `"already approved: it's connected"` || a.Words != "Already approved" || a.Means == "" {
		t.Fatalf("%s, %v", got, err)
	}
	msgs := []model.Message{
		{Role: model.Assistant, Blocks: []model.Block{{Kind: model.ToolUse, CallID: "c1", Tool: show.Name, Input: input}}},
		{Role: model.User, Blocks: []model.Block{{Kind: model.ToolResult, CallID: "c1", Result: got}}},
	}
	if !show.ApprovedIn(msgs)["drf_1"] {
		t.Fatal("the approval no longer reads as one")
	}
	for _, same := range []string{`{"answer":"approved","words":"Approved"}`, `not json`} {
		if got := show.WithMeans(input, json.RawMessage(same)); got != same {
			t.Errorf("%s came back as %s", same, got)
		}
	}
}
