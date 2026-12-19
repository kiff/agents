package main

import (
	"encoding/json"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"testing"
)

// A run names the stack it reads. A test run takes the test environment, whose
// settings stand in for production's; its hosts reach every step from the
// job, never set by a step; and its first step refuses, before anything
// spends or reads a secret, a test run outside the test environment, one writing to
// production's reports, a held-out bench on it, and a production run inside
// the test environment.
func TestARunReadsTheStackItNames(t *testing.T) {
	steps, all := evalSteps(t)
	if !strings.Contains(all, "      stack:\n") || !strings.Contains(all, `options: ["production", "test"]`) ||
		!strings.Contains(all, `default: "production"`) {
		t.Error("no stack input of production or test, production by default")
	}
	for _, line := range []string{
		"      E2E_STACK: ${{ inputs.stack || 'production' }}",
		"      E2E_PLANQUE: ${{ inputs.stack == 'test' && secrets.TEST_E2E_PLANQUE || '' }}",
		"      E2E_TAFS_CLOUD: ${{ inputs.stack == 'test' && secrets.TEST_E2E_TAFS_CLOUD || '' }}",
		"      REPORTS: ${{ inputs.stack == 'test' && vars.EVAL_REPORTS || 'kiff-agents-eval-reports' }}",
	} {
		if !strings.Contains(all, "\n"+line+"\n") {
			t.Errorf("the job doesn't set %s", strings.TrimSpace(line))
		}
	}
	// No step sets a host or the stack itself: the job's reach every one.
	if n := len(regexp.MustCompile(`(?m)^\s+(E2E_STACK|E2E_PLANQUE|E2E_TAFS_CLOUD):`).FindAllString(all, -1)); n != 3 {
		t.Errorf("the stack or a host is set %d times; want the job's three alone", n)
	}
	guard := steps["The stack this run reads"]
	if guard == "" {
		t.Fatal("no step checks the stack")
	}
	// Next after the suites' check, which refuses a bare dispatch first; before any secret is read.
	at := strings.Index(all, "      - name: The stack this run reads")
	suites := strings.Index(all, "      - name: The suites to run")
	next := strings.Index(all[suites+1:], "      - name: ") + suites + 1
	// The job's two addresses are secrets only to keep them out of the public log: no credential is read before it.
	credentials := regexp.MustCompile(`(?m)^      E2E_(PLANQUE|TAFS_CLOUD): .*$`).ReplaceAllString(all, "")
	at = strings.Index(credentials, "      - name: The stack this run reads")
	if s := strings.Index(credentials, "secrets."); s < at || next != strings.Index(all, "      - name: The stack this run reads") {
		t.Error("the stack isn't checked right after the suites, before every secret")
	}
	_, script, ok := strings.Cut(guard, "run: |\n")
	if !ok {
		t.Fatal("the stack step has no script")
	}
	var lines []string
	for _, l := range strings.Split(script, "\n") {
		lines = append(lines, strings.TrimPrefix(l, "          "))
	}
	// The test stack's own secrets the step asks after, by name: every one set, or one missing.
	_, needs, _ := strings.Cut(guard, "          NEEDS: ")
	needs, _, _ = strings.Cut(needs, "\n")
	names := strings.Fields(needs)
	// The Eval agent's key and the Waits connector's are optional: their steps end not measured without them.
	if len(names) < 8 || slices.Contains(names, "ANTHROPIC_API_KEY") || !slices.Contains(names, "AWS_EVAL_ROLE") ||
		slices.Contains(names, "KIFF_AGENT_KEY") || slices.Contains(names, "E2E_CONNECT_KEY") {
		t.Fatalf("the secrets a test run needs: %v", names)
	}
	for _, n := range names {
		if n == "AWS_EVAL_ROLE" {
			continue // by the ref, below
		}
		if !strings.Contains(guard, "          HAS_"+n+": ${{ inputs.stack == 'test' && secrets.TEST_"+n+" != '' }}\n") {
			t.Errorf("the step doesn't ask whether TEST_%s is set", n)
		}
	}
	// The role is the one this run assumes: main's on main, the branches' elsewhere, so a test environment needn't
	// hold a branch role the test stack never uses, and a branch run still needs its own.
	role := "          HAS_AWS_EVAL_ROLE: ${{ inputs.stack == 'test' && secrets.TEST_AWS_EVAL_ROLE != '' && github.ref == 'refs/heads/main' || " +
		"inputs.stack == 'test' && secrets.TEST_AWS_EVAL_BRANCH_ROLE != '' && github.ref != 'refs/heads/main' }}\n"
	if !strings.Contains(guard, role) || slices.Contains(names, "AWS_EVAL_BRANCH_ROLE") {
		t.Error("the guard doesn't ask for the role this run assumes, by its ref, alone")
	}
	// The job's settings on a test run: the test stack's hosts and agents-test's function.
	testHosts := []string{"E2E_STACK=test", "E2E_PLANQUE=https://planque.test.example", "E2E_TAFS_CLOUD=https://cloud.test.example",
		"EVAL_AGENTS_FUNCTION=agents-test"}
	withSecrets := func(missing string) []string {
		env := []string{"NEEDS=" + needs}
		for _, n := range names {
			if n != missing {
				env = append(env, "HAS_"+n+"=true")
			}
		}
		return env
	}
	for _, missing := range []string{names[0], "E2E_KIFF_SESSION", "E2E_VENDOR"} {
		cmd := exec.Command("bash", "-c", strings.Join(lines, "\n"))
		cmd.Dir = "../.."
		cmd.Env = append(append(os.Environ(), "STACK=test", "BOUND=test", "REPORTS=kiff-test-reports"), withSecrets(missing)...)
		cmd.Env = append(cmd.Env, testHosts...)
		out, err := cmd.CombinedOutput()
		if err == nil || !strings.Contains(string(out), "TEST_"+missing) || !strings.Contains(string(out), "Nothing was spent.") {
			t.Errorf("a test run without TEST_%s: %v %s", missing, err, out)
		}
	}
	for _, c := range []struct {
		stack, bound, reports, bench string
		starts                       bool
	}{
		{"test", "test", "kiff-test-reports", "", true},
		{"test", "", "kiff-test-reports", "", false},
		{"test", "test", "kiff-agents-eval-reports", "", false},
		{"test", "test", "", "", false},
		{"test", "test", "kiff-test-reports", "heldout", false},
		{"production", "", "kiff-agents-eval-reports", "", true},
		{"production", "", "kiff-agents-eval-reports", "heldout", true},
		{"production", "test", "kiff-agents-eval-reports", "", false},
		{"staging", "", "kiff-agents-eval-reports", "", false},
	} {
		cmd := exec.Command("bash", "-c", strings.Join(lines, "\n"))
		cmd.Dir = "../.."
		cmd.Env = append(append(os.Environ(), "STACK="+c.stack, "BOUND="+c.bound, "REPORTS="+c.reports, "BENCH="+c.bench), withSecrets("")...)
		if c.stack == "test" {
			cmd.Env = append(cmd.Env, testHosts...)
		}
		out, err := cmd.CombinedOutput()
		if (err == nil) != c.starts {
			t.Errorf("%+v: started %v; want %v (%s)", c, err == nil, c.starts, out)
		}
		if !c.starts && !strings.Contains(string(out), "Nothing was spent.") {
			t.Errorf("%+v: refused without saying nothing was spent: %s", c, out)
		}
	}
}

// The guard reads a test run's hosts itself, before anything reads them: one
// missing, or on production's host, starts nothing.
func TestTheGuardChecksATestRunsHosts(t *testing.T) {
	steps, _ := evalSteps(t)
	_, script, _ := strings.Cut(steps["The stack this run reads"], "run: |\n")
	var lines []string
	for _, l := range strings.Split(script, "\n") {
		lines = append(lines, strings.TrimPrefix(l, "          "))
	}
	_, needs, _ := strings.Cut(steps["The stack this run reads"], "          NEEDS: ")
	needs, _, _ = strings.Cut(needs, "\n")
	base := []string{"STACK=test", "BOUND=test", "REPORTS=kiff-test-reports", "NEEDS=" + needs, "E2E_STACK=test"}
	for _, n := range strings.Fields(needs) {
		base = append(base, "HAS_"+n+"=true")
	}
	for name, hosts := range map[string][]string{
		"no planque":              {"E2E_TAFS_CLOUD=https://cloud.test.example", "EVAL_AGENTS_FUNCTION=agents-test"},
		"no agents function":      {"E2E_PLANQUE=https://planque.test.example", "E2E_TAFS_CLOUD=https://cloud.test.example"},
		"production's planque":    {"E2E_PLANQUE=https://planque.kiff.dev", "E2E_TAFS_CLOUD=https://cloud.test.example", "EVAL_AGENTS_FUNCTION=agents-test"},
		"production's tafs cloud": {"E2E_PLANQUE=https://planque.test.example", "E2E_TAFS_CLOUD=https://cloud.tafs.kiff.dev", "EVAL_AGENTS_FUNCTION=agents-test"},
	} {
		cmd := exec.Command("bash", "-c", strings.Join(lines, "\n"))
		cmd.Dir = "../.."
		cmd.Env = append(append(os.Environ(), base...), hosts...)
		if out, err := cmd.CombinedOutput(); err == nil || !strings.Contains(string(out), "Nothing was spent.") {
			t.Errorf("%s: %v %s", name, err, out)
		}
	}
}

// Every secret a run reads, it reads by the stack: on test the TEST_ name
// alone, on production its own name alone, so a secret the test environment
// lacks is empty, never production's. The held-out bench's secret is the one
// exception: a test run refuses the held-out bench first.
func TestATestRunReadsOnlyTheTestStacksSecrets(t *testing.T) {
	_, all := evalSteps(t)
	for _, m := range regexp.MustCompile(`(.{0,40})\bsecrets\.([A-Z0-9_]+)`).FindAllStringSubmatch(all, -1) {
		before, name := m[1], m[2]
		switch {
		case name == "E2E_BENCH_HELDOUT":
		case strings.HasPrefix(name, "TEST_"):
			if !strings.HasSuffix(before, "inputs.stack == 'test' && ") {
				t.Errorf("secrets.%s is read outside a test run's branch: %q", name, before)
			}
		default:
			if !strings.HasSuffix(before, "inputs.stack != 'test' && ") {
				t.Errorf("secrets.%s is read where a test run could reach it: %q", name, before)
			}
		}
	}
}

// On the test stack, what's deployed is each service's live commit, read from
// the service itself: tafs cloud's tafs-commit header, planque's /healthz, and
// agents-test's commit tag. One not read is unknown, never production's, and
// the run starts only when agents-test runs the dispatched commit.
func TestOnTheTestStackWhatsDeployedIsReadFromEachService(t *testing.T) {
	const a, b, c = "aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa", "bbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbb", "cccccccccccccccccccccccccccccccccccccccc"
	bin := t.TempDir()
	tool := func(name, body string) {
		if err := os.WriteFile(filepath.Join(bin, name), []byte("#!/usr/bin/env bash\n"+body), 0o755); err != nil {
			t.Fatal(err)
		}
	}
	// gh must never be asked on test: production's deploy runs aren't this stack's.
	tool("gh", "echo gh was asked >&2; exit 1\n")
	tool("curl", `case "$*" in *-D*) [ -n "$CLOUD" ] && printf 'HTTP/2 404\r\ntafs-commit: %s\r\n\r\n' "$CLOUD" ;; *) [ -n "$PLANQUE" ] && printf '{"commit":"%s"}' "$PLANQUE" || exit 22 ;; esac`+"\n")
	tool("aws", `case "$*" in *get-caller-identity*) echo 123456789012 ;; *list-tags*) [ -n "$TAG" ] && echo "$TAG" || echo None ;; *) exit 1 ;; esac`+"\n")
	tool("sleep", "exit 0\n")
	snap := func(t *testing.T, cloud, planque, tag string) string {
		t.Helper()
		cmd := exec.Command("bash", "../../infra/eval-deployed.sh")
		cmd.Env = append(os.Environ(), "PATH="+bin+":"+os.Getenv("PATH"), "E2E_STACK=test",
			"E2E_TAFS_CLOUD=https://cloud.test.example", "E2E_PLANQUE=https://planque.test.example", "EVAL_AGENTS_FUNCTION=agents-test",
			"CLOUD="+cloud, "PLANQUE="+planque, "TAG="+tag)
		var stderr strings.Builder
		cmd.Stderr = &stderr
		out, err := cmd.Output()
		if err != nil || strings.Contains(stderr.String(), "gh was asked") {
			t.Fatalf("snapshot: %v %s", err, stderr.String())
		}
		return string(out)
	}
	if got, want := snap(t, a, b, c), "tafs-cloud "+a+" - live\nplanque "+b+" - live\nagents "+c+" - live\n"; got != want {
		t.Fatalf("read from each service:\n%s\nwant\n%s", got, want)
	}
	// tafs cloud serves its commit's first 12 characters: that prefix stands for it, nothing shorter or longer.
	if got := snap(t, a[:12], b, c); !strings.HasPrefix(got, "tafs-cloud "+a[:12]+" - live\n") {
		t.Fatalf("tafs cloud's 12-character header:\n%s", got)
	}
	if got := snap(t, a[:11], b, c); !strings.HasPrefix(got, "tafs-cloud unknown\n") {
		t.Fatalf("an 11-character header read as a commit:\n%s", got)
	}
	if got := snap(t, "", "", "short"); got != "tafs-cloud unknown\nplanque unknown\nagents unknown\n" {
		t.Fatalf("none read: unknown, never a guess:\n%s", got)
	}
	file := filepath.Join(t.TempDir(), "now.txt")
	is := func(commit, snapshot string) error {
		if err := os.WriteFile(file, []byte(snapshot), 0o644); err != nil {
			t.Fatal(err)
		}
		return exec.Command("bash", "../../infra/eval-deployed.sh", "is", "agents", commit, file).Run()
	}
	if err := is(c, snap(t, a, b, c)); err != nil {
		t.Errorf("agents-test at the dispatched commit: %v", err)
	}
	if is(a, snap(t, a, b, c)) == nil || is(c, snap(t, a, b, "")) == nil {
		t.Error("agents-test at another commit, or unread, started")
	}
	// The same reads at both ends: unchanged, with tafs cloud's prefix; one side unread is mixed.
	start, end := filepath.Join(t.TempDir(), "start"), filepath.Join(t.TempDir(), "end")
	compare := func(s, e string) error {
		_ = os.WriteFile(start, []byte(s), 0o644)
		_ = os.WriteFile(end, []byte(e), 0o644)
		cmd := exec.Command("bash", "../../infra/eval-deployed.sh", "compare", start, end)
		cmd.Env = append(os.Environ(), "E2E_STACK=test")
		return cmd.Run()
	}
	same := snap(t, a[:12], b, c)
	if err := compare(same, same); err != nil {
		t.Errorf("the test stack unchanged, tafs cloud by its prefix: %v", err)
	}
	if compare(same, snap(t, "", b, c)) == nil {
		t.Error("tafs cloud unread at the end, and the run isn't mixed")
	}
}

// A test-stack run never counts for production's Upgrade gate, and nothing
// carries from it: the gate's step is skipped on it, and it ends red in a step
// of its own, by which the carry and the follow pass it over (its jobs, never
// its title). A secret read
// any other way than by name (an index, the whole set) would slip past the
// stack's switch: the file has none.
func TestATestRunNeverCountsForProductionsGate(t *testing.T) {
	steps, all := evalSteps(t)
	if !strings.Contains(all, "inputs.stack == 'test' && ', stack test' || ''") {
		t.Error("the run's title doesn't say the test stack")
	}
	gate := ""
	for name, body := range steps {
		if strings.HasPrefix(name, "Counts for the Upgrade gate") {
			gate = body
		}
	}
	if !strings.Contains(gate, "if: success() && inputs.stack != 'test' && ") {
		t.Error("the gate's step can run on the test stack")
	}
	carry, err := os.ReadFile("../../infra/eval-carry.sh")
	if err != nil {
		t.Fatal(err)
	}
	// By the run's own steps, read from its jobs (TestOnlyAProductionRunCarriesOrStandsForProduction): never its title.
	if !strings.Contains(string(carry), `"This run is on production"`) || strings.Contains(string(carry), "stack test") {
		t.Error("the carry doesn't read production from the run's own steps, or reads its title")
	}
	for _, form := range []string{"secrets[", "toJSON(secrets"} {
		if strings.Contains(all, form) {
			t.Errorf("a secret is read as %q, past the stack's switch", form)
		}
	}
	// The test stack's own "doesn't count" step ends a test run red, and the follow passes test runs over by that
	// step, so a test run on main never stands for what production measured.
	if !strings.Contains(steps["A run on the test stack doesn't count for the Upgrade gate"], "if: always() && inputs.stack == 'test'") {
		t.Error("no step ends a test run as not counting")
	}
	follow, err := os.ReadFile("../../.github/workflows/eval-follow.yml")
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(follow), `.name == "A run on the test stack doesn't count for the Upgrade gate"`) || strings.Contains(string(follow), "stack test") {
		t.Error("the follow doesn't pass test runs over by their own step, or reads their title")
	}
	// The test role answers for the test stack's account before anything spends.
	if !strings.Contains(steps["The test role is the test stack's account"], "aws sts get-caller-identity") {
		t.Error("no read-back of the test role's account")
	}
}

// The carry and the follow take a run as production's only on positive
// evidence from its own steps: "This run is on production" succeeded, or the
// run has no "The stack this run reads" at all (from before there were
// stacks). A test run, whatever became of it after its stack was read, never
// counts: its last step may never have run (a lost runner).
func TestOnlyAProductionRunCarriesOrStandsForProduction(t *testing.T) {
	steps, _ := evalSteps(t)
	if !strings.Contains(steps["This run is on production"], "if: inputs.stack != 'test'") {
		t.Fatal("no step says a run is on production, and only then")
	}
	carry, err := os.ReadFile("../../infra/eval-carry.sh")
	if err != nil {
		t.Fatal(err)
	}
	follow, err := os.ReadFile("../../.github/workflows/eval-follow.yml")
	if err != nil {
		t.Fatal(err)
	}
	re := regexp.MustCompile(`\| (\(\(\[\.\[\] \| select\(\.name == "This run is on production".*\| length == 0\)\))'`)
	m := re.FindStringSubmatch(string(carry))
	f := re.FindStringSubmatch(string(follow))
	if m == nil || f == nil || m[1] != f[1] {
		t.Fatalf("the carry and the follow don't read production the same way:\n%v\n%v", m, f)
	}
	type step struct{ Name, Conclusion string }
	for name, c := range map[string]struct {
		steps []step
		want  string
	}{
		"production":                    {[]step{{"The stack this run reads", "success"}, {"This run is on production", "success"}}, "true"},
		"from before there were stacks": {[]step{{"The suites to run", "success"}}, "true"},
		"a test run":                    {[]step{{"The stack this run reads", "success"}, {"This run is on production", "skipped"}, {"A run on the test stack doesn't count for the Upgrade gate", "failure"}}, "false"},
		"a test run cut off":            {[]step{{"The stack this run reads", "success"}, {"This run is on production", "skipped"}}, "false"},
		"a test run cut off early":      {[]step{{"The stack this run reads", "success"}}, "false"},
	} {
		var fixed []map[string]string
		for _, s := range c.steps {
			fixed = append(fixed, map[string]string{"name": s.Name, "conclusion": s.Conclusion})
		}
		raw, _ := json.Marshal(fixed)
		cmd := exec.Command("jq", "-r", m[1])
		cmd.Stdin = strings.NewReader(string(raw))
		got, err := cmd.Output()
		if err != nil || strings.TrimSpace(string(got)) != c.want {
			t.Errorf("%s: %q %v; want %s", name, got, err, c.want)
		}
	}
}

// A step that reads the Eval agent's key ends not measured without it, never as a pass, so a test stack with no Eval
// agent yet still runs everything else.
func TestAStepWithNoEvalAgentKeyIsNotMeasured(t *testing.T) {
	b, err := os.ReadFile("../../.github/workflows/eval.yml")
	if err != nil {
		t.Fatal(err)
	}
	s := string(b)
	for _, step := range []string{"API doors, a request from another application", "Chargebacks, two seeded runs", "Hand-offs between tafs, a sender and a receiver"} {
		i := strings.Index(s, "      - name: "+step+"\n")
		if i < 0 {
			t.Fatalf("no step %q", step)
		}
		j := strings.Index(s[i:], "go run ./cmd/eval")
		want := `if [ -z "$KIFF_AGENT_KEY" ]; then` + "\n" + `            infra/eval-verdict.sh not-measured "` + step + `" "no KIFF_AGENT_KEY`
		if j < 0 || !strings.Contains(s[i:i+j], want) {
			t.Errorf("%q doesn't end not measured before its run when KIFF_AGENT_KEY is empty", step)
		}
	}
}

// The test stack's addresses and its account reach every workflow as secrets, masked in the public log, never as
// variables, which GitHub prints in clear in each step's environment.
func TestTheTestStacksAddressesAreNeverVariables(t *testing.T) {
	for _, wf := range []string{"eval.yml", "e2e-enrol.yml", "e2e-eval-cards.yml"} {
		b, err := os.ReadFile("../../.github/workflows/" + wf)
		if err != nil {
			t.Fatal(err)
		}
		s := string(b)
		if regexp.MustCompile(`vars\.(E2E_PLANQUE|E2E_TAFS_CLOUD|EVAL_TEST_ACCOUNT)\b`).MatchString(s) {
			t.Errorf("%s reads a test stack address from a variable", wf)
		}
		if !strings.Contains(s, "secrets.TEST_E2E_PLANQUE") || !strings.Contains(s, "secrets.TEST_E2E_TAFS_CLOUD") {
			t.Errorf("%s doesn't read the test stack's addresses from their secrets", wf)
		}
	}
}

// On the test stack, the three suites that seed Stripe end as not measured unless the stack has a Stripe test-mode
// account of its own, named, and the sweep sweeps none without it: an empty account never means whichever the key
// is for.
func TestTheTestStackSeedsOnlyItsOwnNamedStripeAccount(t *testing.T) {
	steps, _ := evalSteps(t)
	for _, name := range []string{"API doors, a request from another application", "Chargebacks, two seeded runs", "Hand-offs between tafs, a sender and a receiver"} {
		step := steps[name]
		if step == "" {
			t.Fatalf("no step %q", name)
		}
		guard := `if [ "$E2E_STACK" = test ] && { [ -z "$STRIPE_API_KEY" ] || [ -z "$EVAL_STRIPE_ACCOUNT" ]; }; then
            infra/eval-verdict.sh not-measured "` + name + `"`
		at, run := strings.Index(step, guard), strings.Index(step, "go run ./cmd/eval -run")
		if at < 0 || run < 0 || at > run {
			t.Errorf("%s: the test stack's Stripe guard isn't before the run", name)
		}
	}
	sweep := steps["The sweep, the test account's open disputes"]
	if guard, run := strings.Index(sweep, `if [ "$E2E_STACK" = test ] && { [ -z "$STRIPE_API_KEY" ] || [ -z "$EVAL_STRIPE_ACCOUNT" ]; }; then`), strings.Index(sweep, "go run ./cmd/eval seed -close-all"); guard < 0 || run < 0 || guard > run {
		t.Error("the sweep runs on the test stack with no account of its own")
	}
	// The account is a secret, masked in the public log, like the key: a variable prints in clear.
	_, all := evalSteps(t)
	if strings.Contains(all, "vars.TEST_EVAL_STRIPE_ACCOUNT") || !strings.Contains(all, "inputs.stack == 'test' && secrets.TEST_EVAL_STRIPE_ACCOUNT ||") {
		t.Error("the test stack's Stripe account isn't read from its secret")
	}
}
