package kiff

import (
	"context"
	"encoding/json"
	"fmt"
	"regexp"
	"time"

	"github.com/kiff/agents/agent"
	"github.com/kiff/agents/run"
	"github.com/kiff/agents/tool"
)

// HandResultTool is planque's tool that reads the person's answer to a
// hand-over (browse_hand): a step in their own Chrome that is theirs to do.
const HandResultTool = "browse_hand_result"

// HandWait is the most a run waits for a hand-over's answer: planque keeps
// a hand-over open half an hour, and its answer comes signed by planque
// (server/planquehand). Past it the run goes on, the hand-over expired.
const HandWait = 30 * time.Minute

// handID is a hand-over's id as planque names it, the only thing put in the
// run's exception.
var handID = regexp.MustCompile(`^[A-Za-z0-9._-]{1,128}$`)

// waitingHand is the hand-over a browse_hand_result's structured answer says
// still waits for the person, or "".
func waitingHand(structured json.RawMessage) string {
	var sc struct {
		Hand  string `json:"hand"`
		State string `json:"state"`
	}
	if json.Unmarshal(structured, &sc) != nil || sc.State != "waiting" || !handID.MatchString(sc.Hand) {
		return ""
	}
	return sc.Hand
}

// HandWithdrawn is what a hand-over a cancelled run waited for is recorded
// as: the run stops waiting, and nothing is read from planque.
const HandWithdrawn = "planque:withdrawn"

// HandExpired is a hand-over's result when the person didn't answer within
// HandWait, or planque said it expired: the run goes on without it.
const HandExpired = `{"state":"expired","next":"The person didn't do this step in time, and the hand-over expired. Nothing was done for them. Tell them, and ask whether to hand it over again."}`

// collectHand is the answer to a hand-over a run paused on, once planque's
// signed note said it was answered, or HandWait passed. Answered done or
// skipped, or HandWait passed with no note (one lost on its way: planque
// keeps the person's answer, and says expired when there is none), the
// person's answer is read from planque again: as a new operation (the paused
// call's own answered "waiting", and KIFF gives an operation's first answer
// back), the same each time it's collected, so a repeat reads it once.
// planque's note said expired, the run was cancelled, or any other answer:
// HandExpired, with nothing read.
func collectHand(ctx context.Context, t *gatewayTool, q run.Requirement) (agent.ToolResultBody, error) {
	if q.Answer != "planque:done" && q.Answer != "planque:skipped" && q.Answer != "" {
		return agent.ToolResultBody{CallID: q.CallID, Tool: q.Tool, Result: tool.Result{Text: HandExpired}}, nil
	}
	input, err := withOperation(q.Input, q.Operation+".answered")
	if err != nil {
		return agent.ToolResultBody{}, fmt.Errorf("kiff: call %s: %w", q.CallID, err)
	}
	res, _, err := t.callMeta(ctx, input)
	if err != nil {
		return agent.ToolResultBody{}, fmt.Errorf("kiff: collecting hand-over %s: %w", q.CallID, err)
	}
	// Still "waiting" here (planque's answer and its note disagree): the model reads it as planque said it,
	// never as done, and the run doesn't pause on it again.
	res.State, res.Hold = "", nil
	return agent.ToolResultBody{CallID: q.CallID, Tool: q.Tool, Result: res}, nil
}
