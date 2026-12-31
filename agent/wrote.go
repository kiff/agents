package agent

import (
	"encoding/json"
	"maps"
	"slices"
	"strings"

	"github.com/kiff/agents/currency"
	"github.com/kiff/agents/model"
	"github.com/kiff/agents/tool"
	"github.com/kiff/agents/tool/show"
)

// wroteIn is what the person wrote in the chat msgs hold (tool.Wrote): their messages' text, and what they answered on the
// cards show drew, in the card's words for a choice and in their own where they wrote. What the model wrote, a card's
// choices they didn't take included, is none of it.
func wroteIn(msgs []model.Message) string {
	return personIn(msgs, func(t model.Theirs) string { return t.Wrote + "\n" + t.Gave })
}

// typedIn is wroteIn without the choices they picked, whose words are the model's: their messages, and what they wrote on a
// card themselves (tool.WithTyped).
func typedIn(msgs []model.Message) string {
	return personIn(msgs, func(t model.Theirs) string { return t.Wrote })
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

// AnsweredTheirs is what of an answer is the person's own. The chat's record keeps the answer (AnsweredBody), and a later
// message of the chat reads it there, since the card's own call is gone by then. What they wrote instead of answering is a
// message of its own.
func AnsweredTheirs(b AnsweredBody) model.Theirs {
	if b.AnsweredBy != "" {
		return model.Theirs{}
	}
	return model.Theirs{Wrote: Unforged(ownIn(b.Answer)), Chose: Unforged(b.Chose), Gave: Unforged(b.Words)}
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
	cards := map[string]json.RawMessage{}
	for _, m := range msgs {
		for _, bl := range m.Blocks {
			switch {
			case bl.Kind == model.ToolUse && bl.Tool == show.Name:
				cards[bl.CallID] = bl.Input
			case bl.Kind == model.ToolResult && !bl.IsError:
				var a show.Answered
				if json.Unmarshal([]byte(bl.Result), &a) == nil && a.AnsweredBy == "" {
					picks(cards[bl.CallID], a.Answer, of)
				}
			}
		}
	}
}

// picks is each option that answer picked on card's questions, as the card had it.
func picks(card, answer json.RawMessage, of func(show.Question, show.Option)) {
	var c struct {
		Questions []show.Question `json:"questions"`
	}
	var picked map[string]show.QuestionAnswer
	if json.Unmarshal(card, &c) != nil || json.Unmarshal(answer, &picked) != nil {
		return
	}
	for _, q := range c.Questions {
		p := picked[q.ID]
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

// ownerSays opens the person's own words in a message that tafs cloud put something in front of, such as what a taf has today.
const ownerSays = "\nThe owner says:"

// knock opens a message whose person answered somebody at a door: their words, an empty line, then what that somebody wrote.
const knock = "[door knock "

// openings are how each message begins that tafs cloud wrote something into (kiff/tafs, ownerWords). Both repositories keep the
// same list, with what's its person's part of each (testdata/message-openings.json).
var openings = []string{knock, change, "[tafs coach lines]", "[did this happen ", "[tafs connections]", "[ran out]",
	"[tafs language]", "[tafs time zone]", "[tafs usage]", "[tafs start]", "[tafs page read]"}

// change opens a message about a change to a taf, which has that taf's Cards before its person's words.
const change = "[improve taf "

// Said is what of a message is its person's own, taken as the message comes in: a block that holds several is then theirs
// alone, wherever in it one of tafs cloud's openings stands.
func Said(text string) model.Theirs {
	t := model.Theirs{Wrote: ownPart(text)}
	if strings.HasPrefix(text, change) {
		t.Gave = signedOn(text)
	}
	return t
}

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
func gaveIn(msgs []model.Message) string { return wroteIn(msgs) + signedIn(msgs) }

// limitsSigned follows "[improve taf <id>" on that same line, before each limit its person signed: "100.50 EUR; 3 calls".
const limitsSigned = "] Limits its owner signed: "

// signedOn are the sums on the Cards that a change to a taf opens with, as a person writes them: the ones on its first line, the one
// line that nobody else writes on. An opening without them is one from before tafs cloud wrote them there, with its Cards' own fields.
func signedOn(text string) string {
	var b strings.Builder
	first, _, _ := strings.Cut(text, "\n")
	if _, limits, ok := strings.Cut(first, limitsSigned); ok {
		for l := range strings.SplitSeq(limits, "; ") {
			if !strings.HasSuffix(l, " calls") {
				b.WriteString(l + "\n")
			}
		}
		return b.String()
	}
	before, _, _ := strings.Cut(text, ownerSays)
	for line := range strings.Lines(before) {
		if card, ok := strings.CutPrefix(line, `- {"id":`); ok {
			for _, a := range currency.Sums([]byte(`{"id":` + card)) {
				b.WriteString(a + "\n")
			}
		}
	}
	return b.String()
}

// signedIn are the figures of what the taf's person signed, in KIFF's own words for a Card it was asked for (kiff_card).
func signedIn(msgs []model.Message) string {
	var b strings.Builder
	calls := map[string]string{}
	for _, m := range msgs {
		for _, bl := range m.Blocks {
			switch {
			case bl.Kind == model.ToolUse:
				calls[bl.CallID] = bl.Tool
			case bl.Kind == model.ToolResult && !bl.IsError && strings.HasSuffix(calls[bl.CallID], "kiff_card"):
				for line := range strings.Lines(bl.Result) {
					if _, said, ok := strings.Cut(line, ", as its owner signed it: "); ok && strings.HasPrefix(line, "Card ") {
						b.WriteString(said)
					}
				}
			}
		}
	}
	return b.String()
}

// choseIn are the words of each way the person picked in msgs on a question that offered more than one (tool.WithChose).
func choseIn(msgs []model.Message) string {
	return personIn(msgs, func(t model.Theirs) string { return t.Chose })
}

// choseOf are the words of what answer picked on card, where a question offered more than one way: the option's as it was
// sent, by the value they picked. A confirm puts one thing to them, so a yes to it is no such pick.
func choseOf(card, answer json.RawMessage) string {
	var b strings.Builder
	picks(card, answer, func(q show.Question, o show.Option) {
		if len(q.Options) > 1 {
			b.WriteString(o.Label + "\n" + o.Description + "\n")
		}
	})
	return b.String()
}

// personIn is what of says of all that's the person's in msgs: of each block that whoever made it marked, and of each answer
// to a card of this run.
func personIn(msgs []model.Message, of func(model.Theirs) string) string {
	var b strings.Builder
	cards := map[string]json.RawMessage{}
	for _, m := range msgs {
		for _, bl := range m.Blocks {
			theirs := bl.Theirs
			switch card, shown := cards[bl.CallID]; {
			case bl.Kind == model.ToolUse && bl.Tool == show.Name:
				cards[bl.CallID] = bl.Input
			case bl.Kind == model.ToolResult && shown && !bl.IsError:
				var a show.Answered
				if json.Unmarshal([]byte(bl.Result), &a) == nil {
					theirs = AnsweredTheirs(AnsweredBody{Answer: a.Answer, Words: a.Words, Chose: choseOf(card, a.Answer), AnsweredBy: a.AnsweredBy})
				}
			}
			if said := of(theirs); strings.TrimSpace(said) != "" {
				b.WriteString(said + "\n")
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

// givenIn is every text the agent was given in msgs (tool.WithGiven): what each turn that isn't its own says, a card's answer
// among them, and each tool's result as it was read, even one cleared since.
func givenIn(msgs []model.Message) string {
	var b strings.Builder
	for _, m := range msgs {
		for _, bl := range m.Blocks {
			text := bl.Text
			switch {
			case bl.Kind == model.ToolResult:
				text = wasRead(bl)
			case m.Role == model.Assistant:
				continue
			}
			if text = strings.TrimSpace(text); text != "" {
				b.WriteString(text + "\n")
			}
		}
	}
	return b.String()
}
