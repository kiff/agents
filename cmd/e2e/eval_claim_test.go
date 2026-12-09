package main

import (
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
)

// fakeGH is a gh on PATH that answers `gh api <path> --jq <expr>` from files
// in dir: run_<id>.json for a run, runs.json for the workflow's runs, and
// jobs_<id>.json for a run's jobs. A file that isn't there is a failed read.
const fakeGH = `#!/usr/bin/env bash
path=$2; shift 2; expr=.
[ "${1:-}" = --jq ] && expr=$2
case "$path" in
  */actions/runs/*/jobs) f=jobs_$(basename "$(dirname "$path")").json ;;
  */actions/workflows/eval.yml/runs*) f=runs.json ;;
  */actions/runs/*) f=run_$(basename "$path").json ;;
  *) exit 1 ;;
esac
[ -f "$FAKE_GH/$f" ] || exit 1
jq -r "$expr" "$FAKE_GH/$f"
`

// One dispatch a plan: a second run of the same plan (its title, at the same
// commit) refuses to start while the first is queued or running, or once it
// started spending in the last 24 hours (infra/eval-claim.sh, read by
// eval.yml's preflight before anything is spent). One that refused to start
// spent nothing, so it doesn't hold the plan; nor does a run made after this
// one, or a day-old run that never completed. again lets a deliberate re-run
// through, and a read that fails refuses.
func TestASecondDispatchOfOnePlanRefusesToStart(t *testing.T) {
	const (
		title = "Eval, cases desk"
		this  = 500
		made  = "2026-12-09T20:00:00Z"
		now   = "2026-12-09T20:01:00Z"
	)
	type run struct {
		id            int
		title, status string
		created       string
		gate          string // the earlier run's "Can this run open the gate?" conclusion; "" for no jobs file
	}
	jobs := func(gate string) string {
		return fmt.Sprintf(`{"jobs":[{"name":"eval","steps":[{"name":"The suites to run","conclusion":"success"},{"name":"Can this run open the gate?","conclusion":%q}]}]}`, gate)
	}
	for _, c := range []struct {
		name   string
		runs   []run
		again  string
		noSelf bool
		noList bool
		exit   int
		want   string
	}{
		{name: "no earlier run", exit: 0, want: "is this run's alone"},
		{name: "the same plan queued before it", runs: []run{{400, title, "queued", "2026-12-09T19:59:00Z", ""}}, exit: 5, want: "run 400 of the same plan (\"Eval, cases desk\" at 870b491ae85c) is queued"},
		{name: "the same plan running", runs: []run{{400, title, "in_progress", "2026-12-09T19:00:00Z", ""}}, exit: 5, want: "run 400 of the same plan (\"Eval, cases desk\" at 870b491ae85c) is in_progress"},
		{name: "the same plan spent an hour ago", runs: []run{{400, title, "completed", "2026-12-09T19:00:00Z", "success"}}, exit: 5, want: "run 400 of the same plan (\"Eval, cases desk\" at 870b491ae85c) started spending"},
		{name: "the same plan refused to start", runs: []run{{400, title, "completed", "2026-12-09T19:00:00Z", "failure"}}, exit: 0, want: "is this run's alone"},
		{name: "the same plan stopped before its gate", runs: []run{{400, title, "completed", "2026-12-09T19:00:00Z", "skipped"}}, exit: 0, want: "is this run's alone"},
		{name: "the same plan spent over a day ago", runs: []run{{400, title, "completed", "2026-12-08T19:00:00Z", "success"}}, exit: 0, want: "is this run's alone"},
		{name: "a day-old run left queued", runs: []run{{400, title, "queued", "2026-12-08T19:00:00Z", ""}}, exit: 0, want: "is this run's alone"},
		{name: "another plan running", runs: []run{{400, "Eval, cases desk billing", "in_progress", "2026-12-09T19:59:00Z", ""}}, exit: 0, want: "is this run's alone"},
		{name: "another repeat of the plan spent", runs: []run{{400, title + ", repeat 2", "completed", "2026-12-09T19:00:00Z", "success"}}, exit: 0, want: "is this run's alone"},
		{name: "the same plan dispatched after it", runs: []run{{600, title, "queued", "2026-12-09T20:00:30Z", ""}}, exit: 0, want: "is this run's alone"},
		{name: "the same plan dispatched in the same second, before it", runs: []run{{499, title, "queued", made, ""}}, exit: 5, want: "run 499 of the same plan"},
		{name: "the same plan dispatched in the same second, after it", runs: []run{{501, title, "queued", made, ""}}, exit: 0, want: "is this run's alone"},
		{name: "again, on purpose", runs: []run{{400, title, "completed", "2026-12-09T19:00:00Z", "success"}}, again: "true", exit: 0, want: "on purpose (again)"},
		{name: "an earlier run's jobs can't be read", runs: []run{{400, title, "completed", "2026-12-09T19:00:00Z", ""}}, exit: 5, want: "couldn't read run 400"},
		{name: "this run can't be read", noSelf: true, exit: 5, want: "couldn't read this run (500)"},
		{name: "the earlier runs can't be read", noList: true, exit: 5, want: "couldn't read the earlier runs of \"Eval, cases desk\""},
	} {
		t.Run(c.name, func(t *testing.T) {
			dir := t.TempDir()
			bin := filepath.Join(dir, "bin")
			data := filepath.Join(dir, "data")
			for _, d := range []string{bin, data} {
				if err := os.Mkdir(d, 0o755); err != nil {
					t.Fatal(err)
				}
			}
			write := func(p, s string, mode os.FileMode) {
				if err := os.WriteFile(p, []byte(s), mode); err != nil {
					t.Fatal(err)
				}
			}
			write(filepath.Join(bin, "gh"), fakeGH, 0o755)
			if !c.noSelf {
				write(filepath.Join(data, fmt.Sprintf("run_%d.json", this)), fmt.Sprintf(`{"id":%d,"display_title":%q,"created_at":%q,"status":"in_progress"}`, this, title, made), 0o644)
			}
			list := []string{fmt.Sprintf(`{"id":%d,"display_title":%q,"created_at":%q,"status":"in_progress","conclusion":null}`, this, title, made)}
			for _, r := range c.runs {
				list = append(list, fmt.Sprintf(`{"id":%d,"display_title":%q,"created_at":%q,"status":%q}`, r.id, r.title, r.created, r.status))
				if r.gate != "" {
					write(filepath.Join(data, fmt.Sprintf("jobs_%d.json", r.id)), jobs(r.gate), 0o644)
				}
			}
			if !c.noList {
				write(filepath.Join(data, "runs.json"), `{"workflow_runs":[`+strings.Join(list, ",")+`]}`, 0o644)
			}
			again := c.again
			if again == "" {
				again = "false"
			}
			cmd := exec.Command("bash", "../../infra/eval-claim.sh", fmt.Sprint(this), "870b491ae85c96bd3fd0ed00cbc3b10445443c82", again)
			cmd.Env = append(os.Environ(), "PATH="+bin+":"+os.Getenv("PATH"), "FAKE_GH="+data,
				"GITHUB_REPOSITORY=kiff/agents", "EVAL_CLAIM_NOW="+now, "EVAL_CLAIM_BACKOFF=0")
			out, err := cmd.Output()
			code := 0
			if ee, ok := err.(*exec.ExitError); ok {
				code = ee.ExitCode()
			} else if err != nil {
				t.Fatal(err)
			}
			if code != c.exit || !strings.Contains(string(out), c.want) {
				t.Errorf("exit %d, want %d; want %q in\n%s", code, c.exit, c.want, out)
			}
		})
	}
}

// The preflight asks the claim first, before the deploy check and anything
// that spends, refuses with its words, and passes the again input to it.
func TestThePreflightAsksTheClaimFirst(t *testing.T) {
	b, err := os.ReadFile(filepath.Join("..", "..", ".github", "workflows", "eval.yml"))
	if err != nil {
		t.Fatal(err)
	}
	s := string(b)
	var pre string
	for _, part := range strings.Split(s, "\n      - ")[1:] {
		if strings.HasPrefix(part, "name: Can this run open the gate?\n") {
			pre = part
		}
	}
	if pre == "" {
		t.Fatal("no preflight")
	}
	claim := strings.Index(pre, `if ! claim=$(infra/eval-claim.sh "$GITHUB_RUN_ID" "$DISPATCHED" "$AGAIN"); then`)
	deployed := strings.Index(pre, "infra/eval-deployed.sh > deployed-now.txt")
	if claim < 0 || deployed < 0 || claim > deployed {
		t.Errorf("the preflight doesn't ask the claim before anything else:\n%s", pre)
	}
	if !strings.Contains(pre, "          AGAIN: ${{ inputs.again }}\n") {
		t.Error("the preflight doesn't pass the again input")
	}
	if i := strings.Index(pre[claim:], "exit 1"); i < 0 || !strings.Contains(pre[claim:claim+i], `echo "refused=true" >> "$GITHUB_OUTPUT"`) {
		t.Error("a refused claim doesn't stop the run")
	}
	if !strings.Contains(s, "      again:\n") || !strings.Contains(s, "        type: boolean\n        default: false\n") {
		t.Error("no again input, false by default")
	}
}
