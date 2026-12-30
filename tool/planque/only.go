package planque

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"slices"
	"strings"

	"github.com/kiff/agents/model"
	"github.com/kiff/agents/tool"
)

// Operations are what a definition may give its agent of planque (tool.PlanqueOperations).
var Operations = tool.PlanqueOperations

// ways are request's operations named for the field that takes them.
var ways = tool.PlanqueWays

// fieldOps are the operations each input field is for: a field is offered with any of them, and else left out.
var fieldOps = map[string][]string{
	"server":      {"server"},
	"api":         {"api", "describe"},
	"browser":     {"browser"},
	"setup_reads": {"request", "reads_again"},
	"uses":        {"request"},
	"new_sign_in": {"request"},
	"reuse":       {"request"},
	"taf_name":    {"request"},
	"name":        {"request"},
	"agent":       {"request", "grants"},
	"tools":       {"request", "tools"},
	"profile":     {"tools"},
	"open_to":     {"request", "tools"},
	"q":           {"search", "catalog", "describe"},
	"apps":        {"search"},
	"cursor":      {"search", "catalog", "events"},
	"entry":       {"request", "events", "guide"},
	"tool":        {"catalog", "read"},
	"arguments":   {"read"},
	"grant":       {"status", "catalog", "tools", "read", "reads_again", "withdraw", "events"},
}

// Only is t offering the operations given alone: its schema has their actions and fields, and a call of any other is
// refused, with nothing sent. Each given is one of Operations.
func (t *Tool) Only(ops ...string) tool.Tool {
	c := *t
	c.only = slices.Clone(ops)
	return &c
}

// offers says whether t offers op.
func (t *Tool) offers(op string) bool { return t.only == nil || slices.Contains(t.only, op) }

// notOffered is the refusal of an operation t doesn't offer, naming those it does, or "" when it offers it.
func (t *Tool) notOffered(op string) string {
	if t.offers(op) {
		return ""
	}
	return fmt.Sprintf("%s isn't offered here: %s", op, strings.Join(t.only, ", "))
}

// onlySpec is s with the actions and fields of t's operations alone.
func (t *Tool) onlySpec(s model.ToolSpec) model.ToolSpec {
	if t.only == nil {
		return s
	}
	var top struct {
		Properties json.RawMessage `json:"properties"`
		Required   []string        `json:"required"`
	}
	if json.Unmarshal(s.InputSchema, &top) != nil {
		return s
	}
	d := json.NewDecoder(bytes.NewReader(top.Properties))
	if tk, err := d.Token(); err != nil || tk != json.Delim('{') {
		return s
	}
	var b bytes.Buffer
	b.WriteString(`{"type":"object","properties":{`)
	n := 0
	for d.More() {
		k, err := d.Token()
		if err != nil {
			return s
		}
		var v json.RawMessage
		if d.Decode(&v) != nil {
			return s
		}
		name, _ := k.(string)
		if ops, named := fieldOps[name]; named && !slices.ContainsFunc(ops, t.offers) {
			continue
		}
		if name == "action" {
			actions := slices.DeleteFunc(slices.Clone(Operations), func(op string) bool { return slices.Contains(ways, op) || !t.offers(op) })
			v = json.RawMessage(`{"type":"string","enum":` + string(must(json.Marshal(actions))) + `}`)
		}
		if n > 0 {
			b.WriteByte(',')
		}
		b.WriteString(string(must(json.Marshal(name))))
		b.WriteByte(':')
		b.Write(v)
		n++
	}
	b.WriteString(`},"required":` + string(must(json.Marshal(top.Required))) + `}`)
	s.InputSchema = json.RawMessage(b.Bytes())
	return s
}

func must(b []byte, err error) []byte {
	if err != nil {
		panic(err)
	}
	return b
}

// wayOfKind is the operation a connection of each kind (planque's list) was made by, beyond an app found by search:
// a provider's app is none.
var wayOfKind = map[string]string{"vendor_sign_in": "server", "key": "api", "browser": "browser"}

// reusedWay is the operation the account's connection id was made by, as planque lists it, so a reuse is held to the ways
// the agent was given: "" for a provider's app. A connection the list doesn't hold, or a list that can't be read, is refused.
func (t *Tool) reusedWay(ctx context.Context, path, id string) (string, *tool.Result) {
	raw, refused, err := t.do(ctx, "GET", path, nil)
	if refused != nil {
		return "", refused
	}
	var list struct {
		Grants []struct {
			ID   string `json:"id"`
			Kind string `json:"kind"`
		} `json:"grants"`
	}
	if err != nil || json.Unmarshal(raw, &list) != nil {
		return "", &tool.Result{Text: "the account's connections couldn't be read, so the sign-in to reuse can't be told: nothing was sent", IsError: true}
	}
	for _, g := range list.Grants {
		if g.ID == id {
			return wayOfKind[g.Kind], nil
		}
	}
	return "", &tool.Result{Text: "reuse names no connection on the account's list: grants lists them", IsError: true, Code: tool.CodeCoachRequest}
}
