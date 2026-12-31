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
// log says it was asked once more, what came of it, and, at its end, that it
// failed for saying nothing: codes alone.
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
			Msg         string
			Said        *bool
			NothingSaid *bool `json:"nothing_said"`
		}
		if err := json.Unmarshal([]byte(lines[len(lines)-1]), &end); err != nil || end.Msg != "run ended" || end.Said == nil || *end.Said != c.said ||
			end.NothingSaid == nil || *end.NothingSaid == c.said {
			t.Errorf("%s: the log's last line is %s", name, lines[len(lines)-1])
		}
		// Its one more turn is in the log too, with what came of it, and no words of the run's.
		var nudged []string
		for _, l := range lines {
			var m struct {
				Msg         string
				Nudged      int
				Said        bool
				NothingSaid bool `json:"nothing_said"`
			}
			if json.Unmarshal([]byte(l), &m) == nil && m.Msg == "run nudged" {
				nudged = append(nudged, l)
				if m.Nudged != 1 || m.Said != c.said || m.NothingSaid == c.said {
					t.Errorf("%s: the nudge's line is %s", name, l)
				}
			}
			if strings.Contains(l, "Week 51") || strings.Contains(l, "Which weeks") {
				t.Errorf("%s: a run's words in the log: %s", name, l)
			}
		}
		if len(nudged) != 1 {
			t.Errorf("%s: %d nudge lines, want 1: %q", name, len(nudged), nudged)
		}
	}
}

// lookTool is a gateway tool that only reads.
type lookTool struct{ gatewayTool }

func (*lookTool) Access() tool.Access { return tool.Read }
