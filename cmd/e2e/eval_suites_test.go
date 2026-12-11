package main

import (
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/kiff/agents/eval"
)

// The Eval runs in suites (eval/suites.json): a dispatch names some, and each
// suite's steps run only when it's asked for, or all are. kiff/tafs' Upgrade
// gate takes the latest completed run on main, when it succeeded, as a full
// pass, so a run of some suites says so in its name and counts only when
// every other suite's pass carries (infra/eval-carry.sh): otherwise it ends
// red whatever its checks said.
func TestTheEvalRunsInSuitesAndOnlyAFullVerdictCountsForTheUpgrade(t *testing.T) {
	b, err := os.ReadFile(filepath.Join("..", "..", ".github", "workflows", "eval.yml"))
	if err != nil {
		t.Fatal(err)
	}
	s := string(b)
	steps := map[string]string{}
	var order []string
	for _, part := range strings.Split(s, "\n      - ")[1:] {
		name, _, _ := strings.Cut(part, "\n")
		name = strings.TrimPrefix(name, "name: ")
		steps[name] = part
		order = append(order, name)
	}
	suites, err := eval.LoadSuites()
	if err != nil {
		t.Fatal(err)
	}
	// A dispatch names its suites, all included: nothing by default, and a dispatch with neither suites nor
	// cases refuses to start (TestADispatchNamesItsSuitesOrItsCases).
	if !strings.Contains(s, "      suites:\n") || strings.Contains(s, `default: "all"`) {
		t.Fatal("eval.yml has no suites input, or one that defaults to all")
	}
	// Its name says so, as it does an override or another repeat, which
	// eval-carry.sh leaves out of the earlier runs.
	for _, name := range []string{"format(', suites {0}', inputs.suites)", "format(', override {0}'", "format(', repeat {0}', inputs.repeat)"} {
		if !strings.Contains(strings.SplitN(s, "\n", 7)[5], name) {
			t.Errorf("the run-name doesn't hold %s", name)
		}
	}
	if !strings.Contains(steps["The suites to run"], "go run ./cmd/evalsuites -check -asked") {
		t.Fatal("the asked suites aren't checked against eval/suites.json")
	}
	// Each suite's steps run when it's asked for, or all are.
	inSuite := map[string]string{}
	for _, name := range suites.Names() {
		for _, st := range suites.Suites[name].Steps {
			body, ok := steps[st]
			if !ok {
				t.Fatalf("suite %s names a step eval.yml doesn't have: %q", name, st)
			}
			if other, dup := inSuite[st]; dup {
				t.Fatalf("%q is in suites %s and %s", st, other, name)
			}
			inSuite[st] = name
			want := "(contains(steps.suites.outputs.list, ',all,') || contains(steps.suites.outputs.list, '," + name + ",'))"
			if !strings.Contains(body, want) {
				t.Errorf("%q doesn't run only with suite %s or all", st, name)
			}
		}
	}
	// Every step that runs a case is in a suite: none runs whatever was asked.
	for _, name := range order {
		body := steps[name]
		if (strings.Contains(body, "go run ./cmd/eval -run") || strings.Contains(body, "go run ./cmd/e2e $(")) && inSuite[name] == "" {
			t.Errorf("%q runs a case but is in no suite", name)
		}
	}
	// A run of some suites is decided last of the steps that decide a run, after every other: red
	// below the bar's repeat or when another suite has no pass to carry. Only "Counts for the Upgrade gate"
	// comes after it, which decides nothing: it runs when every step before it held
	// (TestOnlyAFullRunAtTheBarCountsForTheUpgradeGate).
	if len(order) < 2 || !strings.HasPrefix(order[len(order)-1], "Counts for the Upgrade gate, tafs ") {
		t.Fatalf("the last step is %q, not the Counts step", order[len(order)-1])
	}
	last := order[len(order)-2]
	if last != "A run of some suites counts only on earlier passes" {
		t.Fatalf("the step before the Counts step is %q", last)
	}
	body := steps[last]
	for _, want := range []string{
		"if: always() && steps.suites.outputs.list != '' && steps.suites.outputs.list != ',all,'",
		`if [ "$REPEAT" != 1 ]; then`,
		`if ! infra/eval-carry.sh "$LIST"; then`,
		"exit 1",
	} {
		if !strings.Contains(body, want) {
			t.Errorf("the last step doesn't hold %q:\n%s", want, body)
		}
	}
	carry, err := os.ReadFile(filepath.Join("..", "..", "infra", "eval-carry.sh"))
	if err != nil {
		t.Fatal(err)
	}
	for _, want := range []string{`contains(\", override \") or contains(\", repeat \")`, `-carry -asked "$list"`, "set -euo pipefail"} {
		if !strings.Contains(string(carry), want) {
			t.Errorf("eval-carry.sh doesn't hold %s", want)
		}
	}
}

// A green case is carried, not run again: "The cases that carry a pass" reads
// which (infra/eval-carry.sh -carried) before any case runs, and every case's
// step skips when it's named there. Never with rerun_green, an override or
// another repeat than the bar's, where every asked case runs.
func TestEveryCaseSkipsWhenItCarriesAPass(t *testing.T) {
	b, err := os.ReadFile(filepath.Join("..", "..", ".github", "workflows", "eval.yml"))
	if err != nil {
		t.Fatal(err)
	}
	s := string(b)
	steps := map[string]string{}
	var order []string
	for _, part := range strings.Split(s, "\n      - ")[1:] {
		name, _, _ := strings.Cut(part, "\n")
		name = strings.TrimPrefix(name, "name: ")
		steps[name] = part
		order = append(order, name)
	}
	const carry = "The cases that carry a pass"
	body, ok := steps[carry]
	if !ok {
		t.Fatalf("no step %q", carry)
	}
	for _, want := range []string{
		"id: carry",
		"!inputs.rerun_green",
		"inputs.model == '' && inputs.effort == ''",
		"(inputs.repeat == '' || inputs.repeat == '1')",
		`infra/eval-carry.sh -carried "$LIST"`,
		`skip="||"`,
		"title=carried",
		// Each annotation is cmd/evalsuites' own line for the case, with the run it passed in.
		`grep ': carried, passed in run ' "$RUNNER_TEMP/eval-carried.txt"`,
	} {
		if !strings.Contains(body, want) {
			t.Errorf("%q doesn't hold %q:\n%s", carry, want, body)
		}
	}
	if sh, err := os.ReadFile(filepath.Join("..", "..", "infra", "eval-carry.sh")); err != nil || !strings.Contains(string(sh), `why=${RUNNER_TEMP:-/tmp}/eval-carried.txt`) {
		t.Errorf("infra/eval-carry.sh -carried doesn't write each case's run to eval-carried.txt (%v)", err)
	}
	if !strings.Contains(s, "      rerun_green:\n") {
		t.Error("no rerun_green input")
	}
	suites, err := eval.LoadSuites()
	if err != nil {
		t.Fatal(err)
	}
	at := slices.Index(order, carry)
	n := 0
	for _, name := range suites.Names() {
		for _, step := range suites.Suites[name].Steps {
			n++
			i := slices.Index(order, step)
			if i < 0 {
				t.Fatalf("no step %q", step)
			}
			if i < at {
				t.Errorf("%q runs before the carry is read", step)
			}
			skip := "!contains(steps.carry.outputs.skip, '|" + strings.ReplaceAll(step, "'", "''") + "|')"
			var cond string
			for _, l := range strings.Split(steps[step], "\n") {
				if strings.HasPrefix(l, "        if: ") {
					cond = l
					break
				}
			}
			if !strings.Contains(cond, skip) {
				t.Errorf("%q doesn't skip when carried: %s", step, cond)
			}
		}
	}
	if n < 10 {
		t.Fatalf("read only %d case steps", n)
	}
}

// KIFF decides each money, consent and write call of the floor, so a floor
// case passed before a change on KIFF's main never carries past it: the carry
// reads KIFF's main as it reads planque's, every path but its docs touches the
// floor (eval/suites.json), and a read that fails touches the floor too,
// rather than carrying or ending the script.
func TestTheCarryReadsKIFFsMain(t *testing.T) {
	b, err := os.ReadFile(filepath.Join("..", "..", "infra", "eval-carry.sh"))
	if err != nil {
		t.Fatal(err)
	}
	s := string(b)
	for _, want := range []string{
		`kiff=$(gh api "repos/kiff/cloud/commits?sha=main&since=$started&per_page=1" --jq length) || kiff=unread`,
		`[ "$kiff" != 0 ] && [ "$kiff" != unread ]`,
		`before=$(gh api "repos/kiff/cloud/commits?sha=main&until=$started&per_page=1" --jq '.[0].sha // empty') || before=`,
		`changed=$(gh api "repos/kiff/cloud/compare/$before...main" --jq '.files | if length < 300 then .[].filename else "main" end') || changed=`,
		`[ "$kiff" = 0 ] || echo "$kiff_paths" | "$bin" -repo kiff/cloud; }`,
	} {
		if !strings.Contains(s, want) {
			t.Errorf("infra/eval-carry.sh doesn't hold %q", want)
		}
	}
	if i, j := strings.Index(s, "kiff_paths=main\n"), strings.Index(s, `kiff_paths=$changed`); i < 0 || j < i {
		t.Error("KIFF's paths aren't \"main\" (the floor) until they're read")
	}
	suites, err := eval.LoadSuites()
	if err != nil {
		t.Fatal(err)
	}
	floor := []string{"cards", "connect", "doors"}
	if got := suites.For("kiff/cloud", []string{"main"}); !slices.Equal(got, floor) {
		t.Errorf("KIFF's main unread touches %v, want the floor %v", got, floor)
	}
	// A floor case that passed before KIFF's change runs again.
	const cards = "Chargebacks, two seeded runs"
	run := eval.EarlierRun{ID: 50, Steps: map[string]string{cards: "success"}, Touched: suites.For("kiff/cloud", []string{"api/internal/decide.go"})}
	if got := suites.CarriedSteps([]string{eval.All}, []eval.EarlierRun{run}); got[cards] != 0 {
		t.Errorf("chargebacks carried past a KIFF change: %v", got)
	}
}

// A run at any repeat but the bar's 1 ends red, all suites or some, so
// kiff/tafs' Upgrade gate, which reads only the run's conclusion, never takes
// a quality check held on most of three runs. Before, only a run of some
// suites was refused at another repeat: a full run at 3 could end green.
func TestARunAtAnotherRepeatNeverOpensTheGate(t *testing.T) {
	b, err := os.ReadFile(filepath.Join("..", "..", ".github", "workflows", "eval.yml"))
	if err != nil {
		t.Fatal(err)
	}
	const name = "A run at another repeat doesn't count for the Upgrade gate"
	var body string
	for _, part := range strings.Split(string(b), "\n      - ")[1:] {
		if strings.HasPrefix(part, "name: "+name+"\n") {
			body = part
		}
	}
	if body == "" {
		t.Fatalf("no step %q", name)
	}
	// Always, and on the repeat alone: never narrowed to a run of some suites.
	if !strings.Contains(body, "        if: always() && inputs.repeat != '' && inputs.repeat != '1'\n") {
		t.Errorf("%q doesn't run on every run at another repeat:\n%s", name, body)
	}
	if !strings.Contains(body, "::error::") || !strings.HasSuffix(strings.TrimRight(body, "\n"), "exit 1") {
		t.Errorf("%q doesn't end the run red:\n%s", name, body)
	}
}

// The daily follow plans and prices at the bar's repeat of 1 and no other: a
// run of some suites at another repeat is refused at the start, and a run of
// all at another repeat ends red, so a follow at 3 would measure nothing and
// point the owner at a run three times the price. It dispatches nothing: it
// writes the plan, each case under a cap, for the owner's yes.
func TestTheFollowPlansAtTheBarAndDispatchesNothing(t *testing.T) {
	b, err := os.ReadFile(filepath.Join("..", "..", ".github", "workflows", "eval-follow.yml"))
	if err != nil {
		t.Fatal(err)
	}
	s := string(b)
	for _, want := range []string{
		`dispatch="gh workflow run eval.yml --repo $GITHUB_REPOSITORY --ref main -f tafs_ref=$main -f suites=\"$suites\" -f cases=\"$cases\" -f caps=\"$caps\" -f ceiling=$ceiling -f repeat=1"`,
		`plan=$("$RUNNER_TEMP/evalsuites" -capped -asked "$suites" -repeat 1)`,
		`-capped -asked all -repeat 1 |`,
		"the judges' included, draws on its case's cap",
		"  actions: read\n",
	} {
		if !strings.Contains(s, want) {
			t.Errorf("eval-follow.yml doesn't hold %q", want)
		}
	}
	// Nothing it runs dispatches: the gh workflow run is only written, in the plan, and the token can't dispatch.
	if strings.Contains(s, "actions: write") {
		t.Error("the follow's token may dispatch (actions: write)")
	}
	for _, line := range strings.Split(s, "\n") {
		l := strings.TrimSpace(line)
		if strings.HasPrefix(l, "gh workflow") || strings.Contains(l, "/dispatches") || strings.Contains(l, "&& gh workflow") || strings.Contains(l, "; gh workflow") {
			t.Errorf("the follow dispatches: %s", l)
		}
	}
	for _, line := range strings.Split(s, "\n") {
		for _, f := range strings.Fields(line) {
			f = strings.Trim(f, `"();,`)
			if v, ok := strings.CutPrefix(f, "repeat="); ok && v != "1" {
				t.Errorf("the follow passes repeat=%s: %s", v, line)
			}
		}
		if i := strings.Index(line, "-repeat "); i >= 0 && !strings.HasPrefix(line[i+len("-repeat "):], "1") {
			t.Errorf("the follow prices at another repeat: %s", line)
		}
		if strings.Contains(line, "repeat 3") || strings.Contains(line, "repeat of 3") {
			t.Errorf("the follow still says repeat 3: %s", line)
		}
	}
}
