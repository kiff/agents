package eval

import (
	"os"
	"strings"
	"testing"
)

// The pull request workflows that build or spend queue only each pull request's
// newest head: a push cancels the runs of the head it replaces. A push to main
// and a run by hand are each a group of their own, so nothing cancels main's
// checks. The public-text check's review runs are each a group of their own the
// same way, so every review's text is checked.
func TestPullRequestWorkflowsCancelOnlyAnOlderHead(t *testing.T) {
	for _, f := range []string{"../.github/workflows/go.yml", "../.github/workflows/judge-live.yml", "../.github/workflows/public-text-pr.yml"} {
		raw, err := os.ReadFile(f)
		if err != nil {
			t.Fatal(err)
		}
		lines := strings.Split(string(raw), "\n")
		var group, cancel string
		for i, line := range lines {
			if line != "concurrency:" {
				continue
			}
			for _, l := range lines[i+1:] {
				if !strings.HasPrefix(l, "  ") {
					break
				}
				k, v, _ := strings.Cut(strings.TrimSpace(l), ":")
				switch k {
				case "group":
					group = strings.TrimSpace(v)
				case "cancel-in-progress":
					cancel = strings.TrimSpace(v)
				}
			}
		}
		if cancel != "${{ github.event_name == 'pull_request' }}" {
			t.Fatalf("%s: cancel-in-progress must be for a pull request's runs only, got %q", f, cancel)
		}
		for _, want := range []string{"github.event_name == 'pull_request'", "github.event.pull_request.number", "github.run_id"} {
			if !strings.Contains(group, want) {
				t.Fatalf("%s: the group must key a pull request's runs on its number and every other run on its own run id: %q has no %s", f, group, want)
			}
		}
	}
}
