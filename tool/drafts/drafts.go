// Package drafts is the tool through which the setup agent submits a taf's
// KIFF draft: the taf's agent and the rules its owner was shown, from which
// KIFF writes its Cards (rules.go; kiff/agents#91). A draft grants nothing
// until the owner's phone confirms it, so this is an Own tool. KIFF
// answers with the draft's claim secret, which mints the taf's key: the tool
// keeps it sealed and the model never sees it (drafts.Service).
package drafts

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"slices"
	"strings"

	"github.com/kiff/agents/drafts"
	"github.com/kiff/agents/drafts/kiffapi"
	"github.com/kiff/agents/model"
	"github.com/kiff/agents/run"
	"github.com/kiff/agents/tool"
)

// Name is the tool's name, as the model sees it.
const Name = "kiff_draft"

// Tool submits drafts for one agent of one tenant.
type Tool struct {
	svc         *drafts.Service
	tenant, key string
	// granted, when set, says which agents planque holds a grant for, so a
	// draft for an agent with none is refused before KIFF sees it.
	granted tool.Granted
}

// CheckGrants has the tool refuse a draft for an agent planque holds no
// grant for (the setup agent's planque).
func (t *Tool) CheckGrants(g tool.Granted) { t.granted = g }

// grantLister is a planque that lists an agent's grants in every state, with
// their tools' KIFF names (planque.Tool.AgentGrantTools).
type grantLister interface {
	AgentGrantTools(ctx context.Context, agent string) ([]tool.GrantTools, error)
}

// comingStatus are the grant states on the way to connected: the owner's
// approval, sign-in, the tools' listing or their registering in KIFF
// (connecting, seconds from connected) is still to come. Any other state that
// isn't known to KIFF (failed, disconnected, ending) won't connect as it is.
var comingStatus = map[string]bool{"pending": true, "approved": true, "signed_in": true, "listed": true, "connecting": true}

// knownStatus are the grant states whose tools KIFF declares: connected, and
// needs_reconnect (the vendor ended the sign-in; the tools stay in KIFF, and
// the owner signs in again). So a rule for one of their tools is one KIFF can
// hold, and Coach is never told to request such a connection again.
var knownStatus = map[string]bool{"connected": true, "needs_reconnect": true}

// approvableStatus are the grant states whose approval still waits for the owner. A connection signed in with its tools not
// asked yet (listed), or on its way (connecting), has none to show.
var approvableStatus = map[string]bool{"pending": true, "approved": true, "signed_in": true, "needs_reconnect": true}

// revisionHint is what follows a draft KIFF marks as revising the Cards an agent works under. Its owner confirms it when
// they switch to the new version: approved before, it would change the Cards the taf runs on now. A connection the new
// version needs that still waits is approved all the same, with no draft: that yes gives the app and touches no Card.
func revisionHint(grants []tool.GrantTools) string {
	text := "\nThis draft revises Cards the taf works under now, so it's on no approval here: its owner confirms it when they switch to the new version. Next: "
	if _, waiting := liveGrants(grants); len(waiting) > 0 {
		each := make([]string, len(waiting))
		for i, g := range waiting {
			step := "approval"
			if g.Status == "needs_reconnect" {
				step = "sign_in" // its vendor ended the sign-in: nothing new to approve
			}
			each[i] = strings.TrimSpace(fmt.Sprintf("%s {grant: %q} %s", step, g.ID, g.Vendor))
		}
		text += "the connections that still wait, each with no draft (" + strings.Join(each, "; ") + "). Once they're connected, show the notice again with a rule for each of their tools the version uses, if it has none, and submit it. Then "
	}
	return text + "the result, with improves and this draft; with repoints too when it moves a version the owner is trying, never a second version."
}

// liveGrants are the connections that are connected, and those whose approval still waits for the owner.
func liveGrants(grants []tool.GrantTools) (connected, waiting []tool.GrantTools) {
	for _, g := range grants {
		switch {
		case g.ID == "":
		case g.Status == "connected":
			connected = append(connected, g)
		case approvableStatus[g.Status]:
			waiting = append(waiting, g)
		}
	}
	return connected, waiting
}

// next is what follows a draft KIFF took, for its answer to the model: nothing when planque can't say.
func (t *Tool) next(ctx context.Context, d drafts.Draft, connects bool) string {
	var grants []tool.GrantTools
	l, read := t.granted.(grantLister)
	if read {
		var err error
		grants, err = l.AgentGrantTools(ctx, d.AgentID)
		read = err == nil
	}
	if d.Revision {
		return revisionHint(grants)
	}
	if connects {
		return jobHint(grants, d.ID)
	}
	if !read {
		return ""
	}
	return approvalHint(grants, d.ID)
}

// withItsYes is what a new taf's approval says beside its Cards, and what follows it. The owner's yes comes back as "approved"
// alone, and a draft that's confirmed makes no taf by itself.
const withItsYes = " A job with a time has it on that approval, once or cron, as its result will, with asked, the owner's own words for it, or suggested where the time is your idea: the owner reads both before they sign. " +
	"With no time there, it starts nothing by itself, and its result is unscheduled. " +
	"Once it's approved, show the result with this draft: the taf isn't made before."

// jobHint is what follows a draft that names the taf's connections: one approval, of the draft, agrees to its Cards and
// connects them all. One that isn't signed in yet can't be named, so there's no rule for its tools either.
func jobHint(grants []tool.GrantTools, draft string) string {
	text := fmt.Sprintf("\nNext, below the rules notice of its Cards: approval {draft: %q}, once, with no grant. It agrees to every Card and connects the taf's apps, "+
		"so none of them has an approval of its own.", draft) + withItsYes
	var left []string
	for _, g := range grants {
		if g.ID != "" && approvableStatus[g.Status] && len(g.Connection) == 0 {
			left = append(left, strings.TrimSpace(g.ID+" "+g.Vendor))
		}
	}
	if len(left) > 0 {
		text += " Not in it, since the owner hasn't signed in or its tools aren't asked for: " + strings.Join(left, ", ") + ". If the job needs one, finish that first, then show the notice again with a rule for each of its tools the job uses, and submit it."
	}
	return text
}

// approvalHint says which approval a new taf's draft goes on, from planque's own list of
// the taf's connections, as tafs cloud reads them: an approval carries one
// connection's id, and a taf with two apps has two (22 Dec: an approval that
// named neither left the person with nothing to sign). An agent with no
// connection has a taf with no app, whose approval names its draft alone. Empty
// when its connections are all over (failed, disconnected).
func approvalHint(grants []tool.GrantTools, draft string) string {
	connected, waiting := liveGrants(grants)
	named := func(gs []tool.GrantTools) string {
		out := make([]string, len(gs))
		for i, g := range gs {
			out[i] = strings.TrimSpace(g.ID + " " + g.Vendor)
		}
		return strings.Join(out, ", ")
	}
	const next = "\nNext, below the rules notice of its Cards: "
	// An app with no tools yet has no rule, so this draft's approval can't carry it: it's finished first, and the notice goes
	// again with its rules, for one approval of the whole job. One the job does without leaves the draft as it is.
	var unfinished []tool.GrantTools
	waiting = slices.DeleteFunc(waiting, func(g tool.GrantTools) bool {
		if len(g.Names) == 0 {
			unfinished = append(unfinished, g)
		}
		return len(g.Names) == 0
	})
	if len(unfinished) > 0 {
		first := fmt.Sprintf("\nNot ready for the owner's yes: %s has no tools yet. Finish its sign-in and set its tools, then show the notice again with a rule for each the job uses, and submit it.", named(unfinished))
		if len(connected)+len(waiting) == 0 {
			return first
		}
		return first + " If the job does without it, it's ready." + approvalHint(append(connected, waiting...), draft)
	}
	switch {
	case len(grants) == 0:
		return next + fmt.Sprintf("approval {draft: %q}, with no grant: this taf has no app.", draft) + withItsYes
	case len(waiting) > 1:
		return next + fmt.Sprintf("the approvals of its keys and browsers that still wait (%s), each once: all but the last with no draft, and the last with draft %q, which carries every Card.", named(waiting), draft) + withItsYes
	case len(waiting) == 1:
		return next + fmt.Sprintf("approval {grant: %q, draft: %q}. That connection still waits, and its approval carries every Card.", waiting[0].ID, draft) + withItsYes
	case len(connected) > 0:
		return next + fmt.Sprintf("approval {grant: %q, draft: %q}, once. It covers every Card, over all the taf's connections (%s).", connected[0].ID, draft, named(connected)) + withItsYes
	}
	return ""
}

// New returns the draft tool for the agent whose KIFF key is key.
func New(svc *drafts.Service, tenant, key string) *Tool {
	return &Tool{svc: svc, tenant: tenant, key: key}
}

func (t *Tool) Access() tool.Access { return tool.Own }
func (t *Tool) Gateway() bool       { return false }

func (t *Tool) Spec() model.ToolSpec {
	return model.ToolSpec{
		Name: Name,
		Description: "Submit a taf's KIFF draft, made from the rules notice the owner was shown: submit {agent_id, label, notice}, with the notice's id. KIFF writes the taf's Cards from those rules, and you write none. " +
			"The rules are the whole of what the taf may do: for a change to a taf at work, the notice has all of its rules, and KIFF writes again only what changed. " +
			"The draft grants nothing until the owner confirms it on their phone. Its answer says what KIFF will do with each tool and what to show next: for a new taf, the approval it names, where one tap agrees to the rules and connects its apps; for a change to a taf at work, its result. " +
			"A rule KIFF can't hold is refused with every one named and what KIFF can hold: agree that with the owner, show the notice again, and submit it again. " +
			"A taf with no app (it works only from its door, or only keeps its own items) has rules [] on its notice, and is submitted the same way. " +
			"You never get the taf's key; tafs cloud has it claimed once the owner has confirmed.",
		InputSchema: json.RawMessage(`{"type":"object","properties":{` +
			`"action":{"type":"string","enum":["submit"]},` +
			`"agent_id":{"type":"string","description":"the taf's KIFF agent id"},` +
			`"label":{"type":"string","description":"the taf's name, at most 100 characters"},` +
			`"notice":{"type":"string","description":"the id of the newest rules notice in this chat"}},` +
			`"required":["action","agent_id","notice"]}`),
	}
}

// MaxStated is how many of a session's drafts State looks up: the latest.
const MaxStated = 4

// State is where each draft the session's components name stands now, from
// what this runtime keeps of it: waiting for the owner's confirmation, or
// confirmed, its key claimed for the taf. A draft it keeps nothing of (a
// revision, or another runtime's) is said to be unknown here.
func (t *Tool) State(ctx context.Context, shown []json.RawMessage) (string, error) {
	ids := tool.Named(shown, "draft", MaxStated)
	if len(ids) == 0 {
		return "", nil
	}
	// Each draft is read at once, keeping their order: a run's start waits
	// for the slowest read, not their sum.
	lines := make([]string, len(ids))
	tool.Each(len(ids), MaxStated, func(i int) {
		id := ids[i]
		rec, err := t.svc.Store.Get(ctx, t.tenant, id)
		switch {
		case errors.Is(err, drafts.ErrNotFound):
			lines[i] = fmt.Sprintf("- %s: nothing kept of it here (a revision of a taf's Cards, or not submitted here)\n", id)
		case err != nil:
			lines[i] = fmt.Sprintf("- %s: couldn't be read now\n", id)
		case rec.Claimed:
			lines[i] = fmt.Sprintf("- %s, for agent %s: confirmed by the owner, and the taf has its key\n", id, rec.AgentID)
		case rec.Mismatch:
			lines[i] = fmt.Sprintf("- %s, for agent %s: confirmed, but KIFF's key wasn't this agent's, so it wasn't kept\n", id, rec.AgentID)
		default:
			lines[i] = fmt.Sprintf("- %s, for agent %s: submitted; not claimed yet (the owner hasn't confirmed it, or tafs hasn't taken its key)\n", id, rec.AgentID)
		}
	})
	var b strings.Builder
	b.WriteString("Drafts in this conversation, as kept now:\n")
	for _, l := range lines {
		b.WriteString(l)
	}
	return b.String(), nil
}

// onlyFromNotice is the answer to any other call: Cards, or a draft with none, that a chat begun before KIFF wrote them would
// still send. It says what to do in their place, so that chat goes on too.
const onlyFromNotice = "Not submitted: submit takes {action: submit, agent_id, label, notice} and nothing else, and nothing was changed. KIFF writes the Cards, from the rules the owner was shown: " +
	"show the rules notice first (a taf with no app has rules []), then submit it by its id."

// Call submits the draft of the notice it names. What KIFF refuses comes back as a result the model can read and correct.
func (t *Tool) Call(ctx context.Context, input json.RawMessage) (tool.Result, error) {
	var in struct {
		Action  string `json:"action"`
		AgentID string `json:"agent_id"`
		Label   string `json:"label"`
		Notice  string `json:"notice"`
	}
	dec := json.NewDecoder(bytes.NewReader(input))
	dec.DisallowUnknownFields()
	if err := dec.Decode(&in); err != nil || in.Action != "submit" || in.AgentID == "" || in.Notice == "" {
		return tool.Result{Text: onlyFromNotice, IsError: true}, nil
	}
	return t.fromNotice(ctx, in.AgentID, in.Label, in.Notice)
}

// waitsForStart is KIFF's mark on a new taf's draft, in what the person signs: once they've signed, each call the taf
// makes is a trial until they tap Start.
const waitsForStart = "waits_for_start"

// submit sends a draft to KIFF with its mark, whatever the model asked for. A taf at work already never waits, and KIFF
// alone knows which one is: the draft it refuses the mark on goes again without it, unchanged otherwise.
func (t *Tool) submit(ctx context.Context, draft map[string]any, label string) (drafts.Draft, error) {
	for {
		body, _ := json.Marshal(draft)
		d, err := t.svc.Submit(ctx, t.tenant, t.key, body, submitted(ctx, label))
		if _, marked := draft[waitsForStart]; !marked || !worksAlready(err) {
			return d, err
		}
		delete(draft, waitsForStart)
	}
}

// worksAlready says whether KIFF refused a draft because its taf is at work, and so can't wait for a Start.
func worksAlready(err error) bool {
	var ke *kiffapi.Error
	return errors.As(err, &ke) && ke.Status == http.StatusConflict && strings.HasPrefix(ke.Message, "waits_for_start is for a new taf")
}

// deliversSaved is what the model reads where what a taf buys goes to the address its owner keeps.
const deliversSaved = "\nWhat it buys is delivered to the address the owner saved in Settings, Buying: it's on the Card, and the approval says it. Don't ask for it."

// connectsNewTaf is KIFF's code for its refusal of connections on a draft that revises the Cards of a taf at work.
const connectsNewTaf = "connections_new_taf_only"

// waiting are a taf's connections that wait only for its draft's approval (Tool.connections).
type waiting struct {
	named []json.RawMessage // each as planque names it, for the draft
	bare  string            // which of them would connect a tool no rule is for, said beside KIFF's refusal
	left  string            // what a new taf's approval doesn't connect, since planque didn't say it so that it could be read
}

// connections are the taf's connections its draft's one approval connects too: each that waits only for that, as planque
// names it. Coach writes none of it. KIFF says first whether the draft is a new taf's (connectsNewTaf), and only then
// refuses one that holds a tool no rule is for, so nothing is refused here: a change to a taf at work connects nothing.
func (t *Tool) connections(ctx context.Context, agent string, covered map[string]bool) (w waiting) {
	l, ok := t.granted.(grantLister)
	if !ok {
		return w
	}
	grants, err := l.AgentGrantTools(ctx, agent)
	if err != nil {
		w.left = "\nThe taf's connections couldn't be read from planque, so this draft connects none of them. Submit it again in a moment."
		return w
	}
	var unread []string
	for _, g := range grants {
		var c struct {
			Tools []string `json:"tools"`
		}
		if len(g.Connection) == 0 || string(g.Connection) == "null" {
			continue
		}
		if json.Unmarshal(g.Connection, &c) != nil || len(c.Tools) == 0 {
			unread = append(unread, strings.TrimSpace(g.ID+" "+g.Vendor))
			continue
		}
		var bare []string
		for _, name := range c.Tools {
			if !covered[name] {
				bare = append(bare, name)
			}
		}
		if len(bare) > 0 {
			w.bare += fmt.Sprintf(" %s would connect %s too, and no rule is for %s. The owner reads and approves the job's connections with its rules: "+
				"show the notice again with a rule for each, or ask for the connection's tools again without it (tools {grant: %q, tools}), then submit the notice.", g.Vendor, strings.Join(bare, ", "), itThem(len(bare)), g.ID)
		}
		w.named = append(w.named, g.Connection)
	}
	if len(unread) > 0 {
		w.left = "\nThis draft doesn't connect " + strings.Join(unread, ", ") + ": what planque says of it can't be read. Submit it again in a moment, and if it stays so, say that this app can't be connected now."
	}
	return w
}

func itThem(n int) string {
	if n == 1 {
		return "it"
	}
	return "them"
}

// submitNoTools submits a draft for an agent with no Card (KIFF's no_tools): a taf with no app, which works only
// from its door. Its Cards are none, and planque must hold no grant for the agent, so nothing it could call goes
// uncovered; when planque can't say, it isn't submitted.
func (t *Tool) submitNoTools(ctx context.Context, agentID, label string) (tool.Result, error) {
	if t.granted != nil {
		held, err := t.granted.AgentHolds(ctx, agentID)
		if err != nil {
			return tool.Result{Text: "Not submitted: planque didn't answer whether it holds a grant for this agent; try again.", IsError: true}, nil
		}
		if held {
			return tool.Result{Text: fmt.Sprintf("Not submitted: planque holds a grant for agent %q, so its taf has an app: show the rules notice with a rule for each of that app's tools the job uses, then submit that notice.", agentID), IsError: true}, nil
		}
	}
	d, err := t.submit(ctx, map[string]any{"agent_id": agentID, "label": label, "cards": []any{}, "no_tools": true, waitsForStart: true}, label)
	var ke *kiffapi.Error
	if errors.As(err, &ke) {
		return tool.Result{Text: ke.Error(), IsError: true}, nil
	}
	if err != nil {
		return tool.Result{}, err
	}
	b, _ := json.Marshal(d)
	return tool.Result{Text: string(b) + t.next(ctx, d, false)}, nil
}

// ownList are the tools of a taf's own list (its items in the person's Activity), which need no Card, and so no rule.
var ownList = []string{"tafs_create_item", "tafs_update_item", "tafs_list_items", "tafs_read_item"}

// maxKeptLabel is the longest label kept with a draft, in characters, as the
// tool's schema asks: the record is sealed in one KMS call, and the label is
// shown as the taf's name while it's set up.
const maxKeptLabel = 100

// submitted is what's kept of a submit: the draft's name, at most
// maxKeptLabel characters, and who the run that made it was for, as the
// runner marked the run (never the model).
func submitted(ctx context.Context, label string) drafts.Submitted {
	label = strings.TrimSpace(label)
	if r := []rune(label); len(r) > maxKeptLabel {
		label = strings.TrimSpace(string(r[:maxKeptLabel]))
	}
	by := drafts.Submitted{Label: label}
	if q, ok := run.RequesterFrom(ctx); ok && q.Valid() {
		by.Requester = &drafts.Requester{Kind: string(q.Kind), ID: q.ID}
	}
	return by
}
