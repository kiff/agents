package agent

import (
	"encoding/json"
	"slices"
	"strings"

	"github.com/kiff/agents/model"
	"github.com/kiff/agents/tool/show"
)

// handsOver reports whether what the owner approved in this run is still to be
// handed over: a draft's approval card was answered approved, and no card shown
// after it has its answer yet. What they write meanwhile waits where it is, so
// the agent does what was signed before it reads the next thing: with both in
// one turn, it took up the new one and never showed the result, and what was
// approved was never made. It goes by the cards alone, never by their words.
//
// Any answer ends it: the taf made, a hand-over that failed, a card that ended
// with none. A connection's own approval or sign-in doesn't, since it's a step
// on the way there; neither does a card show refused, or one that waits for
// nothing, such as the plan's steps. An agent that shows no card reads the
// message once it has answered (More), and nothing waits from then on.
func (a Agent) handsOver(msgs []model.Message) bool {
	if a.history > len(msgs) {
		return false
	}
	asked := map[string]bool{} // each draft's approval card, by its call
	after := map[string]bool{} // each card shown after the yes that ends the wait, by its call
	waits := false
	for _, m := range msgs[a.history:] {
		for _, b := range m.Blocks {
			switch b.Kind {
			case model.ToolUse:
				var c struct {
					Type  string `json:"type"`
					Draft string `json:"draft"`
				}
				if b.Tool != show.Name || json.Unmarshal(b.Input, &c) != nil {
					continue
				}
				step := c.Type == "sign_in" || c.Type == "approval" && c.Draft == ""
				asked[b.CallID] = c.Type == "approval" && c.Draft != ""
				after[b.CallID] = waits && !step && slices.Contains(show.Answerable, c.Type)
			case model.ToolResult:
				if b.IsError || b.State != "" {
					continue
				}
				if asked[b.CallID] && show.SaysApproved(b.Result) {
					waits = true
				} else if after[b.CallID] {
					waits = false
				}
			case model.Text:
				if m.Role == model.User && strings.HasPrefix(b.Text, SteerNote) {
					waits = false
				}
			}
		}
	}
	return waits
}
