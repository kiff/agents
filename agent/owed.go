package agent

import (
	"context"
	"encoding/json"
	"errors"
	"slices"

	"github.com/kiff/agents/logsafe"
	"github.com/kiff/agents/model"
	"github.com/kiff/agents/run"
	"github.com/kiff/agents/tool"
	"github.com/kiff/agents/tool/drafts"
	"github.com/kiff/agents/tool/show"
)

// ErrNothingSaid ends a run that a person waits for, when it stopped on its
// tool results having done nothing and told them nothing, though it was asked
// once more (CloseNudge). A run is answered when it told its person something
// or acted, and at no other time.
var ErrNothingSaid = logsafe.Register(errors.New("agent: the run ended with nothing done and nothing said to the person who waits for it"), "agent.nothing_said")

// owed reports whether a person waits to hear from the run, and nothing it
// has said or shown since its last calls can be its answer. A person waits
// when they asked for the run, or answered what it was paused on: a
// schedule's run whose send its owner approved is waited for from then on.
func (o Outcome) owed(ctx context.Context) bool {
	return o.ran && !o.told && (o.answered || attended(ctx))
}

// silent reports whether the run stopped as answered while it owed its person
// a word, with nothing done either. One that acted, or whose person said no
// to its call, has an end of its own on the run's record.
func (o Outcome) silent(ctx context.Context) bool {
	return o.Stop == Answered && o.Text == "" && len(o.Done) == 0 && o.Declined == 0 && o.owed(ctx)
}

// tells notes what a turn that made calls told the person: its words and what
// it showed can be the run's answer, unless an app was called in the same
// turn, since words written before an app's answer can't say what came of it.
func (o *Outcome) tells(byName map[string]tool.Tool, results []ToolResultBody) {
	o.ran = true
	said := o.Text != ""
	for _, r := range results {
		if t := byName[r.Tool]; t != nil && t.Gateway() {
			o.told = false
			return
		}
		said = said || !r.IsError && (len(r.Component) > 0 || len(r.TafResult) > 0)
	}
	o.told = o.told || said
}

// personAnswered reports whether a person answered any of what r was paused
// on: a held call they approved or refused (one that went through after its
// hold was approved, whatever the run's record has), or a card. An event of
// an app, or a hold that ran out, is nobody's answer.
func personAnswered(r run.Run, held []ToolResultBody) bool {
	return slices.ContainsFunc(held, func(h ToolResultBody) bool {
		q, ok := requirement(r, h.CallID)
		switch {
		case !ok || q.Event():
			return false
		case q.Card():
			return !q.Answered.IsZero()
		}
		return q.Answer == "approved" || q.Answer == "refused" || wentThrough(h)
	})
}

// answeredQuestions reports whether the run carries on from its person's answer to a questions card it showed: in their own
// words or by a choice, or by a message that comes back as the card's answer (show.Answered.Wrote). A message that reaches
// the run as a new turn of its own, as it does in a chat that waits on cards alone, isn't one, and sets nothing here. An
// approval's answer isn't one either: a hand-over follows its yes.
func answeredQuestions(r run.Run, held []ToolResultBody) bool {
	return slices.ContainsFunc(held, func(h ToolResultBody) bool {
		q, ok := requirement(r, h.CallID)
		if !ok || !q.Card() || q.Answered.IsZero() {
			return false
		}
		for _, b := range r.Paused.Reply.Blocks {
			if b.Kind == model.ToolUse && b.CallID == h.CallID && b.Tool == show.Name {
				var c struct {
					Type string `json:"type"`
				}
				return json.Unmarshal(b.Input, &c) == nil && c.Type == "questions"
			}
		}
		return false
	})
}

// madeIn reports whether msgs show or draft anything that went: a card, or a draft of a taf's rules, whose call came back
// without an error. A refused draft leaves nothing behind, so the person meets the same stop as with no call at all.
func madeIn(msgs []model.Message) bool {
	calls := map[string]bool{} // a card's or a draft's calls, by id
	for _, m := range msgs {
		for _, b := range m.Blocks {
			switch {
			case b.Kind == model.ToolUse && (b.Tool == show.Name || b.Tool == drafts.Name):
				calls[b.CallID] = true
			case b.Kind == model.ToolResult && calls[b.CallID] && !b.IsError:
				return true
			}
		}
	}
	return false
}
