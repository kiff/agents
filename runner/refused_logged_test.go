package runner_test

import (
	"bytes"
	"context"
	"encoding/json"
	"log/slog"
	"strings"
	"testing"

	"github.com/kiff/agents/model"
	"github.com/kiff/agents/server"
	"github.com/kiff/agents/tool"
)

// fussy is an own tool that refuses its first call, with codes for the log, and takes the next.
type fussy struct{ calls *int }

func (fussy) Spec() model.ToolSpec {
	return model.ToolSpec{Name: "fussy", InputSchema: json.RawMessage(`{"type":"object"}`)}
}
func (fussy) Access() tool.Access { return tool.Own }
func (fussy) Gateway() bool       { return false }
func (f fussy) Call(context.Context, json.RawMessage) (tool.Result, error) {
	if *f.calls++; *f.calls == 1 {
		return tool.Result{Text: "Not taken: the rule for Ana's invoices", IsError: true, Refused: []string{"rule_other_title", "rule_no_tool"}}, nil
	}
	return tool.Result{Text: "taken"}, nil
}

// A refusal by a tool of ours is a line in the log, with the tool and why in codes, and nothing of what was asked or answered.
func TestAnOwnToolsRefusalIsLoggedByItsCodes(t *testing.T) {
	f := newFixture(t, use("c1", "fussy", `{"for":"Ana"}`), use("c2", "fussy", `{"for":"Ana"}`), say("done"))
	calls := 0
	f.r.Builder.Own = func(string, string, int) []tool.Tool { return []tool.Tool{fussy{&calls}} }
	var logged bytes.Buffer
	f.r.Log = slog.New(slog.NewJSONHandler(&logged, nil))
	if _, err := f.r.Execute(ctx, "t1", f.start(server.Start{Input: "go"}).ID, nil); err != nil {
		t.Fatal(err)
	}
	if n := strings.Count(logged.String(), `"msg":"own tool refused","tool":"fussy","why":["rule_other_title","rule_no_tool"]}`); n != 1 || calls != 2 {
		t.Errorf("logged %d times over %d calls: %s", n, calls, logged.String())
	}
	if strings.Contains(logged.String(), "Ana") {
		t.Errorf("the log holds what was asked: %s", logged.String())
	}
}
