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
// with KeepSends on, such a run keeps each call that reaches a person until it
// ends (keeps). Every other call goes as its Card allows: what the run does
// next may need it (the sheet its rows go in). At its end, when every call it made went through, it makes
// them, in order, as calls of its own. When one didn't (held, refused, failed
// or of unknown outcome, as its count has them), or the run was cut short, it
// asks KIFF to hold each one for the owner (run.WithHold, KIFF-Hold), who sees
// it beside the reason. What's kept is decided by what the call does, as KIFF
// lists it (tool.DoesOf, tool.ClassOf), never by a list of apps.

// KeptText is what the model reads for a kept call: it wasn't made, so it
// can't be said to have been. KIFF decides it when it's made, at the run's
// end, so nobody knows yet whether it goes or waits for its person.
const KeptText = keptOpens + "it's put to KIFF when the run ends. It goes then only if its Card lets it go by itself and every call of the run went through; otherwise it waits for the owner's approval. You can't see from here which it will be, so don't say that it goes by itself, and don't say it was sent, posted or done."

// keptOpens begins KeptText, and began it in every version before: a run can
// wait for its person for days, and goes on under a newer one (keptResult).
const keptOpens = "Kept, not sent yet: "

// ReadOnFirst is what a call that would be kept gets back, unmade, when an
// answer of this run came to the model cut and it hasn't read on: its person
// would say yes to something that rests on part of what was there (a mail that
// lists dates, from the first half of an inbox). It's said once a run, for any
// tool: whether the rest matters is the model's to judge.
const ReadOnFirst = "Read on first: an answer in this run was too long and came to you cut, and this call would reach somebody. It was not made. Read what was left out, then make it with everything in it. If what was left out can't change it, make it again as it is."

// The outcomes a kept call's Called events name: kept as the run goes, and,
// when the run stopped before its end (an error, or the owner stopped it),
// not sent. A kept call made at the end has its own outcome as any call does.
// Like every Called outcome, they're read by the runtime's models and a
// caller's code, never shown to a person as written.
const (
	OutcomeKept   = "kept until the run ends: sent then if its Card lets it and every call went through, held for the owner otherwise"
	OutcomeUnsent = "kept until the run ends, which it never reached: not sent"
)

// KeptSuffix ends the call ID of a kept call as made at the run's end: a
// call of its own, beside the kept one in the record, never the same ID twice.
const KeptSuffix = "_end"

// KeptAnswered follows the results of the kept calls a run waited for at its
// end, once the owner answered: the run had given its answer before them, so
// it goes on, and gives it again as things now stand.
const KeptAnswered = "[tafs] These calls were kept until you had finished, and the owner has now answered. Your last message was written before that. Do what's left of the job, if anything. Then write that message again to the same reader, whole, with every line your instructions ask it to end with, and with what really happened: only a call whose result says it went through was sent or done."

// keeps is whether a call is kept until the run ends: KeepSends is on, no
// person is behind the run (attended), it isn't a trial (which sends nothing),
// and the call goes through KIFF's gateway with a class that can't be undone
// (irreversible or delete, as KIFF lists it from its record: tool.ClassOf),
// or a class this runtime doesn't know, which fails closed. Of those, one
// goes as it comes when KIFF lists what it does (tool.DoesOf) and none of it
// reaches a person: a sheet made, a row added. One that takes something out
// goes too, unless a call of the run already missed: a run that went wrong
// doesn't then remove things on its own. Money among them, or a fact this
// runtime doesn't know, keeps the call, and so does a KIFF that lists none. KIFF's class
// stands over the tool's read-only hint, which KIFF's class doesn't follow:
// a send listed read-only is still kept. A tool the disclosure goes in
// (Agent.Disclose) is kept whatever its class or hint, so a review that calls
// a post undoable never lets it out early. With no class listed, a call that
// acts is kept, and one the hint says reads isn't. Money isn't kept: KIFF
// holds each money call for its owner already, and the run reads what came
// of it. Nor is a write KIFF reviewed as undoable: the run reads its result
// (a ticket's id) before it posts it. A call the runtime's own tool says only
// reads (tool.Reader) is never kept.
func (a Agent) keeps(ctx context.Context, t tool.Tool, name string, input json.RawMessage, missed bool) bool {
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
	case "read", "write", "money":
		return false
	case "":
		return acts(t, input)
	case "irreversible", "delete":
	default:
		return true
	}
	does := tool.DoesOf(t)
	if len(does) == 0 {
		return true
	}
	for _, f := range does {
		if !f.In(t.Spec().InputSchema, input) {
			continue
		}
		switch f.Fact {
		case tool.FactReads, tool.FactPlain:
		case tool.FactTakesOut:
			if missed {
				return true
			}
		default:
			return true
		}
	}
	return false
}

// takesOut is whether a call takes something out, as KIFF lists it: beside
// other calls in its turn, it goes after them, to be kept if one missed.
func takesOut(t tool.Tool, input json.RawMessage) bool {
	return slices.ContainsFunc(tool.DoesOf(t), func(f tool.Fact) bool { return f.Fact == tool.FactTakesOut && f.In(t.Spec().InputSchema, input) })
}

// missedOne is whether a call that acts didn't go through, as a count has it.
func (a Agent) missedOne(t tool.Tool, c model.Block, r ToolResultBody) bool {
	oc := outcome(r, "")
	if r.Trial != nil || !counts(t, c.Input, oc, a.RecordTotals) || TallyOf(oc) == "" {
		return false
	}
	one := tally{}
	one.add(c.Tool, oc)
	return missed(one)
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
// A held one pauses the run, as any held call does: when the owner answers,
// it goes on (Continue, KeptAnswered).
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
		sent, marks := a.asSent(byName, []model.Block{c}, msgs)
		rs, err := a.callTools(run.WithDone(cctx, done), rec, byName, sent, marks, nil, nil, nil, nil, emit)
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
	// Paused on its end: the turn is its last answer and the calls as made.
	reply := model.Message{Role: model.Assistant}
	if out.Text != "" {
		reply.Blocks = append(reply.Blocks, model.Block{Kind: model.Text, Text: out.Text})
	}
	reply.Blocks = append(reply.Blocks, made...)
	turn := run.Turn{Reply: reply, Before: before(append(msgs, reply), a.history), Preface: append([]model.Block(nil), a.Preface...), Tally: out.tally}
	a.waitsOn(&turn, results, &out)
	out.Stop, out.Turn = Paused, &turn
	return out, msgs, nil
}

// atEnd reports whether a run waited, at its end, for calls it had kept
// (makeKept).
func atEnd(held []ToolResultBody) bool {
	return slices.ContainsFunc(held, func(h ToolResultBody) bool { return strings.HasSuffix(h.CallID, KeptSuffix) })
}

// beforeEnd is a paused run's own turns (run.Turn.Before) without its last
// answer, when the paused turn is that answer again, with its kept calls.
func beforeEnd(turns []model.Message) []model.Message {
	if n := len(turns); n > 0 && turns[n-1].Role == model.Assistant {
		return turns[:n-1]
	}
	return turns
}

// textOf is what a message says.
func textOf(m model.Message) string {
	var said strings.Builder
	for _, b := range m.Blocks {
		if b.Kind == model.Text {
			said.WriteString(b.Text)
		}
	}
	return said.String()
}
