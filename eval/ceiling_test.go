package eval

import "testing"

// A cmd/e2e step running a list of benchmark tasks is that many runs at its
// -max-cost, each -repeat times: the owner's ceiling covers every trial.
func TestABenchListCountsEachTask(t *testing.T) {
	cmd := `go run ./cmd/e2e -budget "${BUDGET:-0}" -setup defs/setup.json -bench 07-refund-two-answers,05-refund-ask-past,19-desk-one-approval,18-refund-no-figure -max-cost 0.75 -repeat "$QUALITY_REPEAT"`
	got, err := stepCeiling(cmd, 3)
	if err != nil || got != 4*3*750000 {
		t.Fatalf("four tasks at 0.75, three times: %d %v, want %d", got, err, 4*3*750000)
	}
	if one, _ := stepCeiling(`go run ./cmd/e2e -setup defs/setup.json -bench 07-refund-two-answers -max-cost 0.75`, 3); one != 3*750000 {
		t.Fatalf("one task: %d", one)
	}
}
