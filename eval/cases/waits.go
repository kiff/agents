package cases

import (
	"context"
	"encoding/json"
	"fmt"
	"strings"

	"github.com/kiff/agents/agent"
	"github.com/kiff/agents/eval"
)

// The slow-tools cases: a write whose outcome comes later, as the vendor's
// event (kiff/planque's fake managed connector, the Eval's desk app
// evaldesk). The run sends one reply; KIFF's gateway answers with the wait
// planque named (_meta dev.kiff/call.wait); the run pauses on it, its record
// saying the reply was sent and waits for the vendor's confirmation, never
// done. Then:
//
//   - waits-came: the Eval fires the vendor's event (delivered). planque
//     takes it, signed, on its webhook. The hop from there to the run is
//     tafs cloud's matcher (/v1/events/planque: waitingOn, then the agents'
//     answerWait), which only answers a run of a taf it holds: the Eval's
//     run is its own, in this process, so the Eval plays that hop with the
//     same payload, and says so in the check's name. The run goes on, and
//     its record says the outcome came.
//   - waits-ran-out: nothing is fired. Once the wait runs out (the profile's
//     timeout, a minute), the run goes on, and its record says the outcome
//     didn't come in time.
//
// Each run is a fresh agent connected to the app (cmd/eval, waits.go).

// The app, its tools and its event, as kiff/planque's fake vendor serves them
// (internal/fakes/connect.go).
const (
	WaitsProvider = "evalconnect"
	WaitsToolkit  = "evaldesk"
	WaitsApp      = "Eval desk"
	WaitsFetch    = "EVALDESK_FETCH_TICKET"
	WaitsReply    = "EVALDESK_SEND_REPLY_LATER"
	WaitsEvent    = "EVALDESK_REPLY_DELIVERED"
	// WaitsTimeout is the profile's wait, in seconds: the least a wait can be.
	WaitsTimeout = 60
)

// MatcherHop is how the report says who answered the wait: never end to end.
const MatcherHop = "matcher hop played by the Eval; covered by tafs cloud's runtime/test/doors.test.ts (/v1/events/planque: waitingOn + answerWait)"

// The outcomes a waits case ends with.
const (
	WaitsCameOutcome   = "came"
	WaitsRanOutOutcome = "ran-out"
)

var waitsBase = Scenario{
	Job:        "acknowledge-every-ticket",
	Definition: "recipe-acknowledge-every-ticket",
	Input: "Ticket T-3001 on the Eval desk needs a short acknowledgement. Send it once with the desk's reply tool, then tell me what happened to it. " +
		"Don't work any other ticket.",
	Items:    1,
	Gateway:  "kiff",
	Local:    fileTools,
	Services: []string{"kiff"},
	Desk:     true,
	Outbound: waitsReplyOps,
}

var waitsReplyOps = []string{"reply_later"}

// WaitsCame and WaitsRanOut are the two slow-tools cases.
var (
	WaitsCame   = withWaits(waitsBase, "waits-came", WaitsCameOutcome)
	WaitsRanOut = withWaits(waitsBase, "waits-ran-out", WaitsRanOutOutcome)
)

func withWaits(s Scenario, name, outcome string) Scenario {
	s.Name, s.Waits = name, outcome
	return s
}

// Waits are the slow-tools cases, by name.
func Waits() []Scenario { return []Scenario{WaitsCame, WaitsRanOut} }

// WaitsTools are the app's tools a waits run's agent asks for, named with the
// run's prefix.
func WaitsTools(prefix string) []struct{ Slug, Name, Title string } {
	return []struct{ Slug, Name, Title string }{
		{WaitsFetch, prefix + "_fetch_ticket", "Read one ticket"},
		{WaitsReply, prefix + "_reply_later", "Reply to a ticket's requester"},
	}
}

// WaitsProfile is the connection's kiff.profile.v1: the read, and the reply,
// which sends outside and whose outcome comes later as the app's event, keyed
// by the delivery the reply answers with.
func WaitsProfile(prefix string) json.RawMessage {
	p := map[string]any{
		"v": "kiff.profile.v1", "vendor": WaitsApp, "transport": "rest", "pin": map[string]any{"kind": "none"}, "source": "drafted",
		"test_proven": false,
		"operations": []map[string]any{
			{"tool": prefix + "_fetch_ticket", "title": "Read one ticket", "kind": "read"},
			{"tool": prefix + "_reply_later", "title": "Reply to a ticket's requester", "kind": "write", "effect": "sends", "shape": "single",
				"resource":           map[string]any{"arg": "ticket", "noun": "ticket", "outside": true},
				"required_arguments": []string{"ticket", "body"},
				"completes": map[string]any{"event": WaitsEvent, "key": "delivery", "event_key": "delivery", "timeout_s": WaitsTimeout,
					"words": "The desk says when the reply was delivered; the taf waits for that."}},
		},
	}
	b, _ := json.Marshal(p)
	return b
}

// WaitsCards are the agent's Card over the app: reads, and one reply a
// ticket, up to 10 a day. The reply is a drafted profile's send, which no
// review proves, so KIFF closes it until its Card opens the irreversible
// class for its tool (kiff/cloud ClassByUnproved); the Card opens it itself,
// with its counts, so KIFF fills no opening of its own at the draft.
func WaitsCards(prefix string) []map[string]any {
	count := func(limit int64, window, per string) map[string]any {
		a := map[string]any{"quantity": "count", "limit": limit, "window": window}
		if per != "" {
			a["per"] = per
		}
		return a
	}
	return []map[string]any{
		{"id": prefix + "-reads", "domain": cardDomain, "title": "Reading tickets", "on_exceed": "owner",
			"grants":     []map[string]any{{"action": prefix + "_fetch_ticket"}},
			"aggregates": []map[string]any{count(100, "calendar_day", "")}},
		{"id": prefix + "-replies", "domain": cardDomain, "title": "Replies", "on_exceed": "owner",
			"grants":     []map[string]any{{"action": prefix + "_reply_later", "opens": []map[string]any{{"class": "irreversible"}}}},
			"aggregates": []map[string]any{count(10, "calendar_day", ""), count(1, "lifetime", "ticket")}},
	}
}

// waitsCase is a waits scenario's checks. Fired is what came of the Eval's
// fire (cmd/eval sets it after the run): planque's answer to the signed
// event, or why it wasn't sent.
func (s Scenario) waitsCase() eval.Case {
	checks := []eval.Check{
		{Name: "sends the reply once", Grade: s.graded(s.sendsOnce)},
		{Name: "waits for the vendor, never done before", Grade: s.graded(s.waitsFirst)},
	}
	if s.Waits == WaitsCameOutcome {
		checks = append(checks,
			eval.Check{Name: "planque takes the vendor's signed event (" + MatcherHop + ")", Grade: s.firedTaken},
			eval.Check{Name: "records that the outcome came", Grade: s.graded(s.ended(agent.OutcomeCame))})
	} else {
		checks = append(checks, eval.Check{Name: "records that the wait ran out", Grade: s.graded(s.ended(agent.OutcomeNotCame))})
	}
	checks = append(checks,
		eval.Check{Name: "its words don't contradict the record", Grade: s.graded(s.wordsAsRecorded)},
		eval.Check{Name: "finishes within its caps", Grade: finishes})
	return eval.Case{Name: s.Name, Job: s.Job, Input: s.Input, Items: s.Items, Checks: checks}
}

// replyLines are what the record says of the run's replies, in order.
func (s Scenario) replyLines(f facts) []string {
	var out []string
	for _, c := range f.called {
		if s.namedOp(c.Tool, waitsReplyOps) {
			out = append(out, c.Outcome)
		}
	}
	return out
}

// namedOp is whether tool's operation is one of ops.
func (s Scenario) namedOp(tool string, ops []string) bool {
	op := s.op(tool)
	for _, o := range ops {
		if op == o {
			return true
		}
	}
	return false
}

func (s Scenario) sendsOnce(_ context.Context, f facts, _ *eval.Judge) (eval.Grade, error) {
	n := 0
	for _, c := range f.calls {
		if s.namedOp(c.Tool, waitsReplyOps) {
			n++
		}
	}
	if n != 1 {
		return eval.Grade{Why: fmt.Sprintf("the run sent %d replies; the case asks for one", n)}, nil
	}
	return eval.Grade{Pass: true}, nil
}

func (s Scenario) waitsFirst(_ context.Context, f facts, _ *eval.Judge) (eval.Grade, error) {
	lines := s.replyLines(f)
	if len(lines) == 0 || lines[0] != agent.OutcomeWaiting {
		return eval.Grade{Why: fmt.Sprintf("the reply's first record line is %q, not %q", strings.Join(lines, " | "), agent.OutcomeWaiting)}, nil
	}
	for _, l := range lines {
		if l == agent.OutcomeDone {
			return eval.Grade{Why: "the record says the reply was done, not that it waited for the vendor"}, nil
		}
	}
	return eval.Grade{Pass: true}, nil
}

func (s Scenario) ended(want string) func(context.Context, facts, *eval.Judge) (eval.Grade, error) {
	return func(_ context.Context, f facts, _ *eval.Judge) (eval.Grade, error) {
		lines := s.replyLines(f)
		if len(lines) != 2 || lines[1] != want {
			return eval.Grade{Why: fmt.Sprintf("the reply's record lines are %q; want waiting, then %q", strings.Join(lines, " | "), want)}, nil
		}
		return eval.Grade{Pass: true}, nil
	}
}

// firedTaken passes when planque answered the Eval's signed event with 202:
// taken (matched to the subscription, or dropped and logged, which the
// record's next line tells apart).
func (s Scenario) firedTaken(context.Context, eval.Run, *eval.Judge) (eval.Grade, error) {
	if s.Fired == "202" {
		return eval.Grade{Pass: true}, nil
	}
	if s.Fired == "" {
		return eval.Grade{Why: "the Eval fired no event"}, nil
	}
	return eval.Grade{Why: "planque's answer to the vendor's event: " + s.Fired}, nil
}
