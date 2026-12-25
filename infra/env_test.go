package infra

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

// Every Bedrock setting the function reads (cmd/lambda/source.go) is kept by
// aws.sh across a rerun of Infra, as given or as the function has it. One it
// didn't keep was dropped by the next run: the store reviewers' slice and each
// account's share went back to their defaults, which are other limits.
func TestARerunKeepsEveryBedrockSetting(t *testing.T) {
	src, err := os.ReadFile("../cmd/lambda/source.go")
	if err != nil {
		t.Fatal(err)
	}
	var read []string
	for _, m := range regexp.MustCompile(`"(AGENTS_(?:MODEL|BEDROCK)_[A-Z_]+)"`).FindAllStringSubmatch(string(src), -1) {
		if !slices.Contains(read, m[1]) {
			read = append(read, m[1])
		}
	}
	if len(read) < 5 {
		t.Fatalf("read %d settings from source.go, want the source, fallback, cap, share and reserved ones: %v", len(read), read)
	}

	script, err := os.ReadFile("aws.sh")
	if err != nil {
		t.Fatal(err)
	}
	loop := regexp.MustCompile(`(?s)\nfor k in (AGENTS_MODEL_SOURCE.*?); do`).FindStringSubmatch(string(script))
	if loop == nil {
		t.Fatal("aws.sh's loop that keeps the Bedrock settings isn't there")
	}
	kept := strings.Fields(strings.ReplaceAll(loop[1], "\\", " "))
	for _, k := range read {
		if !slices.Contains(kept, k) {
			t.Errorf("%s is read by the function but not kept by aws.sh: a rerun of Infra would drop it", k)
		}
	}
}

// Every setting either function reads is written or kept by aws.sh: Infra sets
// each function's whole environment at once, so one it leaves out is dropped by
// the next run. A switch turned on by hand (the hold on held calls, the result
// tool) went off without a word.
func TestARerunKeepsEverySettingTheFunctionsRead(t *testing.T) {
	script, err := os.ReadFile("aws.sh")
	if err != nil {
		t.Fatal(err)
	}
	sh := string(script)

	fn := regexp.MustCompile(`(?s)\nENV_FN=\$\(cat <<EOF\n(.*?)\nEOF\n`).FindStringSubmatch(sh)
	if fn == nil {
		t.Fatal("aws.sh's ENV_FN isn't there")
	}
	loop := regexp.MustCompile(`(?s)\nfor k in (AGENTS_MODEL_SOURCE.*?); do`).FindStringSubmatch(sh)
	if loop == nil {
		t.Fatal("aws.sh's loop that keeps settings as the function has them isn't there")
	}
	written := names(fn[1])
	kept := strings.Fields(strings.ReplaceAll(loop[1], "\\", " "))
	// Left to cmd/lambda's defaults on purpose, and said so in aws.sh.
	defaults := []string{"AGENTS_GATEWAYS", "AGENTS_KIFF_API"}
	if !strings.Contains(sh, "# No AGENTS_GATEWAYS or AGENTS_KIFF_API:") {
		t.Error("aws.sh no longer says it leaves AGENTS_GATEWAYS and AGENTS_KIFF_API to their defaults")
	}
	for _, k := range read(t, "../cmd/lambda") {
		if !slices.Contains(written, k) && !slices.Contains(kept, k) && !slices.Contains(defaults, k) {
			t.Errorf("%s is read by the agents function but neither written nor kept by aws.sh: a rerun of Infra would drop it", k)
		}
	}

	alerts := regexp.MustCompile(`\nENV_ALERTS='(.*)'\n`).FindStringSubmatch(sh)
	if alerts == nil {
		t.Fatal("aws.sh's ENV_ALERTS isn't there")
	}
	for _, k := range read(t, "../cmd/kiffalerts") {
		if !slices.Contains(names(alerts[1]), k) {
			t.Errorf("%s is read by the alerts function but not written by aws.sh: a rerun of Infra would drop it", k)
		}
	}
	// The hold is one switch, set on both functions and read back on each.
	if !slices.Contains(kept, "AGENTS_KIFF_HOLD") || !strings.Contains(alerts[1], "$ALERTS_KEPT") ||
		!strings.Contains(sh, `ALERTS_KEPT=',"AGENTS_KIFF_HOLD":"'"$ALERTS_HOLD"'"'`) {
		t.Error("a rerun of Infra must keep AGENTS_KIFF_HOLD on both functions as each has it")
	}
}

// The settings a function's own code names: each "AGENTS_…", "KIFF_…", "SCHEDULE_…" or
// "PLANQUE_…" in its non-test Go files.
func read(t *testing.T, dir string) []string {
	t.Helper()
	files, err := filepath.Glob(filepath.Join(dir, "*.go"))
	if err != nil || len(files) == 0 {
		t.Fatalf("no Go files in %s: %v", dir, err)
	}
	var out []string
	for _, f := range files {
		if strings.HasSuffix(f, "_test.go") {
			continue
		}
		src, err := os.ReadFile(f)
		if err != nil {
			t.Fatal(err)
		}
		for _, m := range regexp.MustCompile(`"((?:AGENTS|KIFF|PLANQUE|SCHEDULE)_[A-Z0-9_]+)"`).FindAllStringSubmatch(string(src), -1) {
			if !slices.Contains(out, m[1]) {
				out = append(out, m[1])
			}
		}
	}
	if len(out) < 2 {
		t.Fatalf("read %d settings from %s: %v", len(out), dir, out)
	}
	return out
}

// The keys an environment's JSON names.
func names(env string) []string {
	var out []string
	for _, m := range regexp.MustCompile(`"([A-Z][A-Z0-9_]+)":`).FindAllStringSubmatch(env, -1) {
		out = append(out, m[1])
	}
	return out
}

// The hold switch kept by a rerun, run rather than read: aws.sh's own aws(), kept(), keep loop
// and alerts environment, with a stub aws on AWS_BIN that answers each function's settings.
// A function with no file is one that doesn't exist yet; one with a .fail file fails its read.
func TestARerunKeepsTheHoldOnBothFunctionsAsEachHasIt(t *testing.T) {
	script, err := os.ReadFile("aws.sh")
	if err != nil {
		t.Fatal(err)
	}
	sh := string(script)
	var parts []string
	for _, re := range []string{
		`\naws\(\) \{[^\n]*\}\n`,
		`(?s)\nkept\(\) \{.*?\n\}\n`,
		`(?s)\nBEDROCK_ENV=""\n.*?\ndone\n`,
		`(?s)\n# The hold switch is set on both functions.*?\nENV_ALERTS='[^\n]*'\n`,
	} {
		m := regexp.MustCompile(re).FindString(sh)
		if m == "" {
			t.Fatalf("aws.sh has no part matching %s", re)
		}
		parts = append(parts, m)
	}
	stub := filepath.Join(t.TempDir(), "aws")
	if err := os.WriteFile(stub, []byte(`#!/usr/bin/env bash
# aws --region R --output text lambda get-function-configuration --function-name F --query Environment.Variables.K
fn=; key=
while [ $# -gt 0 ]; do
  case $1 in --function-name) fn=$2; shift ;; --query) key=${2#Environment.Variables.}; shift ;; esac
  shift
done
[ -e "$STUB/$fn.fail" ] && { echo "An error occurred (ThrottlingException) when calling the GetFunctionConfiguration operation: Rate exceeded" >&2; exit 255; }
[ -e "$STUB/$fn" ] || { echo "An error occurred (ResourceNotFoundException) when calling the GetFunctionConfiguration operation: Function not found" >&2; exit 254; }
v=$(grep "^$key=" "$STUB/$fn" | cut -d= -f2-)
[ -n "$v" ] && echo "$v" || echo None
`), 0o755); err != nil {
		t.Fatal(err)
	}
	run := func(t *testing.T, given *string, agents, alerts string) (map[string]string, map[string]string, error) {
		t.Helper()
		dir := t.TempDir()
		for fn, v := range map[string]string{"agents": agents, "agents-kiffalerts": alerts} {
			switch v {
			case "absent": // no such function yet
			case "fail":
				os.WriteFile(filepath.Join(dir, fn), nil, 0o644)
				os.WriteFile(filepath.Join(dir, fn+".fail"), nil, 0o644)
			case "none":
				os.WriteFile(filepath.Join(dir, fn), nil, 0o644)
			default:
				os.WriteFile(filepath.Join(dir, fn), []byte("AGENTS_KIFF_HOLD="+v+"\n"), 0o644)
			}
		}
		body := "set -euo pipefail\nREGION=eu-west-1 FN=agents ALERTS_FN=agents-kiffalerts TABLE=t ACCOUNTS_PREFIX=a SECRETS_PREFIX=s KEYS_KEY=k\n" +
			strings.Join(parts, "") + "\nprintf '%s\\n%s\\n' \"{\\\"Variables\\\":{\\\"AGENTS_TABLE\\\":\\\"t\\\"$BEDROCK_ENV}}\" \"$ENV_ALERTS\"\n"
		cmd := exec.Command("bash", "-c", body)
		cmd.Env = []string{"PATH=" + os.Getenv("PATH"), "AWS_BIN=" + stub, "STUB=" + dir}
		if given != nil {
			cmd.Env = append(cmd.Env, "AGENTS_KIFF_HOLD="+*given)
		}
		out, err := cmd.Output()
		if err != nil {
			return nil, nil, err
		}
		lines := strings.Split(strings.TrimSpace(string(out)), "\n")
		if len(lines) != 2 {
			t.Fatalf("want two environments, got %q", out)
		}
		var envs [2]struct{ Variables map[string]string }
		for i, l := range lines {
			if err := json.Unmarshal([]byte(l), &envs[i]); err != nil {
				t.Fatalf("environment %d isn't JSON: %v: %s", i, err, l)
			}
		}
		return envs[0].Variables, envs[1].Variables, nil
	}
	on, empty, spaced := "on", "", "o n"
	for _, c := range []struct {
		name                   string
		given                  *string
		agents, alerts         string
		wantAgents, wantAlerts string // "" is absent
		fails                  bool
	}{
		{name: "given on: on for both", given: &on, agents: "none", alerts: "none", wantAgents: "on", wantAlerts: "on"},
		{name: "both have it on: kept on both", agents: "on", alerts: "on", wantAgents: "on", wantAlerts: "on"},
		{name: "only the agents function has it: the alerts function stays without", agents: "on", alerts: "none", wantAgents: "on"},
		{name: "only the alerts function has it: the agents function stays without", agents: "none", alerts: "on", wantAlerts: "on"},
		{name: "neither has it: absent, never None", agents: "none", alerts: "none"},
		{name: "given empty: removed from both", given: &empty, agents: "on", alerts: "on"},
		{name: "a first run, no functions yet: absent", agents: "absent", alerts: "absent"},
		{name: "given with a space: stops", given: &spaced, agents: "on", alerts: "on", fails: true},
		{name: "kept with a space on the alerts function: stops", agents: "on", alerts: "o n", fails: true},
		{name: "the agents function's read fails: stops", agents: "fail", alerts: "on", fails: true},
		{name: "the alerts function's read fails: stops", agents: "on", alerts: "fail", fails: true},
	} {
		t.Run(c.name, func(t *testing.T) {
			agents, alerts, err := run(t, c.given, c.agents, c.alerts)
			if c.fails {
				if err == nil {
					t.Fatalf("the run went on: agents %v, alerts %v", agents, alerts)
				}
				return
			}
			if err != nil {
				t.Fatalf("the run stopped: %v", err)
			}
			if got := agents["AGENTS_KIFF_HOLD"]; got != c.wantAgents {
				t.Errorf("agents function: AGENTS_KIFF_HOLD %q, want %q", got, c.wantAgents)
			}
			if got := alerts["AGENTS_KIFF_HOLD"]; got != c.wantAlerts {
				t.Errorf("alerts function: AGENTS_KIFF_HOLD %q, want %q", got, c.wantAlerts)
			}
		})
	}
}
