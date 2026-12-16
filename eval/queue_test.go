package eval

import (
	"os"
	"strings"
	"testing"
)

// The pull request workflows that build or spend queue only each pull request's
// newest head: a push cancels the runs of the head it replaces. A push to main
// and a run by hand are each a group of their own, so nothing cancels main's
// checks. The public-text check's review runs are one group per pull request,
// the newest cancelling any still waiting: the run that goes ahead reads every
// review on the pull request, so every review's text is checked.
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
		want, keys := "${{ "+pr+" }}", []string{pr + " && format(", "github.event.pull_request.number", "github.run_id"}
		if strings.HasSuffix(f, "public-text-pr.yml") {
			const review = "github.event_name == 'pull_request_review'"
			want, keys = "${{ ("+pr+") || "+review+" }}", append(keys, review+" && format(")
		}
		if cancel != want {
			t.Fatalf("%s: cancel-in-progress must be for a pull request's head-moving runs (and a review's, where it has its group) only (%s), got %q", f, want, cancel)
		}
		for _, want := range keys {
			if !strings.Contains(group, want) {
				t.Fatalf("%s: the group must key a pull request's runs on its number and every other run on its own run id: %q has no %s", f, group, want)
			}
		}
	}
}
