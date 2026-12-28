package show

import (
	"fmt"
	"github.com/kiff/agents/undrawn"
	"github.com/kiff/cloud/contract"
	"regexp"
	"slices"
	"strings"
	"unicode/utf8"
)

// A rules notice says the job, in the agent's words, and carries beside them, as data, the rules the draft is made from. Its
// words hold no rule: what runs, what asks and each limit are KIFF's lines, drawn on the approval that comes after it, and that
// one tap is the owner's yes. tafs cloud checks the draft's Cards against the newest rules, at Approve.
const (
	MaxRules      = 64
	MaxRuleLimits = 4
	MaxRuleTool   = 128
	// MaxRuleLimit is the largest limit, 2^53-1: tafs cloud reads the
	// notice in JavaScript, where a larger integer is rounded, so the figure
	// it checked would not be the one the owner agreed (as KIFF and planque
	// refuse past it).
	MaxRuleLimit = 1<<53 - 1
	// Agree is the value of the option by which the owner agreed to a rules
	// notice, on a confirm shown before the approval alone did.
	Agree = "agree"
)

// Rule is one tool's, in the shape KIFF writes Cards from (cardrules.go). Tool is planque's name for it before KIFF's suffix
// (send_reply, not send_reply_k3f9), since the rules are agreed before the tools are declared.
//
// Asked is the owner's own words the tool is for, as they wrote them, which tafs cloud looks for in what they typed; it marks a
// tool whose words aren't there as the agent's idea. Suggested says that it is one. For is the rule
// that a tool of the agent's is needed by: whether the owner reads it as needed is KIFF's to say, by what the two do. They're
// labels only: nothing is refused for them.
type Rule struct {
	Tool      string    `json:"tool"`
	On        string    `json:"on,omitempty"`
	EachCall  string    `json:"each_call,omitempty"`
	Wait      string    `json:"wait,omitempty"`
	Purchase  *Purchase `json:"purchase,omitempty"`
	Asked     string    `json:"asked,omitempty"`
	For       *Also     `json:"for,omitempty"`
	Limits    []Limit   `json:"limits,omitempty"`
	Suggested bool      `json:"suggested,omitempty"`
	// Stays is KIFF's word, on a change's notice, that the rule but for its limits is as its owner signed it before.
	Stays bool `json:"stays,omitempty"`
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
func checkDelivery(to *Address, rules []Rule, f *faults) {
	switch {
	case to == nil:
	case !slices.ContainsFunc(rules, func(r Rule) bool { return r.Purchase != nil }):
		f.add("", "deliver_to is where what a taf buys is delivered, and no rule here buys (a checkout pay's rule, with purchase). Leave it out")
	default:
		to.check(f)
	}
}

// check: each field one line that's drawn whole and at most MaxAddressField, the four KIFF needs given, the country its code.
func (a *Address) check(f *faults) {
	for _, one := range []struct {
		name, v  string
		required bool
	}{
		{"name", a.Name, false}, {"line1", a.Line1, true}, {"line2", a.Line2, false},
		{"postal_code", a.PostalCode, true}, {"city", a.City, true}, {"region", a.Region, false}, {"country", a.Country, true},
	} {
		at := "deliver_to." + one.name
		switch i := strings.IndexFunc(one.v, undrawn.Is); {
		case one.required && strings.TrimSpace(one.v) == "":
			f.add(at, "it's required: line1, postal_code, city and country, as the owner gave them")
		case utf8.RuneCountInString(one.v) > MaxAddressField:
			f.add(at, fmt.Sprintf("it's at most %d characters", MaxAddressField))
		case strings.ContainsAny(one.v, "\n\r\t"):
			f.add(at, "it's one line")
		case i >= 0:
			r, _ := utf8.DecodeRuneInString(one.v[i:])
			f.add(at, fmt.Sprintf("it holds a character that draws nothing (%U), and nobody can approve an address with one. Give it again without it", r))
		case one.name == "country" && !countryCode.MatchString(one.v):
			f.add(at, "it's the country's two-letter code, in capitals (FR)")
		}
	}
}

// Limit is one figure the owner agreed for a tool: Of (count, or sum(<arg>)) over Window, at most Most, in the tool's own units (a currency's smallest, for money), and what happens to a call Past it. Per is the argument that each item is counted by, for a total of its own ("one invoice per
// order, ever"). With names the other tools that one total counts.
type Limit struct {
	Of   string `json:"of,omitempty"`
	Most *int64 `json:"most,omitempty"`
	// Amount is Most of a sum of money, as a person writes it: the agent gives it, and it's never kept (inUnits).
	Amount   string `json:"amount,omitempty"`
	Currency string `json:"currency,omitempty"`
	Past     string `json:"past,omitempty"`
	With     []Also `json:"with,omitzero"` // empty is a change's word that the total counts its own tool alone from now on
	Window   string `json:"window"`
	Per      string `json:"per,omitempty"`
	// Asked is the owner's own words this limit is from, as they wrote them, no part of the rule: tafs cloud holds them to
	// what they typed, and the owner reads them beside the limit before they sign.
	Asked string `json:"asked,omitempty"`
	// Suggested marks a figure the agent proposed (Rule.Suggested marks the tool).
	Suggested bool `json:"suggested,omitempty"`
	// Stays is Rule.Stays of this limit.
	Stays bool `json:"stays,omitempty"`
}

var (
	perPattern   = regexp.MustCompile(`^[A-Za-z0-9_.]{1,64}$`)
	sumPattern   = regexp.MustCompile(`^sum\([A-Za-z0-9_.]{1,64}\)$`)
	foldRuleTool = func(s string) string { return strings.ToLower(strings.TrimSpace(s)) }
	currencyCode = regexp.MustCompile(`^[A-Z]{3}$`)
	// checkoutPay matches a browser's pay as planque names its tool: browse_pay, or browse_pay_ and its suffix.
	checkoutPay = regexp.MustCompile(`^browse_pay(_[a-z0-9]+)?$`)
	// noticeLang is a rules notice's lang: the language its text is written in, as tafs codes it ("de", "pt-BR", "zh-Hant").
	noticeLang = regexp.MustCompile(`^[a-z]{2}(-[A-Z][A-Za-z]{1,3})?$`)
)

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
