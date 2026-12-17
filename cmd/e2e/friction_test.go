package main

import (
	"encoding/json"
	"strings"
	"testing"

	"github.com/kiff/agents/agent"
	"github.com/kiff/agents/session"
)

func frictionEvent(t *testing.T, kind session.EventKind, body any) session.Event {
	t.Helper()
	b, err := json.Marshal(body)
	if err != nil {
		t.Fatal(err)
	}
	return session.Event{Kind: kind, Body: b}
}

// A Setup run reports what the person faced and every machinery term that
// reached them (the owner's ruling, 17 Dec: the job done, "not a phd"),
// counts only in the log: the cards that waited on them by type, Coach's own
// questions, and ids, tool or argument names, status codes and machinery
// words shown to them, never one the person used first.
func TestSetupReportsWhatThePersonFacedAndTheTermsThatReachedThem(t *testing.T) {
	events := []session.Event{
		frictionEvent(t, session.OwnerMessage, agent.TextBody{Text: "Refund copies on my Stripe, and use the api if you must"}),
		frictionEvent(t, session.AgentMessage, agent.TextBody{Text: "Which Stripe account should refunds come from?"}),
		frictionEvent(t, session.Component, map[string]any{"type": "question", "id": "q1", "text": "Pick the account", "waits": "owner",
			"options": []map[string]string{{"label": "acct_1Nx8Qk2", "value": "acct_1Nx8Qk2"}}}),
		frictionEvent(t, session.Component, map[string]any{"type": "notice", "id": "rules-1", "tone": "info",
			"text":  "The gateway checks each create_refund call against your mandate.",
			"rules": []map[string]string{{"tool": "create_refund_04f0", "line": "Refunds over €5 ask you first", "over": "ask"}}}),
		frictionEvent(t, session.Component, map[string]any{"type": "confirm", "id": "agree-1", "text": "Agree to these rules?", "waits": "owner"}),
		frictionEvent(t, session.AgentMessage, agent.TextBody{Text: "KIFF answered 422 when I drafted it, so I'm trying again through the API."}),
		frictionEvent(t, session.Component, map[string]any{"type": "approval", "id": "approve-1", "grant": "grt_x7Yy7Xz", "draft": "drf_9a8b7c", "waits": "owner"}),
		frictionEvent(t, session.OwnerMessage, agent.TextBody{Text: "ok"}),
	}

	f := facedIn(events)
	if got := facedLine(f); got != "setup faced: the person answered 4 (approval 1, confirm 1, question 1, asked in Coach's words 1), and wrote 2 messages" {
		t.Errorf("faced: %s", got)
	}

	counts, terms := termsIn(events)
	want := map[string]int{"id": 1, "tool or argument name": 1, "status code": 1, "machinery word": 2}
	for k, n := range want {
		if counts[k] != n {
			t.Errorf("%s: %d, want %d (terms %q)", k, counts[k], n, terms)
		}
	}
	for _, theirs := range []string{"api", "API", "Stripe"} {
		for _, term := range terms {
			if term == theirs {
				t.Errorf("%q counted, though the person used it first", term)
			}
		}
	}
	for _, unshown := range []string{"create_refund_04f0", "grt_x7Yy7Xz", "drf_9a8b7c", "rules-1"} {
		for _, term := range terms {
			if term == unshown {
				t.Errorf("%q counted, though the app never shows it", term)
			}
		}
	}
	line := termsLine(counts)
	if line != "setup internal terms that reached the person: 5 (id 1, tool or argument name 1, status code 1, machinery word 2)" {
		t.Errorf("line: %s", line)
	}
	for _, term := range terms {
		if strings.Contains(line, term) {
			t.Errorf("the public line carries a term: %s", line)
		}
	}
}

// The person's own word is theirs only as a whole word ("capital" doesn't
// make "API" theirs), a term counts once in a run however often it's shown,
// and a link's "?" asks nothing.
func TestATermIsThePersonsOnlyAsAWholeWordAndCountsOncePerRun(t *testing.T) {
	events := []session.Event{
		frictionEvent(t, session.OwnerMessage, agent.TextBody{Text: "Track our capital, telescope orders and permitted refunds"}),
		frictionEvent(t, session.AgentMessage, agent.TextBody{Text: "I'll read the API for that."}),
		frictionEvent(t, session.AgentMessage, agent.TextBody{Text: "The API needs a scope and a permit. See https://example.com/help?topic=refunds"}),
		frictionEvent(t, session.AgentMessage, agent.TextBody{Text: "The api is connected."}),
	}
	counts, terms := termsIn(events)
	if counts["machinery word"] != 3 || len(terms) != 3 {
		t.Errorf("machinery words %d %q, want API, scope and permit once each", counts["machinery word"], terms)
	}
	if f := facedIn(events); f.inWords != 0 {
		t.Errorf("a link's ? counted as a question: %d", f.inWords)
	}
}
