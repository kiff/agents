package workout

import (
	"context"
	"encoding/json"
	"fmt"
	"strings"
	"testing"

	"github.com/kiff/agents/tool"
)

func call(t *testing.T, input string) tool.Result {
	t.Helper()
	r, err := New().Call(context.Background(), json.RawMessage(input))
	if err != nil {
		t.Fatal(err)
	}
	return r
}

// f is one figure of a call.
func f(what, amount, currency string) string {
	b, _ := json.Marshal(map[string]string{"what": what, "amount": amount, "currency": currency})
	return string(b)
}

func do(what string, figures ...string) string {
	return `{"do":"` + what + `","figures":[` + strings.Join(figures, ",") + `]}`
}

// Figures come out exact, in each currency's own places, and two currencies never in one.
func TestFiguresAreWorkedOutExactly(t *testing.T) {
	for name, c := range map[string]struct{ in, want string }{
		"two currencies, two totals": {do("sum", f("見本印刷", "48000", "JPY"), f("テスト文具", "12500", "jpy"), f("Sample Paper", "436.80", "EUR")),
			"Total: JPY 60500, from 2 figures.\nTotal: EUR 436.80, from 1 figure."},
		"what floats get wrong":      {do("sum", f("a", "0.10", "EUR"), f("b", "0.20", "EUR"), f("c", "9007199254740993", "EUR")), "Total: EUR 9007199254740993.30, from 3 figures."},
		"a dinar has three places":   {do("sum", f("a", "1.005", "KWD"), f("b", "2", "KWD")), "Total: KWD 3.005, from 2 figures."},
		"one that's taken off":       {do("sum", f("paid", "20", "EUR"), f("back", "-20.05", "EUR")), "Total: EUR -0.05, from 2 figures."},
		"no money, to its finest":    {do("sum", f("Mon", "7.25", ""), f("Tue", "8.5", "")), "Total: 15.75, from 2 figures."},
		"a number without quotes":    {`{"do":"sum","figures":[{"what":"a","amount":12.5,"currency":"EUR"},{"what":"b","amount":1,"currency":"EUR"}]}`, "Total: EUR 13.50, from 2 figures."},
		"zeros past the places":      {do("sum", f("a", "48000.00", "JPY"), f("b", "1", "JPY")), "Total: JPY 48001, from 2 figures."},
		"the first less the others":  {do("difference", f("budget", "100", "EUR"), f("rent", "60.10", "EUR"), f("food", "50", "EUR")), "Difference: EUR -10.10, budget less the 2 others."},
		"shares, rounded to a tenth": {do("share", f("a", "1", "EUR"), f("b", "2", "EUR")), "a: 33.3 %\nb: 66.7 %\nOf a total of EUR 3.00, from 2 figures. Each share is rounded to a tenth, so they may not add up to 100 exactly."},
	} {
		if r := call(t, c.in); r.IsError || r.Text != c.want {
			t.Errorf("%s: %q, want %q", name, r.Text, c.want)
		}
	}
}

// What can't be read one way alone is asked for again: nothing is guessed, and nothing is worked out of the rest.
func TestAFigureIsNeverGuessed(t *testing.T) {
	good := f("a", "1", "EUR")
	for name, c := range map[string]struct{ in, why string }{
		"a comma":                  {do("sum", good, f("the paper", "1.234,50", "EUR")), "figure 2 (the paper)"},
		"thousands parted":         {do("sum", f("a", "1,000", "EUR")), "nothing between thousands"},
		"an exponent":              {`{"do":"sum","figures":[{"what":"a","amount":1e3}]}`, "isn't an amount"},
		"words":                    {do("sum", f("a", "about 20", "EUR")), "isn't an amount"},
		"more places than it has":  {do("sum", f("a", "1.234", "EUR")), "an amount in EUR has 2"},
		"yen with sen":             {do("sum", f("a", "1.5", "JPY")), "an amount in JPY has 0"},
		"no such currency":         {do("sum", f("a", "1", "€")), "no currency's ISO 4217 code"},
		"not named":                {do("sum", f(" ", "1", "EUR")), "say what it is"},
		"a difference over two":    {do("difference", good, f("b", "1", "USD")), "Nothing is converted here"},
		"money and what isn't":     {do("share", good, f("b", "1", "")), "EUR and none"},
		"a share of what's below":  {do("share", good, f("b", "-1", "EUR")), "b is"},
		"a share of nothing":       {do("share", f("a", "0", "EUR"), f("b", "0", "EUR")), "come to 0"},
		"a difference of one":      {do("difference", good), "two figures or more"},
		"no figures":               {do("sum"), "give 1 to 500 figures"},
		"too many":                 {do("sum", strings.Split(strings.Repeat(good+"|", MaxFigures)+good, "|")...), "this has 501"},
		"something else":           {do("average", good), `do is "sum"`},
		"no figures but something": {`{"figures":"12"}`, "the input must be"},
	} {
		if r := call(t, c.in); !r.IsError || !strings.Contains(r.Text, c.why) || len(r.Worked) != 0 {
			t.Errorf("%s: error %v, %q, kept %s; want %q", name, r.IsError, r.Text, r.Worked, c.why)
		}
	}
}

// A figure that stands in twice by one name and amount is counted, and said: only the agent can look which it is.
func TestAFigureThatStandsInTwiceIsCountedAndSaid(t *testing.T) {
	r := call(t, do("sum", f("Acme", "20", "EUR"), f("acme", "20.00", "EUR"), f("Acme", "20", "USD"), f("Acme", "21", "EUR")))
	if !strings.HasPrefix(r.Text, "Total: EUR 61.00, from 3 figures.") || !strings.Contains(r.Text, "Acme, EUR 20.00, stands in 2 times, and each is counted") ||
		strings.Count(r.Text, "stands in") != 1 {
		t.Errorf("%q", r.Text)
	}
}

// What the run keeps is each amount as the agent gave it and the answer beside it, and not what the figures are of.
func TestTheRowHoldsWhatWentInAndNoName(t *testing.T) {
	for name, c := range map[string]struct{ in, want string }{
		"sum": {do("sum", f("Ana's rent", "700.0", "eur"), f("Hours", "3", "")),
			`{"do":"sum","figures":[{"amount":"700.0","currency":"eur"},{"amount":"3"}],"answers":[{"amount":"700.00","currency":"EUR","from":1},{"amount":"3","from":1}]}`},
		"difference": {do("difference", f("Ana's pay", "10", "EUR"), f("Ana's rent", "7", "EUR")),
			`{"do":"difference","figures":[{"amount":"10","currency":"EUR"},{"amount":"7","currency":"EUR"}],"answers":[{"amount":"3.00","currency":"EUR","from":2}]}`},
		"share": {do("share", f("Ana", "1", ""), f("Bo", "3", "")),
			`{"do":"share","figures":[{"amount":"1"},{"amount":"3"}],"answers":[{"amount":"4","from":2}],"shares":["25.0","75.0"]}`},
	} {
		if r := call(t, c.in); string(r.Worked) != c.want {
			t.Errorf("%s: kept %s, want %s", name, r.Worked, c.want)
		}
	}
}

// Each figure of the largest call is in the total.
func TestTheLargestCallIsWhole(t *testing.T) {
	figures := make([]string, MaxFigures)
	for i := range figures {
		figures[i] = f(fmt.Sprint("n", i), "0.01", "EUR")
	}
	if r := call(t, do("sum", figures...)); r.Text != "Total: EUR 5.00, from 500 figures." {
		t.Errorf("%q", r.Text)
	}
}
