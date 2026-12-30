package server_test

import (
	"context"
	"encoding/json"
	"reflect"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/kiff/agents/run"
	"github.com/kiff/agents/server"
)

// member is what a person's message carries besides its words.
func member(id, input, session string, more map[string]any) map[string]any {
	b := map[string]any{"input": input, "background": true, "joins": true, "requester": map[string]any{"kind": "member", "id": id}}
	if session != "" {
		b["session_id"] = session
	}
	for k, v := range more {
		b[k] = v
	}
	return b
}

// Invariant: a chat has one run of its person at work
// Category: concurrency
// Attack: a person sends two lines in a row, and two agents answer in one chat, each drawing its own card
// Refused: the second goes into the run the first one started, and its answer says so
func TestASecondLineGoesIntoTheRunAtWork(t *testing.T) {
	f := newRunFixture(t)
	f.putAgent("t1", "payouts")
	const path = "/agents/payouts/runs"
	code, first := f.do("t1", "POST", path, member("ana", "make it 100", "", map[string]any{"dedup_key": "m1"}))
	f.want(202, code, first, "the first line")
	id, chat := first["id"].(string), first["session"].(string)

	code, second := f.do("t1", "POST", path, member("ana", "and by card", chat, map[string]any{"dedup_key": "m2", "said": "and by card"}))
	f.want(202, code, second, "the second")
	if second["id"] != id || second["joined"] != true || first["joined"] != nil {
		t.Fatalf("the second line started %v, joined %v; want it in %s", second["id"], second["joined"], id)
	}
	got, _ := f.runs.Get(ctx, "t1", id)
	if len(got.Steering) != 1 || got.Steering[0].Text != "and by card" || got.Steering[0].Said != "and by card" || got.Steering[0].Requester.ID != "ana" {
		t.Fatalf("the run holds %+v", got.Steering)
	}
	// Sent again: the same run, and the line once. Another line of the same key is a client's mistake.
	code, again := f.do("t1", "POST", path, member("ana", "and by card", chat, map[string]any{"dedup_key": "m2"}))
	f.want(202, code, again, "sent again")
	if got, _ = f.runs.Get(ctx, "t1", id); again["id"] != id || again["joined"] != true || len(got.Steering) != 1 {
		t.Fatalf("sent again: %v, %d lines", again["id"], len(got.Steering))
	}
	code, body := f.do("t1", "POST", path, member("ana", "something else", chat, map[string]any{"dedup_key": "m2"}))
	f.want(409, code, body, "the same key, other words")

	// It ends without having read the line: sent again, it was never read, so it starts a run.
	f.ends(id)
	code, next := f.do("t1", "POST", path, member("ana", "and by card", chat, map[string]any{"dedup_key": "m2"}))
	f.want(202, code, next, "sent on once the run ended")
	if next["id"] == id || next["joined"] != nil || next["session"] != chat {
		t.Fatalf("sent on: %v, joined %v", next["id"], next["joined"])
	}
}

// ends takes a pending run to its end.
func (f *runFixture) ends(id string) run.Run {
	f.t.Helper()
	r, err := run.Claim(ctx, f.runs, "t1", id, "i1", now.Add(time.Hour), now)
	if err == nil {
		r, err = run.Change(ctx, f.runs, r, now, func(n *run.Run) error { n.Status = run.Completed; return nil })
	}
	if err != nil {
		f.t.Fatal(err)
	}
	return r
}

// together is runs whose chat is read by n messages before any of them goes on: at once, and not by luck.
type together struct {
	run.Runs
	first sync.WaitGroup
	left  atomic.Int32
}

func (r *together) ChatRun(ctx context.Context, tenant, session string) (string, error) {
	id, err := r.Runs.ChatRun(ctx, tenant, session)
	if r.left.Add(-1) >= 0 {
		r.first.Done()
		r.first.Wait()
	}
	return id, err
}

// Lines sent at once: one starts the run, whoever wins, and the others are in it. What KIFF held for the runs that never
// came is let go.
func TestLinesSentAtOnceHaveOneRun(t *testing.T) {
	f := newRunFixture(t)
	f.putAgent("t1", "payouts")
	code, before := f.do("t1", "POST", "/agents/payouts/runs", member("ana", "hello", "", nil))
	f.want(202, code, before, "the chat")
	chat := before["session"].(string)
	f.ends(before["id"].(string))
	lines := []string{"one", "two", "three", "four"}
	ids := make([]any, len(lines))
	atOnce := &together{Runs: f.runs}
	atOnce.first.Add(len(lines))
	atOnce.left.Store(int32(len(lines)))
	f.server.Runs = atOnce
	f.restart()
	var all sync.WaitGroup
	for i, line := range lines {
		all.Go(func() {
			code, body := f.do("t1", "POST", "/agents/payouts/runs", member("ana", line, chat, map[string]any{"dedup_key": line}))
			if code != 202 {
				t.Errorf("%s: %d %v", line, code, body)
			}
			ids[i] = body["id"]
		})
	}
	all.Wait()
	got, err := f.runs.Get(ctx, "t1", ids[0].(string))
	if err != nil {
		t.Fatal(err)
	}
	read := []string{got.Input}
	for _, m := range got.Steering {
		read = append(read, m.Text)
	}
	slices.Sort(read)
	if len(slices.Compact(slices.Clone(ids))) != 1 || !slices.Equal(read, []string{"four", "one", "three", "two"}) {
		t.Fatalf("runs %v, the first holds %v", ids, read)
	}
	if active, _ := f.runs.CountActive(ctx, "t1"); active != 1 {
		t.Fatalf("%d runs at work in one chat", active)
	}
	if len(f.runner.letGo) != len(lines)-1 || slices.Contains(f.runner.letGo, got.ID) {
		t.Fatalf("let go %v; want the three that never came", f.runner.letGo)
	}
}

// Whose line goes in, and into what: only the run's own person's, while somebody is on it by its own record. A door's, a
// run asked to stop, one its claimant left dead, a paused one, and a caller that doesn't know the answer get a run of
// their own, as before.
func TestWhatDoesntJoin(t *testing.T) {
	for name, c := range map[string]struct {
		change func(*run.Run)
		more   map[string]any
		joined bool
	}{
		"a run at work":                       {func(n *run.Run) { n.Status, n.Lease = run.Running, now.Add(time.Minute) }, nil, true},
		"one its claimant left dead":          {func(n *run.Run) { n.Status, n.Lease = run.Running, now.Add(-time.Minute) }, nil, false},
		"one nobody claimed in its time":      {func(n *run.Run) { n.Wait = now.Add(-time.Second) }, nil, false},
		"one asked to stop":                   {func(n *run.Run) { n.Cancel = true }, nil, false},
		"a caller that doesn't know the word": {func(*run.Run) {}, map[string]any{"joins": false}, false},
	} {
		t.Run(name, func(t *testing.T) {
			f := newRunFixture(t)
			f.putAgent("t1", "payouts")
			code, first := f.do("t1", "POST", "/agents/payouts/runs", member("ana", "one", "", nil))
			f.want(202, code, first, "the first line")
			id := first["id"].(string)
			r, _ := f.runs.Get(ctx, "t1", id)
			if _, err := run.Change(ctx, f.runs, r, now, func(n *run.Run) error { c.change(n); return nil }); err != nil {
				t.Fatal(err)
			}
			code, second := f.do("t1", "POST", "/agents/payouts/runs", member("ana", "two", first["session"].(string), c.more))
			f.want(202, code, second, "the second")
			if (second["id"] == id) != c.joined || (second["joined"] == true) != c.joined || second["after"] != nil {
				t.Fatalf("into %v (joined %v, after %v); the first is %s", second["id"], second["joined"], second["after"], id)
			}
		})
	}
	f := newRunFixture(t)
	f.putAgent("t1", "payouts")
	_, first := f.do("t1", "POST", "/agents/payouts/runs", member("ana", "one", "", nil))
	id, chat := first["id"].(string), first["session"].(string)
	code, body := f.do("t1", "POST", "/agents/payouts/runs", member("bo", "two", chat, nil))
	if code == 202 {
		t.Fatalf("another person's line was taken in ana's chat: %v", body)
	}
	if got, _ := f.runs.Get(ctx, "t1", id); len(got.Steering) != 0 {
		t.Fatalf("her run holds %+v", got.Steering)
	}
}

// What a run at work can't take waits for it: what the person had open, and words past what it holds. A line after that
// goes into the one that waits, so the chat reads them in their order.
func TestWhatCantJoinWaitsItsTurn(t *testing.T) {
	f := newRunFixture(t)
	f.putAgent("t1", "payouts")
	const path = "/agents/payouts/runs"
	_, first := f.do("t1", "POST", path, member("ana", "one", "", nil))
	id, chat := first["id"].(string), first["session"].(string)
	handed := len(f.background)
	code, page := f.do("t1", "POST", path, member("ana", "what's this?", chat, map[string]any{"aside": "a page", "aside_tools": []string{}}))
	f.want(202, code, page, "a line with a page")
	if page["id"] == id || page["after"] != id || page["joined"] != nil || len(f.background) != handed {
		t.Fatalf("a line with a page: %v after %v, joined %v, handed on %d more", page["id"], page["after"], page["joined"], len(f.background)-handed)
	}
	code, third := f.do("t1", "POST", path, member("ana", "and then?", chat, nil))
	f.want(202, code, third, "a line after it")
	if third["id"] != page["id"] || third["joined"] != true {
		t.Fatalf("a line after it went into %v, joined %v; want %v", third["id"], third["joined"], page["id"])
	}

	g := newRunFixture(t)
	g.putAgent("t1", "payouts")
	_, first = g.do("t1", "POST", path, member("ana", "one", "", nil))
	if _, _, err := run.SteerSaid(ctx, g.runs, "t1", first["id"].(string), strings.Repeat("m", run.MaxSteeringBytes-5), "", "", run.Requester{Kind: run.ByMember, ID: "ana"}, now); err != nil {
		t.Fatal(err)
	}
	code, over := g.do("t1", "POST", path, member("ana", "one too many", first["session"].(string), nil))
	g.want(202, code, over, "past what a run holds")
	if over["after"] != first["id"] {
		t.Fatalf("past what a run holds: after %v", over["after"])
	}
}

// A line streamed while a run works streams that run from there, and says that it joined.
func TestAStreamedLineFollowsTheRunItJoined(t *testing.T) {
	f := newRunFixture(t)
	f.putAgent("t1", "payouts")
	_, first := f.do("t1", "POST", "/agents/payouts/runs", member("ana", "one", "", nil))
	id, chat := first["id"].(string), first["session"].(string)
	go func() {
		for {
			if r, _ := f.runs.Get(ctx, "t1", id); len(r.Steering) > 0 {
				f.ends(id)
				return
			}
			time.Sleep(time.Millisecond)
		}
	}()
	code, events := f.stream("t1", "POST", "/agents/payouts/runs", `{"input":"two","joins":true,"session_id":"`+chat+`","requester":{"kind":"member","id":"ana"}}`)
	if code != 200 || len(events) < 2 || events[0].name != "run" || events[0].data["id"] != id || events[0].data["joined"] != true || events[len(events)-1].name != "end" {
		t.Fatalf("%d %+v", code, events)
	}
}

// Invariant: joining gives a line to its own person's run, and nothing else
// Category: authority
// Attack: a line goes into a door's run in the same chat, or is sent by somebody who lost the agent since; "yes" typed while a
// card or a held call waits stands for the tap; or a second line starts the run's counts again
// Refused: a door's run takes none, the account is asked again at each line, a paused run isn't at work, and a line changes
// nothing of the run but what was written to it
func TestJoiningGivesALineAndNothingMore(t *testing.T) {
	const path = "/agents/payouts/runs"
	begun := func(t *testing.T) (*runFixture, run.Run) {
		f := newRunFixture(t)
		f.putAgent("t1", "payouts")
		code, first := f.do("t1", "POST", path, member("ana", "one", "", nil))
		f.want(202, code, first, "the first line")
		r, _ := f.runs.Get(ctx, "t1", first["id"].(string))
		return f, r
	}

	f, r := begun(t)
	r, err := run.Change(ctx, f.runs, r, now, func(n *run.Run) error {
		n.Status, n.Lease, n.Cost, n.Turns, n.Sent = run.Running, now.Add(time.Minute), 1200, 3, 2
		n.Tally = map[string]run.Tally{"stripe_refund": {Sent: 2}}
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
	code, body := f.do("t1", "POST", path, member("ana", "yes", r.Session, nil))
	f.want(202, code, body, "a second line")
	got, _ := f.runs.Get(ctx, "t1", r.ID)
	if body["joined"] != true || len(got.Steering) != 1 {
		t.Fatalf("joined %v, holds %+v", body["joined"], got.Steering)
	}
	got.Steering, got.Version, got.Updated = r.Steering, r.Version, r.Updated
	if !reflect.DeepEqual(got, r) {
		t.Errorf("the line changed more than what was written:\n%+v\nwas\n%+v", got, r)
	}

	// Asked again at each line.
	f.server.Access = func(context.Context, string, string, string) (run.Access, error) { return run.Access{}, nil }
	f.restart()
	code, body = f.do("t1", "POST", path, member("ana", "and this", r.Session, nil))
	f.want(403, code, body, "somebody who lost the agent")
	if got, _ = f.runs.Get(ctx, "t1", r.ID); len(got.Steering) != 1 {
		t.Errorf("their line was taken: %+v", got.Steering)
	}

	// Held for its owner's tap: a line is a run of its own beside it, and the call is still held.
	f, r = begun(t)
	if _, err = run.Change(ctx, f.runs, r, now, func(n *run.Run) error {
		n.Status = run.Running
		n.Lease = now.Add(time.Minute)
		return nil
	}); err != nil {
		t.Fatal(err)
	}
	r, _ = f.runs.Get(ctx, "t1", r.ID)
	if _, err = run.Change(ctx, f.runs, r, now, func(n *run.Run) error {
		n.Status = run.Paused
		n.Requirements = []run.Requirement{{CallID: "c1", Tool: "stripe_refund", Operation: "op1", Exception: "exc_1", Expires: now.Add(time.Hour)}}
		return nil
	}); err != nil {
		t.Fatal(err)
	}
	code, body = f.do("t1", "POST", path, member("ana", "yes", r.Session, nil))
	f.want(202, code, body, "yes, typed")
	if got, _ = f.runs.Get(ctx, "t1", r.ID); body["id"] == r.ID || body["joined"] != nil || got.Status != run.Paused || got.Requirements[0].Resolved(now) || len(got.Steering) != 0 {
		t.Errorf("a yes typed while a call is held: into %v, and it stands %+v", body["id"], got)
	}

	// Another member's run as the chat's: no route puts one there, since a chat is its owner's alone, and her line still
	// goes into no run but her own.
	f, r = begun(t)
	f.ends(r.ID)
	bos := run.New("t1", "payouts", r.Session, run.ByOwner, "bo's", now)
	bos.Requester = run.Requester{Kind: run.ByMember, ID: "bo"}
	if err := f.runs.CreateInChat(ctx, bos, r.ID); err != nil {
		t.Fatal(err)
	}
	code, body = f.do("t1", "POST", path, member("ana", "two", r.Session, nil))
	f.want(202, code, body, "beside another member's")
	if got, _ = f.runs.Get(ctx, "t1", bos.ID); body["id"] == bos.ID || body["joined"] != nil || !got.AtWork(now) || len(got.Steering) != 0 {
		t.Errorf("her line went into another member's run: %v, joined %v, holds %+v", body["id"], body["joined"], got.Steering)
	}

	// A door's run at work in her chat isn't hers.
	f, r = begun(t)
	f.ends(r.ID)
	door := run.New("t1", "payouts", r.Session, run.ByOwner, "from a door", now)
	door.Requester, door.Source = run.Requester{Kind: "door", ID: "thread-1"}, "email"
	if err := f.runs.Create(ctx, door); err != nil {
		t.Fatal(err)
	}
	code, body = f.do("t1", "POST", path, member("ana", "two", r.Session, nil))
	f.want(202, code, body, "beside a door's")
	if got, _ = f.runs.Get(ctx, "t1", door.ID); body["id"] == door.ID || len(got.Steering) != 0 {
		t.Errorf("her line went into a door's run: %v, %+v", body["id"], got.Steering)
	}
}

// "yes" typed while a card waits goes to the run that waits, as before, and as words of the person's own: never the card's
// answer. Under a question or an approval the card stands, answered by nobody, and the run goes on for the message: a
// message is never an answer to an approval, whatever it says.
func TestAYesTypedUnderACardIsWords(t *testing.T) {
	for typ, input := range map[string]string{
		"a question":  `{"type":"confirm","id":"c","text":"Go on?","options":[{"value":"y","label":"Yes"},{"value":"n","label":"No"}]}`,
		"an approval": `{"type":"approval","id":"connect","grant":"grt_1"}`,
	} {
		f := newRunFixture(t)
		f.putAgent("t1", "payouts")
		r := f.waitingOnCard()
		if _, err := run.Change(ctx, f.runs, r, now, func(n *run.Run) error { n.Requirements[0].Input = json.RawMessage(input); return nil }); err != nil {
			t.Fatal(err)
		}
		code, body := f.do("t1", "POST", "/agents/payouts/runs", member("ana", "yes", r.Session, nil))
		f.want(202, code, body, typ)
		got, _ := f.runs.Get(ctx, "t1", r.ID)
		if q := got.Requirements[0]; body["id"] != r.ID || !q.Answered.IsZero() || len(q.Result) > 0 || !q.Stands(now) ||
			len(got.Steering) != 1 || got.Steering[0].Text != "yes" || !got.Steering[0].Woke {
			t.Errorf("under %s: into %v, the card %+v, the messages %+v", typ, body["id"], q, got.Steering)
		}
	}
}

// between is runs where something happens between two looks: once, as the run of id is asked for and isn't there yet.
type between struct {
	run.Runs
	id    string
	asked func()
}

func (b *between) Get(ctx context.Context, tenant, id string) (run.Run, error) {
	r, err := b.Runs.Get(ctx, tenant, id)
	if f := b.asked; f != nil && id == b.id && err != nil {
		b.asked = nil
		f()
	}
	return r, err
}

// One message that arrives twice at once is one run and no line: the second send looks for its run before the first has
// stored it, and finds it as the chat's.
func TestOneMessageTwiceAtOnceIsReadOnce(t *testing.T) {
	f := newRunFixture(t)
	f.putAgent("t1", "payouts")
	const path = "/agents/payouts/runs"
	_, before := f.do("t1", "POST", path, member("ana", "hello", "", nil))
	chat := before["session"].(string)
	f.ends(before["id"].(string))
	send := func() (int, map[string]any) {
		return f.do("t1", "POST", path, member("ana", "make it 100", chat, map[string]any{"dedup_key": "m1"}))
	}
	var first map[string]any
	b := &between{Runs: f.runs, id: server.RequestRunID("t1", "payouts", "m1")}
	b.asked = func() { _, first = send() }
	f.server.Runs = b
	f.restart()
	code, second := send()
	f.want(200, code, second, "the second send")
	got, err := f.runs.Get(ctx, "t1", b.id)
	if err != nil || first["id"] != b.id || second["id"] != b.id || second["joined"] != nil || len(got.Steering) != 0 {
		t.Fatalf("the message is run %v and %v (joined %v), whose input is %q and lines %+v; %v", first["id"], second["id"], second["joined"], got.Input, got.Steering, err)
	}
	if active, _ := f.runs.CountActive(ctx, "t1"); active != 1 {
		t.Fatalf("%d runs at work", active)
	}
}

// firstToChat has another of ana's messages become the chat's run as one is about to.
type firstToChat struct {
	run.Runs
	once sync.Once
}

func (b *firstToChat) CreateInChat(ctx context.Context, r run.Run, was string) error {
	b.once.Do(func() {
		other := run.New(r.Tenant, r.Agent, r.Session, run.ByOwner, "another", now)
		other.Requester = r.Requester
		_ = b.Runs.CreateInChat(ctx, other, was)
	})
	return b.Runs.CreateInChat(ctx, r, was)
}

// What KIFF holds under a message's name is let go when it will have no run: refused the line for good, as well as taken.
func TestMoneyHeldForAMessageRefusedIsLetGo(t *testing.T) {
	f := newRunFixture(t)
	f.putAgent("t1", "payouts")
	const path = "/agents/payouts/runs"
	_, before := f.do("t1", "POST", path, member("ana", "hello", "", nil))
	f.ends(before["id"].(string))
	f.runner.inChat = &firstToChat{Runs: f.runs}
	f.server.Access = func(context.Context, string, string, string) (run.Access, error) { return run.Access{}, nil }
	f.restart()
	code, body := f.do("t1", "POST", path, member("ana", "two", before["session"].(string), map[string]any{"dedup_key": "m2"}))
	f.want(403, code, body, "somebody who lost the agent as another message came")
	if want := []string{server.RequestRunID("t1", "payouts", "m2")}; !slices.Equal(f.runner.letGo, want) {
		t.Fatalf("let go %v, want %v", f.runner.letGo, want)
	}
}
