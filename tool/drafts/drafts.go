// Package drafts is the tool through which the setup agent submits a taf's
// KIFF draft: the taf's agent and its Cards (kiff/agents#91). A draft grants
// nothing until the owner's phone confirms it, so this is an Own tool. KIFF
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
	"regexp"
	"slices"
	"strconv"
	"strings"

	"github.com/kiff/agents/drafts"
	"github.com/kiff/agents/drafts/kiffapi"
	"github.com/kiff/agents/model"
	"github.com/kiff/agents/run"
	"github.com/kiff/agents/tool"
	"github.com/kiff/cloud/contract"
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
	// base is set for the fresh Coach's base: told BaseDescription, and the rest as it is.
	base bool
}

// CheckGrants has the tool refuse a draft for an agent planque holds no
// grant for (the setup agent's planque).
func (t *Tool) CheckGrants(g tool.Granted) { t.granted = g }

// grantLister is a planque that lists an agent's grants in every state, with
// their tools' KIFF names (planque.Tool.AgentGrantTools).
type grantLister interface {
	AgentGrantTools(ctx context.Context, agent string) ([]tool.GrantTools, error)
}

// undeclaredHint is what follows KIFF's refusal of a draft whose Cards name
// an action that is none of the taf's connected tools, as planque lists them:
// the tools' real names, and which connection still waits for the owner. KIFF
// knows a connection's tools only once they're set, so a Card drafted
// before then, or naming a tool by its vendor's name (browse_act for
// browse_act_4vxj), is refused as an action not declared, and the model
// retried with guessed names (12 Dec: three drafts before the owner's Chrome
// connection was approved). The model makes up no total of its own: KIFF adds
// its count to a Card that only reads or makes plain changes, and a total KIFF
// still finds missing is the owner's: the model proposes one in its own words
// for them to change, or every call asks (21 Dec, bench 01: the model asked the person for a daily figure on a
// reads Card; the owner's yes the same day to a total Coach proposes and the
// person signs). Decided by
// planque's grant states and tool names,
// never by KIFF's words; empty when every action is a connected tool, or
// planque can't say.
func undeclaredHint(grants []tool.GrantTools, cards []contract.Card) string {
	connected := map[string]bool{}
	waiting := map[string]string{}
	gone := map[string]string{}
	var named []string
	for _, g := range grants {
		for _, n := range g.Names {
			k := strings.ToLower(strings.TrimSpace(n))
			if knownStatus[g.Status] {
				connected[k] = true
			} else if !comingStatus[g.Status] {
				if _, ok := gone[k]; !ok {
					gone[k] = g.Status
				}
			} else if _, ok := waiting[k]; !ok {
				waiting[k] = g.Status
			}
			if !slices.Contains(named, n) {
				named = append(named, n)
			}
		}
	}
	var unknown, early, ended, endedAs []string
	pending := false
	for _, c := range cards {
		for _, g := range c.Grants {
			k := strings.ToLower(strings.TrimSpace(g.Action))
			if k == "" || connected[k] {
				continue
			}
			if _, ok := waiting[k]; ok {
				if !slices.Contains(early, g.Action) {
					early = append(early, g.Action)
				}
				continue
			}
			if st, ok := gone[k]; ok {
				if !slices.Contains(ended, g.Action) {
					ended = append(ended, g.Action)
					endedAs = append(endedAs, st)
				}
				continue
			}
			if !slices.Contains(unknown, g.Action) {
				unknown = append(unknown, g.Action)
			}
		}
	}
	for _, g := range grants {
		if !knownStatus[g.Status] && comingStatus[g.Status] {
			pending = true
		}
	}
	if len(unknown) == 0 && len(early) == 0 && len(ended) == 0 {
		return ""
	}
	var b strings.Builder
	if len(early) > 0 {
		fmt.Fprintf(&b, " %s %s on a connection that isn't connected yet: KIFF knows a connection's tools once the owner has signed in and you've set them. "+
			"So its sign-in comes first, then its tools, and then the Cards. Don't make up a total of your own: KIFF adds its own count to a Card that only reads or makes plain changes. If KIFF then says a Card bounds nothing, its total is the owner's: propose one in your own words for them to change, or have every call ask them.", strings.Join(early, ", "), isAre(len(early)))
	}
	if len(ended) > 0 {
		fmt.Fprintf(&b, " %s %s on a connection that won't connect as it is (%s): KIFF won't know its tools. "+
			"Request that connection again, or draft the Cards without it.", strings.Join(ended, ", "), isAre(len(ended)), strings.Join(slices.Compact(slices.Sorted(slices.Values(endedAs))), ", "))
	}
	if len(unknown) > 0 {
		fmt.Fprintf(&b, " %s %s none of this taf's tools", strings.Join(unknown, ", "), isAre(len(unknown)))
		if len(named) > 0 {
			fmt.Fprintf(&b, ", whose names are %s: a Card names each tool by that name, never the vendor's", strings.Join(named, ", "))
		}
		b.WriteString(".")
		if pending && len(early) == 0 {
			b.WriteString(" One of its connections waits for the owner: KIFF knows its tools once it's signed in and you've set them, so that comes first.")
		}
	}
	if len(ended) > 0 || len(unknown) > 0 && len(named) == 0 {
		// 22 Dec: "Continue with it" led to a new connection, and the person wasn't told why.
		b.WriteString(" If the owner chose to go on with a connection made before, tell them it can't be used, and what you do in its place, before you do it.")
	}
	return b.String()
}

// comingStatus are the grant states on the way to connected: the owner's
// approval, sign-in, the tools' listing or their registering in KIFF
// (connecting, seconds from connected) is still to come. Any other state that
// isn't known to KIFF (failed, disconnected, ending) won't connect as it is.
var comingStatus = map[string]bool{"pending": true, "approved": true, "signed_in": true, "listed": true, "connecting": true}

// knownStatus are the grant states whose tools KIFF declares: connected, and
// needs_reconnect (the vendor ended the sign-in; the tools stay in KIFF, and
// the owner signs in again). A Card naming one of their tools isn't refused
// as undeclared, so the hint never tells Coach to request such a connection
// again.
var knownStatus = map[string]bool{"connected": true, "needs_reconnect": true}

// approvableStatus are the grant states whose approval still waits for the owner. A connection signed in with its tools not
// asked yet (listed), or on its way (connecting), has none to show.
var approvableStatus = map[string]bool{"pending": true, "approved": true, "signed_in": true, "needs_reconnect": true}

// revisionHint is what follows a draft KIFF marks as revising the Cards an agent works under. Its owner confirms it when
// they switch to the new version: approved before, it would change the Cards the taf runs on now. The connections the draft
// names (connects) go with it: that one yes connects them, so none has an approval of its own. One it doesn't name that still
// waits is approved all the same, with no draft: that yes gives the app and touches no Card.
func revisionHint(grants []tool.GrantTools, connects bool) string {
	text := "\nThis draft revises Cards the taf works under now, so it's on no approval here: its owner confirms it when they switch to the new version. Next: "
	if connects {
		text += "nothing for its connections: they're named on this draft, and the owner's one yes to the new version connects them, so none has an approval of its own. Then "
	} else if _, waiting := liveGrants(grants); len(waiting) > 0 {
		each := make([]string, len(waiting))
		for i, g := range waiting {
			step := "approval"
			if g.Status == "needs_reconnect" {
				step = "sign_in" // its vendor ended the sign-in: nothing new to approve
			}
			each[i] = strings.TrimSpace(fmt.Sprintf("%s {grant: %q} %s", step, g.ID, g.Vendor))
		}
		text += "the connections that still wait, each with no draft (" + strings.Join(each, "; ") + "). Once they're connected, submit this draft again if it has no Card for their tools. Then "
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

// namedOn is grants where a tool that the agent looks with too, and that a draft is for (on), is among the taf's own
// (tool.GrantTool.Look). One that no draft names stays the agent's.
func namedOn(grants []tool.GrantTools, on map[string]bool) []tool.GrantTools {
	out := slices.Clone(grants)
	for i, g := range out {
		out[i].Names = slices.Clone(g.Names)
		for _, tl := range g.Tools {
			if tl.Look && on[tl.Name] {
				out[i].Names = append(out[i].Names, tl.Name)
			}
		}
	}
	return out
}

// next is what follows a draft KIFF took, for its answer to the model: nothing when planque can't say. on are the tools it's for,
// whether Cards or rules name them.
func (t *Tool) next(ctx context.Context, d drafts.Draft, cards []contract.Card, on map[string]bool, connects bool) string {
	var grants []tool.GrantTools
	l, read := t.granted.(grantLister)
	if read {
		var err error
		grants, err = l.AgentGrantTools(ctx, d.AgentID)
		read = err == nil
		grants = namedOn(grants, on)
	}
	if d.Revision {
		return revisionHint(grants, connects)
	}
	if connects {
		return rulesHint(grants, cards) + jobHint(grants, d.ID)
	}
	if !read {
		return ""
	}
	hint := approvalHint(grants, d.ID)
	if hint == "" {
		return ""
	}
	return rulesHint(grants, cards) + hint
}

// rulesHint names the tools a new taf's rules have to answer for, from the Cards just drafted and planque's own list of
// its connections: the notice was written from memory once, left out the one tool the job was for, and the person's yes
// was refused for it (a taf that adds rows to a sheet). Empty when no Card covers a connection's tool.
func rulesHint(grants []tool.GrantTools, cards []contract.Card) string {
	covered := map[string]bool{}
	for _, c := range cards {
		for _, g := range c.Grants {
			covered[strings.ToLower(g.Action)] = true
		}
	}
	connected, waiting := liveGrants(grants)
	var names []string
	for _, g := range append(connected, waiting...) {
		for _, n := range g.Names {
			if covered[strings.ToLower(n)] {
				names = append(names, n)
			}
		}
	}
	if len(names) == 0 {
		return ""
	}
	slices.Sort(names)
	return "\nIts Cards cover " + strings.Join(slices.Compact(names), ", ") + ". The rules notice has a rule for each of these that does more than read, or the owner's yes is refused."
}

// withItsYes is what a new taf's approval says beside its Cards, and what follows it. The owner's yes comes back as "approved"
// alone, and a draft that's confirmed makes no taf by itself.
const withItsYes = " A job with a time has it on that approval, once or cron, as its result will, with asked, the owner's own words for it, or suggested where the time is your idea: the owner reads both before they sign. " +
	"at_setup says there whether it works once as soon as it's set up: what they want now runs right after their yes, and nothing runs that the approval doesn't say. " +
	"With no time there, its result is unscheduled. " +
	"Once it's approved, show the result with this draft: the taf isn't made before."

// jobHint is what follows a draft that names the taf's connections: one approval, of the draft, agrees to its Cards and
// connects them all. One that isn't signed in yet can't be named, so its tools are on no Card of this draft either.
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
		text += " Not in it, since the owner hasn't signed in or its tools aren't asked for: " + strings.Join(left, ", ") + ". If the job needs one, finish that first and submit the draft again."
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
	// An app with no tools yet is on no Card, so this draft's approval can't carry it: it's finished first, and the draft goes
	// again with it, for one approval of the whole job. One the job does without leaves the draft as it is.
	var unfinished []tool.GrantTools
	waiting = slices.DeleteFunc(waiting, func(g tool.GrantTools) bool {
		if len(g.Names) == 0 {
			unfinished = append(unfinished, g)
		}
		return len(g.Names) == 0
	})
	if len(unfinished) > 0 {
		first := fmt.Sprintf("\nNot ready for the owner's yes: %s has no tools yet. Finish its sign-in and set its tools, then submit this draft again with them on its Cards.", named(unfinished))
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

func isAre(n int) string {
	if n == 1 {
		return "is"
	}
	return "are"
}

// New returns the draft tool for the agent whose KIFF key is key.
func New(svc *drafts.Service, tenant, key string) *Tool {
	return &Tool{svc: svc, tenant: tenant, key: key}
}

func (t *Tool) Access() tool.Access { return tool.Own }
func (t *Tool) Gateway() bool       { return false }

// Base is t as the fresh Coach's base has it: the same tool, told in the base's words (BaseDescription).
// WithdrawDraft takes back a draft this agent submitted, while nobody has said yes to it (drafts.Service.Withdraw), so an
// approval it asked for can be taken back: drafts.ErrAnsweredFirst where the yes came first, drafts.ErrNotWithdrawn where
// KIFF has no draft of this agent's by that id.
func (t *Tool) WithdrawDraft(ctx context.Context, draft string) error {
	if t.svc == nil {
		return drafts.ErrNotWithdrawn
	}
	return t.svc.Withdraw(ctx, t.tenant, t.key, draft)
}

func (t *Tool) Base() tool.Tool {
	b := *t
	b.base = true
	return &b
}

// BaseDescription is what the base's Coach is told of the tool: what it takes, what it does and what it refuses, beside
// what every other agent is told, never cut from it.
const BaseDescription = "Submit a taf's KIFF draft, made from the rules notice the owner was shown: submit {agent_id, label, notice}, " +
	"with the notice's id. KIFF writes the taf's Cards from those rules, which are the whole of what the taf may do: for a taf " +
	"that has rules already, the notice has a change, and KIFF keeps every other rule from its own copy. The draft grants " +
	"nothing until the owner confirms it on their own device. Its answer says what KIFF will do with each tool and what to show " +
	"next: for a new taf, the approval it names; for a change to a taf at work, its result. A rule KIFF can't hold is refused " +
	"with every one named and what KIFF can hold. A taf with no app has rules [] on its notice. You never get the taf's key."

func (t *Tool) Spec() model.ToolSpec {
	s := t.spec()
	if t.base {
		s.Description = BaseDescription
	}
	return s
}

func (t *Tool) spec() model.ToolSpec {
	return model.ToolSpec{
		Name: Name,
		Description: "Submit a taf's KIFF draft, made from the rules notice the owner was shown: submit {agent_id, label, notice}, with the notice's id. KIFF writes the taf's Cards from those rules, and you write none. " +
			"The rules are the whole of what the taf may do: for a taf that has rules already, the notice has a change, and KIFF keeps every other rule from its own copy. " +
			"The draft grants nothing until the owner confirms it on their phone. Its answer says what KIFF will do with each tool and what to show next: for a new taf, the approval it names, where one tap agrees to the rules and connects its apps; for a change to a taf at work, its result. " +
			"A rule KIFF can't hold is refused with every one named and what KIFF can hold: agree that with the owner, show the notice again, and submit it again. " +
			"A taf with no app (it works only from its door, or only keeps its own items) has rules [] on its notice, and is submitted the same way. " +
			"You never get the taf's key; tafs cloud has it claimed once the owner has confirmed.",
		InputSchema: json.RawMessage(`{"type":"object","properties":{` +
			`"action":{"type":"string","enum":["submit"]},` +
			`"agent_id":{"type":"string","description":"the taf's KIFF agent id"},` +
			`"label":{"type":"string","description":"the taf's name as its owner reads it, at the head of the card they approve; at most 100 characters"},` +
			`"notice":{"type":"string","description":"the id of the newest rules notice in this chat"}},` +
			`"required":["action","agent_id","label","notice"]}`),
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
		case rec.Withdrawn:
			lines[i] = fmt.Sprintf("- %s, for agent %s: taken back by this agent before anybody said yes to it; it can't be confirmed\n", id, rec.AgentID)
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

// takenID is KIFF's refusal of a draft's Card whose id is a Card the agent
// doesn't hold alone and in force (kiff-cloud's draftCards), naming it by
// its place in the draft.
var takenID = regexp.MustCompile(`^card (\d+): a Card with this id exists, and it isn't this agent's`)

// refusedCard is the place in the draft of the Card KIFF refused for its id
// (takenID), or -1 for any other answer.
func refusedCard(err error) int {
	var ke *kiffapi.Error
	if !errors.As(err, &ke) || ke.Status != http.StatusConflict {
		return -1
	}
	m := takenID.FindStringSubmatch(ke.Message)
	if m == nil {
		return -1
	}
	i, err := strconv.Atoi(m[1])
	if err != nil {
		return -1
	}
	return i
}

// underAgent puts card's id under agent's own name ("refunds-s7zax3qf-reads"
// for "reads") and says what it was, unless it is there already: then there
// is nothing to rename, and KIFF's refusal goes to the model.
func underAgent(agent string, card *contract.Card) (string, bool) {
	id := card.ID
	if id == "" || id == agent || strings.HasPrefix(id, agent+"-") {
		return "", false
	}
	card.ID = agent + "-" + id
	return id, true
}

// nestedOnExceed says where in raw's Cards on_exceed was put inside a grant,
// one of its per_action_max or a total, where a Card has no place for it: the
// agreed rules carry an answer per figure, a Card one answer for all of them.
func nestedOnExceed(raw json.RawMessage) string {
	var cards []struct {
		ID         string                       `json:"id"`
		Grants     []map[string]json.RawMessage `json:"grants"`
		Aggregates []map[string]json.RawMessage `json:"aggregates"`
	}
	if json.Unmarshal(raw, &cards) != nil {
		return ""
	}
	for _, c := range cards {
		for _, g := range c.Grants {
			if _, ok := g["on_exceed"]; ok {
				return "a grant of Card " + strconv.Quote(c.ID)
			}
			var per []map[string]json.RawMessage
			if json.Unmarshal(g["per_action_max"], &per) == nil {
				for _, m := range per {
					if _, ok := m["on_exceed"]; ok {
						return "a per_action_max of Card " + strconv.Quote(c.ID)
					}
				}
			}
		}
		for _, a := range c.Aggregates {
			if _, ok := a["on_exceed"]; ok {
				return "a total of Card " + strconv.Quote(c.ID)
			}
		}
	}
	return ""
}

// cardsOf reads the model's Cards as KIFF takes them (contract.Card): a field the Card has no place for is refused here,
// with KIFF's own words for it, rather than by KIFF after the round trip. What's submitted is the Cards as read.
func cardsOf(raw json.RawMessage) ([]contract.Card, string) {
	dec := json.NewDecoder(bytes.NewReader(raw))
	dec.DisallowUnknownFields()
	var cards []contract.Card
	if err := dec.Decode(&cards); err != nil {
		if where := nestedOnExceed(raw); where != "" {
			return nil, "Not submitted: on_exceed is in " + where + "; nothing was changed. on_exceed goes on the Card itself, once, as its answer past any of its limits. " +
				"To ask past one figure and refuse past another, write two Cards on the action: one with on_exceed \"owner\" and the figures that ask, one with on_exceed \"refuse\" and the figures that refuse"
		}
		if f, ok := strings.CutPrefix(err.Error(), "json: unknown field "); ok {
			return nil, "Not submitted: unknown field " + f + " in a Card; nothing was changed. Check the field name against the Card (per-action limits are per_action_max)"
		}
		return nil, "cards is an array of Cards, each an object with its id"
	}
	return cards, ""
}

// Call submits the draft. What KIFF refuses comes back as a result the
// model can read and correct.
func (t *Tool) Call(ctx context.Context, input json.RawMessage) (tool.Result, error) {
	var in struct {
		Action  string          `json:"action"`
		AgentID string          `json:"agent_id"`
		Label   string          `json:"label"`
		Cards   json.RawMessage `json:"cards"`
		// Notice is the rules notice the draft is made from (rules.go), in place of Cards.
		Notice  string `json:"notice"`
		NoTools bool   `json:"no_tools"`
		// Lines were the Card's lines Coach wrote. KIFF draws them from the Cards now (kiff/cloud#802) and reads none
		// sent, so they're taken and dropped: a conversation still on an older skill may send them, and the decoder
		// refuses an unknown field.
		Lines json.RawMessage `json:"lines"`
	}
	dec := json.NewDecoder(bytes.NewReader(input))
	dec.DisallowUnknownFields()
	if err := dec.Decode(&in); err != nil || in.Action != "submit" {
		return tool.Result{Text: "the input must be {action: submit, agent_id, label, notice}", IsError: true, Refused: []string{"input_unread"}}, nil
	}
	written := len(in.Cards) > 0 && in.Cards[0] == '['
	var lacks []string
	if in.AgentID == "" {
		lacks = append(lacks, "agent_id, the taf's KIFF agent id")
	}
	if strings.TrimSpace(in.Label) == "" { // the card on its owner's phone is headed by it
		lacks = append(lacks, "label, the taf's name as its owner reads it")
	}
	if in.Notice == "" && !written {
		lacks = append(lacks, "notice, the id of the rules notice the owner was shown")
	}
	if len(lacks) > 0 {
		return tool.Result{Text: "Not submitted: submit needs " + strings.Join(lacks, "; and "), IsError: true, Refused: []string{"input_lacks"}}, nil
	}
	if in.Notice != "" {
		if in.NoTools || len(in.Cards) > 0 && string(in.Cards) != "[]" && string(in.Cards) != "null" {
			return tool.Result{Text: "submit {agent_id, label, notice} makes the draft from the notice's rules: no cards and no no_tools with it", IsError: true, Refused: []string{"notice_and_cards"}}, nil
		}
		return t.fromNotice(ctx, in.AgentID, in.Label, in.Notice)
	}
	cards, why := cardsOf(in.Cards)
	if why != "" {
		return tool.Result{Text: why, IsError: true, Refused: []string{"cards_unread"}}, nil
	}
	// A taf with no app (a door-only taf): an agent with no Card at all, which the owner confirms as it is. Only for
	// an agent planque holds no grant for, whose taf has no tool to cover: KIFF refuses it for an agent holding Cards.
	// A taf with no app may carry tafs cloud's two item Cards and nothing else (its own items in the person's Activity,
	// kiff/tafs#3057): drafted as Cards, never as no_tools, which is a draft with no Card at all.
	items := onlyItemCards(cards)
	if in.NoTools && !items {
		return t.submitNoTools(ctx, in.AgentID, in.Label, cards)
	}
	// Every tool the taf was given goes on a Card: tafs cloud checks that at
	// Approve (uncoveredTool, with the Cards in force and the taf's other
	// connections), so it isn't checked here a second time.
	if t.granted != nil {
		// The taf's agent is the one Coach asked planque's grant for. An id
		// planque holds no grant for, in any state, is a guess (a taf's name
		// without the suffix its grant has): KIFF would make a second agent
		// and a second draft, and the approval could show either (16 Nov:
		// "row-counter" 6 s before "row-counter-szmoih7n", one Coach turn).
		// When planque can't say, the draft goes as before.
		// A taf with no app has no grant: its item Cards alone go, checked exactly by tafs cloud at Approve.
		if held, err := t.granted.AgentHolds(ctx, in.AgentID); err == nil && !held && !items {
			return tool.Result{Text: fmt.Sprintf("Not submitted: planque holds no grant for agent %q, so it has no app to call. "+
				"A taf's draft is for the agent its planque grant names (the grant's agent): submit it again under that id, unchanged otherwise.", in.AgentID), IsError: true, Refused: []string{"agent_no_connection"}}, nil
		}
	}
	delivers := savedAddress(ctx, cards)
	// Each id goes as the model named it, so a Card the agent holds is
	// revised. An account keeps the Cards of tafs made before (an Eval's
	// earlier runs), and KIFF refuses a draft naming one (409), which cost the
	// setup a turn each time (Eval 42206117004): the Card KIFF names goes
	// again under the agent's own name, once each, never a Card it accepted.
	var renamed []string
	conns := t.connections(ctx, in.AgentID, actionsOn(cards), false)
	connects := conns.named
	for {
		ask := map[string]any{"agent_id": in.AgentID, "label": in.Label, "cards": cards}
		if len(connects) > 0 {
			ask["connections"] = connects
		}
		body, _ := json.Marshal(ask)
		d, err := t.svc.Submit(ctx, t.tenant, t.key, body, submitted(ctx, in.Label))
		if i := refusedCard(err); i >= 0 && i < len(cards) {
			if was, ok := underAgent(in.AgentID, &cards[i]); ok {
				renamed = append(renamed, strconv.Quote(was))
				continue
			}
		}
		var ke *kiffapi.Error
		if errors.As(err, &ke) {
			text := ke.Error()
			if l, ok := t.granted.(grantLister); ok && ke.Status == http.StatusBadRequest {
				if grants, err := l.AgentGrantTools(ctx, in.AgentID); err == nil {
					text += undeclaredHint(namedOn(grants, actionsOn(cards)), cards)
				}
				if len(connects) > 0 {
					text += conns.bare
				}
			}
			return tool.Result{Text: text, IsError: true, Refused: kiffsCodes(ke)}, nil
		}
		if err != nil {
			return tool.Result{}, err
		}
		b, _ := json.Marshal(d)
		text := string(b)
		if len(renamed) > 0 {
			text += fmt.Sprintf("\nKIFF has a Card with the id %s that this agent doesn't hold alone and in force, so the draft names it under the agent's name (%s-…): "+
				"a new Card, not a revision of that one.", strings.Join(renamed, ", "), in.AgentID)
		}
		text += delivers
		text += t.next(ctx, d, cards, actionsOn(cards), len(connects) > 0)
		if !d.Revision {
			text += conns.left
		}
		return tool.Result{Text: text}, nil
	}
}

// deliversSaved is what the model reads where what a taf buys goes to the address its owner keeps.
const deliversSaved = "\nWhat it buys is delivered to the address the owner saved in Settings, Buying: it's on the Card, and the approval says it. Don't ask for it."

// savedAddress puts the one address the person keeps for what they buy (run.Run.DeliverTo, from tafs cloud) on each
// purchase the model drafted with none, and says what came of it. An address the person named for this taf stands. The
// model is told that an address is there, never which: KIFF's line says it to the person, above their yes. KIFF refuses
// every purchase on a Card with none, so a purchase left without one is said too, or the taf would be signed and never buy.
func savedAddress(ctx context.Context, cards []contract.Card) string {
	saved, ok := run.DeliverToFrom(ctx)
	put, none := false, false
	for i := range cards {
		for j := range cards[i].Grants {
			p := cards[i].Grants[j].Purchase
			switch {
			case p == nil || p.DeliverTo != nil:
			case ok:
				a := saved
				p.DeliverTo, put = &a, true
			default:
				none = true
			}
		}
	}
	switch {
	case put:
		return deliversSaved
	case none:
		return "\nWhat it buys has nowhere to go: no address is on the Card, and KIFF refuses each purchase without one. " +
			"Before you show the approval, ask the owner where it's delivered, and submit again with that address as the purchase's deliver_to."
	}
	return ""
}

// waiting are a taf's connections that wait only for its draft's approval (Tool.connections).
type waiting struct {
	named []json.RawMessage // each as planque names it, for the draft
	bare  string            // which of them would connect a tool no Card names, said beside KIFF's refusal
	left  string            // what a new taf's approval doesn't connect, since planque didn't say it so that it could be read
}

// connections are the taf's connections its draft's one approval connects too, a new taf's or a change's alike: each that
// waits only for that, as planque names it. Coach writes none of it. KIFF refuses one that holds a tool no Card names, so
// nothing is refused here, and a refusal of KIFF's comes back as its own words, never a second draft without them. One that
// the agent looks with alone (allLooks) is named only where each of its tools is on a Card: a look can't be left out of planque's
// request, so the draft goes without that connection, which has an approval of its own. touched, for a change: only a connection
// with a tool that the draft's Cards name goes with it, since one none of whose tools it names is another app's, with an approval of
// its own, and named here it would have the change refused for an app it isn't about.
func (t *Tool) connections(ctx context.Context, agent string, covered map[string]bool, touched bool) (w waiting) {
	l, ok := t.granted.(grantLister)
	if !ok {
		return w
	}
	grants, err := l.AgentGrantTools(ctx, agent)
	if err != nil {
		w.left = "\nThe taf's connections couldn't be read from planque, so this draft connects none of them. Submit it again in a moment."
		return w
	}
	var unread, apart []string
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
		if touched && len(bare) == len(c.Tools) {
			continue
		}
		if len(bare) > 0 && allLooks(g, c.Tools) {
			apart = append(apart, strings.TrimSpace(g.ID+" "+g.Vendor)+" ("+strings.Join(bare, ", ")+")")
			continue
		}
		if len(bare) > 0 {
			w.bare += fmt.Sprintf(" %s would connect %s too, and no Card names %s. The owner reads and approves the job's connections with its Cards: "+
				"put each on a Card, or ask for the connection's tools again without it (tools {grant: %q, tools}), then submit again.", g.Vendor, strings.Join(bare, ", "), itThem(len(bare)), g.ID)
		}
		w.named = append(w.named, g.Connection)
	}
	if len(apart) > 0 && len(w.named) > 0 { // with no other app, what follows the draft says that one's own approval
		w.left = "\nThis draft doesn't connect " + strings.Join(apart, ", ") + ": beside it, in brackets, is what no rule or Card names. If the job needs this app, name each of those too, and submit again: one approval then connects it with the others."
	}
	if len(unread) > 0 {
		w.left += "\nThis draft doesn't connect " + strings.Join(unread, ", ") + ": what planque says of it can't be read. Submit it again in a moment, and if it stays so, say that this app can't be connected now."
	}
	return w
}

// allLooks says whether the agent looks with each of names, tools of g. Then planque says them all of the connection, since it can't
// tell which of them the taf needs.
func allLooks(g tool.GrantTools, names []string) bool {
	return !slices.ContainsFunc(names, func(name string) bool {
		return !slices.ContainsFunc(g.Tools, func(tl tool.GrantTool) bool { return tl.Look && tl.Name == name })
	})
}

// actionsOn is every tool a draft's Cards grant.
func actionsOn(cards []contract.Card) map[string]bool {
	on := map[string]bool{}
	for _, c := range cards {
		for _, g := range c.Grants {
			on[g.Action] = true
		}
	}
	return on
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
func (t *Tool) submitNoTools(ctx context.Context, agentID, label string, cards []contract.Card) (tool.Result, error) {
	if len(cards) > 0 {
		return tool.Result{Text: "Not submitted: no_tools is a draft with no Card, for a taf with no app. Send cards as [], or leave no_tools out to draft Cards.", IsError: true, Refused: []string{"no_tools_with_cards"}}, nil
	}
	if t.granted != nil {
		held, err := t.granted.AgentHolds(ctx, agentID)
		if err != nil {
			return tool.Result{Text: "Not submitted: planque didn't answer whether it holds a grant for this agent; try again.", IsError: true, Refused: []string{"connections_unread"}}, nil
		}
		if held {
			return tool.Result{Text: fmt.Sprintf("Not submitted: planque holds a grant for agent %q, so its taf has an app: show the rules notice with a rule for each of that app's tools the job uses, then submit that notice.", agentID), IsError: true, Refused: []string{"agent_has_connection"}}, nil
		}
	}
	body, _ := json.Marshal(map[string]any{"agent_id": agentID, "label": label, "cards": []any{}, "no_tools": true})
	d, err := t.svc.Submit(ctx, t.tenant, t.key, body, submitted(ctx, label))
	var ke *kiffapi.Error
	if errors.As(err, &ke) {
		return tool.Result{Text: ke.Error(), IsError: true, Refused: kiffsCodes(ke)}, nil
	}
	if err != nil {
		return tool.Result{}, err
	}
	b, _ := json.Marshal(d)
	return tool.Result{Text: string(b) + t.next(ctx, d, cards, actionsOn(cards), false)}, nil
}

// itemCardActions are tafs cloud's two item Cards (draft-the-card), by id, with the actions each may grant: a taf's own
// items in the person's Activity. Only their ids and actions are read here; tafs cloud signs them only exactly as it
// gives them (its approval's itemCardsRefusal).
var itemCardActions = map[string][]string{
	"items-write": {"tafs_create_item", "tafs_update_item"},
	"items-read":  {"tafs_list_items", "tafs_read_item"},
}

// onlyItemCards says whether a draft's Cards are item Cards and nothing else: each named as one, each grant one of its
// own actions. A draft with no Card isn't one.
func onlyItemCards(cards []contract.Card) bool {
	if len(cards) == 0 {
		return false
	}
	for _, c := range cards {
		want, ok := itemCardActions[c.ID]
		if !ok || len(c.Grants) == 0 {
			return false
		}
		for _, g := range c.Grants {
			if !slices.Contains(want, g.Action) {
				return false
			}
		}
	}
	return true
}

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
