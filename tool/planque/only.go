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
	if words, ok := baseDescription(t.only); ok {
		s.Description = words
	}
	return s
}

func must(b []byte, err error) []byte {
	if err != nil {
		panic(err)
	}
	return b
}

// wayOfKind is the operation a connection of each kind (planque's list) was made by, beyond an app found by search: a
// provider's app is none. A kind with no entry here can't be told, and a reuse of it is refused: one planque adds later
// fails closed until it has its way.
var wayOfKind = map[string]string{"provider": "", "vendor_sign_in": "server", "key": "api", "browser": "browser"}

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
	if err != nil || json.Unmarshal(raw, &list) != nil || list.Grants == nil {
		return "", &tool.Result{Text: "the account's connections couldn't be read, so the sign-in to reuse can't be told: nothing was sent", IsError: true}
	}
	for _, g := range list.Grants {
		if g.ID != id {
			continue
		}
		way, known := wayOfKind[g.Kind]
		if !known {
			return "", &tool.Result{Text: "the sign-in to reuse is of a kind this tool can't tell, so it isn't reused: nothing was sent", IsError: true}
		}
		return way, nil
	}
	return "", &tool.Result{Text: "reuse names no connection on the account's list: grants lists them", IsError: true, Code: tool.CodeCoachRequest}
}

// The base's words: what an agent given some of planque's operations is told of the tool, written anew beside what every
// other agent is told (spec), never cut from it. Each says an operation's shape, what its answer holds and what the tool
// refuses: nothing a capable model would do right without, no job, app or sentence of a try, and nothing KIFF holds. An
// agent given an operation with none written here is told today's words whole.

// baseOpening opens the base's words.
const baseOpening = "Connect a taf to the apps its job needs, and follow each connection. planque keeps the sign-in: you never see a " +
	"token, and never ask for a key, a password or a code. Asking gives the taf nothing until the owner approves. Each " +
	"answer says the rest where it matters: read its next, note, choosing and buying before your next step."

// baseWords are each operation's.
var baseWords = map[string]string{
	"grants": "grants with no agent lists every connection on the account, with its agent and its kind; grants {agent} a taf's own.",
	"search": "search {q} finds tools across apps, with each app's state and the guides of the first ones. needs_setup can't be connected yet.",
	"guide":  "guide {entry} reads an app's guide.",
	"request": "request {entry} (as search gave it, with uses) or {reuse} (a connected grant's id), with taf_name and name (a new taf's; " +
		"the answer's agent is its id from then on) or agent (an id already made). A taf has one connection per vendor, and someone " +
		"signed in to an app reuses it; new_sign_in: true asks for another account at the app. The owner is shown nothing for the " +
		"tools yet: the taf's draft comes next, and its one approval connects every app of the job.",
	"catalog":  "catalog {grant} lists a connected app's tools, and {grant, q} searches them.",
	"tools":    "tools {grant, tools} sets the taf's tools: for a taf that has the app, only those to add.",
	"read":     "read {grant, tool, arguments} is one of the setup_reads, read-only, once the owner approved it.",
	"status":   "status {grant}: pending, approved, signed_in, listed (signed in, no tools given yet), connected (the tools are in KIFF), failed (with a reason) or disconnected. Only connected means the taf can use the tools. declared: true means they wait in KIFF for the approval of the taf's draft.",
	"withdraw": "withdraw {grant} ends a request the owner turned down in words.",
}

// baseClosing closes the base's words.
const baseClosing = "A refusal says what the request lacks."

// baseDescription is the base's words for the operations given, in the tool's order, or false where any has none.
func baseDescription(given []string) (string, bool) {
	parts := []string{baseOpening}
	for _, op := range Operations {
		if !slices.Contains(given, op) {
			continue
		}
		w, ok := baseWords[op]
		if !ok {
			return "", false
		}
		parts = append(parts, w)
	}
	return strings.Join(append(parts, baseClosing), "\n"), true
}
