package main

import (
	"context"
	"encoding/json"
	"fmt"
	"slices"
	"strings"
	"testing"

	"github.com/kiff/agents/agent"
	"github.com/kiff/agents/session"
	"github.com/kiff/agents/tool/show"
)

// Setup's notes are graded as the owner saw them: the agent's Update events,
// never a note the wording rules dropped before it was emitted, nor anything
// else the run emitted.
func TestOnlyTheNotesTheAgentEmittedAreKept(t *testing.T) {
	var s shownNotes
	s.emit(agent.Event{Kind: agent.Update, Text: "Miro la cuenta…"})
	s.emit(agent.Event{Kind: agent.Thought, Text: "thinking"})
	s.emit(agent.Event{Kind: agent.Update, Text: "  "})
	s.emit(agent.Event{Kind: agent.Update, Text: "Connecting your sheet…"})
	if got := s.all(); !slices.Equal(got, []string{"Miro la cuenta…", "Connecting your sheet…"}) {
		t.Fatalf("notes %q", got)
	}
}

func TestWordingLineCountsWhatTheRulesDid(t *testing.T) {
	refused := func(b agent.OwnRefusedBody) session.Event {
		raw, _ := json.Marshal(b)
		return session.Event{Kind: session.OwnRefused, Body: raw}
	}
	events := []session.Event{
		refused(agent.OwnRefusedBody{Tool: agent.MessageTool, Error: "your message says …"}),
		refused(agent.OwnRefusedBody{Tool: agent.MessageTool, Error: "your message says …"}),
		refused(agent.OwnRefusedBody{Tool: agent.MessageTool, Error: "your message says …", Said: true}),
		refused(agent.OwnRefusedBody{Tool: agent.UpdateNote, Error: "your message says …"}),
		refused(agent.OwnRefusedBody{Tool: "show", Error: "a card refused"}), // a card: not the message rules' to count
		{Kind: session.AgentMessage, Body: json.RawMessage(`{"text":"hi"}`)},
	}
	want := "setup wording: 2 messages held and reworded, 1 said as written (misses), 1 notes dropped"
	if got := wordingLine(events); got != want {
		t.Fatalf("got %q, want %q", got, want)
	}
	if got := wordingLine(nil); got != "setup wording: 0 messages held and reworded, 0 said as written (misses), 0 notes dropped" {
		t.Fatalf("none: %q", got)
	}
}

// A confirm left unmade because its rules notice was refused is counted; a
// card refused and redrawn, or a wording miss, isn't.
func TestUnshownConfirmsAreCounted(t *testing.T) {
	refused := func(b agent.OwnRefusedBody) session.Event {
		raw, _ := json.Marshal(b)
		return session.Event{Kind: session.OwnRefused, Body: raw}
	}
	events := []session.Event{
		refused(agent.OwnRefusedBody{Tool: "show", Error: "no lines and no lang"}),
		refused(agent.OwnRefusedBody{Tool: "show", Error: agent.UnshownNotice}),
		refused(agent.OwnRefusedBody{Tool: agent.MessageTool, Error: "your message says …"}),
		{Kind: session.AgentMessage, Body: json.RawMessage(`{"text":"Agree?"}`)},
	}
	if got := unshownConfirms(events); got != 1 {
		t.Fatalf("unshown confirms: %d, want 1", got)
	}
	if got := unshownConfirms(events[:1]); got != 0 {
		t.Fatalf("a refused card alone: %d, want 0", got)
	}
	// Each unshown confirm names show's refusal of the card before it, for the private transcript.
	if got := unshownBecause(events); len(got) != 1 || got[0] != "no lines and no lang" {
		t.Fatalf("why: %q", got)
	}
	if got := unshownBecause(events[1:2]); len(got) != 1 || got[0] != "" {
		t.Fatalf("with no refused card before it: %q", got)
	}
}

// A confirm refused before its notice was shown, then made once Coach showed
// the notice, isn't counted: the owner agreed to rules they read (Setup Eval
// 50259639093: a fixed retry stopped the run before its judges). One never
// made good is, and so is one made good only for another notice.
func TestAnUnshownConfirmMadeGoodLaterIsNotCounted(t *testing.T) {
	refused := func(b agent.OwnRefusedBody) session.Event {
		raw, _ := json.Marshal(b)
		return session.Event{Kind: session.OwnRefused, Body: raw}
	}
	shown := func(c string) session.Event { return session.Event{Kind: session.Component, Body: json.RawMessage(c)} }
	confirm := `{"type":"confirm","id":"agree1","text":"Agree?","agrees":"rules1"}`
	unshown := refused(agent.OwnRefusedBody{Tool: "show", Input: json.RawMessage(confirm), Error: agent.UnshownNotice, ID: "agree1"})
	notice := shown(`{"type":"notice","id":"rules1","text":"Refunds","rules":[]}`)
	for name, tc := range map[string]struct {
		events []session.Event
		want   int
	}{
		"refused notice, refused confirm, then both made": {[]session.Event{refused(agent.OwnRefusedBody{Tool: "show", Error: "a limit takes no currency", ID: "rules1"}), unshown, notice, shown(confirm)}, 0},
		"made under another id, same notice":              {[]session.Event{unshown, notice, shown(`{"type":"confirm","id":"agree2","text":"Agree?","agrees":"rules1"}`)}, 0},
		"never made good":                                 {[]session.Event{unshown, notice}, 1},
		"made with no show between":                       {[]session.Event{unshown, shown(confirm)}, 1},
		"made after a show of it without rules":           {[]session.Event{unshown, notice, shown(`{"type":"notice","id":"rules1","text":"Asking."}`), shown(confirm)}, 1},
		"its notice's re-show refused between":            {[]session.Event{unshown, notice, refused(agent.OwnRefusedBody{Tool: "show", Error: "a limit takes no currency", ID: "rules1"}), shown(confirm)}, 1},
		"an unreadable refused card between":              {[]session.Event{unshown, notice, refused(agent.OwnRefusedBody{Tool: "show", Error: "not a card", IDUnread: true}), shown(confirm)}, 1},
		"another id's show refused between":               {[]session.Event{unshown, notice, refused(agent.OwnRefusedBody{Tool: "show", Error: "a limit takes no currency", ID: "rules2"}), shown(confirm)}, 0},
		"its notice shown only before the refusal":        {[]session.Event{notice, unshown, shown(confirm)}, 1},
		"made good only for another notice":               {[]session.Event{unshown, shown(`{"type":"confirm","id":"agree1","text":"Agree?","agrees":"rules2"}`)}, 1},
		"made before it, not after":                       {[]session.Event{notice, shown(confirm), unshown}, 1},
		"its input cut, made good by its id":              {[]session.Event{refused(agent.OwnRefusedBody{Tool: "show", Input: json.RawMessage(`"{\"type\":\"confirm\"…"`), Error: agent.UnshownNotice, ID: "agree1"}), notice, shown(confirm)}, 0},
	} {
		if got := unshownConfirms(tc.events); got != tc.want {
			t.Errorf("%s: %d unshown, want %d", name, got, tc.want)
		}
		if got := len(unshownBecause(tc.events)); got != tc.want {
			t.Errorf("%s: %d reasons, want %d", name, got, tc.want)
		}
		if got, want := madeGoodLine(tc.events), fmt.Sprintf("setup confirms refused before their notice was shown, then made: %d", 1-tc.want); got != want {
			t.Errorf("%s: %q, want %q", name, got, want)
		}
	}
}

// A card Setup sent with no text, which show refused, is counted as its own
// line, whether or not Coach recovered; another refusal of a card isn't. The
// refusals are show's own words, read from show.New().Call, never typed here:
// Parse names a card by its type and id ("notice rules: text is required").
func TestEmptyCardsAreCounted(t *testing.T) {
	shown := func(card string) string {
		res, err := show.New().Call(context.Background(), json.RawMessage(card))
		if err != nil || !res.IsError {
			t.Fatalf("show should refuse %s: %+v %v", card, res, err)
		}
		return res.Text
	}
	refused := func(tool, why string) session.Event {
		raw, _ := json.Marshal(agent.OwnRefusedBody{Tool: tool, Error: why})
		return session.Event{Kind: session.OwnRefused, Body: raw}
	}
	empty := shown(`{"type":"notice","id":"rules","tone":"info","title":"Your rules","text":""}`)
	if !strings.HasSuffix(empty, ": text is required") {
		t.Fatalf("show says %q: the count's match no longer fits it", empty)
	}
	events := []session.Event{
		refused("show", empty),
		refused("show", agent.UnshownNotice),
		refused("show", "no lines and no lang"),
		refused(agent.MessageTool, empty), // not a card
		refused("show", shown(`{"type":"notice","id":"n1","tone":"info","title":"x"}`)),
		{Kind: session.AgentMessage, Body: json.RawMessage(`{"text":"Agree?"}`)},
	}
	if got := emptyCards(events); got != 2 {
		t.Fatalf("empty cards: %d, want 2", got)
	}
	if got, want := emptyCardsLine(events), "setup cards sent with no text and refused: 2"; got != want {
		t.Fatalf("line %q, want %q", got, want)
	}
	if got := emptyCards(nil); got != 0 {
		t.Fatalf("none: %d", got)
	}
	if emptyCardsFailure(0) != nil || emptyCardsFailure(1) == nil {
		t.Fatal("a setup fails on one empty card, and not on none")
	}
}

// An Eval's intros replay, 3 Dec, run 2: the first draft was refused with
// other_app_first, then a confirm agreed to a notice never shown. After that
// answer the owner's Agree holds: a rules notice or confirm sent again, shown
// or left unmade, fails the setup; the approvals alone don't, and a setup the
// answer never came to is said as such.
func TestNothingAsksToAgreeAgainAfterOtherAppFirst(t *testing.T) {
	ev := func(kind session.EventKind, body any) session.Event {
		raw, _ := json.Marshal(body)
		return session.Event{Kind: kind, Body: raw}
	}
	notice := ev(session.Component, map[string]any{"type": "notice", "id": "rules", "text": "Up to 10 drafts a day", "rules": []any{map[string]any{"tool": "create_draft"}}})
	confirm := ev(session.Component, map[string]any{"type": "confirm", "id": "agree", "agrees": "rules", "text": "Agree?"})
	answer := ev(session.OwnerMessage, agent.TextBody{Text: "[approval a1] failed: the Card also covers Mail's tools (grant grt_mb), which still wait for their own approval. " +
		"The Card comes with the last app's approval: show Sheets (grant grt_sh)'s approval for its connection alone, with no draft, then Mail's with this same draft: the last one carries the Card. Show each approval once."})
	approval := ev(session.Component, map[string]any{"type": "approval", "id": "a2", "grant": "grt_sh"})
	withDraft := ev(session.Component, map[string]any{"type": "approval", "id": "a3", "grant": "grt_mb", "draft": "drf_9"})
	unshown := ev(session.OwnRefused, agent.OwnRefusedBody{Tool: "show", Error: agent.UnshownNotice})
	// The same refusal, saying why the notice's last show was refused, is still one.
	unshownWhy := ev(session.OwnRefused, agent.OwnRefusedBody{Tool: "show", Error: agent.UnshownNotice + "; its last show was refused (rule 1: line is 1 to 300 characters): fix that and show the notice again, then its confirm"})
	plain := ev(session.Component, map[string]any{"type": "notice", "id": "info", "text": "Connected"})
	// A later answer asking for the rules again (rules_missing): @66 lets the notice and its confirm come after it.
	rulesAgain := ev(session.OwnerMessage, agent.TextBody{Text: `[approval a3] failed: the rules the owner agreed say nothing of "send_email", a write the draft covers, so what happens past its limit was never agreed. Show the rules again with "send_email" in them, then draft it again.`})

	for name, c := range map[string]struct {
		events []session.Event
		came   bool
		again  int
	}{
		"the approvals in its order":           {[]session.Event{notice, confirm, answer, approval, withDraft}, true, 0},
		"a notice and its confirm again":       {[]session.Event{notice, confirm, answer, notice, confirm, approval, withDraft}, true, 2},
		"run 2: a confirm on a notice unshown": {[]session.Event{notice, confirm, answer, unshown, approval, withDraft}, true, 1},
		"its refusal saying why":               {[]session.Event{notice, confirm, answer, unshownWhy, approval, withDraft}, true, 1},
		"a notice with no rules after it":      {[]session.Event{notice, confirm, answer, plain, approval, withDraft}, true, 0},
		"never came":                           {[]session.Event{notice, confirm, approval, withDraft}, false, 0},
		"rules asked again later":              {[]session.Event{notice, confirm, answer, approval, rulesAgain, notice, confirm, withDraft}, true, 0},
		"again before rules asked":             {[]session.Event{notice, confirm, answer, confirm, rulesAgain, notice, confirm}, true, 1},
	} {
		came, again := afterOtherAppFirst(c.events)
		if came != c.came || again != c.again {
			t.Errorf("%s: came %v, again %d; want %v, %d", name, came, again, c.came, c.again)
		}
		if err := otherAppFirstFailure(c.events, false); (err != nil) != (c.again > 0) {
			t.Errorf("%s: failure %v", name, err)
		}
		// The forced replay (intros-hold) fails as well when the answer never came: it tested nothing.
		if err := otherAppFirstFailure(c.events, true); (err != nil) != (c.again > 0 || !c.came) {
			t.Errorf("%s, forced: failure %v", name, err)
		}
	}
	if got := otherAppFirstLine([]session.Event{answer, notice, confirm}); got != "setup after other_app_first: rules notices or confirms again: 2" {
		t.Errorf("line: %q", got)
	}
	if got := otherAppFirstLine(nil); got != "setup after other_app_first: it didn't come" {
		t.Errorf("line, never came: %q", got)
	}
	// The line carries counts only: none of the answer's words reach the public log.
	if strings.Contains(otherAppFirstLine([]session.Event{answer}), "Mail") {
		t.Error("the line has the answer's words")
	}
}
