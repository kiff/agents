package eval

import (
	"os"
	"regexp"
	"strings"
	"testing"
)

var (
	amountRe = regexp.MustCompile(`(?i)(US\$|\$|€)\s?[0-9]+(\.[0-9]+)?|\b[0-9]+\.[0-9]{2}\b`)
	spentRe  = regexp.MustCompile(`(?i)\b(spent|spends|spend|spending|report)\b`)
)

// spendInComments returns each comment block that names an amount and what
// was spent together: a measured spend, which is private.
func spendInComments(yml string) []string {
	var found []string
	var block []string
	flush := func() {
		b := strings.Join(block, " ")
		if amountRe.MatchString(b) && spentRe.MatchString(b) {
			found = append(found, b)
		}
		block = nil
	}
	for _, line := range strings.Split(yml, "\n") {
		t := strings.TrimSpace(line)
		if strings.HasPrefix(t, "#") {
			block = append(block, t)
			continue
		}
		flush()
		if c := strings.Index(line, " #"); c >= 0 {
			block = append(block, line[c:])
			flush()
		}
	}
	flush()
	return found
}

// What an Eval run spent is private (infra/eval-spent.sh): it lives in the
// run's private report, never in this public repo. A comment may name a cap
// or a ceiling, which is configuration, and may say a cap comes from what a
// run spent, but never with the amount.
func TestTheEvalWorkflowsNameNoMeasuredSpend(t *testing.T) {
	for _, f := range []string{"../.github/workflows/eval.yml", "../.github/workflows/eval-follow.yml"} {
		b, err := os.ReadFile(f)
		if err != nil {
			t.Fatal(err)
		}
		for _, c := range spendInComments(string(b)) {
			t.Errorf("%s: a comment names what a run spent: %q", f, c)
		}
	}
}

// The comment that once carried measured figures is caught, and the one that
// replaced it passes.
func TestASpendFigureInACommentIsCaught(t *testing.T) {
	was := `      # Each connect chat's -max-cost is about 3 times the most one run of it spent in the private
      # report (replays 0.38 and 0.42, desk and billing 0.23): a runaway still stops.
      - name: Replay`
	is := `      # Each connect chat's -max-cost is about 3 times the most one run of it spent in the private
      # report: a runaway still stops.
      - name: Replay
      # The floor's ceiling at repeat 3 is US$30.75.`
	if len(spendInComments(was)) != 1 {
		t.Error("a comment with measured spend figures wasn't caught")
	}
	if got := spendInComments(is); len(got) != 0 {
		t.Errorf("a comment without measured figures was refused: %v", got)
	}
}
