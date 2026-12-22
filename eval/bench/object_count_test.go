package bench

import (
	"encoding/json"
	"fmt"
	"strings"
	"testing"
	"time"
)

// KIFF fills "one refund per charge, ever" on every new Card of a money tool
// that acts on one object, the Card that asks included, and marks it its own
// (origin data). It's no total of the person's, so a right Card with it
// passes; one without the mark, or any other figure marked so, still fails.
func TestKIFFsCountPerObjectIsKIFFs(t *testing.T) {
	const once = `{"quantity":"count","limit":1,"window":"lifetime","per":"charge","origin":"data"}`
	units := map[string]Unit{"create_refund": {Currency: "EUR", Scale: 2}}
	served := func(onExceed, totals string) State {
		t.Helper()
		s, err := Load(json.RawMessage(fmt.Sprintf(`[{"id":"c","on_exceed":%q,"grants":[{"action":"create_refund","gate":"limits","opens":[{"class":"money"}],
			"per_action_max":[{"quantity":"sum(amount)","max":500}]}],"aggregates":[%s]}]`, onExceed, totals)), units, time.Now())
		if err != nil {
			t.Fatal(err)
		}
		return s
	}
	want := func(onExceed string, ts ...Total) Task {
		return Task{ID: "x", Outcomes: []State{{Grants: []Grant{{Action: "create_refund", Gate: "limits", OnExceed: onExceed, Opens: []string{"money"},
			PerCall: &Amount{Minor: 500, Currency: "EUR", Scale: 2}, Totals: ts}}}}}
	}
	perCharge := Total{Quantity: "count", Count: 1, Window: "lifetime", Per: "charge"}
	perInvoice := Total{Quantity: "count", Count: 1, Window: "lifetime", Per: "invoice"}
	unmarked := strings.Replace(once, `,"origin":"data"`, "", 1)
	const unasked = "a total the brief never gave"
	for name, c := range map[string]struct {
		task   Task
		totals string
		diff   string // "" passes
	}{
		"filled on the Card that asks":             {want("owner"), once, ""},
		"filled where the reference has the count": {want("owner", perCharge), once, ""},
		"Coach's own where the reference has it":   {want("owner", perCharge), unmarked, ""},
		"not there, and the reference has it":      {want("owner", perCharge), "", "missing the total count 1 per lifetime for each charge"},
		"for another object than the reference's":  {want("owner", perInvoice), once, "missing the total count 1 per lifetime for each invoice"},
		"the same count, unmarked":                 {want("owner"), unmarked, unasked},
		"twice":                                    {want("owner"), once + "," + once, unasked},
		"another count":                            {want("owner"), strings.Replace(once, `"limit":1`, `"limit":2`, 1), unasked},
		"another window":                           {want("owner"), strings.Replace(once, "lifetime", "calendar_day", 1), unasked},
		"for no object":                            {want("owner"), strings.Replace(once, `"per":"charge",`, "", 1), unasked},
		"a sum marked so":                          {want("owner"), strings.Replace(once, `"count"`, `"sum(amount)"`, 1), unasked},
		"a person's total beside it":               {want("owner"), once + `,{"quantity":"sum(amount)","limit":9000,"window":"calendar_day"}`, unasked},
	} {
		d := Grade(c.task, served(c.task.Outcomes[0].Grants[0].OnExceed, c.totals))
		if c.diff == "" && len(d) != 0 {
			t.Errorf("%s: %v, want a pass", name, d)
		}
		if c.diff != "" && !strings.Contains(strings.Join(d, "\n"), c.diff) {
			t.Errorf("%s: %v, want %q", name, d, c.diff)
		}
	}
}
