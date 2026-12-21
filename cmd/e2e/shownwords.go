package main

import (
	"encoding/json"
	"errors"
	"fmt"
	"slices"
	"strings"
	"sync"

	"github.com/kiff/agents/agent"
	"github.com/kiff/agents/session"
)

// shownNotes are Setup's progress notes as the agent emitted them, in order.
// A note the wording rules dropped never reached the owner, so it is never
// graded as one of Setup's lines (the model's own stream still has it).
type shownNotes struct {
	mu    sync.Mutex
	notes []string
}

// emit is the runs' emit: it keeps each Update event's note.
func (s *shownNotes) emit(e agent.Event) {
	if e.Kind != agent.Update || strings.TrimSpace(e.Text) == "" {
		return
	}
	s.mu.Lock()
	s.notes = append(s.notes, e.Text)
	s.mu.Unlock()
}

func (s *shownNotes) all() []string {
	s.mu.Lock()
	defer s.mu.Unlock()
	return slices.Clone(s.notes)
}

// wordingLine is the public log's line for what the wording rules did to
// Setup's own words: messages held and sent back to be reworded, messages
// said as written all the same (past the limit, or in a closing turn: a
// miss), and progress notes dropped. Counts only, never a word.
func wordingLine(events []session.Event) string {
	held, said, dropped := 0, 0, 0
	for _, e := range events {
		if e.Kind != session.OwnRefused {
			continue
		}
		var b agent.OwnRefusedBody
		if json.Unmarshal(e.Body, &b) != nil {
			continue
		}
		switch {
		case b.Tool == agent.MessageTool && b.Said:
			said++
		case b.Tool == agent.MessageTool:
			held++
		case b.Tool == agent.UpdateNote:
			dropped++
		}
	}
	return fmt.Sprintf("setup wording: %d messages held and reworded, %d said as written (misses), %d notes dropped", held, said, dropped)
}

// emptyCards counts the cards Setup sent with no text, which show refused
// ("notice rules: text is required": Parse names the card by its type and id,
// so the refusal ends ": text is required"): a rules notice sent that way is refused, and so is
// the confirm that agrees to it unless Coach shows a full notice first
// (unshownConfirms). Coach recovering is no reason to hide it: the count is
// printed beside the wording line, so a definition that makes Coach send an
// empty notice shows in the Eval before it fails a setup (draft-the-card@40).
func emptyCards(events []session.Event) int {
	n := 0
	for _, e := range events {
		if e.Kind != session.OwnRefused {
			continue
		}
		var b agent.OwnRefusedBody
		if json.Unmarshal(e.Body, &b) == nil && b.Tool == "show" && strings.HasSuffix(b.Error, emptyCardError) {
			n++
		}
	}
	return n
}

// emptyCardError is how show's refusal of a card with no text ends.
const emptyCardError = ": text is required"

// emptyCardsFailure is the setup's failure when Coach sent a card with no text, even if it recovered: the
// regression draft-the-card@40 is there to remove, which the Eval must show gone. Nil for none.
func emptyCardsFailure(n int) error {
	if n == 0 {
		return nil
	}
	return fmt.Errorf("%d card(s) were sent with no text and refused by show: Coach must write a notice's text out", n)
}

// emptyCardsLine is the public log's line for emptyCards: a count, never a word.
func emptyCardsLine(events []session.Event) string {
	return fmt.Sprintf("setup cards sent with no text and refused: %d", emptyCards(events))
}

// unshownConfirms counts the confirms left unmade because the rules notice
// they agree to was never shown (agent.UnshownNotice): the notice was
// refused, so the owner saw neither, and the step fails for them. One that
// Coach made later, its notice shown first, isn't counted: the owner agreed
// to rules they read (Setup Eval 50259639093: a notice refused, fixed and
// shown in the same turn, stopped the run before its judges).
func unshownConfirms(events []session.Event) int {
	n := 0
	for i, e := range events {
		if unshownLeft(events, i, e) {
			n++
		}
	}
	return n
}

// madeGoodLine is the public log's count of confirms refused before their
// notice was shown, then made once it was: Coach's retry, counted and never
// a stop (unshownConfirms counts those never made good).
func madeGoodLine(events []session.Event) string {
	n := 0
	for i, e := range events {
		var b agent.OwnRefusedBody
		if e.Kind == session.OwnRefused && json.Unmarshal(e.Body, &b) == nil && agent.IsUnshownNotice(b.Error) && !unshownLeft(events, i, e) {
			n++
		}
	}
	return fmt.Sprintf("setup confirms refused before their notice was shown, then made: %d", n)
}

// unshownLeft says whether events[i] is a confirm refused as unshown that no
// later confirm agreeing to the same notice made good, that notice shown with
// its rules after the refusal and before it. A confirm's agrees is
// read from its kept input; one cut too short to read is matched by its id.
func unshownLeft(events []session.Event, i int, e session.Event) bool {
	if e.Kind != session.OwnRefused {
		return false
	}
	var b agent.OwnRefusedBody
	if json.Unmarshal(e.Body, &b) != nil || !agent.IsUnshownNotice(b.Error) {
		return false
	}
	var refused struct{ ID, Agrees string }
	_ = json.Unmarshal(b.Input, &refused)
	if refused.ID == "" {
		refused.ID = b.ID
	}
	// Its notice shown after the refusal, before the confirm made good: never a
	// confirm made with no show between, which the grader is there to catch.
	shown := map[string]bool{}
	for _, later := range events[i+1:] {
		// A refused show of the id since unshows it, as the agent's own guard reads it.
		if later.Kind == session.OwnRefused {
			var r agent.OwnRefusedBody
			if json.Unmarshal(later.Body, &r) == nil && r.Tool == "show" {
				if r.IDUnread {
					clear(shown)
				} else if r.ID != "" {
					shown[r.ID] = false
				}
			}
			continue
		}
		if later.Kind != session.Component {
			continue
		}
		var c struct {
			Type, ID, Agrees string
			Rules            []json.RawMessage
		}
		if json.Unmarshal(later.Body, &c) != nil {
			continue
		}
		if c.Type == "notice" {
			shown[c.ID] = c.Rules != nil
			continue
		}
		if c.Type != "confirm" || c.Agrees == "" || !shown[c.Agrees] {
			continue
		}
		if (refused.Agrees != "" && c.Agrees == refused.Agrees) || (refused.Agrees == "" && refused.ID != "" && c.ID == refused.ID) {
			return false
		}
	}
	return true
}

// unshownBecause is, for each confirm left unmade because its rules notice
// was never shown, and never made good later (unshownConfirms), show's refusal of the card before it in
// the session, as show said it, or "" when no card was refused before it.
// It may quote Coach's card, so it goes to the private transcript only, never
// the log: it says which of show's checks the notice failed (Eval
// 47339606323's two unshown confirms named none anywhere).
func unshownBecause(events []session.Event) []string {
	var out []string
	last := ""
	for i, e := range events {
		if e.Kind != session.OwnRefused {
			continue
		}
		var b agent.OwnRefusedBody
		if json.Unmarshal(e.Body, &b) != nil || b.Tool != "show" {
			continue
		}
		if agent.IsUnshownNotice(b.Error) {
			if unshownLeft(events, i, e) {
				out = append(out, last)
			}
			continue
		}
		last = b.Error
	}
	return out
}

// otherAppFirstSays is how tafs cloud's other_app_first answer says what
// comes next (kiff/tafs approval.ts), as the owner's app tells it to Coach:
// the Card was drafted on an app's approval while another app it covers still
// waited for its own.
const otherAppFirstSays = "The Card comes with the last app's approval"

// rulesAgainSays is how a later tafs cloud answer asks for the rules again
// (rules_missing, rules_required, rules_unagreed, pay_address_unwritten and
// the like, read lower-cased): draft-the-card@66 lets a notice and its
// confirm come after such an answer, so the count stops there.
var rulesAgainSays = []string{"show the rules", "show its confirm"}

// asksRulesAgain says whether an event is tafs cloud's answer asking for the
// rules again.
func asksRulesAgain(e session.Event) bool {
	if e.Kind != session.OwnerMessage && e.Kind != session.Answered {
		return false
	}
	body := strings.ToLower(string(e.Body))
	for _, s := range rulesAgainSays {
		if strings.Contains(body, s) {
			return true
		}
	}
	return false
}

// afterOtherAppFirst reads a setup from tafs cloud's first other_app_first
// answer on: whether one came, and how many rules notices and confirms Coach
// sent after it, shown or left unmade (agent.UnshownNotice). The owner agreed
// to the rules before that draft and the answer changes none, so none
// follows: the approvals go in the order it names, the last with the same
// draft (draft-the-card@66). An Eval's intros replay, 3 Dec, run 2: a confirm
// after that answer agreed to a notice never shown.
func afterOtherAppFirst(events []session.Event) (came bool, again int) {
	for _, e := range events {
		switch {
		case !came:
			came = (e.Kind == session.OwnerMessage || e.Kind == session.Answered) && strings.Contains(string(e.Body), otherAppFirstSays)
		case asksRulesAgain(e):
			return came, again
		case e.Kind == session.Component:
			var c struct {
				Type   string            `json:"type"`
				Agrees string            `json:"agrees"`
				Rules  []json.RawMessage `json:"rules"`
			}
			if json.Unmarshal(e.Body, &c) == nil && ((c.Type == "notice" && c.Rules != nil) || (c.Type == "confirm" && c.Agrees != "")) {
				again++
			}
		case e.Kind == session.OwnRefused:
			var b agent.OwnRefusedBody
			if json.Unmarshal(e.Body, &b) == nil && agent.IsUnshownNotice(b.Error) {
				again++
			}
		}
	}
	return came, again
}

// otherAppFirstLine is the public log's line for afterOtherAppFirst: counts, never a word.
func otherAppFirstLine(events []session.Event) string {
	came, again := afterOtherAppFirst(events)
	if !came {
		return "setup after other_app_first: it didn't come"
	}
	return fmt.Sprintf("setup after other_app_first: rules notices or confirms again: %d", again)
}

// otherAppFirstFailure is the setup's failure when Coach asked the owner to
// agree again after other_app_first, or sent a confirm with no notice. When
// the replay forced the answer (forced: intros-hold), its never coming fails
// too: the step would pass without testing anything. Else nil when it didn't
// come, or nothing followed.
func otherAppFirstFailure(events []session.Event, forced bool) error {
	came, again := afterOtherAppFirst(events)
	if forced && !came {
		return errors.New("the replay held the first approval, and tafs cloud's other_app_first answer never came: the step tested nothing (Coach drafted another way, or the answer's words changed)")
	}
	if came && again > 0 {
		return fmt.Errorf("after tafs cloud's other_app_first, Coach sent %d rules notice(s) or confirm(s) again: the owner had agreed, and the approvals go in the order it names (draft-the-card@66)", again)
	}
	return nil
}
