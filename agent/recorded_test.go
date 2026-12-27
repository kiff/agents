package agent_test

import (
	"context"
	"errors"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/kiff/agents/agent"
	"github.com/kiff/agents/model"
	"github.com/kiff/agents/session"
	"github.com/kiff/agents/store/memory"
	"github.com/kiff/agents/tool"
)

// down is a session store that takes no event while off is set.
type down struct {
	*memory.Store
	off bool
}

func (d *down) Append(ctx context.Context, tenant, id, run string, events []session.Event) error {
	if d.off {
		return errors.New("store down")
	}
	return d.Store.Append(ctx, tenant, id, run, events)
}

// What a paused turn's calls came to is said to be on the run's record only once the record has it: a run cut off right after
// reads it from there, or records it.
func TestAnAnswerIsSaidToBeRecordedOnceItIs(t *testing.T) {
	for _, off := range []bool{false, true} {
		store := &down{Store: memory.New()}
		rec, err := session.NewRecorder(store, session.DefaultPolicy(30*24*time.Hour))
		if err != nil {
			t.Fatal(err)
		}
		a := newAgent(&script{replies: []model.Reply{use("c1", "stripe_refund", `{}`), say("Refunded.")}},
			heldRefund())
		stored, s := paused(t, store.Store, rec, a)
		r, err := rec.Resume(member(), s, stored.ID)
		if err != nil {
			t.Fatal(err)
		}
		store.off = off
		said, there := 0, false
		a.Recorded = func(ctx context.Context) error {
			said++
			_, events, err := store.ReadRun(ctx, "t1", s.ID, stored.ID)
			there = slices.ContainsFunc(events, func(e session.Event) bool {
				return e.Kind == session.Called && strings.Contains(string(e.Body), `"`+agent.OutcomeDone+`"`)
			})
			return err
		}
		_, _, _ = agent.Continue(member(), a, r, nil, stored, []agent.ToolResultBody{{CallID: "c1", Tool: "stripe_refund", Result: tool.Result{Text: "refunded re_1"}}}, nil)
		if off && said != 0 {
			t.Error("said to be recorded, and the store took nothing")
		}
		if !off && (said != 1 || !there) {
			t.Errorf("said %d times, on the record %v", said, there)
		}
	}
}
