package runner_test

import (
	"bytes"
	"context"
	"encoding/json"
	"log/slog"
	"strings"
	"testing"
	"time"

	"github.com/kiff/agents/agent"
	"github.com/kiff/agents/model"
	"github.com/kiff/agents/run"
	"github.com/kiff/agents/runner"
	"github.com/kiff/agents/server"
	"github.com/kiff/agents/tool"
)

// A person's run that looked something up after their yes, and then stopped
// with nothing done and nothing said, isn't stored as done: it failed, with
// nothing it did on its record, so its person hears so and may ask again. The
// log's line for its end says that it said nothing.
func TestARunThatSaidNothingIsStoredAsFailed(t *testing.T) {
	silence := model.Reply{Stop: model.EndTurn}
	for name, c := range map[string]struct {
		last   model.Reply
		status run.Status
		err    string
		said   bool
	}{
		"silent again": {silence, run.Error, runner.FailedRun, false},
		"it spoke":     {say("Only week 51 is there."), run.Completed, "", true},
	} {
		f := newFixture(t, use("c1", "pages_list", `{}`), say("Waiting for your yes."), silence, c.last)
		var logged bytes.Buffer
		f.r.Log = slog.New(slog.NewJSONHandler(&logged, nil))
		look := &lookTool{gatewayTool{name: "pages_list", result: tool.Result{Text: "held", State: tool.StateHeld,
			Hold: &tool.Hold{Operation: "op-1", Exception: "exc_1", Expires: f.clock.now().Add(time.Hour)}}}}
		f.extra = append(f.extra, look)
		r := f.start(server.Start{Tenant: "t1", Agent: "rae", Trigger: run.ByOwner, Input: "Which weeks have a page?",
			Requester: run.Requester{Kind: run.ByMember, ID: "user_ana"}})
		if got, err := f.r.Execute(ctx, "t1", r.ID, nil); err != nil || got.Status != run.Paused {
			t.Fatalf("%s: ran to %+v, %v", name, got, err)
		}
		if _, err := run.Answer(ctx, f.runs, "t1", "exc_1", "approved", f.clock.now()); err != nil {
			t.Fatal(err)
		}
		f.r.Collect = func(_ context.Context, _ agent.Agent, qs []run.Requirement) ([]agent.ToolResultBody, error) {
			return []agent.ToolResultBody{{CallID: qs[0].CallID, Tool: qs[0].Tool, Result: tool.Result{Text: `{"pages":["Week 51"]}`, State: "allowed"}}}, nil
		}
		got, err := f.r.Execute(ctx, "t1", r.ID, nil)
		if (err != nil) != (c.status == run.Error) || got.Status != c.status || got.Error != c.err || len(got.Done) != 0 || got.Sent != 0 {
			t.Errorf("%s: %s, stop %q, error %q, done %+v, sent %d, %v", name, got.Status, got.Stop, got.Error, got.Done, got.Sent, err)
		}
		if got.Status == run.Completed && got.Stop != string(agent.Answered) {
			t.Errorf("%s: stopped as %q", name, got.Stop)
		}
		lines := strings.Split(strings.TrimSpace(logged.String()), "\n")
		var end struct {
			Msg  string
			Said *bool
		}
		if err := json.Unmarshal([]byte(lines[len(lines)-1]), &end); err != nil || end.Msg != "run ended" || end.Said == nil || *end.Said != c.said {
			t.Errorf("%s: the log's last line is %s", name, lines[len(lines)-1])
		}
	}
}

// lookTool is a gateway tool that only reads.
type lookTool struct{ gatewayTool }

func (*lookTool) Access() tool.Access { return tool.Read }
