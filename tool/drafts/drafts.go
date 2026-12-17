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
	// granted, when set, says which tools the taf was given, so a draft
	// that leaves one uncovered is refused before KIFF sees it.
	granted tool.Granted
}

// CheckGrants has the tool refuse a draft whose Cards leave one of the
// taf's granted tools uncovered, as g lists them (the setup agent's planque).
func (t *Tool) CheckGrants(g tool.Granted) { t.granted = g }

// uncovered is each tool of a grant the draft covers in part that no Card of
// cards names in its grants' actions, as KIFF matches them (ignoring case
// and spaces around). A grant the draft names none of is left alone: the
// agent's Cards in force may cover it, and a draft revises only the Cards it
// names, so the setup agent, which can't read those Cards, can't tell.
func uncovered(granted [][]string, cards []contract.Card) []string {
	covered := map[string]bool{}
	for _, c := range cards {
		for _, g := range c.Grants {
			covered[strings.ToLower(strings.TrimSpace(g.Action))] = true
		}
	}
	var out []string
	for _, grant := range granted {
		var missing []string
		for _, name := range grant {
			if !covered[strings.ToLower(strings.TrimSpace(name))] {
				missing = append(missing, name)
			}
		}
		if len(missing) < len(grant) {
			out = append(out, missing...)
		}
	}
	return out
}

// browserPay matches the action of a hosted or Chrome browser's pay, as
// planque names the grant's tool: browse_pay, or browse_pay_ and its suffix.
var browserPay = regexp.MustCompile(`^browse_pay(_[a-z0-9]+)?$`)

// payGrantRefusal says why a Card's grant on a browser's pay can't buy, or ""
// when none of cards grants a pay, or each such grant can. A pay declares no
// amount argument: KIFF counts its checkout's signed total, and buys only
// under a grant that opens money and carries a purchase rule, so a pay
// granted without one would draft a Card that never buys, and a sum on the
// pay is refused by KIFF. The rule's own limits are KIFF's to check
// (validatePurchase): nothing here adds or fills one in.
func payGrantRefusal(cards []contract.Card) string {
	for i, c := range cards {
		for _, g := range c.Grants {
			action := strings.TrimSpace(g.Action)
			if !browserPay.MatchString(strings.ToLower(action)) {
				continue
			}
			money := false
			for _, o := range g.Opens {
				money = money || o.Class == "money"
			}
			switch {
			case g.Purchase == nil || !money:
				return fmt.Sprintf("Not submitted: card %d grants %s, which pays a checkout, so its grant opens money (opens [{class: \"money\"}]) and carries a purchase rule "+
					"(purchase {mode, currency, categories, and the limits the owner gave}). Without one KIFF buys nothing under it. Never put a limit in the taf's instructions instead.", i, action)
			case len(g.PerActionMax) > 0:
				return fmt.Sprintf("Not submitted: card %d limits %s with per_action_max, but a pay declares no amount argument: its purchase rule's per_purchase is its limit.", i, action)
			}
			for _, a := range c.Aggregates {
				if strings.HasPrefix(strings.ReplaceAll(a.Quantity, " ", ""), "sum(") {
					return fmt.Sprintf("Not submitted: card %d grants %s and sums %s, but a pay declares no amount argument: the Card's total is a count, and its purchase rule holds the amounts.", i, action, a.Quantity)
				}
			}
		}
	}
	return ""
}

// holder is a planque that can say whether it holds any grant for an
// agent (planque.Tool.AgentHolds).
type holder interface {
	AgentHolds(ctx context.Context, agent string) (bool, error)
}

// grantLister is a planque that lists an agent's grants in every state, with
// their tools' KIFF names (planque.Tool.AgentGrantTools).
type grantLister interface {
	AgentGrantTools(ctx context.Context, agent string) ([]tool.GrantTools, error)
}

// undeclaredHint is what follows KIFF's refusal of a draft whose Cards name
// an action that is none of the taf's connected tools, as planque lists them:
// the tools' real names, and which connection still waits for the owner. KIFF
// declares a connection's tools only once it's connected, so a Card drafted
// before then, or naming a tool by its vendor's name (browse_act for
// browse_act_4vxj), is refused as an action not declared, and the model
// retried with guessed names (12 Dec: three drafts before the owner's Chrome
// connection was approved). Decided by planque's grant states and tool names,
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
		fmt.Fprintf(&b, " %s %s on a connection that isn't connected yet: it waits for the owner, and KIFF knows a connection's tools only once it's connected. "+
			"Show the owner its approval first, then draft the Cards once it's connected.", strings.Join(early, ", "), isAre(len(early)))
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
			b.WriteString(" One of its connections waits for the owner: KIFF knows its tools only once it's connected, so show its approval first.")
		}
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

func (t *Tool) Spec() model.ToolSpec {
	return model.ToolSpec{
		Name: Name,
		Description: "Submit a taf's KIFF draft: its agent and its Cards, as KIFF takes them. It grants nothing until the owner confirms it on their phone: " +
			"show an approval naming the draft (and the taf's planque grant). submit {agent_id, label, cards}: returns the draft's id, agent and status. " +
			"A taf with no app (it works only from its door) is submit {agent_id, label, no_tools: true, cards: []}: an agent with no Card, for an agent planque holds no grant for; its approval names the draft alone. " +
			"A Card named by an id the agent holds alone revises that Card. An id KIFF refuses as a Card the agent doesn't hold alone and in force goes again under the agent's name (\"reads\" as \"<agent_id>-reads\"), a new Card, and the result says so. " +
			"You never get the taf's key; tafs cloud has it claimed once the owner has confirmed.",
		InputSchema: json.RawMessage(`{"type":"object","properties":{` +
			`"action":{"type":"string","enum":["submit"]},` +
			`"agent_id":{"type":"string","description":"the taf's KIFF agent id"},` +
			`"label":{"type":"string","description":"the taf's name, at most 100 characters"},` +
			`"no_tools":{"type":"boolean","description":"true for a taf with no app, which works only from its door: cards is [] and planque holds no grant for the agent"},` +
			`"lines":{"type":"array","items":{"type":"object"},"description":"the Card's lines, when tafs cloud asks for them: one per category the Cards open plus one unclear line, each {group, category, words}. They go to KIFF beside the Cards, as written"},` +
			`"cards":{"type":"array","items":{"type":"object"},"description":"the taf's Cards, on the gateway domain, each as KIFF issues it: ` +
			`{id, subject (the agent id), domain: \"gateway\", grants: [{action (a connected tool's name), per_action_max?: [{quantity: \"sum(<numeric argument>)\", max}], ` +
			`opens?: [{class: \"money\"}], purchase?: {...}}], ` +
			`aggregates (at least one): [{quantity: \"count\" or \"sum(<numeric argument>)\", limit, window: \"calendar_day\", \"rolling_1h\", \"rolling_24h\", \"rolling_7d\" (any 7 days) or \"lifetime\", ` +
			`per?: a string argument the tools declare, to count each of its values apart (\"1 reminder a week for each invoice\": quantity \"count\", limit 1, window \"rolling_7d\", per \"invoice_id\"; ` +
			`it counts only the tools that declare that argument, holds such a call that names none, and is beside the Card's other totals, never instead of one), ` +
			`origin?: \"guard\" on KIFF's own count only (quantity \"count\", limit 10000, window \"calendar_day\", no per), on that total, never on the Card}], ` +
			`on_exceed?: \"owner\" (held for the owner, the default) or \"refuse\"}. ` +
			`max and limit are in the argument's own units, as the call sends it: with the tool's amount_scale 2, 50.00 is 5000; with scale 0, 50. ` +
			`A grant on a tool that pays a checkout (a browser's browse_pay) is a purchase grant: it opens money (opens [{class: \"money\"}]) and carries ` +
			`purchase {mode: \"ask_each_time\" (each purchase waits for the owner; the default) or \"within_limits\" (KIFF buys inside every limit and holds the rest for the owner; ` +
			`it needs per_purchase, per_day at least per_purchase, and purchases_per_day or purchases_per_hour), currency (\"EUR\"), per_purchase?, per_day? ` +
			`(in the currency's minor units: 5.00 EUR is 500), purchases_per_hour?, purchases_per_day?, categories: 1 to 20 merchant categories, as the card issuer names them ` +
			`(\"stationery_stores_office_and_school_supply_stores\", \"book_stores\"), ` +
			`deliver_to: the one address its purchases are delivered to, as the owner gave it: {line1, postal_code, city, country (its two-letter code, FR), and name, line2, region only when given}; ` +
			`KIFF refuses a checkout whose delivery address isn't that one, so a Card that buys carries it, never the taf's instructions; ` +
			`ways: the ways the owner picked, in their order (\"shop_system\", \"card_on_page\", \"chrome_ready\", \"shop_page\"), as their agreed rule has them: KIFF refuses a purchase in any other way}. ` +
			`A pay declares no amount argument (KIFF counts its checkout's signed total), so its grant has no per_action_max and no total sums one: its Card's total is a count. ` +
			`A limit goes on the Card, never in the taf's instructions. ` +
			`Convert what the owner said into those units, and say it back in theirs."}},` +
			`"required":["action","agent_id","cards"]}`),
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

// them is "it" or "them", for n tools.
func them(n int) string {
	if n == 1 {
		return "it"
	}
	return "them"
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

// cardsOf reads the model's Cards as KIFF takes them (contract.Card): a field the Card has no place for is refused here,
// with KIFF's own words for it, rather than by KIFF after the round trip. What's submitted is the Cards as read.
func cardsOf(raw json.RawMessage) ([]contract.Card, string) {
	dec := json.NewDecoder(bytes.NewReader(raw))
	dec.DisallowUnknownFields()
	var cards []contract.Card
	if err := dec.Decode(&cards); err != nil {
		if f, ok := strings.CutPrefix(err.Error(), "json: unknown field "); ok {
			return nil, "Not submitted: unknown field " + f + " in a Card; nothing was changed. Check the field name against the Card (per-action limits are per_action_max)"
		}
		return nil, "cards is an array of Cards, each an object with its id"
	}
	return cards, ""
}

// linesOf reads the Card's lines: absent, null or [] is none; otherwise an
// array of objects, kept as written for KIFF. tafs cloud checks what they say
// at Approve; this only keeps a malformed value from reaching KIFF.
func linesOf(raw json.RawMessage) (json.RawMessage, string) {
	if t := bytes.TrimSpace(raw); len(t) == 0 || string(t) == "null" {
		return nil, ""
	}
	var lines []map[string]json.RawMessage
	if err := json.Unmarshal(raw, &lines); err != nil {
		return nil, "Not submitted: lines is an array of the Card's lines, each an object {group, category, words}; nothing was changed"
	}
	if len(lines) == 0 {
		return nil, ""
	}
	return raw, ""
}

// withLines puts the Card's lines in KIFF's draft body beside the Cards,
// when there are any.
func withLines(body map[string]any, lines json.RawMessage) map[string]any {
	if lines != nil {
		body["lines"] = lines
	}
	return body
}

// Call submits the draft. What KIFF refuses comes back as a result the
// model can read and correct.
func (t *Tool) Call(ctx context.Context, input json.RawMessage) (tool.Result, error) {
	var in struct {
		Action  string          `json:"action"`
		AgentID string          `json:"agent_id"`
		Label   string          `json:"label"`
		Cards   json.RawMessage `json:"cards"`
		NoTools bool            `json:"no_tools"`
		Lines   json.RawMessage `json:"lines"`
	}
	dec := json.NewDecoder(bytes.NewReader(input))
	dec.DisallowUnknownFields()
	if err := dec.Decode(&in); err != nil || in.Action != "submit" {
		return tool.Result{Text: "the input must be {action: submit, agent_id, label, cards}", IsError: true}, nil
	}
	if in.AgentID == "" || len(in.Cards) == 0 || in.Cards[0] != '[' {
		return tool.Result{Text: "submit needs agent_id and cards (an array)", IsError: true}, nil
	}
	cards, why := cardsOf(in.Cards)
	if why != "" {
		return tool.Result{Text: why, IsError: true}, nil
	}
	lines, why := linesOf(in.Lines)
	if why != "" {
		return tool.Result{Text: why, IsError: true}, nil
	}
	// A taf with no app (a door-only taf): an agent with no Card at all, which the owner confirms as it is. Only for
	// an agent planque holds no grant for, whose taf has no tool to cover: KIFF refuses it for an agent holding Cards.
	// A taf with no app may carry tafs cloud's two item Cards and nothing else (its own items in the person's Activity,
	// kiff/tafs#3057): drafted as Cards, never as no_tools, which is a draft with no Card at all.
	items := onlyItemCards(cards)
	if in.NoTools && !items {
		return t.submitNoTools(ctx, in.AgentID, in.Label, cards, lines)
	}
	// Every tool the taf was given goes on a Card, the reads too: KIFF
	// refuses any call no Card covers, so a tool left off is one the taf
	// can't use, and asks its owner for a Card it shouldn't need (Eval
	// 42781271564). A connection the draft covers in part is covered whole;
	// one it names none of may be covered by Cards in force (uncovered). The
	// setup agent's own reads aren't the taf's and aren't asked for. When
	// planque can't be read, or can't tell those reads apart, nothing is
	// checked: the draft goes as before.
	if t.granted != nil {
		// The taf's agent is the one Coach asked planque's grant for. An id
		// planque holds no grant for, in any state, is a guess (a taf's name
		// without the suffix its grant has): KIFF would make a second agent
		// and a second draft, and the approval could show either (16 Nov:
		// "row-counter" 6 s before "row-counter-szmoih7n", one Coach turn).
		// When planque can't say, the draft goes as before.
		if h, ok := t.granted.(holder); ok {
			// A taf with no app has no grant: its item Cards alone go, checked exactly by tafs cloud at Approve.
			if held, err := h.AgentHolds(ctx, in.AgentID); err == nil && !held && !items {
				return tool.Result{Text: fmt.Sprintf("Not submitted: planque holds no grant for agent %q, so it has no app to call. "+
					"A taf's draft is for the agent its planque grant names (the grant's agent): submit it again under that id, unchanged otherwise.", in.AgentID), IsError: true}, nil
			}
		}
		if names, known, err := t.granted.AgentTools(ctx, in.AgentID); err == nil && known {
			if missing := uncovered(names, cards); len(missing) > 0 {
				return tool.Result{Text: fmt.Sprintf("Not submitted: the taf was given %s, on a connection this draft covers in part, and no Card in it covers %s. "+
					"KIFF refuses every call no Card covers (no_mandate_issued), so the taf couldn't use %s. "+
					"Add each to a Card (a read gets a call count only, generous enough never to get in the way), then submit again.",
					strings.Join(missing, ", "), them(len(missing)), them(len(missing))), IsError: true}, nil
			}
		}
	}
	if why := payGrantRefusal(cards); why != "" {
		return tool.Result{Text: why, IsError: true}, nil
	}
	// Each id goes as the model named it, so a Card the agent holds is
	// revised. An account keeps the Cards of tafs made before (an Eval's
	// earlier runs), and KIFF refuses a draft naming one (409), which cost the
	// setup a turn each time (Eval 42206117004): the Card KIFF names goes
	// again under the agent's own name, once each, never a Card it accepted.
	var renamed []string
	for {
		body, _ := json.Marshal(withLines(map[string]any{"agent_id": in.AgentID, "label": in.Label, "cards": cards}, lines))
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
					text += undeclaredHint(grants, cards)
				}
			}
			return tool.Result{Text: text, IsError: true}, nil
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
		return tool.Result{Text: text}, nil
	}
}

// submitNoTools submits a draft for an agent with no Card (KIFF's no_tools): a taf with no app, which works only
// from its door. Its Cards are none, and planque must hold no grant for the agent, so nothing it could call goes
// uncovered; when planque can't say, it isn't submitted.
func (t *Tool) submitNoTools(ctx context.Context, agentID, label string, cards []contract.Card, lines json.RawMessage) (tool.Result, error) {
	if len(cards) > 0 {
		return tool.Result{Text: "Not submitted: no_tools is a draft with no Card, for a taf with no app. Send cards as [], or leave no_tools out to draft Cards.", IsError: true}, nil
	}
	if t.granted != nil {
		h, ok := t.granted.(holder)
		if !ok {
			return tool.Result{Text: "Not submitted: planque can't say whether it holds a grant for this agent, so a draft with no Card isn't sent.", IsError: true}, nil
		}
		held, err := h.AgentHolds(ctx, agentID)
		if err != nil {
			return tool.Result{Text: "Not submitted: planque didn't answer whether it holds a grant for this agent; try again.", IsError: true}, nil
		}
		if held {
			return tool.Result{Text: fmt.Sprintf("Not submitted: planque holds a grant for agent %q, so its taf has an app: draft its Cards over that app's tools, without no_tools.", agentID), IsError: true}, nil
		}
	}
	body, _ := json.Marshal(withLines(map[string]any{"agent_id": agentID, "label": label, "cards": []any{}, "no_tools": true}, lines))
	d, err := t.svc.Submit(ctx, t.tenant, t.key, body, submitted(ctx, label))
	var ke *kiffapi.Error
	if errors.As(err, &ke) {
		return tool.Result{Text: ke.Error(), IsError: true}, nil
	}
	if err != nil {
		return tool.Result{}, err
	}
	b, _ := json.Marshal(d)
	return tool.Result{Text: string(b)}, nil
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
