package server_test

import (
	"encoding/json"
	"testing"

	"github.com/kiff/agents/run"
	"github.com/kiff/agents/session"
)

// timetableAsks makes a run that no one asked for (by trigger, with requester, zero for none) wait in a session of its own,
// on reqs: a taf's question put to its person by its timetable, say.
func (f *runFixture) timetableAsks(agent, sess string, trigger run.Trigger, requester run.Requester, reqs []run.Requirement) run.Run {
	f.t.Helper()
	if err := f.store.Create(ctx, session.Session{ID: sess, Tenant: "t1", Agent: agent, Kind: session.KindRun, Started: now, Updated: now}); err != nil {
		f.t.Fatal(err)
	}
	r := run.New("t1", agent, sess, trigger, "look for new cancellations", now)
	r.Status, r.Paused, r.Requester, r.Requirements = run.Paused, &run.Turn{}, requester, reqs
	if err := f.runs.Create(ctx, r); err != nil {
		f.t.Fatal(err)
	}
	if err := f.store.Begin(ctx, "t1", sess, r.ID, now); err != nil {
		f.t.Fatal(err)
	}
	if err := f.store.Hold(ctx, "t1", sess, r.ID); err != nil {
		f.t.Fatal(err)
	}
	return r
}

// A timetable's run asked its person a question, and they answered it by typing in the thread: on an account that is one
// person's, the line answers that one card, by its id, and the run goes on, with the person kept on the answer. On an
// account of several people nothing is taken; nor words for a card that isn't the one waiting, nor words for a held call,
// which KIFF's answer alone resolves; nor for a door's run, another taf's, or a line with files.
// Category: authority
// Attack: a typed line made to answer a question, or a held call, of a run that isn't the person's, or a card other than the one they saw
// Refused: card_not_waiting, nothing recorded, nothing started
func TestAPersonsLineAnswersTheQuestionATimetableRunPutToThem(t *testing.T) {
	f := newRunFixture(t)
	f.putAgent("t1", "payouts")
	f.putAgent("t1", "other")
	question := func(id string) run.Requirement {
		return run.Requirement{CallID: id, Tool: "show", Input: json.RawMessage(sizeQuestion), Kind: run.KindCard, Reply: true, Expires: now.Add(run.ReplyWait)}
	}
	held := run.Requirement{CallID: "h1", Tool: "create_coupon", Expires: now.Add(run.CardWait)}
	line := func(agent, sess, answers string, one bool, extra map[string]any) (int, map[string]any) {
		b := map[string]any{"input": "Large, the one you just told me about", "session_id": sess, "answers": answers, "one_person": one, "background": true,
			"requester": map[string]any{"kind": "member", "id": "ana"}}
		for k, v := range extra {
			b[k] = v
		}
		return f.do("t1", "POST", "/agents/"+agent+"/runs", b)
	}
	untouched := func(what string, r run.Run) {
		t.Helper()
		got, _ := f.runs.Get(ctx, "t1", r.ID)
		for _, q := range got.Requirements {
			if !q.Answered.IsZero() {
				t.Fatalf("%s: answered %+v", what, q)
			}
		}
	}
	notWaiting := func(what string, code int, body map[string]any) {
		t.Helper()
		if code != 409 || body["error"] != "card_not_waiting" {
			t.Fatalf("%s: %d %v", what, code, body)
		}
	}

	r := f.timetableAsks("payouts", "s-run", run.BySchedule, run.Requester{}, []run.Requirement{question("s1")})
	code, body := line("payouts", "s-run", "s1", false, nil)
	notWaiting("an account of several people", code, body)
	untouched("an account of several people", r)
	code, body = line("payouts", "s-run", "s0", true, nil)
	notWaiting("a card that isn't the one waiting", code, body)
	untouched("a card that isn't the one waiting", r)
	code, body = line("other", "s-run", "s1", true, nil)
	if code < 400 {
		t.Fatalf("another taf's line answered: %d %v", code, body)
	}
	untouched("another taf's line", r)
	code, body = line("payouts", "s-run", "s1", true, map[string]any{"attachments": []string{"f1"}})
	if code != 400 {
		t.Fatalf("a line with files: %d %v", code, body)
	}
	untouched("a line with files", r)

	code, body = line("payouts", "s-run", "s1", true, nil)
	if code != 202 {
		t.Fatalf("one person's own answer: %d %v", code, body)
	}
	got, _ := f.runs.Get(ctx, "t1", r.ID)
	q := got.Requirements[0]
	if q.Answered.IsZero() || q.AnsweredBy != (run.Requester{Kind: run.ByMember, ID: "ana"}) {
		t.Fatalf("answered %+v", q)
	}
	var said map[string]any
	if json.Unmarshal(q.Result, &said) != nil || said["wrote"] != "Large, the one you just told me about" {
		t.Fatalf("recorded %s", q.Result)
	}

	// A held call is KIFF's to answer: words never stand for its yes.
	h := f.timetableAsks("payouts", "s-held", run.BySchedule, run.Requester{}, []run.Requirement{held})
	code, body = line("payouts", "s-held", "h1", true, nil)
	notWaiting("a held call", code, body)
	untouched("a held call", h)

	// A card that isn't the taf's question (one the person signs or picks from) takes no words either.
	sign := run.Requirement{CallID: "c1", Tool: "show", Input: json.RawMessage(confirmCard), Kind: run.KindCard, Expires: now.Add(run.CardWait)}
	k := f.timetableAsks("payouts", "s-sign", run.BySchedule, run.Requester{}, []run.Requirement{sign, held})
	code, body = line("payouts", "s-sign", "c1", true, nil)
	notWaiting("a card that isn't a question", code, body)
	untouched("a card that isn't a question", k)

	// A door's run answered whoever wrote in: no line of the person's answers it.
	d := f.timetableAsks("payouts", "s-door", run.BySchedule, run.Requester{Kind: run.ByDoor, ID: "door-1"}, []run.Requirement{question("s1")})
	code, body = line("payouts", "s-door", "s1", true, nil)
	notWaiting("a door's run", code, body)
	untouched("a door's run", d)
}
