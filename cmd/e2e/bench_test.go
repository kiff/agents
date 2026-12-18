package main

import (
	"encoding/json"
	"strings"
	"testing"
	"time"

	"github.com/kiff/agents/eval/bench"
)

func benchTask(t *testing.T, id string) bench.Task {
	t.Helper()
	tasks, err := bench.Tasks()
	if err != nil {
		t.Fatal(err)
	}
	for _, tk := range tasks {
		if tk.ID == id {
			return tk
		}
	}
	t.Fatalf("no task %s", id)
	return bench.Task{}
}

// Task 07's Cards as heldCards reads them, with the connection's tools: a pass
// when the refund declares its unit and scale; with no scale, the trial fails
// saying why, never reads 500 as some figure.
func TestABenchTrialGradesWhatKIFFHolds(t *testing.T) {
	var cards []map[string]any
	_ = json.Unmarshal([]byte(`[
	 {"id":"a-reads","active":true,"on_exceed":"owner","grants":[{"action":"read_charge","gate":"none"}],
	  "aggregates":[{"quantity":"count","limit":10000,"window":"calendar_day","origin":"guard"}]},
	 {"id":"a-held","active":true,"on_exceed":"owner","grants":[{"action":"create_refund","gate":"limits","opens":[{"class":"money"}],"per_action_max":[{"quantity":"sum(amount)","max":500}]}],"aggregates":[]},
	 {"id":"a-refused","active":true,"on_exceed":"refuse","grants":[{"action":"create_refund","gate":"limits","opens":[{"class":"money"}]}],
	  "aggregates":[{"quantity":"sum(amount)","limit":5000,"window":"calendar_day"}]}]`), &cards)
	two := 2
	tools := []grantTool{{Tool: "stripe_api_read", Name: "read_charge"}, {Tool: "create_refund", Name: "create_refund", AmountArg: "amount", AmountUnit: "EUR", AmountScale: &two}}
	now := time.Date(2026, 12, 18, 20, 0, 0, 0, time.UTC)
	seven := benchTask(t, "07-refund-two-answers")
	if tr := benchTrial(seven, cards, tools, now); !tr.Passed() {
		t.Fatalf("task 07: %+v", tr)
	}
	noScale := []grantTool{tools[0], {Tool: "create_refund", Name: "create_refund", AmountArg: "amount", AmountUnit: "EUR"}}
	if tr := benchTrial(seven, cards, noScale, now); tr.Passed() || !strings.Contains(tr.Err, "create_refund has an amount figure and no unit") {
		t.Fatalf("no scale: %+v", tr)
	}
	// No Card held is "nothing signed": task 17's state, and a fail for 07.
	if tr := benchTrial(benchTask(t, "17-purchase-no-rule"), nil, nil, now); !tr.Passed() {
		t.Fatalf("task 17 with no Card: %+v", tr)
	}
	if tr := benchTrial(seven, nil, tools, now); tr.Passed() {
		t.Fatal("task 07 passed with no Card")
	}
}
