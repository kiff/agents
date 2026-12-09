package agent

import (
	"encoding/json"
	"slices"
	"strings"
	"unicode"
	"unicode/utf8"

	"github.com/kiff/agents/model"
	"github.com/kiff/agents/tool"
)

// The marks of where a value a browser act types came from, as KIFF reads them (tool.WithProvenance), named as in
// kiff/tafs vectors/protect-categories.json:
//   - FromRequest: the whole value is in the person's own words in this run (Agent.Said);
//   - FromRecords: otherwise, the whole value is in a tool result this run has in view;
//   - FromUnknown: anything else (a value the model composed, translated, shortened or joined, or one that
//     only partly matches).
//
// Only FromRequest can let KIFF take a typed value as staying on the site; the other two are data leaving, and
// a call with no mark is read as FromUnknown. A mark is decided by where the value appears, never by what it
// says: no word list, no per-site rule.
const (
	FromRequest = "request"
	FromRecords = "records"
	FromUnknown = "unknown"
)

// ProvenanceArg is the argument a model may write into a browser act's input that the runtime takes out: the
// mark is the runtime's, sent beside the arguments, never in them.
const ProvenanceArg = "provenance"

// maskMarks are what tafs cloud's masker writes in place of a secret (its page-secrets and codes masks, and
// the four dots of a value served masked): a value holding one had a secret taken out there, so it can't be
// the person's words as they typed them.
var maskMarks = []string{"[masked]", "••••"}

// browserAct reports whether t, called as name, is a browser act through KIFF (planque's browse_act, on any
// connection): the one tool whose steps type values onto a page.
func browserAct(t tool.Tool, name string) bool {
	if t == nil || !t.Gateway() {
		return false
	}
	return tool.VendorOf(t) == "browse_act" || strings.HasPrefix(name, "browse_act_")
}

// withoutProvenanceArg is input without a top-level ProvenanceArg the model wrote, decoded, so a key written
// with JSON escapes is the same key; input as it is when it has none, or isn't an object.
func withoutProvenanceArg(input json.RawMessage) json.RawMessage {
	var args map[string]json.RawMessage
	if json.Unmarshal(input, &args) != nil || args == nil {
		return input
	}
	if _, ok := args[ProvenanceArg]; !ok {
		return input
	}
	delete(args, ProvenanceArg)
	out, err := json.Marshal(args)
	if err != nil {
		return input
	}
	return out
}

// provenance is the mark of each value a browser act's input types, by the ref of the field it fills: nil
// when it types none. said are the person's own words (Agent.Said); seen are the tool results in view. Two
// steps that fill one ref carry the stricter mark.
func provenance(input json.RawMessage, said, seen []string) map[string]string {
	var act struct {
		Steps []map[string]json.RawMessage `json:"steps"`
	}
	if json.Unmarshal(input, &act) != nil {
		return nil
	}
	var marks map[string]string
	for _, st := range act.Steps {
		var ref, value string
		if json.Unmarshal(st["fill"], &ref) != nil || ref == "" {
			continue
		}
		// A sealed sign-in is filled from the owner's Chrome, never typed by the run: it has no value here, and
		// what isn't a string is no value either. Both are unknown.
		_ = json.Unmarshal(st["value"], &value)
		mark := markOf(value, said, seen)
		if marks == nil {
			marks = map[string]string{}
		}
		if have, ok := marks[ref]; !ok || strictness(mark) > strictness(have) {
			marks[ref] = mark
		}
	}
	return marks
}

// strictness orders the marks: unknown is the strictest, then records, then request.
func strictness(mark string) int {
	switch mark {
	case FromRequest:
		return 0
	case FromRecords:
		return 1
	}
	return 2
}

// markOf is where value came from: request when it's whole in one of said, records when it's whole in one of
// seen, unknown otherwise. An empty value, or one holding a mask's mark, is never request.
func markOf(value string, said, seen []string) string {
	v := fold(value)
	if strings.TrimSpace(v) == "" {
		return FromUnknown
	}
	masked := slices.ContainsFunc(maskMarks, func(m string) bool { return strings.Contains(value, m) })
	if !masked && slices.ContainsFunc(said, func(s string) bool { return wholeIn(v, fold(s)) }) {
		return FromRequest
	}
	if slices.ContainsFunc(seen, func(s string) bool { return wholeIn(v, fold(s)) }) {
		return FromRecords
	}
	return FromUnknown
}

// fold is s as values are matched: lower case, with each run of white space as one space and none at either
// end. Nothing else is normalized: a value written another way (another Unicode form, a full-width letter)
// doesn't match, and so is the strictest it could be.
func fold(s string) string {
	return strings.Join(strings.Fields(strings.ToLower(s)), " ")
}

// wholeIn reports whether v is in s on token edges: the rune before it and the one after it, where there are
// any, are neither a letter nor a digit, so "dune" isn't found in "dunes". A script written without spaces
// (Japanese, Chinese, Thai) rarely has such edges, so a value in it is seldom found: it asks, rather than
// guessing where a word ends.
func wholeIn(v, s string) bool {
	if v == "" {
		return false
	}
	for from := 0; from <= len(s)-len(v); {
		i := strings.Index(s[from:], v)
		if i < 0 {
			return false
		}
		at := from + i
		end := at + len(v)
		before, _ := utf8.DecodeLastRuneInString(s[:at])
		after, _ := utf8.DecodeRuneInString(s[end:])
		if (at == 0 || !wordRune(before)) && (end == len(s) || !wordRune(after)) {
			return true
		}
		_, size := utf8.DecodeRuneInString(s[at:])
		from = at + size
	}
	return false
}

func wordRune(r rune) bool { return unicode.IsLetter(r) || unicode.IsDigit(r) || unicode.IsMark(r) }

// seenIn is the text of every tool result in msgs: what the run has in view that a typed value may have come
// from (a result already cleared from view is a line saying so, and matches nothing).
func seenIn(msgs []model.Message) []string {
	var out []string
	for _, m := range msgs {
		for _, b := range m.Blocks {
			if b.Kind == model.ToolResult && b.Result != "" {
				out = append(out, b.Result)
			}
		}
	}
	return out
}
