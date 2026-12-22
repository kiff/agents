package main

import (
	"bytes"
	"cmp"
	"encoding/json"
	"fmt"
	"slices"
	"strconv"
	"strings"

	"github.com/kiff/agents/agent"
	"github.com/kiff/agents/drafts"
	"github.com/kiff/agents/session"
)

// planqueLines is what the transcript keeps of one of Setup's planque calls,
// or of planque's answer to one, so a read can say which answer showed Coach a
// name before it asked for it (Eval 48337502286: a held write asked for,
// whose name the transcript couldn't place, because it kept only calls
// carrying tools, cut at 240 characters, and only refusals).
//
//   - Every call, by its action, with its input on one line, and for a call
//     that names tools, the tools in full on a line of their own.
//   - describe's answer: the operations it listed, by name, and what it says
//     it held back. Never their arguments or titles.
//   - Every refusal: planque's by the action it refused, any other tool's as
//     before ("<tool> refused: …").
//   - Every kiff_draft call, by its action: how many Cards, each Card's
//     granted actions by name, and whether it carried lines and how many; and
//     its answer, accepted or refused, so a read sees the draft an approval
//     used (Eval 50071374481: a draft accepted without lines left no line).
//   - Each drafted grant's purchase rule, whole but for its personal fields,
//     on a line of its own, so a refusal that compares a pay grant's purchase
//     with the agreed rule can be read against what was drafted (bench 16,
//     21 Dec: the drafted purchase wasn't in the report). Buyer, addresses
//     and invoice are the test account's personal data: only which of their
//     fields are set.
//     Never the lines' words, the Cards' limits or the draft's id.
//
// actions keeps each call's action by its call, so its answer can be read as
// that action's.
func planqueLines(e session.Event, actions map[string]string) []string {
	switch e.Kind {
	case session.ToolCall:
		var b agent.ToolCallBody
		if json.Unmarshal(e.Body, &b) == nil && b.Tool == "kiff_draft" {
			return append([]string{draftLine(b.Input)}, draftPurchaseLines(b.Input)...)
		}
		if json.Unmarshal(e.Body, &b) != nil || b.Tool != "planque" {
			return nil
		}
		var in struct {
			Action string          `json:"action"`
			Tools  json.RawMessage `json:"tools"`
		}
		_ = json.Unmarshal(b.Input, &in)
		actions[b.CallID] = in.Action
		action := in.Action
		if action == "" {
			action = "(no action)"
		}
		lines := []string{"setup → planque " + action + ": " + oneLine(string(b.Input))}
		if t := strings.TrimSpace(string(in.Tools)); t != "" && t != "null" {
			lines = append(lines, "setup → planque "+action+" tools: "+compactJSON(in.Tools))
		}
		return lines
	case session.ToolResult:
		var b agent.ToolResultBody
		if json.Unmarshal(e.Body, &b) != nil {
			return nil
		}
		if b.Tool != "planque" {
			// Another tool's refusal, as the transcript always kept it.
			if b.IsError {
				return []string{b.Tool + " refused: " + oneLine(b.Text)}
			}
			if b.Tool == "kiff_draft" {
				return draftLines(b.FillsSkipped)
			}
			return nil
		}
		action := actions[b.CallID]
		if b.IsError {
			return []string{"planque refused " + cmp.Or(action, "a call") + ": " + oneLine(b.Text)}
		}
		if action != "describe" {
			return nil
		}
		return []string{describeLine(b.Text)}
	}
	return nil
}

// describeAnswer is what a read keeps of describe's answer: never the
// operations' arguments or titles, nor the description's servers.
type describeAnswer struct {
	Operations []struct {
		Name string `json:"name"`
	} `json:"operations"`
	Total   *int   `json:"total"`
	Matched *int   `json:"matched"`
	Held    string `json:"held"`
	More    string `json:"more"`
}

// describedNames are the operations describe's answer listed, by name; none
// for an answer that isn't its listing.
func describedNames(text string) []string {
	var ans describeAnswer
	if json.Unmarshal([]byte(text), &ans) != nil {
		return nil
	}
	names := make([]string, 0, len(ans.Operations))
	for _, o := range ans.Operations {
		names = append(names, o.Name)
	}
	return names
}

// describeLine is describe's answer on one line: the operations it listed by
// name, its total and what it matched, and what it says it held back.
func describeLine(text string) string {
	var ans describeAnswer
	if json.Unmarshal([]byte(text), &ans) != nil {
		return "planque describe answered something that isn't its listing"
	}
	names := describedNames(text)
	line := "planque describe listed " + strconv.Itoa(len(names)) + ": " + strings.Join(names, ", ")
	if ans.Total != nil {
		line += "; total " + strconv.Itoa(*ans.Total)
	}
	if ans.Matched != nil {
		line += "; matched " + strconv.Itoa(*ans.Matched)
	}
	if ans.Held != "" {
		line += "; held: " + oneLine(ans.Held)
	}
	if ans.More != "" {
		line += "; " + oneLine(ans.More)
	}
	return line
}

// compactJSON is raw on one line, whole: a request's tools are what a read
// compares against what planque listed, so nothing of them is cut.
func compactJSON(raw json.RawMessage) string {
	var b bytes.Buffer
	if err := json.Compact(&b, raw); err != nil {
		return strings.Join(strings.Fields(string(raw)), " ")
	}
	return b.String()
}

// draftLine is what the transcript keeps of one kiff_draft call: its action,
// each Card's granted actions by name, and whether lines came with them.
func draftLine(input json.RawMessage) string {
	var in struct {
		Action string `json:"action"`
		Cards  []struct {
			Grants []struct {
				Action string `json:"action"`
			} `json:"grants"`
		} `json:"cards"`
		Lines   []json.RawMessage `json:"lines"`
		NoTools bool              `json:"no_tools"`
	}
	if json.Unmarshal(input, &in) != nil {
		return "setup → kiff_draft: (input not readable)"
	}
	var cards []string
	for _, c := range in.Cards {
		var names []string
		for _, g := range c.Grants {
			names = append(names, g.Action)
		}
		cards = append(cards, "["+strings.Join(names, ", ")+"]")
	}
	lines := "no lines"
	if len(in.Lines) > 0 {
		lines = strconv.Itoa(len(in.Lines)) + " lines"
	}
	if in.NoTools {
		lines += ", no tools"
	}
	return "setup → kiff_draft " + cmp.Or(in.Action, "(no action)") + ": " + strconv.Itoa(len(in.Cards)) + " card(s) " + strings.Join(cards, " ") + "; " + lines
}

// draftPurchaseLines are one line per drafted grant that carries a purchase
// rule: the Card's place, the grant's action and the rule on one line, every
// personal field replaced by the names of the fields it sets, never values.
func draftPurchaseLines(input json.RawMessage) []string {
	var in struct {
		Cards []struct {
			Grants []struct {
				Action   string                     `json:"action"`
				Purchase map[string]json.RawMessage `json:"purchase"`
			} `json:"grants"`
		} `json:"cards"`
	}
	if json.Unmarshal(input, &in) != nil {
		return nil
	}
	var out []string
	for i, c := range in.Cards {
		for _, g := range c.Grants {
			if len(g.Purchase) == 0 {
				continue
			}
			p := map[string]json.RawMessage{}
			for k, v := range g.Purchase {
				p[k] = v
			}
			for k, v := range p {
				if personalField(k) {
					p[k] = setFields(v)
				}
			}
			b, _ := json.Marshal(p)
			out = append(out, "setup → kiff_draft card "+strconv.Itoa(i)+" "+cmp.Or(g.Action, "(no action)")+" purchase: "+string(b))
		}
	}
	return out
}

// personalField says whether a purchase rule's field holds a person's data:
// who buys, where it goes, who's invoiced. Only the rule's own terms (mode,
// ways, currency, categories, price_rule and the limits) print their values;
// any other field, a new one included, is masked, never printed.
func personalField(k string) bool {
	switch k {
	case "mode", "ways", "currency", "categories", "price_rule", "per_purchase", "per_day", "purchases_per_day":
		return false
	}
	return true
}

// setFields is personal data as the names of the fields it sets, sorted, with
// no value: `{"set":["city","line1"]}`; a list, each item so; anything else
// just `"set"`.
func setFields(raw json.RawMessage) json.RawMessage {
	var list []json.RawMessage
	if json.Unmarshal(raw, &list) == nil {
		out := make([]json.RawMessage, 0, len(list))
		for _, x := range list {
			out = append(out, setFields(x))
		}
		b, _ := json.Marshal(out)
		return b
	}
	var m map[string]any
	if json.Unmarshal(raw, &m) != nil {
		return json.RawMessage(`"set"`)
	}
	keys := make([]string, 0, len(m))
	for k, v := range m {
		if s, ok := v.(string); ok && strings.TrimSpace(s) == "" {
			continue
		}
		if v != nil {
			keys = append(keys, k)
		}
	}
	slices.Sort(keys)
	b, _ := json.Marshal(map[string][]string{"set": keys})
	return b
}

// maxSkipLines caps the lines one draft's skipped fills write, the rest counted in one line.
const maxSkipLines = 20

// draftLines is a kiff_draft answer as the transcript keeps it: accepted, then each fill KIFF skipped on its Cards
// (the result's recorded FillsSkipped, never its text), one line apiece with its condition, so a report counts them.
// Each name is one line (oneLine): a Card's id is the model's, echoed back by KIFF.
func draftLines(skipped json.RawMessage) []string {
	lines := []string{"kiff_draft accepted"}
	var fills []drafts.FillSkip
	if json.Unmarshal(skipped, &fills) != nil {
		return lines
	}
	for i, s := range fills {
		if i == maxSkipLines {
			lines = append(lines, fmt.Sprintf("KIFF skipped %d more fills", len(fills)-maxSkipLines))
			break
		}
		lines = append(lines, fmt.Sprintf("KIFF skipped a fill: %s on %s (%s)", oneLine(s.Fill), oneLine(s.Card), oneLine(s.Condition)))
	}
	return lines
}
