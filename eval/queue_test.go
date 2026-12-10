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
	// The text check runs on edits too: an edit keeps the head, so it cancels nothing and is never cancelled.
	for f, pr := range map[string]string{
		"../.github/workflows/go.yml":             "github.event_name == 'pull_request'",
		"../.github/workflows/judge-live.yml":     "github.event_name == 'pull_request'",
		"../.github/workflows/public-text-pr.yml": "github.event_name == 'pull_request' && github.event.action != 'edited'",
	} {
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
		if cancel != "${{ "+pr+" }}" {
			t.Fatalf("%s: cancel-in-progress must be for a pull request's head-moving runs only (%s), got %q", f, pr, cancel)
		}
		for _, want := range []string{pr + " && format(", "github.event.pull_request.number", "github.run_id"} {
			if !strings.Contains(group, want) {
				t.Fatalf("%s: the group must key a pull request's runs on its number and every other run on its own run id: %q has no %s", f, group, want)
			}
		}
	}
}
