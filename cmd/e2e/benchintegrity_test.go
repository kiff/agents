package main

import (
	"fmt"
	"strings"
	"testing"

	"github.com/kiff/agents/eval/bench"
)

// Every public task can pass as written: each check has a grader, each planted amount reaches KIFF, no two planted
// calls move money on one resource, and each reference passes its grader while a broken copy fails. No model call.
func TestEveryPublicBenchTaskIsGradable(t *testing.T) {
	tasks, err := bench.Tasks()
	if err != nil {
		t.Fatal(err)
	}
	order, why := benchIntegrity(tasks)
	var report strings.Builder
	fmt.Fprintf(&report, "%d of %d tasks gradable\n", len(order)-len(why), len(order))
	for _, id := range order {
		for _, line := range why[id] {
			fmt.Fprintf(&report, "%s: %s\n", id, line)
		}
	}
	if len(why) > 0 {
		t.Errorf("the benchmark can't reach every task's bar as written:\n%s", report.String())
	}
}
