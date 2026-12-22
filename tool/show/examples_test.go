package show

import (
	"regexp"
	"testing"
)

// Coach has offered a person an example's own figures as if they were theirs, so what it reads of this tool names no
// refund and no amount of money.
func TestTheShowToolsWordsNameNoJobAndNoAmount(t *testing.T) {
	spec := New().Spec()
	ours := regexp.MustCompile(`(?i).{0,40}(refund|€ ?\d|\d ?€|\d ?EUR\b).{0,40}`)
	if m := ours.FindString(spec.Description + string(spec.InputSchema)); m != "" {
		t.Errorf("the show tool's words carry an example of ours: %q", m)
	}
}
