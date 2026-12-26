package show

import (
	"cmp"
	"encoding/json"
	"fmt"
	"github.com/kiff/cloud/contract"
	"regexp"
	"slices"
	"strings"
	"unicode"
	"unicode/utf8"
)

// A rules notice says the job, in the agent's words, and carries beside them,
// as data, the rules the draft will cover: what happens past each tool's limit
// (Over), and the figures of those limits (Limits). Its words hold no rule:
// what runs, what asks and each limit are KIFF's lines, drawn on the approval
// that comes after it, and that one tap is the owner's yes. tafs cloud checks
// the draft's Cards against the newest rules, at Approve (kiff/tafs,
// runtime/src/cloud/rules.ts): the limits here are what it reads, published for
// it in testdata/rules-notice.json (which it pins), so a notice it would read
// as carrying no rules is refused here instead.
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
	// Agree is the value of the option by which the owner agreed to a rules
	// notice, on a confirm shown before the approval alone did.
	Agree = "agree"
)

// Rule is one tool's: Tool is planque's name for it before KIFF's suffix
// (send_reply, not send_reply_k3f9), since the rules are agreed before the
// tools are declared; Over is ask or refuse: what happens past a limit that
// doesn't say its own.
//
// Title and Currency are optional: Title is the tool in the owner's own words
// ("replies to customers"), never a figure, which come only from Limits;
// Currency is the ISO 4217 code of a sum(<arg>) figure's minor units, so 500
// is €5.00. A rule without them is read as before. A checkout pay's rule carries it with no sum: the currency the owner gave for
// its purchases, which its Card's purchase rule carries (KIFF's currency).
//
// DeliverTo is a checkout pay's only: the one address its purchases are
// delivered to, as the owner gave it, which its Card's purchase rule carries
// (KIFF's deliver_to) and tafs cloud checks the draft's against.
//
// Ways are a checkout pay's only too: how the owner pays, the ways they
// picked, each once, in their order (shop_system, card_on_page, chrome_ready,
// shop_page), which its Card's purchase rule carries (KIFF's ways). tafs cloud
// signs no paying Card whose agreed rule has none, and checks the draft's
// against them.
//
// Suggested marks a tool the agent proposed and the owner didn't ask for;
// Limit's marks a figure. tafs cloud labels the row as the agent's idea, so
// the owner sees whose it was before they agree. It's a label only: nothing
// is refused for it.
type Rule struct {
	Tool string `json:"tool"`
	// On, EachCall, Wait and Purchase are a rule's in the shape KIFF writes Cards from (cardrules.go); Over, Title, Currency,
	// DeliverTo and Ways the one before it. Asked is beside either: the owner's own words the tool is for, as they wrote them,
	// which tafs cloud looks for in what they typed, and marks a tool whose words aren't there as the agent's idea.
	On        string    `json:"on,omitempty"`
	EachCall  string    `json:"each_call,omitempty"`
	Wait      string    `json:"wait,omitempty"`
	Purchase  *Purchase `json:"purchase,omitempty"`
	Asked     string    `json:"asked,omitempty"`
	Over      string    `json:"over,omitempty"`
	Limits    []Limit   `json:"limits,omitempty"`
	Title     string    `json:"title,omitempty"`
	Currency  string    `json:"currency,omitempty"`
	DeliverTo *Address  `json:"deliver_to,omitempty"`
	Ways      []string  `json:"ways,omitempty"`
	Suggested bool      `json:"suggested,omitempty"`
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

// BothWays says whether q asks its owner to choose between tools that go by themselves and tools that ask before each call: it
// names them, it takes one answer, and it offers both.
func (q Question) BothWays() bool {
	offers := func(way string) bool {
		return slices.ContainsFunc(q.Options, func(o Option) bool { return o.EachCall == way })
	}
	return len(q.Tools) > 0 && !q.Multi && offers("runs") && offers("asks")
}

// checkBothWays holds a question that asks whether tools ask the owner before each call to offering both ways: one that
// offers a single way, or doesn't say what an option means, leaves no choice to read from its answer.
func checkBothWays(q Question) error {
	means := false
	for _, o := range q.Options {
		means = means || o.EachCall != ""
		if len(q.Tools) > 0 && o.EachCall != "runs" && o.EachCall != "asks" {
			return fmt.Errorf("question %s names tools, so each of its options says each_call, runs or asks", q.ID)
		}
	}
	switch {
	case len(q.Tools) == 0 && means:
		return fmt.Errorf("question %s: an option says each_call only where the question names its tools", q.ID)
	case len(q.Tools) > 0 && !q.BothWays():
		return fmt.Errorf("question %s names tools, so it offers both ways, runs and asks, and takes one answer. Where KIFF asks by itself there is no choice to offer: say so, and ask nothing", q.ID)
	}
	return nil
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

// checkDelivery: an address on a notice is for a taf that buys, by a rule in the shape KIFF writes Cards from. KIFF refuses one
// that nothing buys to, so it's said here, before the owner reads the notice.
func checkDelivery(to *Address, rules []Rule) error {
	switch {
	case to == nil:
		return nil
	case !slices.ContainsFunc(rules, func(r Rule) bool { return r.Purchase != nil }):
		return fmt.Errorf("deliver_to is where what a taf buys is delivered, and no rule here buys (a checkout pay's rule, with purchase). Leave it out")
	}
	return checkAddress("the notice", to)
}

// undrawn are the characters no field of an address may hold: KIFF's own set (api/internal/mandate/purchase_rule.go,
// hiddenRanges), which tafs cloud holds to as well. The joiners U+200C and U+200D aren't in it: names are written with them.
var undrawn = [][2]rune{
	{0x0000, 0x001F}, {0x007F, 0x009F}, {0x00AD, 0x00AD}, {0x034F, 0x034F}, {0x0600, 0x0605}, {0x061C, 0x061C},
	{0x06DD, 0x06DD}, {0x070F, 0x070F}, {0x0890, 0x0891}, {0x08E2, 0x08E2}, {0x115F, 0x1160}, {0x17B4, 0x17B5},
	{0x180B, 0x180F}, {0x200B, 0x200B}, {0x200E, 0x200F}, {0x2028, 0x202E}, {0x2060, 0x2064}, {0x2066, 0x206F},
	{0x2800, 0x2800}, {0x3164, 0x3164},
	{0xFE00, 0xFE0F}, {0xFEFF, 0xFEFF}, {0xFFA0, 0xFFA0}, {0xFFF9, 0xFFFB}, {0x110BD, 0x110BD},
	{0x110CD, 0x110CD}, {0x13430, 0x1343F}, {0x1BCA0, 0x1BCA3}, {0x1D173, 0x1D17A}, {0xE0000, 0xE007F},
}

func drawsNothing(r rune) bool {
	return slices.ContainsFunc(undrawn, func(u [2]rune) bool { return r >= u[0] && r <= u[1] })
}

// checkAddress: each field one line that's drawn whole and at most MaxAddressField, the four KIFF needs given, the country its
// code.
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
		if i := strings.IndexFunc(f.v, drawsNothing); i >= 0 {
			r, _ := utf8.DecodeRuneInString(f.v[i:])
			return fmt.Errorf("%s: deliver_to.%s holds a character that draws nothing (%U), and nobody can approve an address with one. Give it again without it", at, f.name, r)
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
	// Of, Most, Currency and Past are a limit's in the shape KIFF writes Cards from (cardrules.go), with Window and Per;
	// Quantity, Limit, Over and PerLabel the one before it.
	Of   string `json:"of,omitempty"`
	Most *int64 `json:"most,omitempty"`
	// Amount is Most as a person writes it, for what a checkout pay may cost: the agent gives it, and it's never kept (inUnits).
	Amount   string `json:"amount,omitempty"`
	Currency string `json:"currency,omitempty"`
	Past     string `json:"past,omitempty"`
	With     []Also `json:"with,omitempty"`
	Quantity string `json:"quantity,omitempty"`
	Window   string `json:"window"`
	Limit    *int64 `json:"limit,omitempty"`
	Over     string `json:"over,omitempty"`
	Per      string `json:"per,omitempty"`
	PerLabel string `json:"per_label,omitempty"`
	// Asked is the owner's own words this limit is from, as they wrote them, no part of the rule: tafs cloud holds them to
	// what they typed, and the owner reads them beside the limit before they sign.
	Asked string `json:"asked,omitempty"`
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
	// checkoutPay matches a browser's pay as planque names its tool: browse_pay, or browse_pay_ and its suffix.
	checkoutPay = regexp.MustCompile(`^browse_pay(_[a-z0-9]+)?$`)
	// noticeLang is a rules notice's lang: the language its text is written in, as tafs codes it ("de", "pt-BR", "zh-Hant").
	noticeLang = regexp.MustCompile(`^[a-z]{2}(-[A-Z][A-Za-z]{1,3})?$`)
)

// linesOfRules says how to send a rules notice again that carries its rules' words, as notices did before KIFF's lines were
// drawn on the approval, or nil. A conversation that showed one may send its like.
func linesOfRules(input json.RawMessage) error {
	var c struct {
		Type  string                       `json:"type"`
		Lines json.RawMessage              `json:"lines"`
		Rules []map[string]json.RawMessage `json:"rules"`
	}
	_ = json.Unmarshal(input, &c)
	if c.Type != "notice" || c.Lines == nil && !slices.ContainsFunc(c.Rules, func(r map[string]json.RawMessage) bool { return r["line"] != nil }) {
		return nil
	}
	return fmt.Errorf("a rules notice carries no lines: leave out line and lines, and say in text what the taf will do. What runs, what asks and each limit are KIFF's lines, on the approval after it")
}

// ruleWords checks a rule's title or a limit's per_label: short, and one line.
func ruleWords(name, s string) error {
	switch {
	case utf8.RuneCountInString(s) > MaxRuleTitle:
		return fmt.Errorf("%s is at most %d characters: a short name", name, MaxRuleTitle)
	case strings.TrimSpace(s) != s || strings.ContainsAny(s, "\n\r\t"):
		return fmt.Errorf("%s is one line, with no spaces around it", name)
	}
	return nil
}

// checkRules: a rules notice's rules, one per tool. An empty list is the
// rules of a taf with no tools: nothing is limited, and the owner's Agree
// names the notice's words, never nothing; it agrees to no tool.
func checkRules(rules []Rule, lang string) error {
	if lang != "" && !noticeLang.MatchString(lang) {
		return fmt.Errorf("lang is the language the notice is written in: a tafs language code, such as de or pt-BR")
	}
	if len(rules) > MaxRules {
		return fmt.Errorf("rules has at most %d rules, one per tool", MaxRules)
	}
	if CardShape(rules) {
		return checkCardRules(rules)
	}
	tools := map[string]bool{}
	for i, r := range rules {
		name := foldRuleTool(r.Tool)
		// A limit's own currency is the other shape's: here a rule's amounts are all in the rule's.
		if slices.ContainsFunc(r.Limits, func(l Limit) bool { return l.Currency != "" }) {
			return fmt.Errorf("a limit takes no currency: put \"currency\" on its rule, beside \"tool\"")
		}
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
		if checkoutPay.MatchString(name) && !asks(r) {
			return fmt.Errorf("rule %d (%s): every purchase asks the owner, since KIFF pays none they didn't approve: over is ask on the rule, "+
				"with over refuse on a figure they never want passed. Say in text that it asks before each purchase, and that buying by itself up to a figure isn't there yet", i+1, r.Tool)
		}
		if r.Ways != nil {
			if err := checkWays(i, r, name); err != nil {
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
				if strings.IndexFunc(l.PerLabel, unicode.IsDigit) >= 0 {
					return fmt.Errorf("%s: per_label names what is counted, with no figure: the figures are the limits'", at)
				}
			}
			pairs[pair] = true
		}
	}
	return nil
}

// asks says whether every call under r waits for its owner, as tafs cloud reads a checkout pay's rule: the rule asks, or one
// of its figures does.
func asks(r Rule) bool {
	return r.Over == "ask" || slices.ContainsFunc(r.Limits, func(l Limit) bool { return l.Over == "ask" })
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

// checkAgrees: a confirm that agrees names a notice by its id, and has the
// option the owner taps to agree.
func checkAgrees(agrees string, options []Option) error {
	if agrees == "" {
		// An Agree with no notice named agrees to nothing the owner can read: every app draws it as rules that didn't
		// come through.
		if slices.ContainsFunc(options, func(o Option) bool { return o.Value == Agree }) {
			return fmt.Errorf("a confirm has no option with value %q: the approval of their Cards agrees to rules, with its one tap", Agree)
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
