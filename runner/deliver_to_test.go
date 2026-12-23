package runner_test

import (
	"context"
	"encoding/json"
	"testing"

	"github.com/kiff/agents/model"
	"github.com/kiff/agents/run"
	"github.com/kiff/agents/server"
	"github.com/kiff/agents/tool"
	"github.com/kiff/cloud/contract"
)

// addressTool keeps the address its run was given.
type addressTool struct{ got []contract.CardAddress }

func (a *addressTool) Spec() model.ToolSpec {
	return model.ToolSpec{Name: "kiff_draft", InputSchema: json.RawMessage(`{"type":"object"}`)}
}
func (a *addressTool) Access() tool.Access { return tool.Own }
func (a *addressTool) Gateway() bool       { return false }
func (a *addressTool) Call(ctx context.Context, _ json.RawMessage) (tool.Result, error) {
	if to, ok := run.DeliverToFrom(ctx); ok {
		a.got = append(a.got, to)
	}
	return tool.Result{Text: "drafted"}, nil
}

// Invariant: the address a person saved reaches a tool only on a run that person asked for, and is kept no longer than it
// Category: privacy
// Attack: a door's sender or a manager has a purchase delivered to, or learns of, the address of somebody else
// Refused: the runner keeps and gives it on a member's run alone, whatever a stored run holds, and drops it as the run ends
func TestTheSavedAddressIsOnItsPersonsRunAlone(t *testing.T) {
	home := contract.CardAddress{Line1: "1 rue de la Paix", PostalCode: "75002", City: "Paris", Country: "FR"}
	for name, c := range map[string]struct {
		by   run.Requester
		want int
	}{
		"a member's":  {ana, 1},
		"a door's":    {run.Requester{Kind: run.ByDoor, ID: "d1"}, 0},
		"a manager's": {run.Requester{Kind: run.ByManager, ID: "ana"}, 0},
	} {
		t.Run(name, func(t *testing.T) {
			f := newFixture(t, use("c1", "kiff_draft", `{}`), say("Ready."))
			tl := &addressTool{}
			f.extra = append(f.extra, tl)
			r := f.start(server.Start{Input: "buy pens", Requester: c.by, DeliverTo: &home})
			if kept := r.DeliverTo != nil; kept != (c.want == 1) {
				t.Fatalf("kept on the run: %v", kept)
			}
			// One stored on another's run, by a path that didn't check, is never given.
			if r.DeliverTo == nil {
				if _, err := run.Change(ctx, f.runs, r, f.clock.now(), func(n *run.Run) error { n.DeliverTo = &home; return nil }); err != nil {
					t.Fatal(err)
				}
			}
			if _, err := f.r.Execute(ctx, "t1", r.ID, nil); err != nil {
				t.Fatal(err)
			}
			if len(tl.got) != c.want || (c.want == 1 && tl.got[0] != home) {
				t.Fatalf("the tool was given %+v", tl.got)
			}
			if ended, err := f.runs.Get(ctx, "t1", r.ID); err != nil || !ended.Status.Final() || ended.DeliverTo != nil {
				t.Fatalf("kept past its run: %+v %v", ended.DeliverTo, err)
			}
		})
	}
}
