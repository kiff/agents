package main

import (
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"strings"

	"github.com/kiff/agents/chat"
)

// The lines tafs cloud puts in Coach's start that the e2e carries too. The
// e2e drives Setup without tafs cloud (coachskills.go), so a fact tafs cloud
// tells Coach at the start never reaches it on its own; where tafs cloud also
// checks what that fact asks for, no Coach can pass (Eval 50071374481: the
// Card's lines required at approval, never asked for at the start).
//
// A bridge, used only by the e2e: it goes when the e2e starts Setup through
// tafs cloud.

// startLinesFile is what kiff/tafs' export writes beside setup.json
// (infra/eval-definitions.sh): each start line by name, as tafs cloud has it.
const startLinesFile = "start-lines.json"

// cardLinesOn says the run's account has the Card's lines on at tafs cloud
// (TAFS_CARD_LINES names it): set by whoever turns the switch on for the
// run, since the e2e can't read tafs cloud's settings.
func cardLinesOn() bool { return os.Getenv("E2E_CARD_LINES") == "on" }

// readStartLines is the start lines this run's Setup carries: tafs cloud's
// card-lines line when the account has the lines on, read from the export
// beside -setup. With the lines on and no line exported, the run refuses to
// start: a Coach never told would fail tafs cloud's check whatever it said.
func readStartLines(setupDef string) ([]string, error) {
	if !cardLinesOn() {
		return nil, nil
	}
	b, err := os.ReadFile(filepath.Join(filepath.Dir(setupDef), startLinesFile))
	if err != nil {
		return nil, errors.New("E2E_CARD_LINES=on: kiff/tafs' export has no " + startLinesFile + " beside -setup, so Coach can't be told the Card's lines are on")
	}
	var lines struct {
		CardLines string `json:"card_lines"`
	}
	if json.Unmarshal(b, &lines) != nil || strings.TrimSpace(lines.CardLines) == "" {
		return nil, errors.New("E2E_CARD_LINES=on: " + startLinesFile + " carries no card_lines line")
	}
	return []string{lines.CardLines}, nil
}

// startOpenings are the lines tafs cloud opens a Coach message with and keeps
// first (connections.ts OPENINGS).
var startOpenings = []string{"[improve taf ", "[tafs coach lines]", "[did this happen "}

// withStartLines is a Setup chat's first message as tafs cloud sends it when
// it has start lines (connections.ts joined): the lines, then "The owner
// says: " and the owner's words; after an opening line, when the message has
// one. A message after the first, or with no start lines, is as written.
func withStartLines(ch *chat.Chat, lines []string, text string) string {
	if len(lines) == 0 || ch.Session != "" || ch.Agent != "setup" {
		return text
	}
	block := strings.Join(lines, "\n")
	for _, o := range startOpenings {
		if nl := strings.Index(text, "\n"); strings.HasPrefix(text, o) && nl > 0 {
			return text[:nl] + "\n" + block + text[nl:]
		}
	}
	return block + "\nThe owner says: " + text
}
