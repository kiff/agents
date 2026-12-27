package agent

import (
	"encoding/json"
	"maps"
	"slices"
	"strings"

	"github.com/kiff/agents/currency"
	"github.com/kiff/agents/model"
	"github.com/kiff/agents/tool"
	"github.com/kiff/agents/tool/drafts"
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
	return personIn(msgs, func(a show.Answered) string { return a.Wrote + "\n" + ownIn(a.Answer) })
}

// ownIn are the person's own words in a card's answer: what they wrote on a question in place of a choice.
func ownIn(answer json.RawMessage) string {
	var qs map[string]show.QuestionAnswer
	if json.Unmarshal(answer, &qs) != nil {
		return ""
	}
	var own []string
	for _, id := range slices.Sorted(maps.Keys(qs)) {
		if o := qs[id].Own; o != nil {
			own = append(own, *o)
		}
	}
	return strings.Join(own, "\n")
}

// AnsweredOwn are the person's own words in an answer the chat's record keeps (AnsweredBody): a later message of the chat reads
// them there, since the card's own call is gone by then. What they wrote instead of answering is a message of its own.
func AnsweredOwn(b AnsweredBody) string {
	if b.AnsweredBy != "" {
		return ""
	}
	return Unforged(ownIn(b.Answer))
}

// pickedIn are the choices the person made in msgs between a tool that goes by itself and one that asks (tool.WithPicked): on
// a question that named its tools and offered both. What an option means is read from the card as it was sent, by the value
// they picked, and never from its words.
func pickedIn(msgs []model.Message) (out []tool.Picked) {
	eachPick(msgs, func(q show.Question, o show.Option) {
		if q.BothWays() && !q.Multi {
			out = append(out, tool.Picked{Tools: q.Tools, EachCall: o.EachCall})
		}
	})
	return out
}

// eachPick is each option the person picked in msgs, one of a question or several, with its question as it was sent.
func eachPick(msgs []model.Message, of func(show.Question, show.Option)) {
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
					p := picks[q.ID]
					values := p.Values
					if p.Value != nil {
						values = append(values, *p.Value)
					}
					for _, v := range values {
						if o := slices.IndexFunc(q.Options, func(o show.Option) bool { return o.Value == v }); o >= 0 {
							of(q, q.Options[o])
						}
					}
				}
			}
		}
	}
}

// ownerSays opens the person's own words in a message that tafs cloud put something in front of, such as what a taf has today.
const ownerSays = "\nThe owner says:"

// knock opens a message whose person answered somebody at a door: their words, an empty line, then what that somebody wrote.
const knock = "[door knock "

// openings are how each message begins that tafs cloud wrote something into (kiff/tafs, ownerWords). Both repositories keep the
// same list, with what's its person's part of each (testdata/message-openings.json).
var openings = []string{knock, "[improve taf ", "[tafs coach lines]", "[did this happen ", "[tafs connections]", "[ran out]",
	"[tafs language]", "[tafs time zone]", "[tafs usage]", "[tafs start]", "[tafs page read]"}

// ownPart is what its person wrote of a message, as the chat shows it to them: all of it, or their part where tafs cloud opened it,
// and nothing where that has none. The rest is no word of theirs: figures in a Card's units, or a stranger's message.
func ownPart(text string) string {
	if !slices.ContainsFunc(openings, func(o string) bool { return strings.HasPrefix(text, o) }) {
		return text
	}
	if strings.HasPrefix(text, knock) {
		text, _, _ = strings.Cut(text, "\n\n")
		_, own, _ := strings.Cut(text, "] The owner says:")
		return strings.TrimSpace(own)
	}
	if i := strings.LastIndex(text, ownerSays); i >= 0 {
		return strings.TrimSpace(text[i+len(ownerSays):])
	}
	return ""
}

// gaveIn is every text in msgs that a figure of the person's may stand in (tool.WithGave).
func gaveIn(msgs []model.Message) string {
	return personIn(msgs, func(a show.Answered) string { return a.Words + "\n" + a.Wrote }) + signedIn(msgs)
}

// signedIn are the figures of what the taf's person signed, as a person writes them: on the Cards that a change to a taf opens
// with, in KIFF's own words for a Card it was asked for (kiff_card), and in what KIFF says that a change leaves out.
func signedIn(msgs []model.Message) string {
	var b strings.Builder
	calls := map[string]string{}
	for _, m := range msgs {
		for _, bl := range m.Blocks {
			switch {
			case bl.Kind == model.ToolUse:
				calls[bl.CallID] = bl.Tool
			case bl.Kind == model.Text && m.Role == model.User && strings.HasPrefix(bl.Text, "[improve taf "):
				before, _, _ := strings.Cut(bl.Text, ownerSays)
				for line := range strings.Lines(before) {
					if card, ok := strings.CutPrefix(line, `- {"id":`); ok {
						for _, a := range currency.Sums([]byte(`{"id":` + card)) {
							b.WriteString(a + "\n")
						}
					}
				}
			case bl.Kind == model.ToolResult && !bl.IsError && strings.HasSuffix(calls[bl.CallID], "kiff_card"):
				for line := range strings.Lines(bl.Result) {
					if _, said, ok := strings.Cut(line, ", as its owner signed it: "); ok && strings.HasPrefix(line, "Card ") {
						b.WriteString(said)
					}
				}
			case bl.Kind == model.ToolResult && !bl.IsError && calls[bl.CallID] == drafts.Name:
				var d struct {
					LeftOut []struct {
						Limit struct{ Amount string } `json:"limit"`
					} `json:"left_out"`
				}
				_ = json.NewDecoder(strings.NewReader(bl.Result)).Decode(&d)
				for _, l := range d.LeftOut {
					b.WriteString(l.Limit.Amount + "\n")
				}
			}
		}
	}
	return b.String()
}

// choseIn are the words of each way the person picked in msgs on a question that offered more than one (tool.WithChose): the
// option's as it was sent, by the value they picked. A confirm puts one thing to them, so a yes to it is no such pick.
func choseIn(msgs []model.Message) string {
	var b strings.Builder
	eachPick(msgs, func(q show.Question, o show.Option) {
		if len(q.Options) > 1 {
			b.WriteString(o.Label + "\n" + o.Description + "\n")
		}
	})
	return b.String()
}

func personIn(msgs []model.Message, answered func(show.Answered) string) string {
	var b strings.Builder
	cards := map[string]bool{}
	for _, m := range msgs {
		for _, bl := range m.Blocks {
			switch {
			case bl.Kind == model.Text && bl.Wrote != "":
				b.WriteString(ownPart(bl.Wrote) + "\n")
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
