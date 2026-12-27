package runner

import (
	"bytes"
	"context"
	"encoding/json"
	"slices"

	"github.com/kiff/agents/agent"
	"github.com/kiff/agents/run"
	"github.com/kiff/agents/tool"
)

// AskTheOwner is what a held call that wasn't approved says the run does
// next: the owner decides again, never the agent on its own.
const AskTheOwner = "Don't make this call again on your own. Tell the owner it wasn't sent and why, and wait: they can ask again if they still want it."

// NotAgain is the result of a call a run makes again after the owner didn't
// approve it (refused, or the hold expired): it isn't sent, and KIFF isn't
// asked again, so a run never turns one request into a chain of holds.
const NotAgain = "Not sent: this same call was held for the owner earlier in this run and wasn't approved (refused, or the hold expired). Only the owner can ask for it again. Tell them, and wait."

// unapproved is the run's calls the owner didn't approve: those of its
// earlier pauses (before), then each held call of this one they didn't,
// from what KIFF answered and what collecting it returned.
func unapproved(before []run.Call, reqs []run.Requirement, held []agent.ToolResultBody) []run.Call {
	out := slices.Clone(before)
	for _, q := range reqs {
		no := q.Answer == "refused" || q.Answer == "rejected" || q.Answer == "expired"
		if !no && q.Answer == "" {
			for _, h := range held {
				no = no || (h.CallID == q.CallID && h.Result.State == tool.StateRefused)
			}
		}
		if no && !refusedBefore(out, q.Tool, q.Input) { // a pause its run was restarted on is read again
			out = append(out, run.Call{Tool: q.Tool, Input: q.Input})
		}
	}
	return out
}

// refusedBefore reports whether the same call, tool and input, is among the
// run's calls the owner didn't approve.
func refusedBefore(calls []run.Call, name string, input json.RawMessage) bool {
	return slices.ContainsFunc(calls, func(c run.Call) bool { return c.Tool == name && sameJSON(c.Input, input) })
}

// notAgain wraps the run's tools so a call the owner didn't approve isn't
// made again in the same run: the identical call answers NotAgain without
// reaching KIFF. Any other call goes as before.
func notAgain(tools []tool.Tool, calls []run.Call) []tool.Tool {
	out := slices.Clone(tools)
	for i, t := range out {
		if slices.ContainsFunc(calls, func(c run.Call) bool { return c.Tool == t.Spec().Name }) {
			out[i] = onceRefused{Tool: t, calls: calls}
		}
	}
	return out
}

type onceRefused struct {
	tool.Tool
	calls []run.Call
}

func (t onceRefused) Call(ctx context.Context, input json.RawMessage) (tool.Result, error) {
	if refusedBefore(t.calls, t.Spec().Name, input) {
		return tool.Result{Text: NotAgain, IsError: true}, nil
	}
	return t.Tool.Call(ctx, input)
}

// Unwrap is the tool refused calls are kept from (tool.Unwrapper): its vendor
// name still puts the AI disclosure in another call through it.
func (t onceRefused) Unwrap() tool.Tool { return t.Tool }

// sameJSON reports whether a and b are the same JSON value, whatever their
// spacing or key order.
func sameJSON(a, b json.RawMessage) bool {
	var x, y any
	if json.Unmarshal(a, &x) != nil || json.Unmarshal(b, &y) != nil {
		return bytes.Equal(bytes.TrimSpace(a), bytes.TrimSpace(b))
	}
	ja, _ := json.Marshal(x)
	jb, _ := json.Marshal(y)
	return bytes.Equal(ja, jb)
}

// SayWhyFirst is what a held call the owner approved, and that wasn't sent,
// says the run does next: their yes went to that try, so the same call asks
// them again, and they hear why first.
const SayWhyFirst = "Their yes went to this try. Tell the owner that it wasn't done, and why, before you make this call again: it asks them again."
