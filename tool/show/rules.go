package show

import (
	"cmp"
	"fmt"
	"github.com/kiff/cloud/contract"
	"regexp"
	"slices"
	"strings"
	"unicode"
	"unicode/utf8"
)

// A rules notice says, beside its words, what the owner agrees to for each
// tool the draft will cover: what happens past its limit (Over), and the
// figures of those limits (Limits). The confirm that agrees to them names the
// notice (Component.Agrees), and the owner agrees by tapping its option whose
// value is Agree. tafs cloud checks the draft's Cards against the newest rules
// the owner agreed, at Approve (kiff/tafs, runtime/src/cloud/rules.ts): the
// limits here are what it reads, published for it in testdata/rules-notice.json
// (which it pins), so a notice it would read as carrying no rules is refused
// here instead.
const (
	MaxRules      = 64
	MaxRuleLimits = 4
	MaxRuleTool   = 128
	// MaxRuleTitle is the most a rule's title or a limit's per_label is, in
	// characters: a short name, never a sentence.
	MaxRuleTitle = 80
	// MaxRuleLimit is the largest limit, 2^53-1: tafs cloud reads the
	// notice in JavaScript, where a larger integer is rounded, so the figure
	// it checked would not be the one the owner agreed (as KIFF and planque
	// refuse past it).
	MaxRuleLimit = 1<<53 - 1
	// Agree is the value of a confirm's option by which the owner agrees to
	// the rules notice it names.
	Agree = "agree"
)

// Rule is one tool's: Tool is planque's name for it before KIFF's suffix
// (send_reply, not send_reply_k3f9), since the rules are agreed before the
// tools are declared; Over is ask or refuse: what happens past a limit that
// doesn't say its own.
//
// Title and Currency are optional, for the lines tafs cloud writes from the
// figures (limit_lines): Title is the tool in the notice's own words
// ("replies to customers"), never a figure, which come only from Limits;
// Currency is the ISO 4217 code of a sum(<arg>) figure's minor units, so a
// line says €5.00 and not 500. A rule without them is read as before. A
// checkout pay's rule carries it with no sum: the currency the owner gave for
// its purchases, which its Card's purchase rule carries (KIFF's currency).
//
// DeliverTo is a checkout pay's only: the one address its purchases are
// delivered to, as the owner gave it, which its Card's purchase rule carries
// (KIFF's deliver_to) and tafs cloud checks the draft's against. The notice
// writes it, so its numbers (a street's, a postcode) are figures it may say.
//
// Ways are a checkout pay's only too: how the owner pays, the ways they
// picked, each once, in their order (shop_system, card_on_page, chrome_ready,
// shop_page), which its Card's purchase rule carries (KIFF's ways). tafs cloud
// signs no paying Card whose agreed rule has none, and checks the draft's
// against them.
//
// Categories are a checkout pay's only as well: the kinds of shop the owner
// said it may buy from, as the card issuers' merchant category names KIFF's
// purchase rule holds (stationery_stores_office_and_school_supply_stores),
// each once, so the notice holds every answer a pay's Card is built from.
// agents checks their shape only: KIFF refuses a name it doesn't know, on the
// preview, and people read them in KIFF's own words.
//
// Line is the notice's row for this rule, in the owner's words, every limit
// in digits. When every rule carries one, show writes the notice's text from
// them, one a row, so the notice can't hold fewer rows than rules however
// Coach writes (an Eval saw three rules on one line, three rounds running).
//
// Suggested marks a tool the agent proposed and the owner didn't ask for;
// Limit's marks a figure. tafs cloud labels the row as the agent's idea, so
// the owner sees whose it was before they agree. It's a label only: nothing
// is refused for it.
type Rule struct {
	Tool       string   `json:"tool"`
	Over       string   `json:"over"`
	Limits     []Limit  `json:"limits,omitempty"`
	Title      string   `json:"title,omitempty"`
	Currency   string   `json:"currency,omitempty"`
	DeliverTo  *Address `json:"deliver_to,omitempty"`
	Ways       []string `json:"ways,omitempty"`
	Categories []string `json:"categories,omitempty"`
	Line       string   `json:"line,omitempty"`
	Suggested  bool     `json:"suggested,omitempty"`
}

// PayWays are the ways a purchase may be paid, as KIFF's Card names them
// (contract.CardPurchase.Ways; tafs's contracts/payment-ways.json).
var PayWays = []string{"shop_system", "card_on_page", "chrome_ready", "shop_page"}

// checkWaysQuestion refuses a question that offers some of the ways to pay but not all four: the owner picks among
// them all, never among the agent's pick, and tafs cloud counts only a question offering the four as the ways
// question, so a narrower one would ask the owner again. A question naming none of them is any other question.
func checkWaysQuestion(q Question) error {
	offered := 0
	for _, o := range q.Options {
		if slices.Contains(PayWays, o.Value) {
			offered++
		}
	}
	if offered == 0 || (offered == len(PayWays) && len(q.Options) == len(PayWays)) {
		return nil
	}
	return fmt.Errorf("question %s offers all four ways or none: a ways question's options are exactly %s, each once and nothing else, whatever fits this shop; the owner picks", q.ID, strings.Join(PayWays, ", "))
}

// Address is a delivery address in the shape of KIFF's Card (contract.CardAddress): line1, postal_code, city and
// country (ISO 3166-1 alpha-2, as KIFF reads it) always; name, line2 and region only when the owner gave them.
type Address struct {
	Name       string `json:"name,omitempty"`
	Line1      string `json:"line1"`
	Line2      string `json:"line2,omitempty"`
	PostalCode string `json:"postal_code"`
	City       string `json:"city"`
	Region     string `json:"region,omitempty"`
	Country    string `json:"country"`
}

// MaxAddressField is the most an address field is, in characters.
const MaxAddressField = 200

var countryCode = regexp.MustCompile(`^[A-Z]{2}$`)

// checkAddress: each field one line and at most MaxAddressField, the four KIFF needs given, the country its code.
func checkAddress(at string, a *Address) error {
	fields := []struct {
		name, v  string
		required bool
	}{
		{"name", a.Name, false}, {"line1", a.Line1, true}, {"line2", a.Line2, false},
		{"postal_code", a.PostalCode, true}, {"city", a.City, true}, {"region", a.Region, false}, {"country", a.Country, true},
	}
	for _, f := range fields {
		switch {
		case f.required && strings.TrimSpace(f.v) == "":
			return fmt.Errorf("%s: deliver_to.%s is required: line1, postal_code, city and country, as the owner gave them", at, f.name)
		case utf8.RuneCountInString(f.v) > MaxAddressField:
			return fmt.Errorf("%s: deliver_to.%s is at most %d characters", at, f.name, MaxAddressField)
		case strings.ContainsAny(f.v, "\n\r\t"):
			return fmt.Errorf("%s: deliver_to.%s is one line", at, f.name)
		}
	}
	if !countryCode.MatchString(a.Country) {
		return fmt.Errorf("%s: deliver_to.country is the country's two-letter code, in capitals (FR)", at)
	}
	return nil
}

// Limit is one figure the owner agreed for a tool: Quantity (count, or
// sum(<arg>)) over Window (call, or any window of a Card), at most Limit, in the
// Card's own units (minor units of the connection's currency for an amount).
// Per, when given, is a total for each item ("one invoice per order, ever"):
// the argument the Card's aggregate counts it by (its per), over any of a
// Card's windows but call, so tafs cloud signs only the per totals agreed.
// Limit is required: 0 is a figure (never), so a pointer tells it from unsaid.
// Over, when given, is what happens past this figure, where it differs from
// the rule's: ask past €5 a refund, refuse past €50 a day (Eval 16).
// PerLabel, with Per only, is what Per counts in the notice's own words:
// the noun alone, singular ("customer", not "each customer"), since tafs
// cloud's line says "for each" in the owner's language; never a figure.
type Limit struct {
	Quantity string `json:"quantity"`
	Window   string `json:"window"`
	Limit    *int64 `json:"limit"`
	Over     string `json:"over,omitempty"`
	Per      string `json:"per,omitempty"`
	PerLabel string `json:"per_label,omitempty"`
	// Suggested marks a figure the agent proposed (Rule.Suggested marks the tool).
	Suggested bool `json:"suggested,omitempty"`
}

var (
	overs       = []string{"ask", "refuse"}
	ruleWindows = append([]string{"call"}, grammarWindows()...)
	// perWindows are a Card aggregate's windows, as KIFF's Card grammar serves
	// them (contract.CardGrammar): a total for each item may be over any of
	// them. Read from KIFF, never copied here.
	perWindows   = grammarWindows()
	perPattern   = regexp.MustCompile(`^[A-Za-z0-9_.]{1,64}$`)
	sumPattern   = regexp.MustCompile(`^sum\([A-Za-z0-9_.]{1,64}\)$`)
	foldRuleTool = func(s string) string { return strings.ToLower(strings.TrimSpace(s)) }
	currencyCode = regexp.MustCompile(`^[A-Z]{3}$`)
)

// ruleWords checks a rule's title or a limit's per_label: short, one line,
// and no digit, so it can never carry a figure of its own beside the agreed
// ones.
func ruleWords(name, s string) error {
	switch {
	case utf8.RuneCountInString(s) > MaxRuleTitle:
		return fmt.Errorf("%s is at most %d characters: a short name", name, MaxRuleTitle)
	case strings.TrimSpace(s) != s || strings.ContainsAny(s, "\n\r\t"):
		return fmt.Errorf("%s is one line, with no spaces around it", name)
	case strings.IndexFunc(s, unicode.IsDigit) >= 0:
		return fmt.Errorf("%s names the tool or what is counted, with no figure: the figures are the limits'", name)
	}
	return nil
}

// checkRules: a rules notice's rules, one per tool. An empty list is the
// rules of a taf with no tools: nothing is limited, and the owner's Agree
// names the notice's words, never nothing; it agrees to no tool.
func checkRules(rules []Rule) error {
	if len(rules) > MaxRules {
		return fmt.Errorf("rules has at most %d rules, one per tool", MaxRules)
	}
	tools := map[string]bool{}
	for i, r := range rules {
		name := foldRuleTool(r.Tool)
		switch {
		case name == "":
			return fmt.Errorf("rule %d: tool is required, planque's name before KIFF's suffix", i+1)
		case len(strings.TrimSpace(r.Tool)) > MaxRuleTool:
			return fmt.Errorf("rule %d: tool is at most %d characters", i+1, MaxRuleTool)
		case tools[name]:
			return fmt.Errorf("rule %d: another rule has tool %q; one rule per tool", i+1, r.Tool)
		case !slices.Contains(overs, r.Over):
			return fmt.Errorf("rule %d (%s): over is ask or refuse", i+1, r.Tool)
		case r.Limits != nil && len(r.Limits) == 0:
			return fmt.Errorf("rule %d (%s): limits, when given, has at least one limit: leave it out for none", i+1, r.Tool)
		case len(r.Limits) > MaxRuleLimits:
			return fmt.Errorf("rule %d (%s): at most %d limits", i+1, r.Tool, MaxRuleLimits)
		}
		if r.Title != "" {
			if err := ruleWords(fmt.Sprintf("rule %d (%s): title", i+1, r.Tool), r.Title); err != nil {
				return err
			}
		}
		if r.Currency != "" {
			if !currencyCode.MatchString(r.Currency) {
				return fmt.Errorf("rule %d (%s): currency is the ISO 4217 code of its amounts, three capital letters (EUR)", i+1, r.Tool)
			}
			if !checkoutPay.MatchString(name) && !slices.ContainsFunc(r.Limits, func(l Limit) bool { return sumPattern.MatchString(l.Quantity) }) {
				return fmt.Errorf("rule %d (%s): currency is for a rule with a sum(<arg>) limit, or a checkout pay's; leave it out otherwise", i+1, r.Tool)
			}
		}
		if r.DeliverTo != nil {
			if !checkoutPay.MatchString(name) {
				return fmt.Errorf("rule %d (%s): deliver_to is a checkout pay's (browse_pay) only: where its purchases are delivered", i+1, r.Tool)
			}
			if err := checkAddress(fmt.Sprintf("rule %d (%s)", i+1, r.Tool), r.DeliverTo); err != nil {
				return err
			}
		}
		if r.Ways != nil {
			if err := checkWays(i, r, name); err != nil {
				return err
			}
		}
		if r.Categories != nil {
			if err := checkCategories(i, r, name); err != nil {
				return err
			}
		}
		tools[name] = true
		pairs := map[string]bool{}
		for j, l := range r.Limits {
			at := fmt.Sprintf("rule %d (%s), limit %d", i+1, r.Tool, j+1)
			// The same figure may be there twice, once asked and once refused: ask past €50 a day, never past €200.
			pair := strings.Join([]string{l.Quantity, l.Window, l.Per, cmp.Or(l.Over, r.Over)}, " ")
			switch {
			case l.Quantity != "count" && !sumPattern.MatchString(l.Quantity):
				return fmt.Errorf("%s: quantity is count or sum(<arg>), as on the Card", at)
			case l.Per != "" && !perPattern.MatchString(l.Per):
				return fmt.Errorf("%s: per is the argument each item is counted by, as on the Card's aggregate", at)
			case l.Per != "" && !slices.Contains(perWindows, l.Window):
				return fmt.Errorf("%s: a total for each item has the window of the Card's aggregate: %s", at, strings.Join(perWindows, ", "))
			case l.Per == "" && !slices.Contains(ruleWindows, l.Window):
				return fmt.Errorf("%s: window is call, or the Card's aggregate's: %s", at, strings.Join(perWindows, ", "))
			case l.Over != "" && !slices.Contains(overs, l.Over):
				return fmt.Errorf("%s: over is ask or refuse, or left out for the rule's", at)
			case l.Limit == nil:
				return fmt.Errorf("%s: limit is required, in the Card's units", at)
			case *l.Limit < 0:
				return fmt.Errorf("%s: limit is 0 or more", at)
			case *l.Limit > MaxRuleLimit:
				// No figure here: Coach reads this refusal, and copied the
				// largest limit into a Card once (Eval 16).
				return fmt.Errorf("%s: limit is larger than a Card takes; give the figure the owner agreed, in the Card's own units", at)
			case l.PerLabel != "" && l.Per == "":
				return fmt.Errorf("%s: per_label names what per counts; leave it out without per", at)
			case pairs[pair]:
				return fmt.Errorf("%s: another limit has %s per %s with the same over; one figure each, or one that asks and one that refuses", at, l.Quantity, l.Window)
			}
			if l.PerLabel != "" {
				if err := ruleWords(at+": per_label", l.PerLabel); err != nil {
					return err
				}
			}
			pairs[pair] = true
		}
	}
	return nil
}

// checkWays: a checkout pay's ways, at least one, each a way KIFF knows, each once.
func checkWays(i int, r Rule, name string) error {
	at := fmt.Sprintf("rule %d (%s)", i+1, r.Tool)
	switch {
	case !checkoutPay.MatchString(name):
		return fmt.Errorf("%s: ways are a checkout pay's (browse_pay) only: how its purchases are paid", at)
	case len(r.Ways) == 0:
		return fmt.Errorf("%s: ways, when given, has at least one way: the ones the owner picked", at)
	}
	seen := map[string]bool{}
	for _, w := range r.Ways {
		switch {
		case !slices.Contains(PayWays, w):
			return fmt.Errorf("%s: a way is %s or %s, as KIFF's Card names it", at, strings.Join(PayWays[:len(PayWays)-1], ", "), PayWays[len(PayWays)-1])
		case seen[w]:
			return fmt.Errorf("%s: ways has each way once, in the owner's order", at)
		}
		seen[w] = true
	}
	return nil
}

// MaxRuleCategories is how many kinds of shop a checkout pay's rule names, as
// many as KIFF's purchase rule takes (MaxPurchaseCategories).
const MaxRuleCategories = 20

// categoryName is a merchant category's name, as KIFF's purchase rule holds it
// and tafs cloud reads it ([a-z0-9_]{1,80}).
var categoryName = regexp.MustCompile(`^[a-z0-9_]{1,80}$`)

// checkCategories: a checkout pay's kinds of shop, 1 to MaxRuleCategories, each
// once, each a merchant category's name.
func checkCategories(i int, r Rule, name string) error {
	at := fmt.Sprintf("rule %d (%s)", i+1, r.Tool)
	switch {
	case !checkoutPay.MatchString(name):
		return fmt.Errorf("%s: categories are a checkout pay's (browse_pay) only: the kinds of shop it may buy from", at)
	case len(r.Categories) == 0:
		return fmt.Errorf("%s: categories, when given, has at least one: the kinds of shop the owner named", at)
	case len(r.Categories) > MaxRuleCategories:
		return fmt.Errorf("%s: at most %d categories", at, MaxRuleCategories)
	}
	seen := map[string]bool{}
	for _, c := range r.Categories {
		switch {
		case !categoryName.MatchString(c):
			return fmt.Errorf("%s: a category is a merchant category's name as KIFF's purchase rule holds it (stationery_stores_office_and_school_supply_stores), not the owner's words", at)
		case seen[c]:
			return fmt.Errorf("%s: categories has each kind of shop once", at)
		}
		seen[c] = true
	}
	return nil
}

// checkAgrees: a confirm that agrees names a notice by its id, and has the
// option the owner taps to agree.
func checkAgrees(agrees string, options []Option) error {
	if agrees == "" {
		// An Agree with no notice named agrees to nothing the owner can read: every app draws it as rules that didn't
		// come through. It's refused here, so the agent shows the notice with its rules and a confirm naming it.
		if slices.ContainsFunc(options, func(o Option) bool { return o.Value == Agree }) {
			return fmt.Errorf("a confirm with an option %q agrees to rules: set agrees to the id of the rules notice (type notice, with rules) shown before it, and show that notice first if it wasn't", Agree)
		}
		return nil
	}
	if !idPattern.MatchString(agrees) {
		return fmt.Errorf("agrees names the rules notice by its id, 1 to 64 of a-z 0-9 - _")
	}
	if !slices.ContainsFunc(options, func(o Option) bool { return o.Value == Agree }) {
		return fmt.Errorf("a confirm that agrees has an option with value %q, which the owner taps to agree", Agree)
	}
	return nil
}

// grammarWindows are the window ids of KIFF's Card grammar, in its order.
func grammarWindows() []string {
	var ids []string
	for _, w := range contract.CardGrammar().Windows {
		ids = append(ids, w.ID)
	}
	return ids
}
