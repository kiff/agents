package infra

import (
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"testing"
)

// Whoever adds a setting says, once, whether both servers have it alike; one that's gone leaves the file too.
func TestEverySettingSaysWhetherBothServersHaveIt(t *testing.T) {
	b, err := os.ReadFile("settings.tsv")
	if err != nil {
		t.Fatal(err)
	}
	kinds := map[string]string{}
	for _, line := range strings.Split(strings.TrimSpace(string(b)), "\n") {
		if strings.HasPrefix(line, "#") {
			continue
		}
		f := append(strings.Split(line, "\t"), "")
		if kinds[f[0]] != "" || f[1] != "same" && (f[1] != "each" && f[1] != "own" || f[2] == "") {
			t.Errorf("%q: once, as same, or as each or own with why", line)
		}
		kinds[f[0]] = f[1]
	}
	reads := append(read(t, "../cmd/lambda"), read(t, "../cmd/kiffalerts")...)
	for n := range kinds {
		if !slices.Contains(reads, n) {
			t.Errorf("settings.tsv has %s, which neither function reads", n)
		}
	}
	for _, n := range reads {
		if kinds[n] == "" {
			t.Errorf("settings.tsv doesn't say whether both servers have %s", n)
		}
	}
}

// Each stack's reading says what isn't alike beside the other's last one, each function beside its own, by name, and
// shows and keeps no value. The script itself is run, with a stub aws.
func TestAReadingSaysWhichSettingsArentAlike(t *testing.T) {
	if _, err := exec.LookPath("python3"); err != nil {
		t.Skip("python3 is unavailable")
	}
	bin, kept := t.TempDir(), filepath.Join(t.TempDir(), "kept")
	if err := os.WriteFile(filepath.Join(bin, "aws"), []byte(`#!/usr/bin/env bash
case "$*" in
  "--region eu-west-1 lambda get-function-configuration --function-name $FN "*) printf '%s' "$RUNS" ;;
  "--region eu-west-1 lambda get-function-configuration --function-name $FN-kiffalerts "*) printf '%s' "$ALERTS" ;;
  *) echo "not a reading of this stack: $*" >&2; exit 1 ;;
esac
`), 0o755); err != nil {
		t.Fatal(err)
	}
	run := func(stack, fn, runs, alerts string) string {
		t.Helper()
		cmd := exec.Command("bash", "settings.sh")
		cmd.Env = append(os.Environ(), "PATH="+bin+":"+os.Getenv("PATH"), "AGENTS_REGION=", "AGENTS_SETTINGS_DIR="+kept,
			"AGENTS_STACK="+stack, "FN="+fn, "RUNS="+runs, "ALERTS="+alerts)
		out, err := cmd.CombinedOutput()
		if err != nil {
			t.Fatalf("%v: %s", err, out)
		}
		return string(out)
	}
	const runs, alerts = `{"AGENTS_TOTALS":"record","AGENTS_RESULTS":"on","AGENTS_TABLE":"one-table","AGENTS_BEDROCK_DAILY_USD":"77"}`, `{"AGENTS_KIFF_HOLD":"on","AGENTS_TABLE":"one-table"}`
	if out := run("production", "agents", runs, alerts); strings.Count(out, "when the other server is read") != 2 {
		t.Errorf("the first: %s", out)
	}
	out := run("test", "agents-test", `{"AGENTS_RESULTS":"off","AGENTS_TABLE":"two-table","AGENTS_NEW":"x"}`, `{"AGENTS_TABLE":"two-table"}`)
	for _, want := range []string{"AGENTS_TOTALS: missing here, beside production", "AGENTS_RESULTS: another value, beside production",
		"AGENTS_NEW is set here", "AGENTS_KIFF_HOLD: missing here, beside production"} {
		if !strings.Contains(out, want) {
			t.Errorf("not said: %s\n%s", want, out)
		}
	}
	if strings.Contains(out, "AGENTS_TABLE") || strings.Contains(out, "AGENTS_BEDROCK_DAILY_USD") || strings.Contains(out, "two-table") {
		t.Errorf("what each has of its own is said: %s", out)
	}
	if out = run("test", "agents-test", runs, alerts); strings.Count(out, "alike beside production") != 2 {
		t.Errorf("alike: %s", out)
	}
	if out = run("production", "agents", "", alerts); !strings.Contains(out, "they couldn't be compared") || !strings.Contains(out, "alike beside test") {
		t.Errorf("settings that couldn't be read stopped the run, or went unsaid: %s", out)
	}
	files, err := filepath.Glob(filepath.Join(kept, "*", "*"))
	if err != nil || len(files) != 4 {
		t.Fatal(files, err)
	}
	for _, f := range files {
		b, _ := os.ReadFile(f)
		if i, err := os.Stat(f); err != nil || i.Mode().Perm() != 0o600 || strings.Contains(string(b), "-table") || strings.Contains(string(b), "77") {
			t.Errorf("%s: %v %s", f, i.Mode(), b)
		}
	}
}

// A run of aws.sh reads them once both functions have what it wrote.
func TestTheRunReadsTheSettingsItWrote(t *testing.T) {
	b, err := os.ReadFile("aws.sh")
	if err != nil {
		t.Fatal(err)
	}
	reads := strings.Index(string(b), "\nbash \"$(dirname \"$0\")/settings.sh\"\n")
	if wrote := strings.LastIndex(string(b), "\nfunction_up \""); wrote < 0 || reads < wrote {
		t.Fatal("aws.sh doesn't read the settings after both functions are written")
	}
}
