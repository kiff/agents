package agent_test

import (
	"encoding/json"
	"strings"
	"testing"

	"github.com/kiff/agents/agent"
	"github.com/kiff/agents/session"
)

const (
	newTafResult  = `{"type":"result","id":"r1","text":"Your taf is ready.","tools":[],"taf":{"agent":"meeting-notes","name":"Meeting action items","draft":"drf_1","kickoff":"List the action items in the notes I paste.","instructions":"Name each owner; when it isn't clear, say so.","unscheduled":true}}`
	approvalDrf1  = `{"type":"approval","id":"a1","draft":"drf_1"}`
	approvalOther = `{"type":"approval","id":"a2","draft":"drf_2"}`
)

// approvalAnswered records the owner's answer to the card id in r, as the runner
// does when a run goes on with it.
func approvalAnswered(t *testing.T, r *session.Recording, id, answer string) {
	t.Helper()
	raw, _ := json.Marshal(answer)
	if err := r.Record(session.Answered, agent.AnsweredBody{ID: id, Type: "approval", Answer: raw}); err != nil {
		t.Fatal(err)
	}
}

func shownCard(t *testing.T, r *session.Recording, card string) {
	t.Helper()
	if err := r.Record(session.Component, json.RawMessage(card)); err != nil {
		t.Fatal(err)
	}
}

// Invariant: a new taf's result is shown only after the owner approved its draft in this conversation; before, it's refused unmade,
// with Coach told to show the approval first, and the app shows nothing failed.
// Category: authority
// Attack: customer zero, 2 Dec 08:28Z: Coach went from the draft straight to the result, the app drew "wasn't set up" before the
// approval card the owner then answered
func TestANewTafsResultWaitsForItsApproval(t *testing.T) {
	// No approval at all: not made.
	store, r := start(t, session.KindChat)
	shown, answers, _, refused := shownAndMade(t, store, r, calls(newTafResult))
	if strings.Join(refused, ",") != "not_made" || len(shown) != 0 || !strings.Contains(strings.Join(answers, "\n"), agent.UnapprovedResult) {
		t.Fatalf("no approval: shown %v, refused %v, answers %v", shown, refused, answers)
	}
	// An approval card for the draft, not answered yet, or declined, or another draft's approved: still not made.
	for name, setup := range map[string]func(*session.Recording){
		"unanswered":  func(r *session.Recording) { shownCard(t, r, approvalDrf1) },
		"declined":    func(r *session.Recording) { shownCard(t, r, approvalDrf1); approvalAnswered(t, r, "a1", "declined") },
		"other draft": func(r *session.Recording) { shownCard(t, r, approvalOther); approvalAnswered(t, r, "a2", "approved") },
		"failed": func(r *session.Recording) {
			shownCard(t, r, approvalDrf1)
			approvalAnswered(t, r, "a1", "failed: KIFF refused")
		},
	} {
		store, r := start(t, session.KindChat)
		setup(r)
		shown, _, _, refused := shownAndMade(t, store, r, calls(newTafResult))
		if strings.Join(refused, ",") != "not_made" || strings.Contains(strings.Join(shown, ","), "result:") {
			t.Fatalf("%s: shown %v, refused %v", name, shown, refused)
		}
	}
	// Approved, or already approved: the result is shown.
	for _, answer := range []string{"approved", "already approved: the draft was signed before"} {
		store, r := start(t, session.KindChat)
		shownCard(t, r, approvalDrf1)
		approvalAnswered(t, r, "a1", answer)
		shown, _, _, refused := shownAndMade(t, store, r, calls(newTafResult))
		if len(refused) != 0 || !strings.Contains(strings.Join(shown, ","), "result:r1") {
			t.Fatalf("%s: shown %v, refused %v", answer, shown, refused)
		}
	}
}
