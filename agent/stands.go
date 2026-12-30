package agent

import (
	"context"
	"slices"

	"github.com/kiff/agents/model"
	"github.com/kiff/agents/run"
	"github.com/kiff/agents/session"
)

// A card stands (run.Requirement.Standing) when its person wrote while it waited only on their cards, and the run went on
// for their message: its call was answered as still waiting (runner.StandsOpen), and the card keeps its id, its call and
// its wait. Its real answer comes later as an entry of its own, after the results of the turn the run paused in last
// (stoodAnswered), never as a second result of a call that has one. A run whose turn ends while one of its cards stands
// pauses again on it (standStill): it waits for that card as it did.

// StoodAnswered opens the entry that carries a standing card's answer: the card was shown before, its call answered as
// waiting, and its person answered it since.
const StoodAnswered = "[tafs] Your owner answered a card you showed earlier, while you went on for a message of theirs. The card was a call of "

// stoodAnswered is the entry of a card that stood, answered since: what its answer means, as its call's result would have
// said it.
func stoodAnswered(q run.Requirement, h ToolResultBody) model.Block {
	return model.Block{Kind: model.Text, Text: StoodAnswered + q.Tool + " (" + q.CallID + "). What it came to: " + h.Result.Text}
}

// standing are r's cards that still stand as of the agent's clock: the run waits for each of them as before.
func (a Agent) standing(r run.Run) []run.Requirement {
	now := a.clock()
	var out []run.Requirement
	for _, q := range r.Requirements {
		if q.Stands(now) {
			out = append(out, q)
		}
	}
	return out
}

// standStill has a run that went on while some of its cards stood wait for them again: a turn that ended with an answer
// pauses in that turn, on those cards, and a turn that paused on more waits for those as well. Any other end (a cap, a
// cancel, a refusal, an error) ends the run as it would have, and the cards with it.
func (a Agent) standStill(ctx context.Context, rec *session.Recording, r run.Run, msgs []model.Message, out Outcome, err error) (Outcome, []model.Message, error) {
	still := a.standing(r)
	if err != nil || len(still) == 0 {
		return out, msgs, err
	}
	switch out.Stop {
	case Paused:
		for _, q := range still {
			if !slices.ContainsFunc(out.Requirements, func(p run.Requirement) bool { return p.CallID == q.CallID }) {
				out.Requirements = append(out.Requirements, q)
			}
		}
	case Answered:
		if len(msgs) == 0 || msgs[len(msgs)-1].Role != model.Assistant {
			return out, msgs, err
		}
		turn := run.Turn{Reply: msgs[len(msgs)-1], Tally: out.tally, Kept: slices.Clone(out.kept)}
		a.keepEarlier(&turn, msgs)
		out.Stop, out.Turn, out.Requirements = Paused, &turn, still
	}
	return out, msgs, err
}
