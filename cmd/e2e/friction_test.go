package main

import (
	"bytes"
	"encoding/json"
	"io"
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

// The run's public log gets the counts and never a term: a term can be an id
// from the run's account, and agents' CI log is public. The private
// transcript gets the terms.
func TestTheLogGetsCountsAndOnlyTheTranscriptGetsTheTerms(t *testing.T) {
	events := []session.Event{
		frictionEvent(t, session.OwnerMessage, agent.TextBody{Text: "Refund my customers"}),
		frictionEvent(t, session.AgentMessage, agent.TextBody{Text: "I'll use acct_1Nx8Qk2Z with create_refund_04f0."}),
	}
	var log, transcript bytes.Buffer
	reportFriction(&log, &transcript, events)
	for _, term := range []string{"acct_1Nx8Qk2Z", "create_refund_04f0"} {
		if strings.Contains(log.String(), term) {
			t.Errorf("the public log carries %q:\n%s", term, log.String())
		}
		if !strings.Contains(transcript.String(), term) {
			t.Errorf("the transcript lacks %q:\n%s", term, transcript.String())
		}
	}
	if !strings.Contains(log.String(), "setup internal terms that reached the person: 2 (id 1, tool or argument name 1") ||
		!strings.Contains(log.String(), "setup faced: the person answered 0") {
		t.Errorf("the log lacks the counts:\n%s", log.String())
	}
	// No transcript: nothing is written anywhere else.
	log.Reset()
	reportFriction(&log, nil, events)
	if strings.Contains(log.String(), "acct_") {
		t.Errorf("without a transcript, a term reached the log:\n%s", log.String())
	}
}

// Coach's own question counts in every language it speaks, whatever its
// question mark: a run in Japanese, Arabic or Armenian counted none before.
func TestAQuestionInCoachsWordsCountsInEveryScript(t *testing.T) {
	for _, text := range []string{"どのアカウントから返金しますか？", "من أي حساب تريد الاسترداد؟", "Ո՞ր հաշվից", "Which account should refunds come from?"} {
		f := facedIn([]session.Event{frictionEvent(t, session.AgentMessage, agent.TextBody{Text: text})})
		if f.inWords != 1 {
			t.Errorf("%q: %d questions in Coach's words, want 1", text, f.inWords)
		}
	}
}

// A rules notice's limits are data the app words itself, so a window like
// calendar_day never counts as a term that reached the person; the rule's own
// line and title do count (Eval 50102118218 counted calendar_day).
func TestANoticesLimitsAreNotWordsThePersonRead(t *testing.T) {
	notice := map[string]any{"type": "notice", "id": "rules-1", "text": "Refunds' rules", "rules": []map[string]any{{
		"tool": "create_refund_02sv", "over": "refuse", "title": "Refund a charge", "line": "Refunds over €5 wait for you",
		"currency": "EUR", "limits": []map[string]any{{"quantity": "sum(amount)", "window": "calendar_day", "limit": 5000, "per": "charge_id"}}}}}
	counts, terms := termsIn([]session.Event{frictionEvent(t, session.Component, notice)})
	if len(terms) != 0 {
		t.Errorf("a notice's limits counted as shown: %q (%v)", terms, counts)
	}
	notice["text"] = "Refunds' rules, per calendar_day"
	if _, terms := termsIn([]session.Event{frictionEvent(t, session.Component, notice)}); len(terms) != 1 {
		t.Errorf("the notice's own text with a machinery name: %q, want it counted", terms)
	}
}

// Each term the person was shown is placed, in the private transcript, by
// its card's id and key path, or as Coach's message: so a finding names the
// field to fix (Eval 50221599093 counted read_charge and create_refund, and
// its record couldn't say which field of which card held them).
func TestEachTermIsPlacedByItsCardAndKeyPath(t *testing.T) {
	card := map[string]any{"type": "approve", "id": "approve2", "text": "Refunds may: Read a charge",
		"terms": []any{"Read a charge (stripe_api_read)", "Refund a charge (create_refund)"}}
	events := []session.Event{
		frictionEvent(t, session.AgentMessage, agent.TextBody{Text: "Your grant_id is ready."}),
		frictionEvent(t, session.Component, card),
	}
	_, terms := termsIn(events)
	got := strings.Join(termsWhere(events, terms), "; ")
	for _, want := range []string{"create_refund in card approve2 at terms[1]", "grant_id in Coach's message"} {
		if !strings.Contains(got, want) {
			t.Errorf("placed: %s\nwant %q", got, want)
		}
	}
	var transcript strings.Builder
	reportFriction(io.Discard, &transcript, events)
	if !strings.Contains(transcript.String(), "where they were shown: ") || !strings.Contains(transcript.String(), "at terms[1]") {
		t.Errorf("the private transcript doesn't place them:\n%s", transcript.String())
	}
}

// A result card's tools are KIFF's names, which the app draws by their titles:
// never words the person read (Eval 50221599093 counted read_charge and
// create_refund from "Refunds is set up"). The result's own text still counts.
func TestAResultsToolsAreNotWordsThePersonRead(t *testing.T) {
	result := map[string]any{"type": "result", "id": "done", "taf": "Refunds", "text": "Refunds is set up",
		"tools": []any{"read_charge", "create_refund"}}
	if _, terms := termsIn([]session.Event{frictionEvent(t, session.Component, result)}); len(terms) != 0 {
		t.Errorf("a result's tools counted as shown: %q", terms)
	}
	result["text"] = "Refunds is set up with create_refund"
	if _, terms := termsIn([]session.Event{frictionEvent(t, session.Component, result)}); len(terms) != 1 {
		t.Errorf("the result's own text naming a tool: %q, want it counted", terms)
	}
}

// A component whose body isn't an object is placed without its id, never a
// panic: the report runs once, at the end, and a panic there loses it. A
// card's terms are placed in key order, the same in every run.
func TestATermIsPlacedWhateverTheCardsShape(t *testing.T) {
	events := []session.Event{
		frictionEvent(t, session.Component, []any{"read_charge"}),
		frictionEvent(t, session.Component, map[string]any{"id": "c", "b": "create_refund", "a": "create_refund"}),
	}
	_, terms := termsIn(events)
	got := strings.Join(termsWhere(events, terms), "; ")
	if !strings.Contains(got, "read_charge in card  at [0]") || !strings.Contains(got, "create_refund in card c at a") {
		t.Errorf("placed: %s", got)
	}
}

// A class KIFF gives a call is machinery: the person reads its row's words
// ("Looking up a charge asks you each time"), never "money lookup". It's the
// person's only when they wrote it first.
func TestAClassNameIsAMachineryWord(t *testing.T) {
	events := []session.Event{
		frictionEvent(t, session.OwnerMessage, agent.TextBody{Text: "Refund my customers"}),
		frictionEvent(t, session.AgentMessage, agent.TextBody{Text: "One change from what you agreed: looking up a charge now counts as a money lookup."}),
		frictionEvent(t, session.AgentMessage, agent.TextBody{Text: "Money lookups ask you each time."}),
	}
	counts, terms := termsIn(events)
	if counts["machinery word"] != 2 || len(terms) != 2 {
		t.Errorf("machinery words %d %q, want money lookup and money lookups", counts["machinery word"], terms)
	}
	theirs := []session.Event{
		frictionEvent(t, session.OwnerMessage, agent.TextBody{Text: "Is a money lookup counted?"}),
		frictionEvent(t, session.AgentMessage, agent.TextBody{Text: "A money lookup asks you each time."}),
	}
	if counts, _ := termsIn(theirs); counts["machinery word"] != 0 {
		t.Errorf("the person's own words counted: %v", counts)
	}
}
