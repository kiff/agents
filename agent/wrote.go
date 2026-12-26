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

// answeredIn is typedIn with what they picked on a question's card (tool.WithAnswered): of the cards, only a questions card is
// answered by question. An approval's yes, or a confirm's, is to all that stood on it.
func answeredIn(msgs []model.Message) string {
	return personIn(msgs, func(a show.Answered) string {
		var qs map[string]show.QuestionAnswer
		if json.Unmarshal(a.Answer, &qs) == nil && len(qs) > 0 {
			return a.Words + "\n" + a.Wrote
		}
		return a.Wrote
	})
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
