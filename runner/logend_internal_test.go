package runner

import (
	"bytes"
	"encoding/json"
	"log/slog"
	"strings"
	"testing"

	"github.com/kiff/agents/run"
)

// A final run's end is one log line of codes: what started it, how it ended
// and why. No id, and none of its input, output or error words; nothing for a
// run still going.
func TestLogEndCodesOnly(t *testing.T) {
	var buf bytes.Buffer
	rn := &Runner{Log: slog.New(slog.NewJSONHandler(&buf, nil))}
	words := "the owner's private words"
	rn.logEnd(run.Run{Tenant: "t1", Agent: "a1", Trigger: run.BySchedule, Status: run.Error, Error: run.AIUnavailable, Input: words, Output: words}, 0, false)
	rn.logEnd(run.Run{Tenant: "t1", Agent: "a1", Trigger: run.ByOwner, Status: run.Completed, Stop: "answered", Refusal: "cyber", Input: words}, 2, false)
	rn.logEnd(run.Run{Tenant: "t1", Agent: "a1", Trigger: run.ByOwner, Status: run.Paused, Input: words}, 0, false)
	rn.logEnd(run.Run{Tenant: "t1", Agent: "a1", Trigger: run.ByOwner, Status: run.Error, Error: words}, 0, false)

	lines := strings.Split(strings.TrimSpace(buf.String()), "\n")
	if len(lines) != 3 {
		t.Fatalf("got %d lines, want 3 (a paused run isn't an end):\n%s", len(lines), buf.String())
	}
	for _, private := range []string{"private", "AI provider", `"t1"`, `"a1"`} {
		if strings.Contains(buf.String(), private) {
			t.Fatalf("the log names %q:\n%s", private, buf.String())
		}
	}
	want := []map[string]any{
		{"msg": "run ended", "trigger": "schedule", "status": "ERROR", "stop": "", "code": "ai_unavailable", "refused": false, "worked_out": 0.0},
		{"msg": "run ended", "trigger": "owner", "status": "COMPLETED", "stop": "answered", "code": "", "refused": true, "worked_out": 2.0},
		{"msg": "run ended", "trigger": "owner", "status": "ERROR", "stop": "", "code": "", "refused": false},
	}
	for i, l := range lines {
		var got map[string]any
		if err := json.Unmarshal([]byte(l), &got); err != nil {
			t.Fatal(err)
		}
		for k, v := range want[i] {
			if got[k] != v {
				t.Errorf("line %d: %s = %v, want %v", i, k, got[k], v)
			}
		}
	}
}

// With no logger, nothing happens.
func TestLogEndNoLogger(t *testing.T) {
	(&Runner{}).logEnd(run.Run{Status: run.Completed}, 0, false)
}
