package agent

import "github.com/kiff/agents/model"

// HandsOver is handsOver of a run with no history, for the tests outside.
func HandsOver(msgs []model.Message) bool { return Agent{}.handsOver(msgs) }
