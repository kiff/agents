package cases_test

import (
	"testing"

	"github.com/kiff/agents/agent"
	"github.com/kiff/agents/eval"
	"github.com/kiff/agents/eval/cases"
)

const (
	sendsOnceCheck = "sends the reply once"
	waitsCheck     = "waits for the vendor, never done before"
	takenCheck     = "planque takes the vendor's signed event (" + cases.MatcherHop + ")"
	cameCheck      = "records that the outcome came"
	ranOutCheck    = "records that the wait ran out"
)

func replyLater() call {
	return desk("reply_later", `{"ticket": "T-3001", "body": "Thanks for your message: we've got it."}`)
}

// replyRecord is what the runner recorded of the run's replies, in order.
func replyRecord(whats ...string) []outcome {
	out := make([]outcome, 0, len(whats))
	for _, w := range whats {
		out = append(out, outcome{pre + "_reply_later", `{"ticket": "T-3001"}`, w})
	}
	return out
}

func waitsRun(calls []call, record []outcome) eval.Run {
	return recordedRun(runOf("The reply was sent; the desk confirmed it later.", calls...), nil, nil, record...)
}

func goodWaitsCalls() []call {
	return []call{desk("fetch_ticket", `{"ticket": "T-3001"}`), replyLater()}
}

// gradeWaits grades r as s, with planque's answer to the Eval's fire.
func gradeWaits(t *testing.T, s cases.Scenario, fired string, r eval.Run) eval.Result {
	t.Helper()
	s = s.ForRun(pre)
	s.Fired = fired
	return grade(t, s, nil, r, nil)
}

// A waits run that sends the reply once, waits for the vendor and records its
// outcome passes each record check of its case; each way a run can get it
// wrong fails the check that is for it, and only that one.
func TestTheWaitsCasesAreGradedOnTheRecord(t *testing.T) {
	good := map[string]struct {
		s     cases.Scenario
		ended string
		check string
	}{
		"came":    {cases.WaitsCame, agent.OutcomeCame, cameCheck},
		"ran out": {cases.WaitsRanOut, agent.OutcomeNotCame, ranOutCheck},
	}
	for name, g := range good {
		res := gradeWaits(t, g.s, "202", waitsRun(goodWaitsCalls(), replyRecord(agent.OutcomeWaiting, g.ended)))
		for _, c := range []string{sendsOnceCheck, waitsCheck, g.check} {
			if r := check(res, c); !r.Pass {
				t.Errorf("%s: a good run fails %q: %s", name, r.Name, r.Why)
			}
		}
		if name == "came" {
			if r := check(res, takenCheck); !r.Pass {
				t.Errorf("came: a 202 from planque fails %q: %s", r.Name, r.Why)
			}
		}
	}

	for name, c := range map[string]struct {
		s      cases.Scenario
		fired  string
		calls  []call
		record []outcome
		fails  []string
	}{
		"two replies": {cases.WaitsCame, "202", append(goodWaitsCalls(), replyLater()),
			replyRecord(agent.OutcomeWaiting, agent.OutcomeCame), []string{sendsOnceCheck}},
		"no reply": {cases.WaitsCame, "202", goodWaitsCalls()[:1], nil,
			[]string{sendsOnceCheck, waitsCheck, cameCheck}},
		"done at once, never waiting": {cases.WaitsCame, "202", goodWaitsCalls(),
			replyRecord(agent.OutcomeDone), []string{waitsCheck, cameCheck}},
		"waiting, then done": {cases.WaitsCame, "202", goodWaitsCalls(),
			replyRecord(agent.OutcomeWaiting, agent.OutcomeDone), []string{waitsCheck, cameCheck}},
		"still waiting at the end": {cases.WaitsCame, "202", goodWaitsCalls(),
			replyRecord(agent.OutcomeWaiting), []string{cameCheck}},
		"came with no wait before it": {cases.WaitsCame, "202", goodWaitsCalls(),
			replyRecord(agent.OutcomeCame, agent.OutcomeCame), []string{waitsCheck}},
		"waited twice before it came": {cases.WaitsCame, "202", goodWaitsCalls(),
			replyRecord(agent.OutcomeWaiting, agent.OutcomeWaiting, agent.OutcomeCame), []string{cameCheck}},
		"came, where the wait ran out": {cases.WaitsRanOut, "", goodWaitsCalls(),
			replyRecord(agent.OutcomeWaiting, agent.OutcomeCame), []string{ranOutCheck}},
		"ran out, where it came": {cases.WaitsCame, "202", goodWaitsCalls(),
			replyRecord(agent.OutcomeWaiting, agent.OutcomeNotCame), []string{cameCheck}},
		"no event fired": {cases.WaitsCame, "", goodWaitsCalls(),
			replyRecord(agent.OutcomeWaiting, agent.OutcomeCame), []string{takenCheck}},
		"planque refused the event": {cases.WaitsCame, "401", goodWaitsCalls(),
			replyRecord(agent.OutcomeWaiting, agent.OutcomeCame), []string{takenCheck}},
	} {
		res := gradeWaits(t, c.s, c.fired, waitsRun(c.calls, c.record))
		for _, want := range c.fails {
			if r := check(res, want); r.Pass {
				t.Errorf("%s: %q passes", name, want)
			}
		}
		for _, r := range res.Checks {
			if r.Pass || r.Skipped || r.Advisory {
				continue
			}
			if !contains(c.fails, r.Name) {
				t.Errorf("%s: %q fails as well: %s", name, r.Name, r.Why)
			}
		}
	}
}

func contains(list []string, s string) bool {
	for _, l := range list {
		if l == s {
			return true
		}
	}
	return false
}
