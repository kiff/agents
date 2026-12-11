package main

import (
	"os"
	"regexp"
	"slices"
	"strings"
	"testing"
)

// The runs read reads one account per dispatch: its account input is test
// or customer0, and each account's read is its own step, run only for that
// account, with that account's session and no other secret: the read makes
// only GETs, so no phone key is in reach of it. So a dispatch for
// one account can never sign in as the other, and no secret is in reach of a
// step that doesn't use it.
func TestTheRunsReadUsesOnlyTheChosenAccountsSecrets(t *testing.T) {
	b, err := os.ReadFile("../../.github/workflows/e2e-runs-read.yml")
	if err != nil {
		t.Fatal(err)
	}
	w := string(b)
	own := map[string][]string{
		"test":      {"E2E_KIFF_SESSION"},
		"customer0": {"E2E_CUSTOMER0_KIFF_SESSION"},
	}
	// The input: a choice of exactly the two accounts, test by default.
	in, _, ok := strings.Cut(w, "\npermissions:")
	in += "\n"
	if !ok || !strings.Contains(in, "      account:\n") || !strings.Contains(in, "        type: choice\n") ||
		!strings.Contains(in, "        options:\n          - test\n          - customer0\n        default: test\n") {
		t.Errorf("the account input isn't a choice of test and customer0, test by default:\n%s", in)
	}
	if !strings.Contains(w, "  group: ${{ inputs.account == 'customer0' && 'customer0' || 'test-account-2' }}\n") {
		t.Error("the test account's read isn't in its group, test-account-2")
	}
	secret := regexp.MustCompile(`secrets\.([A-Z0-9_]+)`)
	_, steps, _ := strings.Cut(w, "    steps:\n")
	if head, _, _ := strings.Cut(w, "    steps:\n"); secret.MatchString(head) {
		t.Errorf("a secret outside the steps: %v", secret.FindAllString(head, -1))
	}
	read := map[string]int{}
	for _, step := range strings.Split(steps, "\n      - ")[1:] {
		used := secret.FindAllStringSubmatch(step, -1)
		if !strings.Contains(step, "go run ./cmd/e2e -runs-read") {
			if len(used) > 0 {
				t.Errorf("a step that doesn't read has secrets: %s", step)
			}
			continue
		}
		m := regexp.MustCompile(`(?m)^        if: inputs\.account == '([a-z0-9]+)'$`).FindStringSubmatch(step)
		if m == nil || own[m[1]] == nil {
			t.Errorf("a read that isn't for exactly one account: %s", step)
			continue
		}
		read[m[1]]++
		var names []string
		for _, u := range used {
			names = append(names, u[1])
		}
		slices.Sort(names)
		want := slices.Clone(own[m[1]])
		slices.Sort(want)
		if !slices.Equal(names, want) {
			t.Errorf("%s's read uses %v, want only %v", m[1], names, want)
		}
	}
	for a := range own {
		if read[a] != 1 {
			t.Errorf("%s has %d reads, want 1", a, read[a])
		}
	}
}
