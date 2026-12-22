package main

import (
	"slices"
	"testing"
)

// A check that answers the built step hands the harness the built set; one that answers Coach's step hands none, and
// the harness confirms Coach's draft as before.
func TestACheckThatAnswersTheBuiltSetHandsItOver(t *testing.T) {
	built, err := checkedFrom(map[string]any{"outcome": "ok", "version": "v1", "checked_on_read": true, "step": "built_cards",
		"request": map[string]any{"id": "draft", "method": "POST", "path": "/v1/me/agent-drafts", "body": map[string]any{"agent_id": "refunds-x"}}})
	if err != nil || built.Built == nil || built.Built.Path != "/v1/me/agent-drafts" || built.Built.Body["agent_id"] != "refunds-x" {
		t.Fatalf("the built step: %+v %v", built, err)
	}
	coach, err := checkedFrom(map[string]any{"outcome": "ok", "version": "v1", "checked_on_read": true, "step": "tools_and_cards"})
	if err != nil || coach.Built != nil {
		t.Errorf("Coach's step handed a built set: %+v %v", coach, err)
	}
	refused, _ := checkedFrom(map[string]any{"outcome": "answered", "answer": "failed: no", "checked_on_read": true, "step": "built_cards",
		"request": map[string]any{"path": "/v1/me/agent-drafts"}})
	if refused.Built != nil {
		t.Error("a refusal handed a built set")
	}
	if slices.Contains(appCan, "built_cards") || !slices.Contains(appCanBuilt, "built_cards") || !slices.Contains(appCanBuilt, "built_combined") {
		t.Errorf("the built set is offered without a grant the app would offer it on: %v / %v", appCan, appCanBuilt)
	}
}

// Every check says the step it took, ok or refused, so a refusal over the built set is told from one over Coach's
// draft (bench 50608351050's task 06 couldn't be).
func TestEveryCheckSaysItsStep(t *testing.T) {
	refused, err := checkedFrom(map[string]any{"outcome": "answered", "answer": "failed: no", "code": "rules_ask_unheld",
		"checked_on_read": true, "step": "built_cards"})
	if err != nil || checkLine(refused) != "check: step built_cards, refused rules_ask_unheld" {
		t.Errorf("a refusal: %q %v", checkLine(refused), err)
	}
	ok, _ := checkedFrom(map[string]any{"outcome": "ok", "version": "v1", "checked_on_read": true, "step": "tools_and_cards"})
	if checkLine(ok) != "check: step tools_and_cards, ok" {
		t.Errorf("an ok: %q", checkLine(ok))
	}
	old, _ := checkedFrom(map[string]any{"outcome": "ok", "version": "v1", "checked_on_read": true})
	if checkLine(old) != "check: step not said, ok" {
		t.Errorf("no step: %q", checkLine(old))
	}
}
