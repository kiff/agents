package main

import (
	"os"
	"regexp"
	"strings"
	"testing"
)

// The handover improves on the test account alone: its one secret is that
// account's session, on the case's own step. It takes no input, so a dispatch
// can never point it at another account, and it waits in the test account's
// group, never beside an Eval or E2E run.
func TestTheHandoverUsesOnlyTheTestAccountsSessionAndItsKeys(t *testing.T) {
	b, err := os.ReadFile("../../.github/workflows/e2e-handover.yml")
	if err != nil {
		t.Fatal(err)
	}
	w := string(b)
	if !strings.Contains(w, "\non:\n  workflow_dispatch:\npermissions:\n  contents: read\n") {
		t.Error("the read isn't by hand only, with no input, reading contents only")
	}
	if !strings.Contains(w, "\nconcurrency:\n  group: test-account-2\n  cancel-in-progress: false\n") {
		t.Error("the read isn't in the test account's group, test-account-2")
	}
	secret := regexp.MustCompile(`secrets\.([A-Z0-9_]+)`)
	head, steps, _ := strings.Cut(w, "    steps:\n")
	if secret.MatchString(head) {
		t.Errorf("a secret outside the steps: %v", secret.FindAllString(head, -1))
	}
	reads := 0
	for _, step := range strings.Split(steps, "\n      - ")[1:] {
		used := secret.FindAllStringSubmatch(step, -1)
		if !strings.Contains(step, "go run ./cmd/e2e -handover any") {
			if len(used) > 0 {
				t.Errorf("a step that doesn't read has secrets: %s", step)
			}
			continue
		}
		reads++
		if strings.Contains(step, "run: go run ./cmd/e2e -handover any ") || !strings.HasSuffix(strings.TrimSpace(step), "run: go run ./cmd/e2e -handover any") {
			t.Errorf("the case runs more than -handover any: %s", step)
		}
		// The session reads; the fixture taf's draft on an account with only Coach is signed with the phone key, or its approval key on a session held to one.
		var names []string
		for _, u := range used {
			names = append(names, u[1])
		}
		if strings.Join(names, ",") != "E2E_KIFF_SESSION,E2E_PHONE_KEY,E2E_APPROVAL_KEY" {
			t.Errorf("the case uses %v, want only E2E_KIFF_SESSION, E2E_PHONE_KEY and E2E_APPROVAL_KEY", names)
		}
	}
	if reads != 1 {
		t.Errorf("%d reads, want 1", reads)
	}
}
