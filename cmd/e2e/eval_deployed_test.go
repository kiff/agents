package main

import (
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
)

// The Eval says what tafs cloud, planque and agents ran: each one's newest
// successful deploy on main, read at the start and at the end
// (infra/eval-deployed.sh). A deploy between the two, one under way, or a side
// not read makes the run mixed, and a mixed run ends red: kiff/tafs' Upgrade
// gate takes it only once it's judged.
func TestTheEvalSaysWhatWasDeployedAndAMixedRunEndsRed(t *testing.T) {
	b, err := os.ReadFile(filepath.Join("..", "..", ".github", "workflows", "eval.yml"))
	if err != nil {
		t.Fatal(err)
	}
	steps := map[string]string{}
	var order []string
	for _, part := range strings.Split(string(b), "\n      - ")[1:] {
		name, _, _ := strings.Cut(part, "\n")
		name = strings.TrimPrefix(name, "name: ")
		steps[name] = part
		order = append(order, name)
	}
	at := func(name string) int {
		for i, n := range order {
			if n == name {
				return i
			}
		}
		t.Fatalf("no step %q", name)
		return -1
	}
	start, end, gate := "What's deployed, at the start", "What's deployed, at the end", "A run with a deploy in the middle counts only once judged"
	// The start is read before the first suite, the end after the sweep and
	// before the report goes up, whatever the suites did.
	if at(start) > at("Chargebacks, two seeded runs") {
		t.Errorf("%q comes after the first suite", start)
	}
	if at(end) < at("The sweep, the test account's leftover tafs") || at(end) > at("The full report, to the private bucket") {
		t.Errorf("%q isn't between the sweep and the report", end)
	}
	for _, want := range []string{"always()", "id: deployed", "infra/eval-deployed.sh compare deployed-start.txt deployed-end.txt > deployed.md", `echo "mixed=$mixed" >> "$GITHUB_OUTPUT"`} {
		if !strings.Contains(steps[end], want) {
			t.Errorf("%q doesn't hold %s", end, want)
		}
	}
	if !strings.Contains(steps["The full report, to the private bucket"], " deployed.md; do") {
		t.Error("the report doesn't carry deployed.md")
	}
	if !strings.Contains(steps[gate], "if: always() && steps.deployed.outputs.mixed == 'true'") || !strings.Contains(steps[gate], "exit 1") {
		t.Errorf("%q doesn't end a mixed run red", gate)
	}

	// The comparison, on the script itself.
	dir := t.TempDir()
	write := func(name, s string) string {
		p := filepath.Join(dir, name)
		if err := os.WriteFile(p, []byte(s), 0o644); err != nil {
			t.Fatal(err)
		}
		return p
	}
	same := "tafs-cloud 46b97dd192121ff5175af9c7e0c6b00f3072a619 2026-11-17T13:18:38Z 1\n" +
		"planque 80265693b9b05ab1f206c9d3164030c5d1dadc22 2026-11-17T11:35:01Z 2\n" +
		"agents 7577749b1c7098d785a41bf47c5632d06b1985e9 2026-11-17T11:48:12Z 3\n"
	a := write("a", same)
	for _, c := range []struct {
		name, end, want string
		mixed           bool
	}{
		{"nothing changed", same, "deployed: unchanged", false},
		{"planque deployed in between", strings.Replace(same, "80265693b9b05ab1f206c9d3164030c5d1dadc22 2026-11-17T11:35:01Z 2", "1111111111111111111111111111111111111111 2026-11-17T12:40:00Z 9", 1), "deployed: mixed: planque", true},
		{"agents deploying at the end", "agents deploying 9\n" + same, "deployed: mixed: agents", true},
		{"tafs cloud not read at the end", strings.SplitN(same, "\n", 2)[1], "deployed: mixed: tafs-cloud", true},
		{"tafs cloud's deploy not found", strings.Replace(same, "tafs-cloud 46b97dd192121ff5175af9c7e0c6b00f3072a619 2026-11-17T13:18:38Z 1", "tafs-cloud unknown", 1), "deployed: mixed: tafs-cloud", true},
	} {
		out, err := exec.Command("bash", "../../infra/eval-deployed.sh", "compare", a, write("end", c.end)).Output()
		mixed := err != nil
		if ee, ok := err.(*exec.ExitError); ok && ee.ExitCode() != 3 {
			t.Errorf("%s: exit %d, want 3", c.name, ee.ExitCode())
		}
		if mixed != c.mixed || !strings.Contains(string(out), c.want) {
			t.Errorf("%s: mixed %v, want %v; got\n%s", c.name, mixed, c.mixed, out)
		}
	}
	// A start that wasn't read proves nothing either.
	out, err := exec.Command("bash", "../../infra/eval-deployed.sh", "compare", filepath.Join(dir, "none"), a).Output()
	if err == nil || !strings.Contains(string(out), "deployed: mixed: tafs-cloud planque agents") {
		t.Errorf("no start: %v\n%s", err, out)
	}
}

// Every Eval starts only once agents' newest successful deploy is the commit
// it was dispatched on, with none under way (infra/eval-deployed.sh is, in the
// preflight): an Eval, 4 Dec, started four minutes before its own commit's
// deploy landed, and ran mixed. Refused, it says which deploy it waits for.
func TestTheEvalStartsOnlyOnceItsOwnCommitIsDeployed(t *testing.T) {
	b, err := os.ReadFile(filepath.Join("..", "..", ".github", "workflows", "eval.yml"))
	if err != nil {
		t.Fatal(err)
	}
	var pre string
	for _, part := range strings.Split(string(b), "\n      - ")[1:] {
		if strings.HasPrefix(part, "name: Can this run open the gate?\n") {
			pre = part
		}
	}
	if pre == "" {
		t.Fatal("no preflight step")
	}
	// It runs for every run, all suites and overrides too, and refuses through the output every suite tests.
	if strings.Contains(pre, "\n        if: ") {
		t.Error("the preflight runs only for some runs: the deploy check must hold for every run")
	}
	for _, want := range []string{"DISPATCHED: ${{ github.sha }}", `infra/eval-deployed.sh is agents "$DISPATCHED" deployed-now.txt`, `echo "refused=true" >> "$GITHUB_OUTPUT"`, `[ "$PARTIAL" = true ] || exit 0`} {
		if !strings.Contains(pre, want) {
			t.Errorf("the preflight doesn't hold %s", want)
		}
	}
	if strings.Index(pre, "infra/eval-deployed.sh is agents") > strings.Index(pre, `[ "$PARTIAL" = true ]`) {
		t.Error("the deploy check comes after the partial runs' early exit")
	}

	dir := t.TempDir()
	const sha, older = "c74a96605228aaaaaaaaaaaaaaaaaaaaaaaaaaaa", "edfb8aca1290bbbbbbbbbbbbbbbbbbbbbbbbbbbb"
	for _, c := range []struct {
		name, snap string
		ok         bool
		says       string
	}{
		{"its own commit", "tafs-cloud " + older + " 2026-12-04T10:19:40Z 1\nagents " + sha + " 2026-12-04T11:06:22Z 47321869715\n", true, "agents runs the dispatched c74a96605228 (deploy run 47321869715)"},
		{"an older commit", "agents " + older + " 2026-12-04T04:28:04Z 47266590832\n", false, "agents runs edfb8aca1290 (deploy run 47266590832), not the dispatched c74a96605228"},
		{"a deploy under way", "agents deploying 47321869715\nagents " + older + " 2026-12-04T04:28:04Z 47266590832\n", false, "agents's deploy run 47321869715 is under way"},
		{"its own, with a newer under way", "agents deploying 47400000000\nagents " + sha + " 2026-12-04T11:06:22Z 47321869715\n", false, "deploy run 47400000000 is under way"},
		{"not read", "agents unknown\n", false, "agents's deploys couldn't be read"},
		{"another service's line only", "planque " + sha + " 2026-12-04T03:41:15Z 9\n", false, "couldn't be read"},
	} {
		f := filepath.Join(dir, strings.ReplaceAll(c.name, " ", "-"))
		if err := os.WriteFile(f, []byte(c.snap), 0o600); err != nil {
			t.Fatal(err)
		}
		out, err := exec.Command("bash", "../../infra/eval-deployed.sh", "is", "agents", sha, f).Output()
		code := 0
		if e, ok := err.(*exec.ExitError); ok {
			code = e.ExitCode()
		} else if err != nil {
			t.Fatal(err)
		}
		if (code == 0) != c.ok || (!c.ok && code != 4) || !strings.Contains(string(out), c.says) {
			t.Errorf("%s: exit %d, %q; want ok %v, saying %q", c.name, code, out, c.ok, c.says)
		}
	}
	if err := exec.Command("bash", "../../infra/eval-deployed.sh", "is", "agents", sha, filepath.Join(dir, "none")).Run(); err == nil {
		t.Error("a snapshot that isn't there passed")
	}
}

// planque's live commit is read from its /healthz, not from its last green
// deploy job: on 9 Dec its deploy job ended red on the browser worker's step
// with the function already live (105 to 106 at 23:34 Paris, inside Eval C),
// the green job before it was read at both ends, and the run said unchanged.
// GitHub and planque are planted here (gh, curl and sleep on PATH), so no
// network is used.
func TestTheEvalReadsPlanquesLiveCommitNotItsLastGreenDeploy(t *testing.T) {
	const a, b, c = "424be65aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa", "4941670bbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbb", "cccccccccccccccccccccccccccccccccccccccc"
	bin := t.TempDir()
	tool := func(name, body string) {
		if err := os.WriteFile(filepath.Join(bin, name), []byte("#!/usr/bin/env bash\n"+body), 0o755); err != nil {
			t.Fatal(err)
		}
	}
	// gh answers each path from a file named after it, already as --jq leaves it.
	tool("gh", `f="$FAKE/$(printf '%s' "$2" | tr -c 'a-zA-Z0-9' _)"; [ -f "$f" ] && cat "$f"; exit 0`+"\n")
	tool("curl", `[ -f "$FAKE/healthz" ] && cat "$FAKE/healthz" || exit 22`+"\n")
	tool("sleep", "exit 0\n")
	key := func(path string) string {
		return strings.Map(func(r rune) rune {
			if r >= 'a' && r <= 'z' || r >= 'A' && r <= 'Z' || r >= '0' && r <= '9' {
				return r
			}
			return '_'
		}, path)
	}
	runs := "repos/kiff/planque/actions/workflows/ci.yml/runs?branch=main&per_page=15"
	type run struct{ id, sha, job string }
	snapshot := func(t *testing.T, healthz string, planque ...run) (string, string) {
		t.Helper()
		fake := t.TempDir()
		put := func(path, s string) {
			if err := os.WriteFile(filepath.Join(fake, key(path)), []byte(s), 0o644); err != nil {
				t.Fatal(err)
			}
		}
		var list strings.Builder
		for _, r := range planque {
			list.WriteString(r.id + " " + r.sha + "\n")
			put("repos/kiff/planque/actions/runs/"+r.id+"/jobs", r.job+"\n")
		}
		put(runs, list.String())
		if healthz != "" {
			put("healthz", healthz)
		}
		cmd := exec.Command("bash", "../../infra/eval-deployed.sh")
		cmd.Env = append(os.Environ(), "PATH="+bin+":"+os.Getenv("PATH"), "FAKE="+fake)
		var stderr strings.Builder
		cmd.Stderr = &stderr
		out, err := cmd.Output()
		if err != nil {
			t.Fatalf("snapshot: %v\n%s", err, stderr.String())
		}
		for _, line := range strings.Split(string(out), "\n") {
			if strings.HasPrefix(line, "planque ") {
				return line, stderr.String()
			}
		}
		t.Fatalf("no planque line in\n%s", out)
		return "", ""
	}
	green := run{"105", a, "completed success 2026-12-09T22:12:00Z"}
	red := run{"106", b, "completed failure 2026-12-09T22:34:18Z"}
	for _, tc := range []struct {
		name, healthz string
		runs          []run
		want, warns   string
	}{
		{"live at the red run's commit: the worker's step failed after the function went live", `{"ok":true,"commit":"` + b + `"}`, []run{red, green}, "planque " + b + " 2026-12-09T22:34:18Z 106", ""},
		{"live at the green one: the red run put the code before it back", `{"commit":"` + a + `"}`, []run{red, green}, "planque " + a + " 2026-12-09T22:12:00Z 105", ""},
		{"live at a commit none of its deploy runs took there", `{"commit":"` + c + `"}`, []run{red, green}, "planque " + c + " - live", ""},
		{"/healthz not read: the newest green job stands for it", "", []run{red, green}, "planque " + a + " 2026-12-09T22:12:00Z 105", "planque's live commit couldn't be read"},
		{"/healthz naming no commit: the same", `{"ok":true}`, []run{red, green}, "planque " + a + " 2026-12-09T22:12:00Z 105", "planque's live commit couldn't be read"},
		{"/healthz naming a short commit: the same, as a commit is read whole", `{"commit":"4941670"}`, []run{red, green}, "planque " + a + " 2026-12-09T22:12:00Z 105", "planque's live commit couldn't be read"},
		{"a deploy under way", `{"commit":"` + a + `"}`, []run{{"107", c, "in_progress null null"}, green}, "planque deploying 107", ""},
	} {
		t.Run(tc.name, func(t *testing.T) {
			got, stderr := snapshot(t, tc.healthz, tc.runs...)
			if got != tc.want {
				t.Errorf("got %q, want %q", got, tc.want)
			}
			if (tc.warns == "") != (stderr == "") || !strings.Contains(stderr, tc.warns) {
				t.Errorf("stderr %q, want %q", stderr, tc.warns)
			}
		})
	}

	// Eval C again: 105 live at the start; at the end 106 live, its job red.
	// The run is mixed, as it was, where the green job alone said unchanged.
	dir := t.TempDir()
	start, _ := snapshot(t, `{"commit":"`+a+`"}`, green)
	end, _ := snapshot(t, `{"commit":"`+b+`"}`, red, green)
	rest := "tafs-cloud de621d7c6ca15456fb99f2d0ac5ea47e912e7f48 2026-12-09T22:00:00Z 1\nagents 4af6a5c5bf7a441605d46f58cc22b0605a0471c5 2026-12-09T22:10:00Z 3\n"
	for name, s := range map[string]string{"start": start, "end": end} {
		if err := os.WriteFile(filepath.Join(dir, name), []byte(rest+s+"\n"), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	out, err := exec.Command("bash", "../../infra/eval-deployed.sh", "compare", filepath.Join(dir, "start"), filepath.Join(dir, "end")).Output()
	if e, ok := err.(*exec.ExitError); !ok || e.ExitCode() != 3 || !strings.Contains(string(out), "deployed: mixed: planque\n") ||
		!strings.Contains(string(out), "| planque | 424be65aaaaa 2026-12-09T22:12:00Z 105 | 4941670bbbbb 2026-12-09T22:34:18Z 106 |") {
		t.Errorf("Eval C's planque: %v\n%s", err, out)
	}
}
