package agent

import (
	"testing"

	"github.com/kiff/agents/run"
)

// Every kind of call that didn't go through is a miss: held, refused,
// failed, and of unknown outcome. A count of calls sent only is none.
func TestMissedIsEveryCallThatDidntGoThrough(t *testing.T) {
	for name, n := range map[string]run.Tally{"held": {Held: 1}, "refused": {Refused: 1}, "failed": {Failed: 1}, "unknown": {Unknown: 1}} {
		if !missed(tally{"x": {Sent: 2}, "y": n}) {
			t.Errorf("%s isn't a miss", name)
		}
	}
	if missed(tally{"x": {Sent: 3}}) || missed(nil) {
		t.Error("a clean count is a miss")
	}
}
