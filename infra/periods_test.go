package infra

import (
	"encoding/json"
	"os"
	"regexp"
	"testing"
	"time"

	"github.com/kiff/agents/exports"
	"github.com/kiff/agents/files"
)

// The periods tafs Privacy states for what agents keeps, each pinned to what
// keeps it: the constant a record's expiry comes from, and the attachments
// bucket's lifecycle rule in aws.sh, which removes the bytes left behind.
// Changing one of these changes what the page promises: change the page in the
// same release, in every language, then this test.

const day = 24 * time.Hour

type lifecycle struct {
	Rules []struct {
		ID         string
		Status     string
		Filter     struct{ Prefix string }
		Expiration struct{ Days int }
	}
}

// attachmentsLifecycle reads the rules aws.sh puts on the attachments bucket.
func attachmentsLifecycle(t *testing.T) map[string]int {
	t.Helper()
	b, err := os.ReadFile("aws.sh")
	if err != nil {
		t.Fatal(err)
	}
	m := regexp.MustCompile(`--bucket "\$ATTACHMENTS" --lifecycle-configuration \\\n\s*'([^']+)'`).FindAllSubmatch(b, -1)
	if len(m) != 1 {
		t.Fatalf("aws.sh sets the attachments bucket's lifecycle %d times, want once", len(m))
	}
	var l lifecycle
	if err := json.Unmarshal(m[0][1], &l); err != nil {
		t.Fatalf("the attachments lifecycle isn't JSON: %v", err)
	}
	days := map[string]int{}
	for _, r := range l.Rules {
		if r.Status != "Enabled" {
			t.Errorf("rule %s is %s", r.ID, r.Status)
		}
		if _, twice := days[r.Filter.Prefix]; twice {
			t.Errorf("two rules for prefix %q", r.Filter.Prefix)
		}
		days[r.Filter.Prefix] = r.Expiration.Days
	}
	return days
}

func TestThePrivacyPeriodsAgentsKeeps(t *testing.T) {
	days := attachmentsLifecycle(t)

	// "Files your tafs deliver: 30 days from when the run made them, then deleted
	// automatically within a day."
	if files.Kept != 30*day {
		t.Errorf("a delivered file is kept %v; the page says 30 days", files.Kept)
	}
	if got, ok := days[files.Prefix]; !ok || time.Duration(got)*day != files.Kept+day {
		t.Errorf("delivered files' bytes go after %d days; the page says within a day after 30", got)
	}

	// "Files you attach in a chat: with the message they're attached to, 30 days,
	// [...] and in any case within 38 days."
	if got := days[""]; got != 38 {
		t.Errorf("anything left in the attachments bucket goes after %d days; the page says within 38", got)
	}

	// "A download you ask for with Download my data: the file and the record of
	// your request, 24 hours from when you asked, then deleted."
	// The bucket's rule is the backstop for the sweep: never before the record
	// ends, and no more than a day after.
	if exports.Kept != 24*time.Hour {
		t.Errorf("an export is kept %v; the page says 24 hours", exports.Kept)
	}
	if got, ok := days[exports.Prefix]; !ok || time.Duration(got)*day < exports.Kept || time.Duration(got)*day > exports.Kept+day {
		t.Errorf("exports' bytes go after %d days; want between 1 and 2", got)
	}
}
