package agent

import (
	"encoding/json"
	"slices"
	"strings"

	"github.com/kiff/agents/model"
	"github.com/kiff/agents/tool"
	"github.com/kiff/agents/tool/show"
)

// wroteIn is what the person wrote in the chat msgs hold (tool.Wrote): their messages' text, and what they answered on the
// cards show drew, in the card's words for a choice and in their own where they wrote. What the model wrote, a card's
// choices they didn't take included, is none of it.
func wroteIn(msgs []model.Message) string {
	return personIn(msgs, func(a show.Answered) string { return a.Words + "\n" + a.Wrote })
}

// typedIn is wroteIn without the choices they picked, whose words are the model's: their messages, and what they wrote on a
// card themselves (tool.WithTyped).
func typedIn(msgs []model.Message) string {
	return personIn(msgs, func(a show.Answered) string {
		own := a.Wrote
		var qs map[string]show.QuestionAnswer
		if json.Unmarshal(a.Answer, &qs) == nil {
			for _, q := range qs {
				if q.Own != nil {
					own += "\n" + *q.Own
				}
			}
		}
		return own
	})
}

// pickedIn are the choices the person made in msgs between a tool that goes by itself and one that asks (tool.WithPicked): on
// a question that named its tools and offered both. What an option means is read from the card as it was sent, by the value
// they picked, and never from its words.
func pickedIn(msgs []model.Message) (out []tool.Picked) {
	asked := map[string][]show.Question{}
	for _, m := range msgs {
		for _, bl := range m.Blocks {
			switch {
			case bl.Kind == model.ToolUse && bl.Tool == show.Name:
				var c struct {
					Questions []show.Question `json:"questions"`
				}
				if json.Unmarshal(bl.Input, &c) == nil {
					asked[bl.CallID] = c.Questions
				}
			case bl.Kind == model.ToolResult && !bl.IsError:
				var a show.Answered
				var picks map[string]show.QuestionAnswer
				if json.Unmarshal([]byte(bl.Result), &a) != nil || a.AnsweredBy != "" || json.Unmarshal(a.Answer, &picks) != nil {
					continue
				}
				for _, q := range asked[bl.CallID] {
					if p := picks[q.ID]; p.Value != nil {
						if o := slices.IndexFunc(q.Options, func(o show.Option) bool { return o.Value == *p.Value }); o >= 0 && q.BothWays() {
							out = append(out, tool.Picked{Tools: q.Tools, EachCall: q.Options[o].EachCall})
						}
					}
				}
			}
		}
	}
	return out
}

func personIn(msgs []model.Message, answered func(show.Answered) string) string {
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
					b.WriteString(answered(a) + "\n")
				}
			}
		}
	}
	return b.String()
}

// earlierIn is what the tool of that name answered in msgs, oldest first, without its refusals (tool.WithEarlier).
func earlierIn(msgs []model.Message, name string) (out []string) {
	calls := map[string]bool{}
	for _, m := range msgs {
		for _, bl := range m.Blocks {
			switch {
			case bl.Kind == model.ToolUse && bl.Tool == name:
				calls[bl.CallID] = true
			case bl.Kind == model.ToolResult && calls[bl.CallID] && !bl.IsError:
				out = append(out, bl.Result)
			}
		}
	}
	return out
}
