package drafts

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"regexp"

	"github.com/kiff/agents/drafts"
	"github.com/kiff/agents/drafts/kiffapi"
	"github.com/kiff/agents/model"
	"github.com/kiff/agents/tool"
)

// DomainName is the tool that saves a standard domain's draft by its slug.
const DomainName = "kiff_domain_draft"

// domainSlug is a standard domain's slug, as KIFF's catalogue names it.
var domainSlug = regexp.MustCompile(`^[a-z0-9][a-z0-9-]{0,63}$`)

// DomainTool saves one of KIFF's standard domains (refunds, invoices, the
// support desk) as the account's domain draft, by its slug and nothing else:
// KIFF writes the domain from its own catalogue, never from words Coach sends,
// and it grants nothing until the person reads and activates it.
type DomainTool struct {
	kiff drafts.DomainDrafter
	key  string
}

// NewDomain returns the domain draft tool for the agent whose KIFF key is key;
// nil when the service's KIFF can't save one.
func NewDomain(svc *drafts.Service, key string) *DomainTool {
	d, ok := svc.KIFF.(drafts.DomainDrafter)
	if !ok {
		return nil
	}
	return &DomainTool{kiff: d, key: key}
}

func (t *DomainTool) Access() tool.Access { return tool.Own }
func (t *DomainTool) Gateway() bool       { return false }

func (t *DomainTool) Spec() model.ToolSpec {
	return model.ToolSpec{
		Name: DomainName,
		Description: "Save one of KIFF's standard domains as the account's domain draft, by its slug (template), as the pick-a-domain skill names it. " +
			"KIFF writes the domain from its own catalogue, never from your words, in the account's own currency. It grants nothing until the person reads it " +
			"and activates it with their signature. Returns KIFF's own lines for what it would hold, to show the person as they are; or why it wasn't saved.",
		InputSchema: json.RawMessage(`{"type":"object","properties":{` +
			`"template":{"type":"string","description":"the standard domain's slug, as KIFF's catalogue names it"}},` +
			`"required":["template"],"additionalProperties":false}`),
	}
}

func (t *DomainTool) Call(ctx context.Context, input json.RawMessage) (tool.Result, error) {
	var in struct {
		Template string `json:"template"`
	}
	dec := json.NewDecoder(bytes.NewReader(input))
	dec.DisallowUnknownFields()
	if err := dec.Decode(&in); err != nil || !domainSlug.MatchString(in.Template) {
		return tool.Result{Text: "the input must be {template: <a standard domain's slug>}, nothing else: KIFF writes the domain from its own catalogue", IsError: true, Code: tool.CodeCoachRequest}, nil
	}
	d, err := t.kiff.DomainDraft(ctx, t.key, in.Template)
	var refused *kiffapi.Error
	if errors.As(err, &refused) && refused.Status < 500 {
		// KIFF's own words: a person's open draft, an unknown slug, a currency it can't name.
		return tool.Result{Text: "not saved: " + refused.Message, IsError: true}, nil
	}
	if err != nil {
		return tool.Result{}, err
	}
	out, _ := json.Marshal(map[string]any{"saved": true, "digest": d.Digest, "prepared_by": d.PreparedBy,
		"lines": d.Lines, "lines_error": d.LinesError, "issues": d.Issues})
	return tool.Result{Text: string(out)}, nil
}
