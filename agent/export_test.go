package agent

import (
	"github.com/kiff/agents/model"
	"github.com/kiff/agents/run"
	"github.com/kiff/agents/session"
)

// HandsOver is handsOver of a run with no history, for the tests outside.
func HandsOver(msgs []model.Message) bool { return Agent{}.handsOver(msgs) }

// RecordHeld is recordHeld, for the record of what a paused run waited for.
func RecordHeld(a Agent, rec *session.Recording, r run.Run, held []ToolResultBody) error {
	return a.recordHeld(rec, r, held)
}
