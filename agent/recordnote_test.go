package agent_test

import (
	"strings"
	"testing"

	"github.com/kiff/agents/agent"
)

// After a hold the owner answered, a look-up made before it gets no word in the answer (kiff/tafs#560, #347), and the
// note invites none.
func TestTheRecordNoteAsksForNoWordOnAnEarlierCheck(t *testing.T) {
	if !strings.Contains(agent.RecordNote, "Neither gets a word in your answer: it was made before the owner answered.") {
		t.Error("the record note doesn't say an earlier check gets no word")
	}
	for _, invite := range []string{"say it was checked earlier", "if anywhere", "one short clause"} {
		if strings.Contains(agent.RecordNote, invite) {
			t.Errorf("the record note still invites a word on the check: %q", invite)
		}
	}
}
