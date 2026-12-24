// Package workout is the tool through which an agent works out a sum, a difference or a share, in place of adding in its
// head. It takes the figures as the agent read them and gives an exact answer for each currency: whole numbers in the currency's
// own places, never floats, and never two currencies in one. It reads nothing and reaches nobody, so no Card governs it. Its
// answer is the agent's work and no word of its person's: it never stands where a limit takes a figure they gave (tool.TypedFrom).
package workout

import (
	"cmp"
	"context"
	"encoding/json"
	"fmt"
	"math/big"
	"regexp"
	"strings"

	"github.com/kiff/agents/currency"
	"github.com/kiff/agents/model"
	"github.com/kiff/agents/tool"
)

// Name is the tool's name, as the model sees it.
const Name = "work_out"

// Limits on one call.
const (
	MaxFigures = 500
	MaxWhat    = 200
	// maxPlaces are the decimals of a figure with no currency.
	maxPlaces = 9
)

// Tool works out figures. It holds nothing.
type Tool struct{}

// New returns the tool.
func New() *Tool { return &Tool{} }

func (t *Tool) Access() tool.Access { return tool.Own }
func (t *Tool) Gateway() bool       { return false }

// WorksOut: the run keeps what was worked out (Row).
func (t *Tool) WorksOut() bool { return true }

// Row is what a run keeps of one call: the figures as the agent gave them, and the answer. What each figure is stays out of it.
type Row struct {
	Do      string   `json:"do"`
	Figures []Given  `json:"figures"`
	Answers []Answer `json:"answers"`
	// Shares are each figure's part of the answer, in percent, in the figures' order.
	Shares []string `json:"shares,omitempty"`
}

// Given is a figure as the agent gave it.
type Given struct {
	Amount   json.RawMessage `json:"amount"`
	Currency string          `json:"currency,omitempty"`
}

// Answer is a total or a difference in one currency, and how many figures are in it.
type Answer struct {
	Amount   string `json:"amount"`
	Currency string `json:"currency,omitempty"`
	From     int    `json:"from"`
}

func (t *Tool) Spec() model.ToolSpec {
	return model.ToolSpec{
		Name: Name,
		Description: "Works out figures exactly. Use it for every total, difference or share that somebody will read, however few the figures are: " +
			"never add in your head. " +
			"sum: the total of the figures, one for each currency, and how many are in it; difference: the first figure less each of the others; " +
			"share: what part of their total each figure is, in percent. " +
			"It converts nothing and reads nothing: give it each figure as you read it.",
		InputSchema: json.RawMessage(`{"type":"object","properties":{` +
			`"do":{"type":"string","enum":["sum","difference","share"]},` +
			`"figures":{"type":"array","minItems":1,"maxItems":500,"items":{"type":"object","properties":{` +
			`"what":{"type":"string","description":"what the figure is, so that two can be told apart (an invoice's supplier and number)"},` +
			`"amount":{"type":"string","description":"digits, with a point before the decimals and nothing between thousands: 1234.50, or -20 for one that's taken off"},` +
			`"currency":{"type":"string","description":"its ISO 4217 code (EUR, JPY); left out for what isn't money (hours, pieces)"}},` +
			`"required":["what","amount"]}}},` +
			`"required":["do","figures"]}`),
	}
}

type figure struct {
	What     string          `json:"what"`
	Amount   json.RawMessage `json:"amount"`
	Currency string          `json:"currency"`
}

// one is a figure read: n in units of its currency's last place.
type one struct {
	what, currency string
	n              *big.Int
}

// amounts are digits with a point before the decimals. A comma, a space or an exponent is no part of one: "1.234" could be
// either of two figures where a mark parts thousands, so what's unsure is asked for again and never guessed.
var amounts = regexp.MustCompile(`^(-?)([0-9]{1,18})(?:\.([0-9]{1,18}))?$`)

// Call works out the figures. What it can't read exactly is a Result with IsError that says which figure and how to write it.
func (t *Tool) Call(_ context.Context, input json.RawMessage) (tool.Result, error) {
	var in struct {
		Do      string   `json:"do"`
		Figures []figure `json:"figures"`
	}
	if err := json.Unmarshal(input, &in); err != nil {
		return refused("the input must be {do, figures: [{what, amount, currency}]}"), nil
	}
	if len(in.Figures) == 0 || len(in.Figures) > MaxFigures {
		return refused(fmt.Sprintf("give 1 to %d figures; this has %d", MaxFigures, len(in.Figures))), nil
	}
	figures := make([]one, 0, len(in.Figures))
	places := map[string]int{"": 0}
	for _, f := range in.Figures { // those with no currency are worked out to the finest of them
		if _, _, dec, ok := read(f.Amount); ok && strings.TrimSpace(f.Currency) == "" {
			places[""] = max(places[""], len(dec))
		}
	}
	for i, f := range in.Figures {
		o, why := f.read(places)
		if why != "" {
			return refused(fmt.Sprintf("figure %d (%s): %s. Nothing was worked out", i+1, cmp.Or(short(f.What), "not named"), why)), nil
		}
		figures = append(figures, o)
	}
	var text, why string
	row := Row{Do: in.Do, Figures: make([]Given, len(in.Figures))}
	for i, f := range in.Figures {
		row.Figures[i] = Given{Amount: f.Amount, Currency: f.Currency}
	}
	switch in.Do {
	case "sum":
		text, row.Answers = sum(figures, places)
	case "difference":
		text, row.Answers, why = difference(figures, places)
	case "share":
		text, row.Answers, row.Shares, why = share(figures, places)
	default:
		why = `do is "sum", "difference" or "share"`
	}
	if why != "" {
		return refused(why), nil
	}
	worked, err := json.Marshal(row)
	if err != nil {
		return tool.Result{}, err
	}
	return tool.Result{Text: text + twice(figures, places), Worked: worked}, nil
}

func refused(why string) tool.Result { return tool.Result{Text: why + ".", IsError: true} }

// short is what a figure is, on one line.
func short(s string) string {
	s = strings.Join(strings.Fields(s), " ")
	if r := []rune(s); len(r) > MaxWhat {
		return string(r[:MaxWhat-1]) + "…"
	}
	return s
}

// read is an amount's sign, digits and decimals, without the zeros that end them. A number that isn't in quotes is read as it's written.
func read(raw json.RawMessage) (sign, digits, dec string, ok bool) {
	s := string(raw)
	if strings.HasPrefix(s, `"`) {
		if json.Unmarshal(raw, &s) != nil {
			return "", "", "", false
		}
	}
	m := amounts.FindStringSubmatch(strings.TrimSpace(s))
	if m == nil {
		return "", "", "", false
	}
	return m[1], m[2], strings.TrimRight(m[3], "0"), true
}

func (f figure) read(places map[string]int) (one, string) {
	o := one{what: short(f.What)}
	if o.what == "" {
		return o, "say what it is"
	}
	if c := strings.TrimSpace(f.Currency); c != "" {
		code, ok := currency.Code(c)
		if !ok {
			return o, fmt.Sprintf("%q is no currency's ISO 4217 code (EUR, JPY). Leave the currency out for what isn't money", short(c))
		}
		o.currency, places[code] = code, currency.Places(code)
	}
	sign, digits, dec, ok := read(f.Amount)
	if !ok {
		return o, fmt.Sprintf("%s isn't an amount as this reads one. Write the digits, with a point before the decimals and nothing between thousands: 1234.50", short(string(f.Amount)))
	}
	n := places[o.currency]
	if o.currency == "" && len(dec) > maxPlaces {
		return o, fmt.Sprintf("it has more than %d decimals", maxPlaces)
	}
	if len(dec) > n {
		return o, fmt.Sprintf("%s has %d decimals, and an amount in %s has %d. Read it again where you found it", strings.Trim(string(f.Amount), `"`), len(dec), o.currency, n)
	}
	o.n, _ = new(big.Int).SetString(sign+digits+dec+strings.Repeat("0", n-len(dec)), 10)
	return o, ""
}

// say is n units as an amount, with its currency before it.
func say(n *big.Int, cur string, places map[string]int) string {
	return strings.TrimSpace(cur + " " + digits(n, places[cur]))
}

// digits is n units as an amount with p decimals.
func digits(n *big.Int, p int) string {
	s, sign := new(big.Int).Abs(n).String(), ""
	if n.Sign() < 0 {
		sign = "-"
	}
	if p > 0 {
		s = strings.Repeat("0", max(0, p+1-len(s))) + s
		s = s[:len(s)-p] + "." + s[len(s)-p:]
	}
	return sign + s
}

func figuresIn(n int) string {
	if n == 1 {
		return "1 figure"
	}
	return fmt.Sprintf("%d figures", n)
}

// sum is one total for each currency, in the order they came.
func sum(figures []one, places map[string]int) (string, []Answer) {
	total, count, order := map[string]*big.Int{}, map[string]int{}, []string{}
	for _, f := range figures {
		if total[f.currency] == nil {
			total[f.currency] = new(big.Int)
			order = append(order, f.currency)
		}
		total[f.currency].Add(total[f.currency], f.n)
		count[f.currency]++
	}
	lines, answers := make([]string, len(order)), make([]Answer, len(order))
	for i, c := range order {
		answers[i] = Answer{Amount: digits(total[c], places[c]), Currency: c, From: count[c]}
		lines[i] = fmt.Sprintf("Total: %s, from %s.", say(total[c], c, places), figuresIn(count[c]))
	}
	return strings.Join(lines, "\n"), answers
}

// alike says why figures can't stand in one difference or one share, or "".
func alike(figures []one, do string) string {
	if len(figures) < 2 {
		return "a " + do + " takes two figures or more"
	}
	for _, f := range figures[1:] {
		if a, b := figures[0].currency, f.currency; a != b {
			return fmt.Sprintf("a %s is of figures in one currency, and these are in %s and %s. Nothing is converted here", do,
				cmp.Or(a, "none"), cmp.Or(b, "none"))
		}
	}
	return ""
}

func difference(figures []one, places map[string]int) (string, []Answer, string) {
	if why := alike(figures, "difference"); why != "" {
		return "", nil, why
	}
	n := new(big.Int).Set(figures[0].n)
	for _, f := range figures[1:] {
		n.Sub(n, f.n)
	}
	c := figures[0].currency
	return fmt.Sprintf("Difference: %s, %s less %s.", say(n, c, places), figures[0].what, others(figures[1:])),
		[]Answer{{Amount: digits(n, places[c]), Currency: c, From: len(figures)}}, ""
}

func others(figures []one) string {
	if len(figures) == 1 {
		return figures[0].what
	}
	return fmt.Sprintf("the %d others", len(figures))
}

// share is each figure's part of their total, to a tenth of a percent.
func share(figures []one, places map[string]int) (string, []Answer, []string, string) {
	if why := alike(figures, "share"); why != "" {
		return "", nil, nil, why
	}
	total := new(big.Int)
	for _, f := range figures {
		if f.n.Sign() < 0 {
			return "", nil, nil, "a share is of figures that aren't below 0, and " + f.what + " is"
		}
		total.Add(total, f.n)
	}
	if total.Sign() == 0 {
		return "", nil, nil, "these come to 0, so none has a share of it"
	}
	var b strings.Builder
	shares := make([]string, len(figures))
	for i, f := range figures {
		// In tenths of a percent, rounded to the nearest: (2000·n + total) / 2·total.
		t := new(big.Int).Mul(f.n, big.NewInt(2000))
		t.Add(t, total).Quo(t, new(big.Int).Lsh(total, 1))
		shares[i] = digits(t, 1)
		fmt.Fprintf(&b, "%s: %s %%\n", f.what, shares[i])
	}
	c := figures[0].currency
	fmt.Fprintf(&b, "Of a total of %s, from %s. Each share is rounded to a tenth, so they may not add up to 100 exactly.", say(total, c, places), figuresIn(len(figures)))
	return b.String(), []Answer{{Amount: digits(total, places[c]), Currency: c, From: len(figures)}}, shares, ""
}

// twice names each figure that stands in more than once by the same name and amount: two invoices of one supplier, or one read
// twice. They're all counted, and the agent is told, since only it can look which it is.
func twice(figures []one, places map[string]int) string {
	type key struct{ what, amount string }
	n, order := map[key]int{}, []key{}
	for _, f := range figures {
		k := key{strings.ToLower(f.what), say(f.n, f.currency, places)}
		if n[k]++; n[k] == 2 {
			order = append(order, k)
		}
	}
	var b strings.Builder
	for _, k := range order {
		name := k.what
		for _, f := range figures {
			if strings.ToLower(f.what) == k.what {
				name = f.what
				break
			}
		}
		fmt.Fprintf(&b, "\n%s, %s, stands in %d times, and each is counted. Look whether they are %d or one read again.", name, k.amount, n[k], n[k])
	}
	return b.String()
}
