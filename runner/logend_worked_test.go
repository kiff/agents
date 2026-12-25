package runner_test

import (
	"bytes"
	"encoding/json"
	"log/slog"
	"strings"
	"testing"

	"github.com/kiff/agents/agent"
	"github.com/kiff/agents/server"
	"github.com/kiff/agents/tool"
	"github.com/kiff/agents/tool/workout"
)

// A run's end says how many times figures were worked out by the tool, and none of them: one it refused isn't counted, nor
// another tool's call, and whoever listens to the run hears what they did before.
func TestARunsEndSaysThatFiguresWereWorkedOut(t *testing.T) {
	const sum = `{"do":"sum","figures":[{"what":"Sample Paper","amount":"436.80","currency":"EUR"},{"what":"Elektro","amount":"127.35","currency":"EUR"}]}`
	f := newFixture(t, use("c1", workout.Name, sum), use("c2", workout.Name, `{"do":"sum","figures":[]}`), use("c3", "stripe_refund", `{"order":42}`), say("564.15 euros"))
	f.r.Builder.Own = func(string, string, int) []tool.Tool { return []tool.Tool{workout.New()} }
	var logged bytes.Buffer
	f.r.Log = slog.New(slog.NewJSONHandler(&logged, nil))
	heard := 0
	if _, err := f.r.Execute(ctx, "t1", f.start(server.Start{Input: "add them up"}).ID, func(e agent.Event) {
		if e.Kind == agent.CallResult {
			heard++
		}
	}); err != nil {
		t.Fatal(err)
	}
	lines := strings.Split(strings.TrimSpace(logged.String()), "\n")
	var end struct {
		Msg    string `json:"msg"`
		Worked int    `json:"worked_out"`
	}
	if err := json.Unmarshal([]byte(lines[len(lines)-1]), &end); err != nil || end.Msg != "run ended" || end.Worked != 1 || heard != 3 {
		t.Errorf("%+v, %v, %d results heard: want 1 worked out, and 3 heard", end, err, heard)
	}
	// The amounts whole: three digits alone also turn up in the time of a line.
	for _, private := range []string{"436.80", "564.15", "EUR", "Sample"} {
		if strings.Contains(logged.String(), private) {
			t.Errorf("the log says %q: %s", private, logged.String())
		}
	}
}
