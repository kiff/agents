package main

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/kiff/agents/chat"
)

// With the Card's lines on, Setup's first message carries tafs cloud's line
// for them, as tafs cloud sends it (the line, then "The owner says: "); later
// messages, another agent's chat and a run with the lines off are as written
// (Eval 50071374481: the line never reached Coach, and tafs cloud required
// the lines).
func TestSetupsFirstMessageCarriesTheCardLinesLine(t *testing.T) {
	dir := t.TempDir()
	setup := filepath.Join(dir, "setup.json")
	line := "The Card's lines are on for this account (from tafs cloud, cards)."
	if err := os.WriteFile(filepath.Join(dir, startLinesFile), []byte(`{"card_lines":"`+line+`"}`), 0o600); err != nil {
		t.Fatal(err)
	}

	t.Setenv("E2E_CARD_LINES", "")
	if lines, err := readStartLines(setup); err != nil || lines != nil {
		t.Fatalf("lines off: %q %v, want none", lines, err)
	}

	t.Setenv("E2E_CARD_LINES", "on")
	lines, err := readStartLines(setup)
	if err != nil || len(lines) != 1 || lines[0] != line {
		t.Fatalf("lines on: %q %v", lines, err)
	}
	first := &chat.Chat{Agent: "setup"}
	if got, want := withStartLines(first, lines, "Refund my customers"), line+"\nThe owner says: Refund my customers"; got != want {
		t.Errorf("first message:\n%s\nwant:\n%s", got, want)
	}
	if got := withStartLines(first, lines, "[improve taf refunds]\nmake it weekly"); got != "[improve taf refunds]\n"+line+"\nmake it weekly" {
		t.Errorf("after an opening line: %q", got)
	}
	if got := withStartLines(&chat.Chat{Agent: "setup", Session: "s1"}, lines, "yes"); got != "yes" {
		t.Errorf("a later message: %q", got)
	}
	if got := withStartLines(&chat.Chat{Agent: "refunds"}, lines, "hello"); got != "hello" {
		t.Errorf("a taf's chat: %q", got)
	}

	// On, with no line exported: the run refuses, since no Coach could pass.
	if _, err := readStartLines(filepath.Join(t.TempDir(), "setup.json")); err == nil || !strings.Contains(err.Error(), startLinesFile) {
		t.Errorf("no export: %v, want a refusal naming %s", err, startLinesFile)
	}
}
