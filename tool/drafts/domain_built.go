package drafts

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"

	"github.com/kiff/agents/drafts"
	"github.com/kiff/agents/drafts/kiffapi"
	"github.com/kiff/agents/model"
	"github.com/kiff/agents/tool"
)

// BuiltName is the tool that saves a domain KIFF writes from build-a-domain's
// walk.
const BuiltName = "kiff_domain_built"

// builtWalk is build-a-domain's walk as KIFF takes it: the thing the job acts
// on, its states in order, the actions with the states each is allowed from
// and the one it leads to, the actions that ask the person first, and the
// person's own names, by language. Nothing else: no slug, amount, limit or
// window, so Coach can't set a rule the walk didn't ask the person. KIFF
// checks the rest (an empty walk, identifiers, bounds, that every name words
// the domain).
type builtWalk struct {
	Thing   string                     `json:"thing"`
	States  []string                   `json:"states"`
	Actions []builtAction              `json:"actions"`
	Asks    []string                   `json:"asks"`
	Names   map[string]json.RawMessage `json:"names"`
}

type builtAction struct {
	Name string   `json:"name"`
	From []string `json:"from"`
	To   string   `json:"to,omitempty"`
}

// BuiltTool saves the domain KIFF writes from the person's answers to
// build-a-domain's walk as the account's domain draft. Coach sends the
// answers, never YAML; KIFF writes the domain, and it grants nothing until the
// person reads and activates it.
type BuiltTool struct {
	kiff drafts.DomainBuilder
	key  string
}

// NewBuilt returns the built domain tool for the agent whose KIFF key is key;
// nil when the service's KIFF can't save one.
func NewBuilt(svc *drafts.Service, key string) *BuiltTool {
	b, ok := svc.KIFF.(drafts.DomainBuilder)
	if !ok {
		return nil
	}
	return &BuiltTool{kiff: b, key: key}
}

func (t *BuiltTool) Access() tool.Access { return tool.Own }
func (t *BuiltTool) Gateway() bool       { return false }

func (t *BuiltTool) Spec() model.ToolSpec {
	return model.ToolSpec{
		Name: BuiltName,
		Description: "Save the domain the person built with you, as build-a-domain's walk asked it, as the account's domain draft. " +
			"Send their answers only: KIFF writes the domain from them, never from YAML or words of yours. It grants nothing until the person reads it " +
			"and activates it with their signature. Returns KIFF's own lines for what it would hold, for the person to agree to as they are, never your summary; " +
			"or why it wasn't saved, for you: ask the person again in your own words about the one thing KIFF named, never pasting its keys (names.<lang>, a state's identifier).",
		InputSchema: json.RawMessage(`{"type":"object","properties":{` +
			`"thing":{"type":"string","description":"the record the job acts on, in the person's words"},` +
			`"states":{"type":"array","items":{"type":"string"},"description":"the thing's states in order, each an identifier in capitals (REQUESTED)"},` +
			`"actions":{"type":"array","items":{"type":"object","properties":{` +
			`"name":{"type":"string","description":"an identifier in capitals (CONFIRM_BOOKING)"},` +
			`"from":{"type":"array","items":{"type":"string"},"description":"the states it's allowed from"},` +
			`"to":{"type":"string","description":"the state it leads to"}},"required":["name","from"],"additionalProperties":false}},` +
			`"asks":{"type":"array","items":{"type":"string"},"description":"the actions that ask the person first"},` +
			`"names":{"type":"object","description":"the person's own names, by language code: the thing, each state and each action, as build-a-domain asked them"}},` +
			`"required":["thing","states","actions","names"],"additionalProperties":false}`),
	}
}

func (t *BuiltTool) Call(ctx context.Context, input json.RawMessage) (tool.Result, error) {
	var walk builtWalk
	dec := json.NewDecoder(bytes.NewReader(input))
	dec.DisallowUnknownFields()
	// The walk's shape alone: what it holds is KIFF's to judge (readWalk), in
	// its own words.
	if err := dec.Decode(&walk); err != nil || dec.More() {
		return tool.Result{Text: "the input must be the walk's answers alone: {thing, states, actions: [{name, from, to}], asks, names}, nothing else: " +
			"KIFF writes the domain from them", IsError: true, Code: tool.CodeCoachRequest}, nil
	}
	if walk.Asks == nil {
		walk.Asks = []string{}
	}
	body, _ := json.Marshal(walk)
	d, err := t.kiff.DomainBuilt(ctx, t.key, body)
	var refused *kiffapi.Error
	if errors.As(err, &refused) && refused.Status < 500 {
		// KIFF's own words: a person's open draft, an identifier or a name it can't take, a language it can't word.
		return tool.Result{Text: "not saved: " + refused.Message, IsError: true}, nil
	}
	if err != nil {
		return tool.Result{}, err
	}
	out, _ := json.Marshal(map[string]any{"saved": true, "digest": d.Digest, "prepared_by": d.PreparedBy,
		"lines": d.Lines, "lines_error": d.LinesError, "issues": d.Issues})
	return tool.Result{Text: string(out)}, nil
}
