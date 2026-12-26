package show

import (
	"encoding/json"
	"fmt"
	"slices"
	"strings"

	"github.com/kiff/cloud/contract"

	"github.com/kiff/agents/currency"
	"github.com/kiff/agents/tool"
)

// The shape KIFF writes a taf's Cards from (kiff/cloud, "From rules, in place of Cards"), on a rules notice: what each call
// does (EachCall), and each limit with what happens past it. The draft tool hands it to KIFF as it is, so what the owner
// agreed is what KIFF is given, and nobody writes it a second time. KIFF says which rule it can't hold, and why; only the
// shape is checked here.

// Purchase is what a checkout pay's rule says may be bought: the currency, how it's paid, in the owner's order, and the
// kinds of shop. How it's paid is put on by inItsWays. Where it's delivered is never here: it's the notice's own (Component.DeliverTo), or the owner's one saved address,
// and goes to KIFF from their own session either way.
type Purchase struct {
	Currency   string   `json:"currency"`
	Ways       []string `json:"ways,omitempty"`
	Categories []string `json:"categories"`
	// Asked and Suggested say whose idea the kinds of shop were, as a figure's do: the owner's own words for them, or the agent's
	// pick. KIFF wants some named, so an agent whose owner named none has to pick. No part of what's agreed (drafts, agreedPart).
	Asked     string `json:"asked,omitempty"`
	Suggested bool   `json:"suggested,omitempty"`
}

// shopKinds is every kind of shop that a Card may name, as KIFF has them, for the schema: whoever writes a rule that buys picks
// from KIFF's own list, and KIFF refuses any other.
var shopKinds = func() string {
	b, _ := json.Marshal(contract.ShopKindCodes())
	return string(b)
}()

// Also is another of the taf's rules whose calls a limit counts too: one total in all, on one rule, that names the others.
type Also struct {
	Tool string `json:"tool"`
	On   string `json:"on,omitempty"`
}

// What each call of a tool does, and what happens past a limit, as KIFF spells them.
const (
	CallRuns    = "runs"
	CallAsks    = "asks"
	pastAsks    = "asks"
	pastRefused = "refused"
	eachCall    = "each"
	month       = "rolling_30d" // a checkout pay's total alone: no other limit of a Card has it
	// noCurrency is the currency of a sum that's no money (hours, pieces): said once, so that a sum whose currency was
	// forgotten is asked for here, before the owner reads the rules, and not by KIFF after they did.
	noCurrency = "none"
	// maxQuote is the most KIFF shows of what somebody typed beside a limit.
	maxQuote = 120
)

// CardShape says whether rules are in the shape KIFF writes Cards from. The one before it (over, and limits by quantity) is
// read for the conversations that showed one.
func CardShape(rules []Rule) bool {
	return slices.ContainsFunc(rules, func(r Rule) bool { return r.EachCall != "" })
}

// noMoney leaves out of rules the currency of a sum that has none: KIFF and tafs cloud read a limit with no currency.
func noMoney(rules []Rule) {
	for _, r := range rules {
		for j := range r.Limits {
			if r.Limits[j].Currency == noCurrency {
				r.Limits[j].Currency = ""
			}
		}
	}
}

// buysUpTo says whether limits let a purchase go by itself: up to a figure for one, inside totals over a time, asking past each.
// Whether KIFF pays such a purchase on this account is KIFF's to say, and it's told on the draft.
func buysUpTo(limits []Limit) bool {
	each, total := false, false
	for _, l := range limits {
		switch {
		case l.Window == eachCall:
			each = each || l.Past == pastAsks && l.Of != "count"
		case l.Past != pastAsks:
			return false
		default:
			total = total || l.Of != "count"
		}
	}
	return each && total
}

// inUnits turns each amount of what a checkout pay may cost into the Card's units, exactly, in the rule's currency. That tool
// sends no amount, so nothing would tell the agent what a bare number is in: "up to 30 euros" was once written as 30, and
// drawn as €0.30. From here on a rule holds units alone, as KIFF takes it.
func inUnits(rules []Rule) error {
	for i, r := range rules {
		for j := range r.Limits {
			l := &r.Limits[j]
			if l.Amount == "" {
				continue
			}
			at := fmt.Sprintf("rule %d (%s), limit %d", i+1, r.Tool, j+1)
			if r.Purchase == nil || l.Of == "count" || l.Most != nil {
				return fmt.Errorf("%s: amount is what a checkout pay may cost, of sum(total), and stands alone; every other limit has most", at)
			}
			n, ok := currency.Units(l.Amount, r.Purchase.Currency)
			if !ok {
				return fmt.Errorf("%s: amount is written in digits, with a point before any decimals and none before thousands, and no more decimals than %s has: 30, or 1200.50 of a currency with cents", at, r.Purchase.Currency)
			}
			l.Most, l.Amount = &n, ""
		}
	}
	return nil
}

// toolPays is how each of planque's pay tools pays, of KIFF's ways, and the one place that says it: a tool that learns another way
// gets it here. Its one entry is the hosted browser's, which enters a card made for the order on the shop's page.
var toolPays = map[string][]string{"browse_pay": {"card_on_page"}}

// inItsWays puts on each purchase how it's paid. Where its tool has one way there's nothing to choose, and what the agent wrote
// isn't read. Where it has more, the owner chooses, and a rule without their choice isn't kept.
func inItsWays(rules []Rule) error {
	for i, r := range rules {
		if r.Purchase == nil {
			continue
		}
		can := toolPays[checkoutPay.ReplaceAllString(foldRuleTool(r.Tool), "browse_pay")]
		switch {
		case len(can) == 0:
			return fmt.Errorf("rule %d (%s): no way to pay is known for this tool, so it can't be on the taf's rules yet: show them without it, and tell the owner that the taf stops at the checkout and they pay", i+1, r.Tool)
		case len(can) == 1:
			r.Purchase.Ways = slices.Clone(can)
		case len(r.Purchase.Ways) == 0 || slices.ContainsFunc(r.Purchase.Ways, func(w string) bool { return !slices.Contains(can, w) }):
			return fmt.Errorf("rule %d (%s): how it's paid is the owner's choice, of %s: ask them which, and put it in the purchase's ways", i+1, r.Tool, strings.Join(can, ", "))
		}
	}
	return nil
}

// amountsNotUnits refuses a notice whose agent wrote what a checkout pay may cost as most: nothing says which unit it was in.
func amountsNotUnits(input json.RawMessage) error {
	var c struct {
		Rules []struct {
			Tool     string           `json:"tool"`
			Purchase *json.RawMessage `json:"purchase"`
			Limits   []struct {
				Of   string           `json:"of"`
				Most *json.RawMessage `json:"most"`
			} `json:"limits"`
		} `json:"rules"`
	}
	if json.Unmarshal(input, &c) != nil {
		return nil // said by Parse
	}
	for i, r := range c.Rules {
		for j, l := range r.Limits {
			if r.Purchase != nil && l.Of != "count" && l.Most != nil {
				return fmt.Errorf("rule %d (%s), limit %d: what a checkout pay may cost goes in amount, as its person would write it, and never in most: 30 for 30 euros, 30.50 for 30 euros 50. The owner hasn't seen this notice: show it again with it", i+1, r.Tool, j+1)
			}
		}
	}
	return nil
}

// checkCardRules is the first thing wrong with the shape of a notice's rules, and how to write it.
func checkCardRules(rules []Rule) error {
	buysAlone := slices.ContainsFunc(rules, func(r Rule) bool { return r.Purchase != nil && r.EachCall == CallRuns })
	var unsaid []string // the rules whose tool nobody is named for: all of them in one answer
	seen := map[string]bool{}
	for i, r := range rules {
		at := fmt.Sprintf("rule %d (%s)", i+1, r.Tool)
		switch {
		case r.Tool == "" || strings.TrimSpace(r.Tool) != r.Tool || len(r.Tool) > MaxRuleTool:
			return fmt.Errorf("rule %d: tool is planque's name for the tool, at most %d characters", i+1, MaxRuleTool)
		case seen[r.Tool+"\n"+r.On]:
			return fmt.Errorf("%s: another rule is for it; one rule for each tool, or one for each connection with on", at)
		case r.EachCall != CallRuns && r.EachCall != CallAsks:
			return fmt.Errorf("%s: each_call is runs, or asks for a call that asks the owner every time", at)
		case r.Over != "" || r.Title != "" || r.Currency != "" || r.Ways != nil || r.DeliverTo != nil:
			return fmt.Errorf("%s: a rule has tool, each_call and limits, and for a checkout pay purchase; over, title, currency, ways and deliver_to are no part of it. A limit has its own past and currency; deliver_to stands beside rules, on the notice itself", at)
		case checkoutPay.MatchString(foldRuleTool(r.Tool)) != (r.Purchase != nil):
			return fmt.Errorf("%s: purchase {currency, categories} goes on a checkout pay's rule (browse_pay), and on no other", at)
		case len([]rune(r.Asked)) > MaxText:
			return fmt.Errorf("%s: asked is the few words of the owner's this tool is for", at)
		}
		seen[r.Tool+"\n"+r.On] = true
		if p := r.Purchase; p != nil {
			switch {
			case r.EachCall == CallRuns && !buysUpTo(r.Limits):
				return fmt.Errorf("%s: a purchase goes by itself only up to a figure of the owner's and inside a total of theirs over a time, and asks past either: "+
					"window each with past asks, and a total with past asks (rolling_30d is a month). With one of them missing, or a total they never want passed, each_call is asks: say in text that it asks before each purchase", at)
			case !currencyCode.MatchString(p.Currency) || len(p.Categories) == 0:
				return fmt.Errorf("%s: purchase has the currency (EUR) and 1 or more categories, as the card issuer names them", at)
			}
		}
		for j, l := range r.Limits {
			at := fmt.Sprintf("%s, limit %d", at, j+1)
			switch {
			case l.Quantity != "" || l.Limit != nil || l.Over != "" || l.PerLabel != "":
				return fmt.Errorf("%s: a limit is {of, most, currency?, window, past, per?, with?}", at)
			case len([]rune(l.Asked)) > maxQuote:
				return fmt.Errorf("%s: asked is the few words of the owner's this limit is from, at most %d characters", at, maxQuote)
			case l.Of != "count" && !sumPattern.MatchString(l.Of):
				return fmt.Errorf("%s: of is count, or sum(<the tool's argument>)", at)
			case l.Most == nil || *l.Most <= 0 || *l.Most > MaxRuleLimit:
				return fmt.Errorf("%s: a limit has its figure: most, above 0, in the tool's own units, or, for what a checkout pay may cost, amount, as a person writes it. For a tool that asks every time, each_call is asks, with no limit", at)
			case l.Window != eachCall && !slices.Contains(grammarWindows(), l.Window) && (l.Window != month || r.Purchase == nil):
				return fmt.Errorf("%s: window is each, for one call, or %s", at, strings.Join(grammarWindows(), ", "))
			case l.Past != pastAsks && l.Past != pastRefused:
				return fmt.Errorf("%s: past is asks or refused, what happens to a call past it", at)
			case l.Per != "" && !perPattern.MatchString(l.Per):
				return fmt.Errorf("%s: per is the argument each item is counted by", at)
			case l.Of != "count" && l.Currency == "" && r.Purchase == nil:
				return fmt.Errorf("%s: a sum of money has its currency, the one the tool's amount is in (EUR); a sum of anything else, currency none. The owner hasn't seen this notice: show it again with it", at)
			case l.Currency != "" && l.Currency != noCurrency && !currencyCode.MatchString(l.Currency):
				return fmt.Errorf("%s: currency is the ISO 4217 code of the amount (EUR)", at)
			case len(l.With) > 0 && l.Window == eachCall:
				return fmt.Errorf("%s: with is for a total over a time that several tools share; each is one call of one tool", at)
			case slices.ContainsFunc(l.With, func(a Also) bool {
				return a == Also{r.Tool, r.On} || !slices.ContainsFunc(rules, func(o Rule) bool { return o.Tool == a.Tool && o.On == a.On })
			}):
				return fmt.Errorf("%s: with names other rules of this notice, by their tool, and on where the rule has it", at)
			}
		}
		// With neither its words nor the mark, the owner reads the tool as the agent's idea, beside their own words for how much of it:
		// a gap isn't an answer. Nor are a limit's words given again as the tool's: they say how much, and would vouch for the tool.
		// A gap is right where a tool asks beside a purchase that runs: its asked is their wish to be asked (tool/drafts holds it to that).
		if !r.Suggested && (r.sayOfLimits() ||
			tool.Joined(r.Asked) == "" && !(r.EachCall == CallAsks && buysAlone) &&
				slices.ContainsFunc(r.Limits, func(l Limit) bool { return l.Asked != "" && !l.Suggested })) {
			unsaid = append(unsaid, at)
		}
	}
	if len(unsaid) > 0 {
		return fmt.Errorf("%s: the owner gave a limit there in their own words, and nothing says whose idea the tool was. For each, copy into the rule's asked the words of theirs that the tool itself is for, and not the limit's alone. Where one sentence says both, the limit's asked is only the part that says how much, and the rule's may hold it with the rest around it. Where they asked for no such thing, suggested is true. The owner hasn't seen this notice: show it again with one of the two on each of them", strings.Join(unsaid, ", "))
	}
	return nil
}

// sayOfLimits says whether r's asked is made of its own limits' words and nothing else.
func (r Rule) sayOfLimits() bool {
	rest := tool.Joined(r.Asked)
	if rest == "" {
		return false
	}
	said := make([]string, 0, len(r.Limits))
	for _, l := range r.Limits {
		said = append(said, tool.Joined(l.Asked))
	}
	slices.SortFunc(said, func(a, b string) int { return len(b) - len(a) }) // one limit's words may stand in another's
	for _, w := range said {
		if w != "" {
			rest = strings.ReplaceAll(rest, w, "")
		}
	}
	return rest == ""
}
