package agent

import (
	"encoding/json"
	"strings"
	"testing"

	"github.com/kiff/agents/tool/show"
)

// Invariant: a run that reads a sign-in or an approval that didn't go through hears why, though the person's line doesn't carry it
// Category: words
// Attack: the why leaves the person's line and the run loses it too, so Coach asks for the same yes again blind
// Refused: the answered line the model reads carries the why beside the person's words, marked as data (Unforged)
func TestTheRunHearsWhyAYesDidntGoThrough(t *testing.T) {
	answer := json.RawMessage(`"failed: Not connected: only the device that approved this connection may finish its sign-in"`)
	got, err := show.Answer(show.Component{Type: "sign_in", ID: "sheets", Grant: "grt_1", Service: "mcp.example"}, answer)
	if err != nil {
		t.Fatal(err)
	}
	line := AnsweredLine(AnsweredBody{ID: "sheets", Type: "sign_in", Answer: got.Answer, Words: got.Words})
	if !strings.Contains(line, "Sign in · it didn't go through: Not connected: only the device that approved") {
		t.Fatalf("the run read %q", line)
	}
	if line := AnsweredLine(AnsweredBody{ID: "sheets", Type: "sign_in", Answer: json.RawMessage(`"signed in"`), Words: "Signed in"}); strings.Contains(line, "Signed in:") {
		t.Fatalf("a sign-in that went through read %q", line)
	}
}
