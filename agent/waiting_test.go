package agent_test

import (
	"context"
	"encoding/json"
	"testing"
	"time"

	"github.com/kiff/agents/agent"
	"github.com/kiff/agents/model"
	"github.com/kiff/agents/run"
	"github.com/kiff/agents/session"
	"github.com/kiff/agents/store/memory"
	"github.com/kiff/agents/tool"
)

// calledOutcomes are the outcomes the record has for tool name, in order.
func calledOutcomes(t *testing.T, store *memory.Store, s session.Session, name string) []string {
	t.Helper()
	_, events, err := store.Read(context.Background(), "t1", s.ID)
	if err != nil {
		t.Fatal(err)
	}
	var out []string
	for _, e := range events {
		var b agent.CalledBody
		if e.Kind == session.Called && json.Unmarshal(e.Body, &b) == nil && b.Tool == name {
			out = append(out, b.Outcome)
		}
	}
	return out
}

// Invariant: a call the vendor confirms later is never "done" before its confirmation comes: the record says it
// waits, the run doesn't count it among the calls that went through, and a wait that runs out leaves it unknown
// Category: honesty
// Attack: a taf sends a reply whose outcome the vendor confirms by an event; the event comes late, or never
// Refused: while it waits, the record says "waiting for the vendor's confirmation" and the run's done list hasn't it;
// when the event comes it is done, once; when the wait runs out it is recorded as not come and is still not done
func TestACallTheVendorConfirmsLaterIsntDoneUntilItsConfirmationComes(t *testing.T) {
	for _, came := range []bool{true, false} {
		t.Run(map[bool]string{true: "the event comes", false: "the wait runs out"}[came], func(t *testing.T) {
			reply := &seqTool{name: "desk_reply", access: tool.Write, results: []tool.Result{{Text: `{"id":"reply_1"}`, State: tool.StateWaiting,
				Wait: &tool.Wait{Grant: "grt_desk", Event: "DESK_NEW_TICKET", Key: "reply_1", TimeoutS: 900}}}}
			m := &script{replies: []model.Reply{uses("c1", "desk_reply"), say("Waiting for the desk."), say("Over.")}}
			store := memory.New()
			rec, err := session.NewRecorder(store, session.DefaultPolicy(30*24*time.Hour))
			if err != nil {
				t.Fatal(err)
			}
			a := newAgent(m, reply)
			ctx := member()
			s, err := rec.Open(ctx, "t1", "rae", session.KindRun)
			if err != nil {
				t.Fatal(err)
			}
			r, err := rec.Start(ctx, s, "r1", time.Now())
			if err != nil {
				t.Fatal(err)
			}
			sent := time.Now()
			out, _, err := agent.Run(ctx, a, r, nil, "Answer the ticket.", nil)
			if err != nil || out.Stop != agent.Paused {
				t.Fatalf("outcome %+v, %v", out, err)
			}
			if len(out.Done) != 0 {
				t.Fatalf("before its confirmation, the run counts %+v as gone through", out.Done)
			}
			if len(out.Requirements) != 1 || !out.Requirements[0].Event() || out.Requirements[0].Expires.Before(sent.Add(899*time.Second)) || out.Requirements[0].Expires.After(time.Now().Add(901*time.Second)) {
				t.Fatalf("the wait: %+v", out.Requirements)
			}
			if err := r.Pause(ctx); err != nil {
				t.Fatal(err)
			}
			if got := calledOutcomes(t, store, s, "desk_reply"); len(got) != 1 || got[0] != agent.OutcomeWaiting || agent.TallyOf(got[0]) == "sent" {
				t.Fatalf("while it waits, the record says %q", got)
			}
			stored := run.Run{ID: "r1", Tenant: "t1", Agent: "rae", Session: s.ID, Status: run.Running, Input: "Answer the ticket.",
				Cost: out.Cost, Turns: out.Turns, Requirements: out.Requirements, Paused: out.Turn}
			result := tool.Result{Text: "The outcome of this call didn't come in time: no DESK_NEW_TICKET event arrived before the wait ran out."}
			want := agent.OutcomeNotCame
			if came {
				stored.Requirements[0].Answered = time.Now()
				result = tool.Result{Text: `The outcome of this call came later, as the DESK_NEW_TICKET event: {"ticket":"tk_1"}`}
				want = agent.OutcomeCame
			}
			resumed, err := rec.Resume(context.Background(), s, stored.ID)
			if err != nil {
				t.Fatal(err)
			}
			end, _, err := agent.Continue(context.Background(), a, resumed, nil, stored, []agent.ToolResultBody{{CallID: "c1", Tool: "desk_reply", Result: result}}, nil)
			if err != nil {
				t.Fatal(err)
			}
			// The record is read once the run ended, as the app reads it.
			if err := resumed.End(context.Background()); err != nil {
				t.Fatal(err)
			}
			if got := calledOutcomes(t, store, s, "desk_reply"); len(got) != 2 || got[0] != agent.OutcomeWaiting || got[1] != want {
				t.Fatalf("the record says %q, want waiting then %q", got, want)
			}
			done := 0
			for _, d := range end.Done {
				if d.CallID == "c1" {
					done++
				}
			}
			if came && done != 1 || !came && done != 0 {
				t.Fatalf("came %v: the run counts the call as gone through %d times", came, done)
			}
		})
	}
}
