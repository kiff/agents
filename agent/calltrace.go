package agent

import (
	"encoding/json"
	"slices"
	"sort"
	"unicode/utf8"

	"github.com/kiff/agents/model"
	"github.com/kiff/agents/scrub"
	"github.com/kiff/agents/session"
	"github.com/kiff/agents/tool"
)

// Trace is what a kept call trace holds of each call (session.CallTrace), by the tool's name: Whole are the tools
// whose input and result are kept as they were, Inputs those whose input is kept but whose result is only its size.
// Any other tool keeps its input's field names, its result's size, and whether it failed, never a failure's words. A definition names only tools whose content is
// its own, never a read of a company's data in Whole: what's kept outlives the run.
type Trace struct {
	Whole  []string `json:"whole,omitempty"`
	Inputs []string `json:"inputs,omitempty"`
}

// recordTrace records call's trace, scrubbed by trace. The recording's policy decides whether it's kept at all: with
// no rule for session.CallTrace, nothing is written. An input argument the tool's schema marks write-only stays
// hidden, as on a Called line.
func recordTrace(rec *session.Recording, trace Trace, t tool.Tool, call model.Block, result tool.Result) error {
	// A vendor's tool (its gateway name is its vendor's) keeps its field names only, whatever the trace lists: its input
	// and answer are a company's data. Checked each call, since KIFF's gateway adds a vendor's tools mid-conversation.
	vendor := tool.VendorOf(t) != ""
	whole := !vendor && slices.Contains(trace.Whole, call.Tool)
	kept := whole || !vendor && slices.Contains(trace.Inputs, call.Tool)
	b := session.CallTraceBody{CallID: call.CallID, Tool: call.Tool, IsError: result.IsError}
	// What's kept outlives the run: an address, a number or a secret-shaped string is masked wherever it is (scrub).
	s := scrub.New()
	if kept {
		input := call.Input
		if t != nil {
			input = withoutWriteOnly(t.Spec().InputSchema, input)
		}
		masked, err := s.Raw(input)
		if err != nil {
			// Input that isn't JSON is kept as its field names would be: none.
			masked = nil
		}
		b.Input = masked
	} else {
		for _, f := range fieldsOf(call.Input) {
			b.Fields = append(b.Fields, s.Text(f))
		}
	}
	if whole {
		b.Result = s.Text(result.Text)
	} else {
		b.ResultBytes = len(result.Text)
	}
	// A failure's words only for a tool the trace keeps: any other's error is recorded as what it is, never its words,
	// since a vendor's error can carry a customer's name that no mask finds.
	if result.IsError && kept {
		// Masked, then cut: a cut inside a value would leave a piece no pattern matches.
		b.Error = cutText(s.Text(result.Text), CalledInputMax)
	}
	return rec.Record(session.CallTrace, b)
}

// fieldsOf is an input's top-level field names, sorted: none for input that isn't an object.
func fieldsOf(input json.RawMessage) []string {
	var in map[string]json.RawMessage
	if json.Unmarshal(input, &in) != nil {
		return nil
	}
	out := make([]string, 0, len(in))
	for k := range in {
		out = append(out, k)
	}
	sort.Strings(out)
	return out
}

// cutText is s within max bytes, cut on a rune boundary.
func cutText(s string, max int) string {
	if len(s) <= max {
		return s
	}
	cut := max
	for cut > 0 && !utf8.RuneStart(s[cut]) {
		cut--
	}
	return s[:cut] + "…"
}
