package agent

import (
	"context"
	"encoding/json"
	"errors"
	"slices"
	"strings"

	"github.com/kiff/agents/model"
	"github.com/kiff/agents/run"
	"github.com/kiff/agents/session"
	"github.com/kiff/agents/tool"
)

// A run with no person behind it (a door's, a schedule's) can post before it
// knows how its other calls went: a door bot told the writer "done" while the
// refund it spoke of was refused, and the owner saw it only afterwards. So,
// with KeepSends on, such a run keeps each call that can't be undone until it
// ends (keeps). At its end, when every call it made went through, it makes
// them, in order, as calls of its own. When one didn't (held, refused, failed
// or of unknown outcome, as its count has them), or the run was cut short, it
// asks KIFF to hold each one for the owner (run.WithHold, KIFF-Hold), who sees
// it beside the reason. What's kept is decided by what the call does, as KIFF
// classes it (tool.ClassOf), never by a list of apps.

// KeptText is what the model reads for a kept call: it wasn't made, so it
// can't be said to have been.
const KeptText = "Kept, not sent yet: it goes when the run ends, and only if every call of the run went through; if one didn't, it waits for the owner's approval instead. Don't say it was sent, posted or done."

// The outcomes a kept call's Called events name: kept as the run goes, and,
// when the run stopped before its end (an error, or the owner stopped it),
// not sent. A kept call made at the end has its own outcome as any call does.
// Like every Called outcome, they're read by the runtime's models and a
// caller's code, never shown to a person as written.
const (
	OutcomeKept   = "kept until the run ends: sent then if every call went through, held for the owner otherwise"
	OutcomeUnsent = "kept until the run ends, which it never reached: not sent"
)

// KeptSuffix ends the call ID of a kept call as made at the run's end: a
// call of its own, beside the kept one in the record, never the same ID twice.
const KeptSuffix = "_end"

// keeps is whether a call is kept until the run ends: KeepSends is on, no
// person is behind the run (attended), it isn't a trial (which sends nothing),
// and the call goes through KIFF's gateway with a class that can't be undone
// (irreversible or delete, as KIFF lists it from its record: tool.ClassOf),
// or a class this runtime doesn't know, which fails closed. KIFF's class
// stands over the tool's read-only hint, which KIFF's class doesn't follow:
// a send listed read-only is still kept. A tool the disclosure goes in
// (Agent.Disclose) is kept whatever its class or hint, so a review that calls
// a post undoable never lets it out early. With no class listed, a call that
// acts is kept, and one the hint says reads isn't. Money isn't kept: KIFF
// holds each money call for its owner already, and the run reads what came
// of it. Nor is a write KIFF reviewed as undoable: the run reads its result
// (a ticket's id) before it posts it. A call the runtime's own tool says only
// reads (tool.Reader) is never kept.
func (a Agent) keeps(ctx context.Context, t tool.Tool, name string, input json.RawMessage) bool {
	if !a.KeepSends || attended(ctx) || t == nil || !t.Gateway() || t.Access() == tool.Own {
		return false
	}
	if _, trial := run.TrialFrom(ctx); trial {
		return false
	}
	if r, ok := t.(tool.Reader); ok && r.Reads(input) {
		return false
	}
	if a.Disclose.fields(name, vendorOf(t)) != nil {
		return true
	}
	switch tool.ClassOf(t) {
	case "irreversible", "delete":
		return true
	case "read", "write", "money":
		return false
	case "":
		return acts(t, input)
	}
	return true
}

// missed is whether a count has a call that didn't go through: held,
// refused, failed, or of unknown outcome.
func missed(t tally) bool {
	for _, n := range t {
		if n.Held > 0 || n.Refused > 0 || n.Failed > 0 || n.Unknown > 0 {
			return true
		}
	}
	return false
}

// settle ends a run that kept calls (keeps): the run stopped as out says,
// with err, and msgs end with its last turn. A paused run keeps them
// (run.Turn.Kept) for when it goes on. One that stopped on an error, or that
// its owner stopped, sends none, and its record says so. Any other run makes
// them (makeKept).
func (a Agent) settle(ctx context.Context, rec *session.Recording, msgs []model.Message, out Outcome, emit func(Event), err error) (Outcome, []model.Message, error) {
	if len(out.kept) == 0 || (err == nil && out.Stop == Paused) {
		return out, msgs, err
	}
	kept := out.kept
	out.kept = nil
	if err != nil || out.Stop == Cancelled {
		errs := []error{err}
		for _, c := range kept {
			errs = append(errs, recordCalled(rec, a.tool(c.Tool), c.Tool, c.Input, OutcomeUnsent, ""))
			out.Withheld = append(out.Withheld, run.Done{CallID: c.CallID, Tool: c.Tool, Input: c.Input})
		}
		return out, msgs, errors.Join(errs...)
	}
	return a.makeKept(ctx, rec, msgs, out, kept, emit)
}

// makeKept makes a run's kept calls at its end, in order, each as a call of
// its own: as they are, while the run answered and every call it made went
// through; held for the owner otherwise (run.WithHold), and so is every one
// after a call that waits, so none goes before the owner's answer. Placing a
// hold is no call a cap refuses: a run cut short by one still places them.
// A held one pauses the run (Settling): when the owner answers, it records
// what came of them and ends.
func (a Agent) makeKept(ctx context.Context, rec *session.Recording, msgs []model.Message, out Outcome, kept []model.Block, emit func(Event)) (Outcome, []model.Message, error) {
	byName := make(map[string]tool.Tool, len(a.Tools))
	for _, t := range a.Tools {
		byName[t.Spec().Name] = t
	}
	var made []model.Block
	var results []ToolResultBody
	waiting := false
	out.tally = out.tally.with(nil)
	for _, c := range kept {
		c.CallID += KeptSuffix
		cctx := ctx
		if out.Stop != Answered || waiting || missed(out.tally) {
			cctx = run.WithHold(ctx)
		}
		done := append(slices.Clip(run.DoneFrom(ctx)), out.Done...)
		rs, err := a.callTools(run.WithDone(cctx, done), rec, byName, []model.Block{c}, msgs, nil, emit)
		if err != nil {
			if acts(byName[c.Tool], c.Input) {
				out.Sent++ // its result never came back: it may have gone out
			}
			return out, msgs, err
		}
		r := rs[0]
		made, results = append(made, c), append(results, r)
		if counts(byName[r.Tool], c.Input, outcome(r, ""), a.RecordTotals) && TallyOf(outcome(r, "")) != "" && !r.Waits() {
			out.tally.add(r.Tool, outcome(r, ""))
		}
		if wentThrough(r) {
			out.Done = append(out.Done, doneOf(r, c.Input))
		}
		if maySend(r) {
			out.Sent++
		}
		if r.State == tool.StateRefused {
			out.Refused++
		}
		if !r.Waits() && !wentThrough(r) && !maySend(r) {
			out.Withheld = append(out.Withheld, run.Done{CallID: r.CallID, Tool: r.Tool, Input: c.Input})
		}
		waiting = waiting || r.Waits()
	}
	if !waiting {
		return out, msgs, nil
	}
	// Paused on its end: the turn is its last answer and the calls as made,
	// which no model turn reads again (Continue, Settling).
	reply := model.Message{Role: model.Assistant}
	if out.Text != "" {
		reply.Blocks = append(reply.Blocks, model.Block{Kind: model.Text, Text: out.Text})
	}
	reply.Blocks = append(reply.Blocks, made...)
	turn := run.Turn{Reply: reply, Before: before(append(msgs, reply), a.history), Preface: append([]model.Block(nil), a.Preface...), Tally: out.tally, Settling: true}
	a.waitsOn(&turn, results, &out)
	out.Stop, out.Turn = Paused, &turn
	return out, msgs, nil
}

// settled ends a run continued from its end (run.Turn.Settling): the held
// calls' outcomes are recorded and counted (Continue), and it answers with
// what it answered before it paused, with no model turn more. msgs are the
// conversation up to the run's turns before its end (run.Turn.Before).
func settled(r run.Run, msgs []model.Message, out Outcome) (Outcome, []model.Message) {
	var said []string
	for _, b := range r.Paused.Reply.Blocks {
		if b.Kind == model.Text {
			said = append(said, b.Text)
		}
	}
	out.Stop, out.Text = Answered, strings.Join(said, "")
	if out.Text != "" && (len(msgs) == 0 || msgs[len(msgs)-1].Role != model.Assistant) {
		msgs = append(msgs, model.Message{Role: model.Assistant, Blocks: []model.Block{{Kind: model.Text, Text: out.Text}}})
	}
	return out, msgs
}
