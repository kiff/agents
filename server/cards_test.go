package server_test

import (
	"context"
	"encoding/json"
	"fmt"
	"strings"
	"testing"
	"time"

	"github.com/kiff/agents/run"
	"github.com/kiff/agents/session"
	"github.com/kiff/agents/tool/show"
)

const confirmCard = `{"type":"confirm","id":"which","text":"Which account?","options":[{"value":"live","label":"Live"},{"value":"test","label":"Test mode"}]}`

// waitingOnCard is a run of ana's, paused on a confirm card, its session
// holding it.
func (f *runFixture) waitingOnCard() run.Run {
	f.t.Helper()
	ana := run.Requester{Kind: run.ByMember, ID: "ana"}
	if err := f.store.Create(ctx, session.Session{ID: "s-card", Tenant: "t1", Agent: "payouts", Kind: session.KindChat, Started: now, Updated: now, Owner: ana.Key()}); err != nil {
		f.t.Fatal(err)
	}
	r := run.New("t1", "payouts", "s-card", run.ByOwner, "Connect Stripe", now)
	r.Status, r.Paused = run.Paused, &run.Turn{}
	r.Requester = ana
	r.Requirements = []run.Requirement{{CallID: "s1", Tool: "show", Input: json.RawMessage(confirmCard), Kind: run.KindCard, Expires: now.Add(run.CardWait)}}
	if err := f.runs.Create(ctx, r); err != nil {
		f.t.Fatal(err)
	}
	if err := f.store.Begin(ctx, "t1", "s-card", r.ID, now); err != nil {
		f.t.Fatal(err)
	}
	if err := f.store.Hold(ctx, "t1", "s-card", r.ID); err != nil {
		f.t.Fatal(err)
	}
	return r
}

// A card is answered as data, by the person whose run it is: checked
// against the card, recorded on the run, and the run goes on. Anyone else,
// a door, or an answer the card doesn't take is refused, and a card is
// answered once.
func TestACardIsAnsweredByItsOwnerAsData(t *testing.T) {
	f := newRunFixture(t)
	f.putAgent("t1", "payouts")
	r := f.waitingOnCard()
	path := "/agents/payouts/runs/" + r.ID + "/cards/which/answer"
	as := func(kind, id string, answer any) map[string]any {
		return map[string]any{"answer": answer, "background": true, "requester": map[string]any{"kind": kind, "id": id}}
	}
	code, body := f.do("t1", "POST", path, as("member", "luis", "test"))
	f.want(404, code, body, "another person's run")
	code, body = f.do("t1", "POST", path, as("door", "email:x@y.test", "test"))
	f.want(400, code, body, "a door's message")
	code, body = f.do("t1", "POST", path, as("member", "ana", "staging"))
	f.want(400, code, body, "an answer the card doesn't take")
	code, body = f.do("t1", "POST", "/agents/payouts/runs/"+r.ID+"/cards/other/answer", as("member", "ana", "test"))
	f.want(409, code, body, "a card the run doesn't wait on")

	code, body = f.do("t1", "POST", path, as("member", "ana", "test"))
	f.want(202, code, body, "ana's answer")
	got, _ := f.runs.Get(ctx, "t1", r.ID)
	if q := got.Requirements[0]; q.Answered.IsZero() || string(q.Result) != `{"answer":"test","words":"Test mode"}` {
		t.Fatalf("recorded %+v", q)
	}
	if len(f.background) != 1 || !strings.HasSuffix(f.background[0], r.ID) {
		t.Fatalf("went on in the background: %v", f.background)
	}
	code, body = f.do("t1", "POST", path, as("member", "ana", "live"))
	f.want(409, code, body, "a second answer")
}

// The owner writing while a card of theirs waits is answered, and the card stands: their message is kept on the run as
// their own, never as the card's answer, and that run goes on for it, with no second run beside it. A door's message
// starts a run as before, and touches no card.
func TestWritingWhileACardWaitsIsAnsweredAndTheCardStands(t *testing.T) {
	f := newRunFixture(t)
	f.putAgent("t1", "payouts")
	r := f.waitingOnCard()
	msg := func(kind, id string) map[string]any {
		return map[string]any{"input": "Use the live account, please", "session_id": "s-card", "background": true,
			"requester": map[string]any{"kind": kind, "id": id}}
	}
	// Whatever a door's message does (here, refused: it has no grant to this
	// chat), it never touches the card.
	code, body := f.do("t1", "POST", "/agents/payouts/runs", msg("door", "email:x@y.test"))
	if code == 202 && body["id"] == r.ID {
		t.Fatalf("a door's message went to the waiting run: %v", body)
	}
	if got, _ := f.runs.Get(ctx, "t1", r.ID); !got.Requirements[0].Answered.IsZero() || !got.Requirements[0].Standing.IsZero() {
		t.Fatalf("a door's message touched the card: %+v", got.Requirements[0])
	}

	code, body = f.do("t1", "POST", "/agents/payouts/runs", msg("member", "ana"))
	f.want(202, code, body, "ana writes while the card waits")
	if body["id"] != r.ID {
		t.Fatalf("ana's message started run %v; want the waiting run %s to go on", body["id"], r.ID)
	}
	got, _ := f.runs.Get(ctx, "t1", r.ID)
	q := got.Requirements[0]
	if !q.Answered.IsZero() || len(q.Result) > 0 || !q.Stands(now) {
		t.Fatalf("the card didn't stand: %+v", q)
	}
	if len(got.Steering) != 1 || !got.Steering[0].Woke || got.Steering[0].Text != "Use the live account, please" || !got.Woken(now) {
		t.Fatalf("the message isn't the run's own, to answer: %+v", got.Steering)
	}
}

// A taf's own question is answered by what its person writes, as before; and a run that waits on a held call too can't
// go on for a message, so the card it waits on is set aside by it, as before.
func TestWritingStillAnswersATafsQuestionAndACardBesideAHold(t *testing.T) {
	for name, reqs := range map[string][]run.Requirement{
		"a taf's question": {{CallID: "s1", Tool: "show", Input: json.RawMessage(`{"type":"ask_owner","id":"which","text":"Which account?"}`), Kind: run.KindCard, Reply: true, Expires: now.Add(run.ReplyWait)}},
		"a card beside a hold": {
			{CallID: "s1", Tool: "show", Input: json.RawMessage(confirmCard), Kind: run.KindCard, Expires: now.Add(run.CardWait)},
			{CallID: "c1", Tool: "stripe_refund", Operation: "op1", Exception: "exc_1", Expires: now.Add(time.Hour)},
		},
	} {
		f := newRunFixture(t)
		f.putAgent("t1", "payouts")
		r := f.waitingOnCard()
		got, _ := f.runs.Get(ctx, "t1", r.ID)
		if _, err := run.Change(ctx, f.runs, got, now, func(n *run.Run) error { n.Requirements = reqs; return nil }); err != nil {
			t.Fatal(err)
		}
		code, body := f.do("t1", "POST", "/agents/payouts/runs", map[string]any{"input": "The live one", "session_id": "s-card", "background": true,
			"requester": map[string]any{"kind": "member", "id": "ana"}})
		f.want(202, code, body, name)
		got, _ = f.runs.Get(ctx, "t1", r.ID)
		var res struct {
			Wrote string `json:"wrote"`
		}
		if err := json.Unmarshal(got.Requirements[0].Result, &res); err != nil || res.Wrote != "The live one" || !got.Requirements[0].Standing.IsZero() {
			t.Errorf("%s: the card recorded %s, standing %v", name, got.Requirements[0].Result, got.Requirements[0].Standing)
		}
	}
}

// An approval card answered "approved" is the owner's word on the card, never
// KIFF's signed approval: a hold KIFF keeps on the same run stays held, and
// the run doesn't go on.
func TestAnApprovalCardNeverStandsInForKIFFsApproval(t *testing.T) {
	f := newRunFixture(t)
	f.putAgent("t1", "payouts")
	r := f.waitingOnCard()
	got, _ := f.runs.Get(ctx, "t1", r.ID)
	if _, err := run.Change(ctx, f.runs, got, now, func(n *run.Run) error {
		n.Requirements = []run.Requirement{
			{CallID: "s2", Tool: "show", Input: json.RawMessage(`{"type":"approval","id":"connect","grant":"grt_1"}`), Kind: run.KindCard, Expires: now.Add(run.CardWait)},
			{CallID: "c1", Tool: "stripe_refund", Operation: "op1", Exception: "exc_1", Expires: now.Add(time.Hour)},
		}
		return nil
	}); err != nil {
		t.Fatal(err)
	}
	code, body := f.do("t1", "POST", "/agents/payouts/runs/"+r.ID+"/cards/connect/answer",
		map[string]any{"answer": "approved", "background": true, "requester": map[string]any{"kind": "member", "id": "ana"}})
	f.want(202, code, body, "the approval card answered")
	got, _ = f.runs.Get(ctx, "t1", r.ID)
	hold := got.Requirements[1]
	if got.Status != run.Paused || !hold.Answered.IsZero() || hold.Answer != "" || len(f.background) != 0 || len(f.runner.execs) != 0 {
		t.Fatalf("the hold moved: status %s, hold %+v, went on %v %v", got.Status, hold, f.background, f.runner.execs)
	}
	code, body = f.do("t1", "POST", "/agents/payouts/runs/"+r.ID+"/continue", nil)
	f.want(409, code, body, "the run still waits for KIFF")
}

const resultCard = `{"type":"result","id":"done","text":"Refunds is ready.","taf":{"agent":"refunds","name":"Refunds","draft":"drf_1","kickoff":"Work the refund queue.","cron":"*/30 * * * *","check":{"tool":"helpdesk_list_open","items":"data","cursor":"created","first":"all"}}}`

// A result is answered by the service that hands the owner over, naming
// itself, and the run records it as that service's answer, never the
// owner's. The person can't answer it, a service can't answer the person's
// cards, and an answer can't name both.
func TestAResultIsAnsweredByTheServiceNeverAsTheOwner(t *testing.T) {
	f := newRunFixture(t)
	f.putAgent("t1", "payouts")
	r := f.waitingOnCard()
	got, _ := f.runs.Get(ctx, "t1", r.ID)
	if _, err := run.Change(ctx, f.runs, got, now, func(n *run.Run) error {
		n.Requirements = append(n.Requirements, run.Requirement{CallID: "s2", Tool: "show", Input: json.RawMessage(resultCard), Kind: run.KindCard, Expires: now.Add(run.CardWait)})
		return nil
	}); err != nil {
		t.Fatal(err)
	}
	result := "/agents/payouts/runs/" + r.ID + "/cards/done/answer"
	ana := map[string]any{"kind": "member", "id": "ana"}
	code, body := f.do("t1", "POST", result, map[string]any{"answer": map[string]any{"taf_id": "taf_9"}, "requester": ana})
	f.want(400, code, body, "the person answering a result")
	code, body = f.do("t1", "POST", result, map[string]any{"answer": map[string]any{"taf_id": "taf_9"}, "requester": ana, "answered_by": "tafs cloud"})
	f.want(400, code, body, "both the person and a service")
	code, body = f.do("t1", "POST", result, map[string]any{"answer": map[string]any{"taf_id": "taf_9"}, "answered_by": "Tafs Cloud!"})
	f.want(400, code, body, "a service name out of shape")
	code, body = f.do("t1", "POST", "/agents/payouts/runs/"+r.ID+"/cards/which/answer", map[string]any{"answer": "test", "answered_by": "tafs cloud"})
	f.want(400, code, body, "a service answering the person's card")

	code, body = f.do("t1", "POST", result, map[string]any{"answer": map[string]any{"taf_id": "taf_9"}, "answered_by": "tafs cloud", "background": true})
	f.want(202, code, body, "tafs cloud's answer")
	got, _ = f.runs.Get(ctx, "t1", r.ID)
	if q := got.Requirements[1]; q.Answered.IsZero() || string(q.Result) != `{"answer":{"taf_id":"taf_9"},"words":"Refunds is set up","answered_by":"tafs cloud"}` {
		t.Fatalf("recorded %+v", q)
	}
	if !got.Requirements[0].Answered.IsZero() || len(f.background) != 0 {
		t.Fatalf("the person's card moved, or the run went on before it was answered: %+v %v", got.Requirements[0], f.background)
	}
	code, body = f.do("t1", "POST", result, map[string]any{"answer": map[string]any{"failed": "x"}, "answered_by": "tafs cloud"})
	f.want(409, code, body, "a second answer")
}

// Invariant: what came of a new taf is said by the service that made it, and a yes or a no by the person whose run it is
// Category: authority
// Attack: the service says yes in the person's place, or the person says that a taf was made
// Refused: 400, and the card goes on waiting; an approval that holds no taf takes nothing from a service
func TestAnApprovalThatHoldsItsTafIsAnsweredWithWhatCameOfIt(t *testing.T) {
	f := newRunFixture(t)
	f.putAgent("t1", "payouts")
	r := f.waitingOnCard()
	got, _ := f.runs.Get(ctx, "t1", r.ID)
	if _, err := run.Change(ctx, f.runs, got, now, func(n *run.Run) error {
		for id, taf := range map[string]string{"whole": `,"taf":{"name":"Refunds","kickoff":"Work the refund queue."}`, "bare": ""} {
			n.Requirements = append(n.Requirements, run.Requirement{CallID: "c-" + id, Tool: "show", Kind: run.KindCard, Expires: now.Add(run.CardWait),
				Input: json.RawMessage(`{"type":"approval","id":"` + id + `","draft":"drf_` + id + `"` + taf + `}`)})
		}
		return nil
	}); err != nil {
		t.Fatal(err)
	}
	ana := map[string]any{"kind": "member", "id": "ana"}
	made := map[string]any{"taf_id": "taf_9"}
	at := func(id string) string { return "/agents/payouts/runs/" + r.ID + "/cards/" + id + "/answer" }
	for what, c := range map[string]struct {
		card string
		body map[string]any
	}{
		"a service says yes":                {"whole", map[string]any{"answer": "approved", "answered_by": "tafs cloud"}},
		"the person says that it's made":    {"whole", map[string]any{"answer": made, "requester": ana}},
		"a service, on one that has no taf": {"bare", map[string]any{"answer": made, "answered_by": "tafs cloud"}},
		"a service's yes, on the same":      {"bare", map[string]any{"answer": "approved", "answered_by": "tafs cloud"}},
	} {
		code, body := f.do("t1", "POST", at(c.card), c.body)
		f.want(400, code, body, what)
	}
	code, body := f.do("t1", "POST", at("whole"), map[string]any{"answer": made, "answered_by": "tafs cloud", "background": true})
	f.want(202, code, body, "the taf made at the yes")
	code, body = f.do("t1", "POST", at("bare"), map[string]any{"answer": "approved", "requester": ana, "background": true})
	f.want(202, code, body, "the person's own yes")
	got, _ = f.runs.Get(ctx, "t1", r.ID)
	for _, q := range got.Requirements {
		if q.CallID == "c-whole" && string(q.Result) != `{"answer":{"taf_id":"taf_9"},"words":"Refunds is set up","answered_by":"tafs cloud"}` {
			t.Errorf("recorded %s", q.Result)
		}
	}
}

// A result's answer says which steps of the plan shown last in its chat aren't finished, so the run doesn't close beside a
// plan that says otherwise. A plan that's finished, or none, adds nothing.
func TestAResultsAnswerSaysWhichStepsOfThePlanAreOpen(t *testing.T) {
	plan := func(steps string) string { return `{"type":"steps","id":"setup","steps":[` + steps + `]}` }
	const done, pending = `{"label":"Connect Fake Vendor","status":"done"}`, `{"label":"Approve Fake Vendor","status":"pending"}`
	for _, c := range []struct {
		name  string
		shown []string
		want  string
	}{
		{"one step left", []string{plan(pending), plan(done + "," + pending), `{"type":"notice","id":"n","text":"Fine"}`},
			`the owner still sees your plan (steps setup) with steps that aren't finished: "Approve Fake Vendor" is pending. Show it again, under the same id, with each step as it stands now, before your closing message.`},
		{"two left", []string{plan(`{"label":"Connect","status":"active"},` + pending)},
			`the owner still sees your plan (steps setup) with steps that aren't finished: "Connect" is active, "Approve Fake Vendor" is pending. Show it again, under the same id, with each step as it stands now, before your closing message.`},
		{"finished since", []string{plan(pending), plan(done + `,{"label":"Try it","status":"skipped"},{"label":"Tell Ana","status":"failed"}`)}, ""},
		{"no plan", nil, ""},
	} {
		f := newRunFixture(t)
		f.putAgent("t1", "payouts")
		r := f.waitingOnCard()
		var events []session.Event
		for i, s := range c.shown {
			events = append(events, session.Event{Run: r.ID, Seq: int64(i + 1), Kind: session.Component, Body: json.RawMessage(s), Time: now})
		}
		if err := f.store.Append(ctx, "t1", "s-card", r.ID, events); err != nil {
			t.Fatal(err)
		}
		got, _ := f.runs.Get(ctx, "t1", r.ID)
		if _, err := run.Change(ctx, f.runs, got, now, func(n *run.Run) error {
			n.Requirements = append(n.Requirements, run.Requirement{CallID: "s2", Tool: "show", Input: json.RawMessage(resultCard), Kind: run.KindCard, Expires: now.Add(run.CardWait)})
			return nil
		}); err != nil {
			t.Fatal(err)
		}
		code, body := f.do("t1", "POST", "/agents/payouts/runs/"+r.ID+"/cards/done/answer", map[string]any{"answer": map[string]any{"taf_id": "taf_9"}, "answered_by": "tafs cloud", "background": true})
		f.want(202, code, body, c.name)
		got, _ = f.runs.Get(ctx, "t1", r.ID)
		var said show.Answered
		if err := json.Unmarshal(got.Requirements[1].Result, &said); err != nil || said.Plan != c.want || said.Words != "Refunds is set up" {
			t.Errorf("%s: %s", c.name, got.Requirements[1].Result)
		}
	}
}

const sizeQuestion = `{"type":"ask_owner","id":"size","text":"Which size did you mean?","options":[{"value":"m","label":"Medium"},{"value":"l","label":"Large"}]}`

// waitingOnQuestion is waitingOnCard with a taf's question in place of the
// confirm: ana's run, waiting in s-card for run.ReplyWait.
func (f *runFixture) waitingOnQuestion() run.Run {
	f.t.Helper()
	r := f.waitingOnCard()
	got, _ := f.runs.Get(ctx, "t1", r.ID)
	next, err := run.Change(ctx, f.runs, got, now, func(n *run.Run) error {
		n.Requirements = []run.Requirement{{CallID: "s1", Tool: "show", Input: json.RawMessage(sizeQuestion), Kind: run.KindCard, Reply: true, Expires: now.Add(run.ReplyWait)}}
		return nil
	})
	if err != nil {
		f.t.Fatal(err)
	}
	return next
}

// A taf's question is answered by the person the run acts for, from the chat
// it waits in. From another session, theirs too, it's refused and nothing is
// recorded; another person's answer is refused as before. Their choice is
// recorded as their own words (wrote), never as data.
func TestAQuestionIsAnsweredOnlyFromItsOwnChat(t *testing.T) {
	f := newRunFixture(t)
	f.putAgent("t1", "payouts")
	r := f.waitingOnQuestion()
	path := "/agents/payouts/runs/" + r.ID + "/cards/size/answer"
	as := func(id, session string, answer any) map[string]any {
		return map[string]any{"answer": answer, "background": true, "session_id": session, "requester": map[string]any{"kind": "member", "id": id}}
	}
	code, body := f.do("t1", "POST", path, as("ana", "s-other", "l"))
	f.want(409, code, body, "ana, from another chat")
	code, body = f.do("t1", "POST", path, as("ana", "", "l"))
	f.want(409, code, body, "ana, naming no chat")
	code, body = f.do("t1", "POST", path, as("luis", "s-card", "l"))
	f.want(404, code, body, "another person, from the run's chat")
	if got, _ := f.runs.Get(ctx, "t1", r.ID); !got.Requirements[0].Answered.IsZero() {
		t.Fatalf("a refused answer was recorded: %+v", got.Requirements[0])
	}

	code, body = f.do("t1", "POST", path, as("ana", "s-card", "l"))
	f.want(202, code, body, "ana, from the run's chat")
	got, _ := f.runs.Get(ctx, "t1", r.ID)
	if q := got.Requirements[0]; q.Answered.IsZero() || string(q.Result) != `{"answer":null,"words":"Large","wrote":"Large"}` {
		t.Fatalf("recorded %s", q.Result)
	}
}

// Writing in another chat while a question waits answers nothing: the
// question waits on, and the message starts its own run there.
func TestWritingInAnotherChatDoesntAnswerAQuestion(t *testing.T) {
	f := newRunFixture(t)
	f.putAgent("t1", "payouts")
	r := f.waitingOnQuestion()
	ana := run.Requester{Kind: run.ByMember, ID: "ana"}
	if err := f.store.Create(ctx, session.Session{ID: "s-other", Tenant: "t1", Agent: "payouts", Kind: session.KindChat, Started: now, Updated: now, Owner: ana.Key()}); err != nil {
		t.Fatal(err)
	}
	msg := func(session string) map[string]any {
		return map[string]any{"input": "Large, please", "session_id": session, "background": true, "requester": map[string]any{"kind": "member", "id": "ana"}}
	}
	code, body := f.do("t1", "POST", "/agents/payouts/runs", msg("s-other"))
	if code == 202 && body["id"] == r.ID {
		t.Fatalf("a message in another chat answered the question: %v", body)
	}
	if got, _ := f.runs.Get(ctx, "t1", r.ID); !got.Requirements[0].Answered.IsZero() {
		t.Fatalf("a message in another chat answered the question: %+v", got.Requirements[0])
	}
	code, body = f.do("t1", "POST", "/agents/payouts/runs", msg("s-card"))
	f.want(202, code, body, "ana writes in the question's chat")
	if body["id"] != r.ID {
		t.Fatalf("ana's message started run %v; want the waiting run %s to go on", body["id"], r.ID)
	}
}

// staleOnce answers the first look at id with stale: the run as it was read before something moved it.
type staleOnce struct {
	run.Runs
	id    string
	stale *run.Run
}

func (s *staleOnce) Get(ctx context.Context, tenant, id string) (run.Run, error) {
	if s.stale != nil && id == s.id {
		r := *s.stale
		s.stale = nil
		return r, nil
	}
	return s.Runs.Get(ctx, tenant, id)
}

// A second message, read while the first was waking the run, isn't taken as the answer of the card that stands: the
// card is answered by nobody, and the message is a run's message as any other.
func TestASecondMessageInARaceAnswersNoCard(t *testing.T) {
	f := newRunFixture(t)
	f.putAgent("t1", "payouts")
	r := f.waitingOnCard()
	stale, _ := f.runs.Get(ctx, "t1", r.ID)
	if _, _, err := run.Stand(ctx, f.runs, "t1", r.ID, "is it done?", "", run.Requester{Kind: run.ByMember, ID: "ana"}, now); err != nil {
		t.Fatal(err)
	}
	if _, err := run.Claim(ctx, f.runs, "t1", r.ID, "claim-1", now.Add(time.Minute), now); err != nil {
		t.Fatal(err)
	}
	f.server.Runs = &staleOnce{Runs: f.runs, id: r.ID, stale: &stale}
	code, body := f.do("t1", "POST", "/agents/payouts/runs", map[string]any{"input": "and the other one?", "session_id": "s-card", "background": true,
		"requester": map[string]any{"kind": "member", "id": "ana"}})
	if code >= 500 {
		t.Fatalf("the second message: %d %v", code, body)
	}
	got, _ := f.runs.Get(ctx, "t1", r.ID)
	if q := got.Requirements[0]; !q.Answered.IsZero() || len(q.Result) > 0 {
		t.Errorf("the second message answered the card: %+v", q)
	}
}

// A run whose messages are full says so to the next one: it's never a run of its own, and the card stands as it was.
func TestAMessageToAFullRunIsRefused(t *testing.T) {
	f := newRunFixture(t)
	f.putAgent("t1", "payouts")
	r := f.waitingOnCard()
	got, _ := f.runs.Get(ctx, "t1", r.ID)
	if _, err := run.Change(ctx, f.runs, got, now, func(n *run.Run) error {
		for i := range run.MaxSteering {
			n.Steering = append(n.Steering, run.Steering{Text: fmt.Sprint("note ", i), At: now})
		}
		return nil
	}); err != nil {
		t.Fatal(err)
	}
	code, body := f.do("t1", "POST", "/agents/payouts/runs", map[string]any{"input": "is it done?", "session_id": "s-card", "background": true,
		"requester": map[string]any{"kind": "member", "id": "ana"}})
	f.want(409, code, body, "a full run")
	if body["error"] != "steering_full" || len(f.runner.starts) != 0 {
		t.Errorf("a full run: %v, starts %d", body, len(f.runner.starts))
	}
	if got, _ := f.runs.Get(ctx, "t1", r.ID); !got.Requirements[0].Standing.IsZero() || !got.Requirements[0].Answered.IsZero() {
		t.Errorf("the card: %+v", got.Requirements[0])
	}
}

// A taf's own question is answered by what its person writes, though another card of the run came first.
func TestATafsQuestionIsAnsweredThoughACardCameFirst(t *testing.T) {
	f := newRunFixture(t)
	f.putAgent("t1", "payouts")
	r := f.waitingOnCard()
	got, _ := f.runs.Get(ctx, "t1", r.ID)
	if _, err := run.Change(ctx, f.runs, got, now, func(n *run.Run) error {
		n.Requirements = append(n.Requirements, run.Requirement{CallID: "s2", Tool: "show", Input: json.RawMessage(`{"type":"ask_owner","id":"which","text":"Which account?"}`), Kind: run.KindCard, Reply: true, Expires: now.Add(run.ReplyWait)})
		return nil
	}); err != nil {
		t.Fatal(err)
	}
	code, body := f.do("t1", "POST", "/agents/payouts/runs", map[string]any{"input": "The live one", "session_id": "s-card", "background": true,
		"requester": map[string]any{"kind": "member", "id": "ana"}})
	f.want(202, code, body, "the answer to the question")
	got, _ = f.runs.Get(ctx, "t1", r.ID)
	var res struct {
		Wrote string `json:"wrote"`
	}
	if err := json.Unmarshal(got.Requirements[1].Result, &res); err != nil || res.Wrote != "The live one" || !got.Requirements[0].Answered.IsZero() {
		t.Errorf("the question recorded %s; the first card %+v", got.Requirements[1].Result, got.Requirements[0])
	}
}
