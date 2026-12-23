package agent

import (
	"encoding/json"
	"strings"

	"github.com/kiff/agents/model"
	"github.com/kiff/agents/tool/show"
)

// wroteIn is what the person wrote in the chat msgs hold (tool.Wrote): their messages' text, and what they answered on the
// cards show drew, in the card's words for a choice and in their own where they wrote. What the model wrote, a card's
// choices they didn't take included, is none of it.
func wroteIn(msgs []model.Message) string {
	var b strings.Builder
	cards := map[string]bool{}
	for _, m := range msgs {
		for _, bl := range m.Blocks {
			switch {
			case bl.Kind == model.Text && m.Role == model.User:
				b.WriteString(bl.Text + "\n")
			case bl.Kind == model.ToolUse && bl.Tool == show.Name:
				cards[bl.CallID] = true
			case bl.Kind == model.ToolResult && cards[bl.CallID] && !bl.IsError:
				var a show.Answered
				if json.Unmarshal([]byte(bl.Result), &a) == nil && a.AnsweredBy == "" {
					b.WriteString(a.Words + "\n" + a.Wrote + "\n")
				}
			}
		}
	}
	return b.String()
}
