package kiff

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"slices"

	"github.com/kiff/agents/agent"
	"github.com/kiff/agents/run"
	"github.com/kiff/agents/tool"
)

// OperationArg is the argument the gateway reads a call's operation ID from.
const OperationArg = run.OperationArg

// ErrNotFinal means KIFF has no final outcome for a call yet: the gateway
// answered its repeat with retry "same_call" (it still holds the call, or is
// still deciding or sending it).
var ErrNotFinal = errors.New("kiff: the call has no final outcome yet")

// Collect gets the outcome of each call a paused run waits for: it repeats
// the identical call through the gateway with the call's kiff_operation_id.
// An approved call is sent by KIFF once, and its result comes back; a refused,
// expired or withdrawn one comes back refused. Repeating a call already
// collected returns the same outcome without sending it again, so Collect
// can be retried. Where two of them are one call asked for twice, on one
// question, the app is asked once and the second has the first's answer
// (agent.ToolResultBody.Same). Each answer comes as a run reads one given at once
// (agent.Read). It is runner.Runner's Collect.
//
// A call with no final outcome yet (retry "same_call": held, deciding or
// forwarding) is ErrNotFinal, and nothing is returned: the run stays paused,
// and a later Collect gets the outcome.
func Collect(ctx context.Context, a agent.Agent, held []run.Requirement) ([]agent.ToolResultBody, error) {
	out := make([]agent.ToolResultBody, 0, len(held))
	add := func(q run.Requirement, res tool.Result) {
		out = append(out, agent.ToolResultBody{CallID: q.CallID, Tool: q.Tool, Result: a.Read(q.Tool, q.Input, res)})
	}
	for i, q := range held {
		if q.Operation == "" {
			return nil, fmt.Errorf("kiff: call %s has no operation ID to collect it by", q.CallID)
		}
		if first := slices.IndexFunc(held[:i], func(p run.Requirement) bool { return oneCall(p, q) }); first >= 0 {
			same := out[first]
			same.CallID, same.Same = q.CallID, true
			out = append(out, same)
			continue
		}
		// A step handed to the owner: its answer, from KIFF's API.
		if ys := findYourStep(a, q.Tool); ys != nil {
			res, err := ys.Collect(ctx, q)
			if err != nil {
				return nil, err
			}
			add(q, res)
			continue
		}
		t := find(a, q.Tool)
		if t == nil {
			return nil, fmt.Errorf("kiff: call %s: the agent has no gateway tool %q", q.CallID, q.Tool)
		}
		// A hand-over in the person's Chrome: its answer, from planque, once planque's signed note came.
		if q.Hand() {
			res, err := collectHand(ctx, t, q)
			if err != nil {
				return nil, err
			}
			add(q, res)
			continue
		}
		input, err := withOperation(q.Input, q.Operation)
		if err != nil {
			return nil, fmt.Errorf("kiff: call %s: %w", q.CallID, err)
		}
		res, m, err := t.callMeta(ctx, input)
		if err != nil {
			return nil, fmt.Errorf("kiff: collecting call %s: %w", q.CallID, err)
		}
		if m.Retry == "same_call" || res.Held() { // held says so on its own too
			return nil, fmt.Errorf("%w: call %s is %s", ErrNotFinal, q.CallID, m.State)
		}
		add(q, res)
	}
	return out, nil
}

// oneCall reports whether p and q are one call asked for twice: on one
// question of KIFF's, by the same tool, with nothing in their inputs that
// differs. An operation the model named isn't the app's to read, so it tells
// no two calls apart. Where anything else differs, each is a call of its own.
func oneCall(p, q run.Requirement) bool {
	if q.Exception == "" || p.Exception != q.Exception || p.Tool != q.Tool {
		return false
	}
	a, errA := withOperation(p.Input, "")
	b, errB := withOperation(q.Input, "")
	return errA == nil && errB == nil && agent.CallKey(p.Tool, a) == agent.CallKey(q.Tool, b)
}

// find is the agent's KIFF gateway tool named name, or nil.
func find(a agent.Agent, name string) *gatewayTool {
	for _, t := range a.Tools {
		if g, ok := t.(*gatewayTool); ok && g.spec.Name == name {
			return g
		}
	}
	return nil
}

// findYourStep is the agent's your_step tool named name, or nil.
func findYourStep(a agent.Agent, name string) *YourStep {
	for _, t := range a.Tools {
		if y, ok := t.(*YourStep); ok && name == YourStepName {
			return y
		}
	}
	return nil
}

// withOperation is a call's input, a JSON object, with its operation ID set.
func withOperation(input json.RawMessage, op string) (json.RawMessage, error) {
	args := map[string]json.RawMessage{}
	if len(input) > 0 && string(input) != "null" {
		if err := json.Unmarshal(input, &args); err != nil {
			return nil, fmt.Errorf("its input is not a JSON object: %w", err)
		}
	}
	v, err := json.Marshal(op)
	if err != nil {
		return nil, err
	}
	args[OperationArg] = v
	return json.Marshal(args)
}
