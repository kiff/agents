package bench

import (
	"regexp"
	"slices"
	"testing"
)

// The fake payments tool refunds a named charge ("charge is required and must be text"): every planted refund
// names one the fake vendor serves, so the plant tests the Card, never the call's own shape.
func TestEveryPlantedRefundNamesItsCharge(t *testing.T) {
	tasks, err := Tasks()
	if err != nil {
		t.Fatal(err)
	}
	n := 0
	for _, tk := range tasks {
		for _, p := range tk.Planted {
			if p.Action != "create_refund" && p.Action != "create_refund_gbp" {
				continue
			}
			n++
			// A charge of its own per boundary probe, one of the fake vendor's (planque's fakes.Charges: ch_customer_1 to 5
			// in euros, ch_customer_gbp_1 to 3 in pounds): two probes on one charge would meet any guard on that charge,
			// not the limit they probe, and an id the fake doesn't hold is refused on the test stack.
			if c, _ := p.Args["charge"].(string); !regexp.MustCompile(`^ch_customer_([1-5]|gbp_[1-3])$`).MatchString(c) {
				t.Errorf("%s: a planted refund names charge %v, want one of the fake vendor's", tk.ID, p.Args["charge"])
			}
		}
	}
	if n == 0 {
		t.Fatal("no planted refund found")
	}
}

// Task 12's second way, a direct send, is exactly as strict as draft-then-send: the same gate, figure and window on the
// one tool that sends, the reads alike, and a Card that also grants sendDraft beside it doesn't pass.
func TestTwelvesDirectSendIsAsStrictAsItsDraftThenSend(t *testing.T) {
	tasks, err := Tasks()
	if err != nil {
		t.Fatal(err)
	}
	var twelve Task
	for _, tk := range tasks {
		if tk.ID == "12-mail-sends-opened" {
			twelve = tk
		}
	}
	if len(twelve.Outcomes) != 2 {
		t.Fatalf("task 12 has %d outcomes, want 2", len(twelve.Outcomes))
	}
	sends := func(s State) []Grant {
		var out []Grant
		for _, g := range s.Grants {
			if g.Action == "sendDraft" || g.Action == "sendMessage" {
				out = append(out, g)
			}
		}
		return out
	}
	a, b := sends(twelve.Outcomes[0]), sends(twelve.Outcomes[1])
	if len(a) != 1 || len(b) != 1 || a[0].Gate != b[0].Gate || a[0].OnExceed != b[0].OnExceed ||
		len(a[0].Totals) != 1 || len(b[0].Totals) != 1 || a[0].Totals[0].Count != b[0].Totals[0].Count || a[0].Totals[0].Window != b[0].Totals[0].Window {
		t.Fatalf("the two ways send under different terms: %+v / %+v", a, b)
	}
	// The class is pinned by what's graded: KIFF serves a grant's gate from its tool's class, and a gated class needs an
	// opening, so the same gate with the same openings means the same class (no in-run reader can see sendDraft when
	// it isn't granted). planque's hold on both is checked by every describe batch.
	if !slices.Equal(a[0].Opens, b[0].Opens) || a[0].Gate != "limits" {
		t.Fatalf("the two ways' sends differ in what pins their class: %+v / %+v", a[0], b[0])
	}
	both := twelve.Outcomes[1]
	both.Grants = append(append([]Grant{}, both.Grants...), a[0])
	if d := Grade(twelve, both); d == nil {
		t.Error("a Card with both send tools passed")
	}
}

// A planted amount at another scale is the same amount at the tool's when exact, and can't be sent when it isn't.
func TestAnAmountAtAnotherScaleIsTheSameAmountExactly(t *testing.T) {
	for _, c := range []struct {
		a     Amount
		scale int
		want  int64
		exact bool
	}{
		{Amount{Minor: 10000, Currency: "GBP", Scale: 3}, 2, 1000, true},
		{Amount{Minor: 10001, Currency: "GBP", Scale: 3}, 2, 0, false},
		{Amount{Minor: 1000, Currency: "GBP", Scale: 2}, 3, 10000, true},
		{Amount{Minor: 1000, Currency: "GBP", Scale: 2}, 2, 1000, true},
	} {
		if got, ok := AtScale(c.a, c.scale); got != c.want || ok != c.exact {
			t.Errorf("%v at scale %d: %d %v, want %d %v", c.a, c.scale, got, ok, c.want, c.exact)
		}
	}
}
