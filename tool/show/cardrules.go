package show

import (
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
	// Asked and Suggested say whose idea the kinds of shop were: the owner's own words for each, or the agent's pick. KIFF wants
	// some named, so an agent whose owner named none has to pick. No part of what's agreed (drafts, agreedPart).
	Asked     []AskedKind `json:"asked,omitempty"`
	Suggested bool        `json:"suggested,omitempty"`
}

// AskedKind is a kind of shop that the owner named, and the words of theirs that name it. One quote is for one kind: "from
// stationery shops only" once stood behind office supply shops too, which its owner had left out.
type AskedKind struct {
	Kind  string `json:"kind"`
	Words string `json:"words"`
}

// Buying is how a checkout pay's rule is written, and where what's bought goes: said where a connection can pay (tool/planque) and
// where such a rule is refused without it, so whoever sets up any other job never reads it. The kinds of shop are KIFF's own list,
// each with what its owner reads on the Card: a code is the card issuer's, and two of them can begin with one word and be two kinds.
var Buying = func() string {
	var kinds []string
	for _, k := range contract.ShopKinds() {
		kinds = append(kinds, k.Code+": "+k.En)
	}
	return "A checkout pay's rule has purchase {currency, categories, asked? or suggested?}, and its limits are sum(total), each with its amount and no currency; a total over any 30 days is rolling_30d. " +
		"each_call asks: each purchase asks, and one past a refused limit is refused. runs, only where the owner said that it may buy by itself: up to a figure (window each, past asks) and inside a total they gave (past asks). " +
		"At a shop where the owner has never approved a purchase themselves that went through it asks all the same, and at one where they have it doesn't: which those are isn't said here, so never say of a named shop that its first will ask. KIFF says if this account can't yet, and then each asks. " +
		"Beside one that runs, every other tool of the same browser runs too, with no limit and no kind: opening and reading its pages and the checkout, and its page tool (browse_act), since choosing, the cart and the delivery address go under the purchase's yes, and what else it does on a page still asks. asks there means a question at every page or click, so only where the owner chose that, with their words for it in that rule's asked, or a choice they picked on a question that names the tool. " +
		"categories are the kinds of shop it may buy at. Where the owner named the kinds, those and no other, and asked has each, {kind, words}, with the words of theirs that name it, copied exactly as they typed them: words that name one kind name no other. " +
		"Where they named none, every kind here that sells the thing they asked for, the general ones among them, since a shop of a kind that isn't there is refused at the end of the purchase, with suggested: true. Never every kind there is, and never one that doesn't sell it. Pick by what the owner reads for each, and not by its code: " + strings.Join(kinds, "; ") + ". " +
		"deliver_to, beside the rules, is where that's delivered: {name?, line1, line2?, postal_code, city, region?, country, its two-letter code in capitals}, each as the owner said it in this chat, never a guess. It's for this taf alone and stands over an address they keep. Leave it out where they said none: the one they keep is then used, and kiff_draft says when there's none to use."
}()

// Pays says whether a tool, by planque's name for it or KIFF's, is a checkout's pay.
func Pays(name string) bool { return checkoutPay.MatchString(foldRuleTool(name)) }

// Also names another of the taf's rules: one whose calls a limit counts too (one total in all, on one rule, that names the
// others), or the one a tool is for (Rule.For).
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

// inUnits turns a sum of money, as its person writes it, into the Card's units by its currency, exactly. The agent was to work them out
// itself, and twice wrote a figure as it was said: 30 euros was drawn as €0.30, and 135 as €1.35. So amount is what's read, and most
// beside it passes only where it's the same sum. From here on a rule holds units alone, as KIFF takes it: planque connects no money
// tool whose amount is in other units than its currency's own.
func (l *Limit) inUnits(at, code string, f *faults) {
	n, ok := currency.Units(l.Amount, code)
	most := l.Most
	l.Most = nil // a figure that's refused here is in no unit anybody can say, so nothing else is made of it
	switch {
	case l.Amount == "" && most == nil:
		f.add(at, noFigure)
	case l.Amount == "":
		f.add(at, "a sum of money goes in amount, as its person would write it, in digits, and most is left out there")
	case !currencyCode.MatchString(code):
		// Said of the currency: no amount is read before it is.
	case !ok:
		f.add(at, fmt.Sprintf("amount is written in digits, with a point before any decimals and none before thousands, and no more decimals than %s has", code))
	case n <= 0 || n > MaxRuleLimit:
		f.add(at, noFigure)
	case most != nil && *most != n:
		f.add(at, fmt.Sprintf("amount is %s and most is another sum: write the sum in amount alone, and leave most out", currency.Amount(n, code)))
	case l.Currency != "" && l.Currency != code:
		f.add(at, "what a purchase may cost is in the purchase's currency: leave currency out of its limits")
	default:
		l.Most, l.Amount, l.Currency = &n, "", code // on a purchase it's said once, and KIFF reads it on each figure
	}
}

// noFigure is said of a limit with no figure, or with one that no Card takes. It names no number: the agent copied one once.
const noFigure = "a limit has its figure: amount for a sum of money, as a person writes it; most, a whole number above 0, for a count and for a sum that isn't money. For a tool that asks every time, each_call is asks, with no limit"

// toolPays is how each of planque's pay tools pays, of KIFF's ways, and the one place that says it: a tool that learns another way
// gets it here. Its one entry is the hosted browser's, which enters a card made for the order on the shop's page.
var toolPays = map[string][]string{"browse_pay": {"card_on_page"}}

// inItsWays puts on a purchase how it's paid. Where its tool has one way there's nothing to choose, and what the agent wrote
// isn't read. Where it has more, the owner chooses, and a rule without their choice isn't kept.
func (r Rule) inItsWays(at string, f *faults) {
	can := toolPays[checkoutPay.ReplaceAllString(foldRuleTool(r.Tool), "browse_pay")]
	switch {
	case len(can) == 0:
		f.add(at, "no way to pay is known for this tool, so it can't be on the taf's rules yet: show them without it, and tell the owner that the taf stops at the checkout and they pay")
	case len(can) == 1:
		r.Purchase.Ways = slices.Clone(can)
	case len(r.Purchase.Ways) == 0 || slices.ContainsFunc(r.Purchase.Ways, func(w string) bool { return !slices.Contains(can, w) }):
		f.add(at, fmt.Sprintf("how it's paid is the owner's choice, of %s: ask them which, and put it in the purchase's ways", strings.Join(can, ", ")))
	}
}

// whoseKinds holds a purchase to saying whose idea its kinds of shop were: all the agent's, or each the owner's by words of its
// own. Which kind a quote means is for its owner to see: KIFF draws the two side by side.
func (p *Purchase) whoseKinds(at string, f *faults) {
	named := func() bool {
		said := map[string]string{}
		for _, a := range p.Asked {
			words := tool.Joined(a.Words)
			if words == "" || len([]rune(a.Words)) > maxQuote || said[a.Kind] != "" || !slices.Contains(p.Categories, a.Kind) {
				return false
			}
			for _, other := range said {
				if strings.Contains(other, words) || strings.Contains(words, other) {
					return false
				}
			}
			said[a.Kind] = words
		}
		return len(said) == len(p.Categories)
	}
	if p.Suggested == (len(p.Asked) > 0) || !p.Suggested && !named() {
		f.add(at, fmt.Sprintf("the purchase says whose idea its kinds of shop were. Where the owner named the kinds, asked has each of them once with the words of theirs that name that one, at most %d characters, copied as they typed them, and no words serve two: leave out a kind with none. Where they named none, suggested is true, with no asked", maxQuote))
	}
}

const forAnother = "for names the other rule of this notice that needs this tool, by its tool, and on where that rule has it: put that there, or leave for out"

// checkRules finds all that's wrong with the shape of a notice's rules, one for each tool, and how to write it. An empty list is
// the rules of a taf with no tools. Each sum of money comes out in units, and each purchase with how it's paid. With change they're
// what a change puts on rules in force: a field that isn't there stays as it is, and a rule that's named may be one of those.
func checkRules(rules []Rule, change bool, f *faults) {
	if len(rules) > MaxRules {
		f.add("", fmt.Sprintf("rules has at most %d rules, one per tool", MaxRules))
	}
	buysAlone := slices.ContainsFunc(rules, func(r Rule) bool { return r.Purchase != nil && r.EachCall == CallRuns })
	seen := map[Also]bool{}
	for i := range rules {
		r := &rules[i]
		at := fmt.Sprintf("rule %d (%s)", i+1, r.Tool)
		if r.Tool == "" || strings.TrimSpace(r.Tool) != r.Tool || len(r.Tool) > MaxRuleTool {
			at = fmt.Sprintf("rule %d", i+1)
			f.add(at, fmt.Sprintf("tool is planque's name for the tool, at most %d characters", MaxRuleTool))
		} else if seen[Also{r.Tool, r.On}] {
			f.add(at, "another rule is for it; one rule for each tool, or one for each connection with on")
		}
		seen[Also{r.Tool, r.On}] = true
		if r.EachCall != CallRuns && r.EachCall != CallAsks && !(change && r.EachCall == "") {
			f.add(at, "each_call is runs, or asks for a call that asks the owner every time")
		}
		if len([]rune(r.Asked)) > MaxText {
			f.add(at, "asked is the few words of the owner's this tool is for")
		}
		if r.For != nil && !change && !another(rules, *r, *r.For) {
			f.add(at, forAnother)
		}
		buys, code := Pays(r.Tool), ""
		if buys != (r.Purchase != nil) && !(buys && change) {
			if buys {
				f.add(at, "it pays, and its purchase is missing. "+Buying)
			} else {
				f.add(at, "purchase goes on a checkout pay's rule (browse_pay), and on no other")
			}
		} else if r.Purchase != nil {
			code = r.Purchase.Currency
			if !currencyCode.MatchString(code) || len(r.Purchase.Categories) == 0 {
				f.add(at, "purchase has the currency (EUR) and 1 or more categories, as the card issuer names them")
			}
			r.Purchase.whoseKinds(at, f)
			r.inItsWays(at, f)
		}
		if buys && r.EachCall == CallRuns && !change && !buysUpTo(r.Limits) {
			f.add(at, "a purchase goes by itself only up to a figure of the owner's and inside a total of theirs over a time, and asks past either: "+
				"window each with past asks, and a total with past asks (rolling_30d is a month). With one of them missing, or a total they never want passed, each_call is asks: say in text that it asks before each purchase")
		}
		for j := range r.Limits {
			r.Limits[j].check(fmt.Sprintf("limit %d of rule %d (%s)", j+1, i+1, r.Tool), *r, rules, change, buys, code, f)
		}
		// With neither its words nor the mark, the owner reads the tool as the agent's idea, beside their own words for how much of it:
		// a gap isn't an answer. Nor are a limit's words given again as the tool's: they say how much, and would vouch for the tool.
		// A gap is right where a tool asks beside a purchase that runs: its asked is their wish to be asked (tool/drafts holds it to that).
		if !r.Suggested && !(change && r.EachCall == "") && (r.sayOfLimits() ||
			tool.Joined(r.Asked) == "" && !(r.EachCall == CallAsks && buysAlone) &&
				slices.ContainsFunc(r.Limits, func(l Limit) bool { return l.Asked != "" && !l.Suggested })) {
			f.add(at, "the owner gave a limit there in their own words, and nothing says whose idea the tool was. Copy into the rule's asked the words of theirs that the tool itself is for, and not the limit's alone. Where one sentence says both, the limit's asked is only the part that says how much, and the rule's may hold it with the rest around it. Where they asked for no such thing, suggested is true")
		}
	}
}

// check finds all that's wrong with one limit of r, where buys says that r is a checkout pay's and code is its currency.
func (l *Limit) check(at string, r Rule, rules []Rule, change, buys bool, code string, f *faults) {
	counts, priced := l.Of == "count", r.Purchase != nil // a purchase says its currency once, for all of its sums
	if !counts && !sumPattern.MatchString(l.Of) {
		f.add(at, "of is count, or sum(<the tool's argument>)")
	}
	switch {
	case priced && !counts:
		l.inUnits(at, code, f)
	case !counts && l.Currency != noCurrency:
		l.inUnits(at, l.Currency, f)
	case l.Amount != "":
		f.add(at, "amount is for a sum of money; a count, and a sum with currency none, have most")
	case l.Most == nil || *l.Most <= 0 || *l.Most > MaxRuleLimit:
		f.add(at, noFigure)
	}
	switch {
	case !counts && l.Currency == "" && !priced:
		f.add(at, "a sum of money has its currency, the one the tool's amount is in (EUR); a sum of anything else, currency none")
	case l.Currency != "" && l.Currency != noCurrency && !currencyCode.MatchString(l.Currency):
		f.add(at, "currency is the ISO 4217 code of the amount (EUR)")
	}
	windows := grammarWindows()
	if buys {
		windows = append(windows, month)
	}
	if l.Window != eachCall && !slices.Contains(windows, l.Window) {
		f.add(at, "window is each, for one call, or "+strings.Join(windows, ", "))
	}
	if l.Past != pastAsks && l.Past != pastRefused {
		f.add(at, "past is asks or refused, what happens to a call past it")
	}
	if l.Per != "" && !perPattern.MatchString(l.Per) {
		f.add(at, "per is the argument each item is counted by")
	}
	if len([]rune(l.Asked)) > maxQuote {
		f.add(at, fmt.Sprintf("asked is the few words of the owner's this limit is from, at most %d characters", maxQuote))
	}
	if len(l.With) == 0 && !change {
		l.With = nil // a new taf's rule has nobody to leave out
	}
	if len(l.With) > 0 && l.Window == eachCall {
		f.add(at, "with is for a total over a time that several tools share; each is one call of one tool")
	}
	if !change && slices.ContainsFunc(l.With, func(a Also) bool { return !another(rules, r, a) }) {
		f.add(at, "with names other rules of this notice, by their tool, and on where the rule has it")
	}
}

// another says whether a names a rule of these other than r.
func another(rules []Rule, r Rule, a Also) bool {
	return a != Also{r.Tool, r.On} && slices.ContainsFunc(rules, func(o Rule) bool { return a == Also{o.Tool, o.On} })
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
