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

// StoodLapsed opens the entry of a card that stood, whose wait ran out with no answer.
const StoodLapsed = "[tafs] A card you showed earlier, while you went on for a message of your owner's, ran out with no answer reaching this run; what the services it named hold is theirs to say. The card was a call of "

// stoodLapsed is the entry of a card that stood, whose wait ran out.
func stoodLapsed(q run.Requirement) model.Block {
	return model.Block{Kind: model.Text, Text: StoodLapsed + q.Tool + " (" + q.CallID + ")."}
}

// TakenBackBody is a card the agent took back (session.TakenBack): its id and its type, as it was shown.
type TakenBackBody struct {
	ID   string `json:"id"`
	Type string `json:"type"`
}

// TakenBackLine is a card the agent took back as its chat's later turns read it: a card shown in the history that no
// longer waits, with no answer.
func TakenBackLine(b TakenBackBody) string {
	return "[tafs] You took back your card " + Unforged(b.Type) + " " + Unforged(b.ID) + ": it has no answer, and it can't be answered any more."
}

// recordTakenBack records each card this turn took back, once, however its turn ends: the run keeps the mark only while
// the card is among its requirements, and a run that pauses on other cards, or ends, drops it.
func (a Agent) recordTakenBack(rec *session.Recording) error {
	if rec == nil || a.takeBack == nil {
		return nil
	}
	for _, q := range a.stood {
		if !a.takeBack.took(q.CallID) {
			continue
		}
		c := readCard(q.Input)
		if err := rec.Record(session.TakenBack, TakenBackBody{ID: c.ID, Type: c.Type}); err != nil {
			return err
		}
	}
	return nil
}

// standing are r's cards that still stand as of the agent's clock, but for those this turn took back: the run waits for
// each of them as before.
func (a Agent) standing(r run.Run) []run.Requirement {
	now := a.clock()
	var out []run.Requirement
	for _, q := range r.Requirements {
		if q.Stands(now) && !a.takeBack.took(q.CallID) {
			out = append(out, q)
		}
	}
	return out
}

// withStanding is a with the cards of r that stand, for a turn its person's message began: a card shown again for the
// same thing is refused while one stands (setAside), and a card that may be taken back is offered to take_back.
func (a Agent) withStanding(r run.Run) Agent {
	a.stood = a.standing(r)
	withdraw := draftWithdrawer(a.Tools)
	if slices.ContainsFunc(a.stood, func(q run.Requirement) bool { return readCard(q.Input).withdrawable(withdraw) }) {
		a.takeBack = newTakeBack(a.stood, a.TakeBack, withdraw)
		a.Tools = append(slices.Clip(a.Tools), a.takeBack)
	}
	return a
}

// standStill has a run that went on while some of its cards stood wait for them again: a turn that ended with an answer
// pauses in that turn, on those cards, and a turn that paused on more waits for those as well. Any other end (a cap, a
// cancel, a refusal, an error) ends the run as it would have, and the cards with it: a run at its cap or out of room
// takes no turn more, whatever is answered after.
func (a Agent) standStill(ctx context.Context, rec *session.Recording, r run.Run, msgs []model.Message, out Outcome, err error) (Outcome, []model.Message, error) {
	if terr := a.recordTakenBack(rec); terr != nil && err == nil {
		return out, msgs, terr
	}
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
