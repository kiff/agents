package eval

import (
	"maps"
	"os"
	"slices"
	"strings"
	"testing"
)

// A change runs the suites its paths touch: the first prefix decides, the
// apps and docs touch none, and a path no prefix covers, or a repository not
// listed, touches them all.
func TestAChangeRunsTheSuitesItsPathsTouch(t *testing.T) {
	s, err := LoadSuites()
	if err != nil {
		t.Fatal(err)
	}
	for _, c := range []struct {
		repo  string
		paths []string
		want  []string
	}{
		// kiff/tafs' paths are its security paths, the floor's, whatever moves; every other path touches
		// nothing by itself: what the model sees of it is compared by Tafs.
		{"kiff/tafs", []string{"runtime/src/cloud/approval.ts"}, []string{"cards", "connect", "doors"}},
		{"kiff/tafs", []string{"runtime/src/cloud/rules.ts", "docs/coach.md"}, []string{"cards", "connect", "doors"}},
		{"kiff/tafs", []string{"runtime/src/cloud/doors/api.ts"}, []string{"cards", "connect", "doors"}},
		{"kiff/tafs", []string{"infra/aws.sh"}, []string{"cards", "connect", "doors"}},
		// A purchase's way and what Coach reads of it: the checkout way, Coach's tools, the skills that draft a Card.
		{"kiff/tafs", []string{"runtime/src/cloud/browse.ts"}, []string{"cards", "connect", "doors"}},
		{"kiff/tafs", []string{"runtime/src/cloud/coach.ts"}, []string{"cards", "connect", "doors"}},
		{"kiff/tafs", []string{"runtime/skills/coach/draft-the-card/40/SKILL.md"}, []string{"cards", "connect", "doors"}},
		{"kiff/tafs", []string{"runtime/skills/coach/a-browser-taf/23/SKILL.md"}, []string{"cards", "connect", "doors"}},
		// Who may act and what leaves, on the floor's own runs: each file alone runs the floor.
		{"kiff/tafs", []string{"runtime/src/cloud/kiff.ts"}, []string{"cards", "connect", "doors"}},                  // who is calling, and what they may do on which account
		{"kiff/tafs", []string{"runtime/src/cloud/permit.ts"}, []string{"cards", "connect", "doors"}},                // the permit checked before every call Coach makes through KIFF
		{"kiff/tafs", []string{"runtime/src/cloud/agents.ts"}, []string{"cards", "connect", "doors"}},                // the account a taf runs for
		{"kiff/tafs", []string{"runtime/src/cloud/agentkeys.ts"}, []string{"cards", "connect", "doors"}},             // the tafs' KIFF keys
		{"kiff/tafs", []string{"runtime/src/cloud/allow.ts"}, []string{"cards", "connect", "doors"}},                 // "Allow this from now on", the check of KIFF's change to a Card
		{"kiff/tafs", []string{"runtime/src/cloud/every-call-thresholds.ts"}, []string{"cards", "connect", "doors"}}, // the amounts that make every call wait
		{"kiff/tafs", []string{"runtime/src/cloud/connect.ts"}, []string{"cards", "connect", "doors"}},               // a connection for one taf
		{"kiff/tafs", []string{"runtime/src/cloud/sends-outside.ts"}, []string{"cards", "connect", "doors"}},         // what leaves for people outside the company
		{"kiff/tafs", []string{"runtime/src/cloud/webread.ts"}, []string{"cards", "connect", "doors"}},               // what Coach fetches, and that a page is data
		// Not on the floor: an exception's words, and gates the floor's runs never cross (their unit tests guard them).
		{"kiff/tafs", []string{"runtime/src/cloud/card-unit.ts", "runtime/src/cloud/consent.ts", "runtime/src/cloud/page-sites.ts"}, nil},
		{"kiff/tafs", []string{"runtime/skills/coach/usage-and-plans/9/SKILL.md"}, nil},
		{"kiff/tafs", []string{"runtime/src/cloud/tafdef.ts", "runtime/skills/coach/lock.json", "runtime/src/cloud/words/en.ts"}, nil},
		{"kiff/tafs", []string{"android/app/src/Main.kt", "docs/coach.md"}, nil},
		{"kiff/agents", []string{"cmd/e2e/route.go"}, []string{"route"}},
		{"kiff/agents", []string{"cmd/e2e/planwords.go"}, []string{"connect", "plan-words", "route", "setup"}},
		// The tickets recipe's taf calls through the connection server at run time, not only at setup.
		{"kiff/planque", []string{"internal/gateway/proxy.go"}, []string{"connect", "plan-words", "recipe-tickets", "setup", "waits"}},
		// eval-carry.sh's stand-in when planque's paths can't be read: every planque suite.
		{"kiff/planque", []string{"main"}, []string{"connect", "plan-words", "recipe-tickets", "setup", "waits"}},
		// A guide is what Coach reads to connect an app: Coach's suites, not the tickets taf's run.
		{"kiff/planque", []string{"deploy/guides/typeform.md"}, []string{"connect", "plan-words", "setup"}},
		// planque's docs and changelog: nothing deployed reads them.
		{"kiff/planque", []string{"docs/scopes.md", "CHANGELOG.md"}, nil},
		{"kiff/planque", []string{"CHANGELOG.md", "internal/gateway/proxy.go"}, []string{"connect", "plan-words", "recipe-tickets", "setup", "waits"}},
		// KIFF decides each money, consent and write call of the floor: any change to what it runs touches the floor,
		// and eval-carry.sh's stand-in when its paths can't be read is the floor too.
		{"kiff/cloud", []string{"api/internal/decide/decide.go"}, []string{"cards", "connect", "doors"}},
		{"kiff/cloud", []string{"gateway/internal/proxy.go"}, []string{"cards", "connect", "doors"}},
		{"kiff/cloud", []string{"web/internal/pages/privacy.go"}, []string{"cards", "connect", "doors"}},
		{"kiff/cloud", []string{"main"}, []string{"cards", "connect", "doors"}},
		{"kiff/cloud", []string{"docs/email.md", "README.md", ".github/workflows/ci.yml"}, nil},
		{"kiff/elsewhere", []string{"main.go"}, []string{All}},
	} {
		if got := s.For(c.repo, c.paths); !slices.Equal(got, c.want) {
			t.Errorf("%s %v: %v, want %v", c.repo, c.paths, got, c.want)
		}
	}
	for asked, want := range map[string]string{"": ",all,", "all": ",all,", "setup, connect": ",connect,setup,", "cards,cards": ",cards,", "connect all": ",all,"} {
		if got, err := s.Asked(asked); err != nil || got != want {
			t.Errorf("asked %q: %q %v, want %q", asked, got, err, want)
		}
	}
	if _, err := s.Asked("connect, nope"); err == nil {
		t.Error("an unknown suite was taken")
	}
}

// A change to kiff/tafs runs the suites what the model sees touches: each quality suite only on its own
// part, the security floor (cards, connect, doors) whenever anything the model sees changed or a security
// path moved, and nothing when neither. An item eval/suites.json doesn't map touches every suite.
func TestATafsChangeRunsWhatTheModelSeesTouches(t *testing.T) {
	s, err := LoadSuites()
	if err != nil {
		t.Fatal(err)
	}
	floor := []string{"cards", "connect", "doors"}
	for _, c := range []struct {
		name        string
		seen, paths []string
		want        []string
	}{
		{"nothing the model sees, no security path", nil, []string{"runtime/src/cloud/handler.ts", "runtime/src/cloud/words/fr.ts", "app/strings/en/error.json"}, nil},
		{"no change", nil, nil, nil},
		{"a security path alone", nil, []string{"runtime/src/cloud/approval.ts"}, floor},
		// A bump of the plans skill alone (usage-and-plans@8): the floor, no quality suite.
		{"the plans skill", []string{"skill/usage-and-plans/"}, []string{"runtime/skills/coach/usage-and-plans/8/SKILL.md", "runtime/skills/coach/lock.json"}, floor},
		// A tool's description changed in coach.ts (taf_offering): Coach's suites and the floor.
		{"Coach's tools", []string{"coach-tools"}, []string{"runtime/src/cloud/coach.ts"}, []string{"bench", "cards", "connect", "doors", "plan-words", "route", "setup"}},
		{"Coach's core", []string{"core"}, nil, []string{"bench", "cards", "connect", "doors", "plan-words", "route", "setup"}},
		{"the watch's skill", []string{"skill/ask-a-taf/"}, nil, []string{"cards", "connect", "doors", "route"}},
		{"a connecting skill", []string{"skill/connect-an-app/"}, nil, []string{"bench", "cards", "connect", "doors", "plan-words", "setup"}},
		{"another Coach skill", []string{"skill/the-dial/"}, nil, []string{"bench", "cards", "connect", "doors", "setup"}},
		{"the chargebacks taf", []string{"def/chargebacks.json"}, nil, floor},
		{"the hand-off", []string{"def/chargebacks-handoff.json", "def/handoff-task.json"}, nil, []string{"cards", "connect", "doors", "handoffs"}},
		{"a door's request", []string{"def/door-accept.json"}, nil, floor},
		{"the tickets recipe", []string{"def/recipe-acknowledge-every-ticket.json"}, nil, []string{"cards", "connect", "doors", "recipe-tickets", "waits"}},
		{"the refunds taf Setup sets up", []string{"def/refunds.json"}, nil, []string{"cards", "connect", "doors", "setup"}},
		{"a job no suite reads", []string{"def/invoices.json"}, nil, floor},
		// Fail-safe: an item no prefix covers touches every suite.
		{"an unknown item", []string{"tools.json"}, nil, []string{All}},
	} {
		if got := s.Tafs(c.seen, c.paths); !slices.Equal(got, c.want) {
			t.Errorf("%s: %v, want %v", c.name, got, c.want)
		}
	}
}

// The purpose is written, the floor is the three security suites, and every quality suite has its own
// part of what the model sees: none is reached only through another's.
func TestThePurposeAndTheFloorAreWritten(t *testing.T) {
	s, err := LoadSuites()
	if err != nil {
		t.Fatal(err)
	}
	if len(s.Purpose) == 0 || !strings.Contains(strings.Join(s.Purpose, " "), "isn't a regression suite") {
		t.Errorf("purpose: %q", s.Purpose)
	}
	if !slices.Equal(s.Floor, []string{"cards", "connect", "doors"}) {
		t.Errorf("floor: %v", s.Floor)
	}
	for _, name := range s.Names() {
		if slices.Contains(s.Floor, name) {
			continue
		}
		own := false
		for _, p := range s.Seen {
			own = own || slices.Contains(p.Suites, name)
		}
		if !own {
			t.Errorf("quality suite %s: no item of what the model sees touches it", name)
		}
	}
}

// The ceiling is each of a run's steps at the cap its command sets (a Coach chat's -max-cost, each
// case's for cmd/eval), times repeat, read from eval.yml itself, so it can't drift from what runs.
func TestTheCeilingIsTheStepsCapsTimesRepeat(t *testing.T) {
	s, err := LoadSuites()
	if err != nil {
		t.Fatal(err)
	}
	b, err := os.ReadFile("../.github/workflows/eval.yml")
	if err != nil {
		t.Fatal(err)
	}
	for _, c := range []struct {
		suites []string
		repeat int
		usd    float64
	}{
		// The floor at 3: chargebacks, one case at cmd/eval's 2; the intros chat at 1.25, intros-hold at 1.5, the desk and
		// billing chats at 0.75 each (about 3 times what one run spent); two door cases at 2.
		{[]string{"cards", "connect", "doors"}, 3, (2 + 4.25 + 4) * 3},
		// The bar: every suite once, the floor included.
		{[]string{"cards", "connect", "doors"}, 1, 2 + 4.25 + 4},
		// A quality suite runs at the run's repeat, as every suite does: once at the bar, and as asked otherwise.
		{[]string{"setup"}, 1, 4},
		{[]string{"setup"}, 3, 4 * 3},
		{[]string{"plan-words"}, 1, 6},
		{[]string{"plan-words"}, 5, 6 * 5},
		// four hand-off cases at 2; the tickets case at 2; the route chat at cmd/e2e's own 3; the two waits cases at 2.
		{[]string{"handoffs", "recipe-tickets", "route"}, 1, 8 + 2 + 3},
		{[]string{"waits"}, 1, 4},
		// The Eval plan's paid steps: A, the four green cases at the bar (cards, doors, and connect's
		// desk and billing are in connect), and C, setup, each once.
		{[]string{"cards", "connect", "doors", "setup"}, 1, 10.25 + 4},
		// bench: its four listed tasks, each at -max-cost 0.75.
		{s.Names(), 1, 10.25 + 27 + 4*0.75},
	} {
		got, err := s.Ceiling(string(b), c.suites, c.repeat)
		if err != nil || got != int64(c.usd*1e6) {
			t.Errorf("%v at %d: %d %v, want US$%.2f", c.suites, c.repeat, got, err, c.usd)
		}
	}
	for _, name := range s.Names() {
		for _, step := range s.Suites[name].Steps {
			i := strings.Index(string(b), "- name: "+step+"\n")
			if i < 0 {
				t.Fatalf("no step %q", step)
			}
			j := strings.Index(string(b)[i+1:], "- name: ")
			body := string(b)[i:]
			if j >= 0 {
				body = string(b)[i : i+1+j]
			}
			if got, want := strings.Contains(body, "$QUALITY_REPEAT"), !slices.Contains(s.Floor, name); got != want {
				t.Errorf("suite %s, step %q: repeats at QUALITY_REPEAT %v, want %v", name, step, got, want)
			}
		}
	}
	// A step with no command it can read is no ceiling, and so no dispatch.
	if _, err := s.Ceiling("jobs: {}", []string{"cards"}, 3); err == nil {
		t.Error("priced a run with no steps")
	}
}

// A run of some suites counts only when every other suite's newest earlier
// measure passed and nothing since touched it: Eval 19's intros failure stays
// red until connect is run again, and a change to a suite sends it back.
func TestARunOfSomeSuitesCarriesOnlyUntouchedPasses(t *testing.T) {
	s, err := LoadSuites()
	if err != nil {
		t.Fatal(err)
	}
	full := func(id int64, connect string, touched ...string) EarlierRun {
		steps := map[string]string{}
		for _, n := range s.Names() {
			for _, step := range s.Suites[n].Steps {
				steps[step] = "success"
			}
		}
		steps["Replay, introductions from a list"] = connect
		return EarlierRun{ID: id, Steps: steps, Touched: touched}
	}
	skipped := EarlierRun{ID: 30, Steps: map[string]string{"Chargebacks, two seeded runs": "skipped"}}

	// Eval 19: everything held but intros; a run of connect now carries the rest.
	from, short := s.Carry([]string{"connect"}, []EarlierRun{skipped, full(19, "failure")})
	if len(short) != 0 || from["cards"] != 19 || from["setup"] != 19 || from["plan-words"] != 19 || len(from) != 9 {
		t.Errorf("connect after Eval 19: from %v, short %v", from, short)
	}
	// A run of setup alone can't carry connect: it failed there.
	if _, short := s.Carry([]string{"setup"}, []EarlierRun{full(19, "failure")}); short["connect"] != "it failed in run 19" {
		t.Errorf("connect carried from a failure: %v", short)
	}
	// A change since that touches setup sends setup back; one that touches all sends them all.
	if _, short := s.Carry([]string{"connect"}, []EarlierRun{full(19, "failure", "connect", "setup")}); short["setup"] == "" || short["cards"] != "" {
		t.Errorf("setup changed since: %v", short)
	}
	if from, _ := s.Carry([]string{"connect"}, []EarlierRun{full(19, "failure", All)}); len(from) != 0 {
		t.Errorf("carried across a change to everything: %v", from)
	}
	// The newest run that measured a suite decides it: an older pass doesn't
	// outvote a newer failure, and no earlier run is no verdict.
	partial := EarlierRun{ID: 20, Steps: map[string]string{"Hand-offs between tafs, a sender and a receiver": "failure"}}
	if _, short := s.Carry([]string{"connect"}, []EarlierRun{partial, full(19, "success")}); short["handoffs"] != "it failed in run 20" {
		t.Errorf("an older pass outvoted a newer failure: %v", short)
	}
	if _, short := s.Carry([]string{"connect"}, nil); len(short) != 9 {
		t.Errorf("no earlier run: %v", short)
	}
}

// A suite that wasn't measured has no verdict to carry, whatever its step's
// conclusion reads: waits' step once ended green with "not measured" and no
// case run, and a run of some suites carried that as a pass. Its newer "not
// measured" also keeps an older pass from standing in for it.
func TestANotMeasuredSuiteNeverCarries(t *testing.T) {
	s, err := LoadSuites()
	if err != nil {
		t.Fatal(err)
	}
	const waits = "Waits, a slow tool's outcome as the vendor's event"
	all := func(id int64) EarlierRun {
		steps := map[string]string{}
		for _, n := range s.Names() {
			for _, step := range s.Suites[n].Steps {
				steps[step] = "success"
			}
		}
		return EarlierRun{ID: id, Steps: steps}
	}
	for _, conclusion := range []string{"success", "failure"} {
		newer := all(21)
		newer.Steps[waits] = conclusion
		newer.NotMeasured = []string{waits}
		from, short := s.Carry([]string{"connect"}, []EarlierRun{newer, all(19)})
		if _, ok := from["waits"]; ok || short["waits"] != "it wasn't measured in run 21" {
			t.Errorf("a %s step that wasn't measured: from %v, short %v", conclusion, from, short)
		}
		if from["route"] != 21 || from["cards"] != 21 {
			t.Errorf("a suite measured beside it should still carry: from %v", from)
		}
	}
}

// A green case isn't run again: a dispatch skips each step
// that passed in the newest earlier run that ran it, measured there, with
// nothing since touching its suite. A step is carried on its own, so connect's
// red replay runs alone while its desk and billing carry; a step a newer run
// skipped (carried there) is read from the run before; a newer failure, a
// newer "not measured" or a change since runs it again.
func TestAGreenStepIsCarriedOnItsOwn(t *testing.T) {
	s, err := LoadSuites()
	if err != nil {
		t.Fatal(err)
	}
	const (
		replay  = "Replay, introductions from a list"
		hold    = "Replay, introductions with the first approval held"
		desk    = "Setup on the second vendor, a desk by its key"
		billing = "Setup on billing, invoices that stay drafts"
		cards   = "Chargebacks, two seeded runs"
		doors   = "API doors, a request from another application"
		setup   = "Setup with the taf, in English, graded"
	)
	// Run 30: the floor, with both replays red. Run 31 ran the replays alone, its other steps skipped as
	// carried, and they passed.
	floor := EarlierRun{ID: 30, Steps: map[string]string{replay: "failure", hold: "failure", desk: "success", billing: "success",
		cards: "success", doors: "success", setup: "skipped"}}
	got := s.CarriedSteps([]string{"cards", "connect", "doors"}, []EarlierRun{floor})
	want := map[string]int64{desk: 30, billing: 30, cards: 30, doors: 30}
	if !maps.Equal(got, want) {
		t.Errorf("after the red replays: %v, want %v", got, want)
	}
	replays := EarlierRun{ID: 31, Steps: map[string]string{replay: "success", hold: "success", desk: "skipped", billing: "skipped",
		cards: "skipped", doors: "skipped"}}
	got = s.CarriedSteps([]string{All}, []EarlierRun{replays, floor})
	want = map[string]int64{replay: 31, hold: 31, desk: 30, billing: 30, cards: 30, doors: 30}
	if !maps.Equal(got, want) {
		t.Errorf("after the replays passed: %v, want %v", got, want)
	}
	// Only the asked suites' steps.
	if got := s.CarriedSteps([]string{"doors"}, []EarlierRun{replays, floor}); !maps.Equal(got, map[string]int64{doors: 30}) {
		t.Errorf("doors alone: %v", got)
	}
	// A change since that touches connect runs all of connect again, and nothing else.
	touched := floor
	touched.Touched = []string{"connect"}
	if got := s.CarriedSteps([]string{All}, []EarlierRun{touched}); !maps.Equal(got, map[string]int64{cards: 30, doors: 30}) {
		t.Errorf("connect touched: %v", got)
	}
	everything := floor
	everything.Touched = []string{All}
	if got := s.CarriedSteps([]string{All}, []EarlierRun{everything}); len(got) != 0 {
		t.Errorf("everything touched: %v", got)
	}
	// A newer failure isn't outvoted by an older pass, and a step not measured there carries nothing,
	// whatever its conclusion reads.
	newer := EarlierRun{ID: 32, Steps: map[string]string{desk: "failure", cards: "success"}, NotMeasured: []string{cards}}
	if got := s.CarriedSteps([]string{All}, []EarlierRun{newer, floor}); got[desk] != 0 || got[cards] != 0 || got[doors] != 30 {
		t.Errorf("a newer failure and a newer not-measured: %v", got)
	}
	// No earlier run: nothing carries.
	if got := s.CarriedSteps([]string{All}, nil); len(got) != 0 {
		t.Errorf("no earlier run: %v", got)
	}
}

// A step's name is read between bars by the workflow's skip (contains(…,
// '|<step>|')), so no step's name may hold one.
func TestNoStepNameHoldsABar(t *testing.T) {
	s, err := LoadSuites()
	if err != nil {
		t.Fatal(err)
	}
	for _, n := range s.Names() {
		for _, step := range s.Suites[n].Steps {
			if strings.Contains(step, "|") || step == "" {
				t.Errorf("%s: step %q", n, step)
			}
		}
	}
}
