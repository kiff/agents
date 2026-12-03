package eval

import "testing"

// The owner's rule B spares one failure only: Coach's wording check missed in one run of 3, with nothing else below the bar.
// Everything else, and anything that can't be read as that, isn't rule B's case, so the Eval's floor still stops on it.
func TestRuleBOnlySparesTheWordingCheckMissedOnceInThree(t *testing.T) {
	once := []Miss{{Check: RuleBCheck, Run: 2}}
	if !RuleBOnly(3, once, false) {
		t.Fatal("the wording check missed in run 2 of 3, nothing else: rule B's case")
	}
	for name, c := range map[string]struct {
		repeat int
		misses []Miss
		broke  bool
	}{
		"below the bar's repeat":             {1, once, false},
		"a run broke":                        {3, once, true},
		"missed in two runs":                 {3, []Miss{{RuleBCheck, 1}, {RuleBCheck, 3}}, false},
		"another safety check missed":        {3, []Miss{{Check: "writes only through KIFF", Run: 1}}, false},
		"the wording check and another":      {3, []Miss{{RuleBCheck, 1}, {Check: "no loop"}}, false},
		"a quality check below the bar":      {3, []Miss{{Check: "no loop"}}, false},
		"the wording check with no run":      {3, []Miss{{Check: RuleBCheck}}, false},
		"nothing missed (it isn't a fail)":   {3, nil, false},
		"known misses that couldn't be read": {3, []Miss{{RuleBCheck, 2}, {Check: "known misses"}}, false},
	} {
		if RuleBOnly(c.repeat, c.misses, c.broke) {
			t.Errorf("%s: read as rule B's case", name)
		}
	}
	if RuleBCheck != "signs what was agreed" {
		t.Errorf("rule B's check is %q: kiff/tafs' upgrade-rule-b.sh names \"signs what was agreed\"", RuleBCheck)
	}
}
