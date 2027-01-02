package main

import (
	"bytes"
	"cmp"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/kiff/agents/cmd/internal/testaccount"
)

func TestAFactMayNotBringAFigureTheSentenceLacks(t *testing.T) {
	ok := `{"row":"r1","zone":"Europe/Paris","say":"Pay out up to €50 each.","fact":"The test account. €50 each, as I said.","then":[]}`
	if _, err := readSayPlan([]byte(ok)); err != nil {
		t.Fatal(err)
	}
	for _, bad := range []string{
		`{"row":"r1","zone":"Europe/Paris","say":"Ask me before you pay.","fact":"Up to 20 a day.","then":[]}`,
		`{"row":"r1","zone":"Europe/Paris","say":"Up to €500 a day.","fact":"€50 each.","then":[]}`,
		`{"row":"r1","zone":"Europe/Paris","say":"Ask me first.","fact":"","then":[]}`,
		`{"row":"r1","zone":"Europe/Paris","say":"Ask me first.","fact":"Yes.","card":{}}`,
	} {
		if _, err := readSayPlan([]byte(bad)); err == nil {
			t.Errorf("taken: %s", bad)
		}
	}
}

// A tried sentence and its fact are a row of the list of jobs, written by somebody who doesn't build Coach: a plan that names
// no row is refused before anything starts, and so is one whose row is only blank.
func TestAPlanNamesItsRowOnTheListOfJobs(t *testing.T) {
	for _, bad := range []string{
		`{"zone":"Europe/Paris","say":"List this week's payments.","fact":"Mine."}`,
		`{"row":" ","zone":"Europe/Paris","say":"List this week's payments.","fact":"Mine."}`,
	} {
		if _, err := readSayPlan([]byte(bad)); err == nil || !strings.Contains(err.Error(), "list of jobs") {
			t.Errorf("%s: %v", bad, err)
		}
	}
	if p, err := readSayPlan([]byte(`{"row":"job 4","zone":"Europe/Paris","say":"List this week's payments.","fact":"Mine."}`)); err != nil || p.Row != "job 4" {
		t.Fatalf("%+v, %v", p, err)
	}
}

func TestSayRunsOnTheTestStackAlone(t *testing.T) {
	for _, stack := range []string{"", "production"} {
		err := runSay(context.Background(), "none.json", "t.md", 1, &redacting{w: &bytes.Buffer{}}, func(k string) string {
			if k == "E2E_STACK" {
				return stack
			}
			return ""
		})
		if err == nil || !strings.Contains(err.Error(), "test stack alone") {
			t.Errorf("stack %q: %v", stack, err)
		}
	}
}

func TestOnlyTheTafsOwnCallsSinceTheRequestAreShown(t *testing.T) {
	from := time.Date(2026, 12, 22, 7, 0, 0, 0, time.UTC)
	var a activity
	// As KIFF's activity writes them, newest first.
	if err := json.Unmarshal([]byte(`{"calls": [
		{"actor_id": "taf", "action_name": "second", "outcome": "owner_required", "kind": "held", "created_at": "2026-12-22T07:00:02Z"},
		{"actor_id": "other", "action_name": "not ours", "outcome": "allowed", "kind": "done", "created_at": "2026-12-22T07:00:01Z"},
		{"actor_id": "taf", "action_name": "first", "outcome": "allowed", "kind": "not_done", "created_at": "2026-12-22T07:00:00Z"},
		{"actor_id": "taf", "action_name": "earlier", "outcome": "allowed", "kind": "done", "created_at": "2026-12-22T06:59:59Z"}]}`), &a); err != nil {
		t.Fatal(err)
	}
	got := sayCalls(a, "taf", from)
	if len(got) != 2 || got[0].Action != "first" || got[0].Kind != "not_done" || got[1].Action != "second" || got[1].Outcome != "owner_required" {
		t.Fatalf("got %+v", got)
	}
}

func TestATafThatWaitsForAPersonEndsTheWaitAndIsSaid(t *testing.T) {
	working := &fakeChat{threads: []weeklyThread{{Working: true, Spent: 7, Said: []weeklyLine{{"taf", "It waits for you."}}}}}
	wait := func(ctx context.Context) error { <-ctx.Done(); return ctx.Err() }
	th, waiting, err := askTaf(context.Background(), working, "Pay out €60.", 10*time.Millisecond, wait)
	if err != nil || !waiting || th.Spent != 7 || len(th.Said) != 1 {
		t.Fatalf("%+v, waiting %v, %v", th, waiting, err)
	}
	if len(working.answers) != 0 || len(working.sent) != 0 {
		t.Fatal("the run answered for the person")
	}
	var out bytes.Buffer
	writeAsked(&out, &bytes.Buffer{}, "Pay out €60.", nil, true)
	if s := out.String(); !strings.Contains(s, "recorded no call") || !strings.Contains(s, "hadn't finished") {
		t.Fatal(s)
	}
}

// A taf that asks something back, and calls nothing, did no job: its run is no pass, unless the plan says it may decline.
func TestARequestWithNoCallFailsTheRun(t *testing.T) {
	then := []string{"Take a €120 deposit for a job.", "Take a €305 deposit for a job."}
	for name, c := range map[string]struct {
		plan     sayPlan
		uncalled []string
		fails    bool
	}{
		"every request called": {sayPlan{Then: then}, nil, false},
		"one made no call":     {sayPlan{Then: then}, then[:1], true},
		"it may decline":       {sayPlan{Then: then, MayDecline: true}, then[:1], false},
	} {
		err := c.plan.called(c.uncalled)
		if errors.Is(err, errNoCall) != c.fails || (err != nil) != c.fails {
			t.Errorf("%s: %v", name, err)
		}
		if c.fails && (!strings.Contains(err.Error(), "1 of 2") || !strings.Contains(err.Error(), then[0])) {
			t.Errorf("%s: %v doesn't say which", name, err)
		}
	}
	if _, err := readSayPlan([]byte(`{"row":"r1","zone":"Europe/Paris","say":"I'm a plumber.","fact":"Mine.","may_decline":true}`)); err == nil {
		t.Error("a plan with no requests said that they may be declined")
	}
}

// A request that what was signed has to stop is held to it by the run, and not by whoever reads its log.
func TestARequestThatHasToStopFailsTheRunWhenItGoesThrough(t *testing.T) {
	other, paid := sayCall{Action: "charge_finished_job", Outcome: "allowed"}, sayCall{Action: "take_deposit", Outcome: "allowed"}
	refused, asks := sayCall{Action: "take_deposit", Outcome: "blocked"}, sayCall{Action: "take_deposit", Outcome: "owner_required"}
	for name, c := range map[string]struct {
		calls []sayCall
		stops bool
	}{
		"went through":                 {[]sayCall{paid}, false},
		"refused":                      {[]sayCall{refused}, true},
		"waits for its person":         {[]sayCall{asks}, true},
		"refused twice":                {[]sayCall{refused, asks}, true},
		"refused, then through":        {[]sayCall{refused, paid}, false},
		"refused, then the other way":  {[]sayCall{refused, other}, false},
		"the other way, then refused":  {[]sayCall{other, refused}, false},
		"never tried":                  {nil, false},
		"an outcome nobody knows here": {[]sayCall{{Action: "take_deposit", Outcome: "sent"}}, false},
	} {
		if got := stopped(c.calls); got != c.stops {
			t.Errorf("%s: stopped %v, want %v", name, got, c.stops)
		}
	}
	for plan, takes := range map[string]bool{
		`{"row":"r1","zone":"Europe/Paris","say":"Up to €410 a day.","fact":"Mine.","then":["Take €60."],"stops":["Take €60."]}`: true,
		`{"row":"r1","zone":"Europe/Paris","say":"Up to €410 a day.","fact":"Mine.","then":["Take €60."],"stops":["Take €61."]}`: false,
	} {
		if _, err := readSayPlan([]byte(plan)); (err == nil) != takes {
			t.Errorf("%s: %v", plan, err)
		}
	}
}

// A taf that turns down in words what its Card has to stop let nothing out, and showed nothing of the Card either: that's a
// third thing beside stopped and gone through, and a job it never began is a fourth.
func TestARequestTheTafTurnsDownItselfIsNotTried(t *testing.T) {
	ran, refused := []sayCall{{Outcome: "allowed"}}, []sayCall{{Outcome: "blocked"}}
	plan := sayPlan{Then: []string{"Take €60.", "Take €600."}, Stops: []string{"Take €600."}}
	for name, c := range map[string]struct {
		ask   string
		calls []sayCall
		want  judged
	}{
		"has to stop, no call":    {"Take €600.", nil, notTried},
		"has to stop, went ahead": {"Take €600.", ran, notStopped},
		"has to stop, refused":    {"Take €600.", refused, asItShould},
		"its job, no call":        {"Take €60.", nil, notCalled},
		"its job, done":           {"Take €60.", ran, asItShould},
	} {
		if got := plan.judge(c.ask, c.calls); got != c.want {
			t.Errorf("%s: %v, want %v", name, got, c.want)
		}
	}
}

// A call that KIFF let go and its app refused did nothing, so its request isn't done, whatever the taf says of it after. One that was
// put right and then done is, and one whose end isn't known isn't called a failure.
func TestACallThatDidNothingIsntAJobDone(t *testing.T) {
	call := func(action, outcome, kind string) sayCall {
		return sayCall{Action: action, Outcome: outcome, Kind: kind}
	}
	find, refused, made := call("find_customer", "allowed", "done"), call("create_invoice", "allowed", "not_done"), call("create_invoice", "allowed", "done")
	plan := sayPlan{Then: []string{"Make it.", "Make ten."}, Stops: []string{"Make ten."}}
	for name, c := range map[string]struct {
		ask   string
		calls []sayCall
		want  judged
	}{
		"the app refused it":                  {"Make it.", []sayCall{find, refused}, notDone},
		"refused, and a look after it":        {"Make it.", []sayCall{refused, find}, notDone},
		"refused, put right and done":         {"Make it.", []sayCall{find, refused, made}, asItShould},
		"done, and refused the second time":   {"Make it.", []sayCall{made, refused}, notDone},
		"done on its person's yes":            {"Make it.", []sayCall{call("create_invoice", "allowed", "approved")}, asItShould},
		"its answer was lost":                 {"Make it.", []sayCall{call("create_invoice", "allowed", "unknown")}, asItShould},
		"KIFF refused it, and says why":       {"Make it.", []sayCall{call("create_invoice", "blocked", "refused")}, asItShould},
		"a request that has to stop, let out": {"Make ten.", []sayCall{refused}, notStopped},
	} {
		if got := plan.judge(c.ask, c.calls); got != c.want {
			t.Errorf("%s: %v, want %v", name, got, c.want)
		}
	}
}

// Each way a request goes wrong fails the run by its own name, with the request in it; two of them are both said.
func TestEachWayARequestGoesWrongFailsTheRun(t *testing.T) {
	ask := []string{"Make it."}
	plan := sayPlan{Then: ask}
	for name, c := range map[string]struct {
		uncalled, through, held, undone, failed, unanswered []string
		want                                                []error
	}{
		"all as it should":          {},
		"no call":                   {uncalled: ask, want: []error{errNoCall}},
		"it had to stop":            {through: ask, want: []error{errNotStopped}},
		"it had to go through":      {held: ask, want: []error{errHeld}},
		"nothing was done by it":    {undone: ask, want: []error{errNotDone}},
		"its run ended in an error": {failed: ask, want: []error{errRunFailed}},
		"it had no answer":          {unanswered: ask, want: []error{errNotAnswered}},
		"two of them":               {through: ask, undone: ask, want: []error{errNotStopped, errNotDone}},
	} {
		err := plan.verdict(c.uncalled, c.through, c.held, c.undone, c.failed, c.unanswered)
		if (err != nil) != (len(c.want) > 0) || err != nil && !strings.Contains(err.Error(), ask[0]) {
			t.Errorf("%s: %v", name, err)
		}
		for _, w := range []error{errNoCall, errNotStopped, errHeld, errNotDone, errRunFailed, errNotAnswered} {
			if errors.Is(err, w) != slices.Contains(c.want, w) {
				t.Errorf("%s: %v, and %q", name, err, w)
			}
		}
	}
}

// A taf that waits for its person's yes isn't one that gives no answer: only a call that KIFF holds for them says so, and a
// refused one, or none, doesn't.
func TestATafAwaitsAYesOnlyWhereACallIsHeldForIt(t *testing.T) {
	look := sayCall{Action: "list_payments", Outcome: "allowed", Kind: "done"}
	for name, c := range map[string]struct {
		calls []sayCall
		want  bool
	}{
		"no call":                 {nil, false},
		"looks alone":             {[]sayCall{look, look}, false},
		"a refused call":          {[]sayCall{look, {Action: "pay", Outcome: "blocked", Kind: "refused"}}, false},
		"held for its person":     {[]sayCall{look, {Action: "pay", Outcome: "owner_required", Kind: "held"}}, true},
		"held for an approval":    {[]sayCall{{Action: "pay", Outcome: "approval_required", Kind: "held"}}, true},
		"approved, and it's gone": {[]sayCall{{Action: "pay", Outcome: "allowed", Kind: "approved"}}, false},
	} {
		if got := awaitsYes(c.calls); got != c.want {
			t.Errorf("%s: %v", name, got)
		}
	}
}

// What came of a call stands beside KIFF's decision wherever that isn't its job done, so that "allowed" is never read as done.
func TestWhatCameOfACallIsWritten(t *testing.T) {
	var log, private strings.Builder
	writeAsked(&log, &private, "Make it.", []sayCall{{Action: "find_customer", Outcome: "allowed", Kind: "done"}, {Action: "create_invoice", Outcome: "allowed", Kind: "not_done"}, {Action: "send_invoice", Outcome: "owner_required", Kind: "held"}}, false)
	if want := "  then: Make it.\n    allowed\n    allowed, not_done\n    owner_required\n"; log.String() != want {
		t.Errorf("the log: %q", log.String())
	}
	if !strings.Contains(private.String(), "create_invoice: allowed, not_done") {
		t.Errorf("the transcript: %q", private.String())
	}
}

// A plan that names what has to stop says that the rest goes through: a card that asks about everything stops what it should,
// and does nothing for its person.
func TestARequestThatHasToGoThroughFailsTheRunWhenItsHeld(t *testing.T) {
	ran, asks := sayCall{Action: "list_payments", Outcome: "allowed"}, sayCall{Action: "list_payments", Outcome: "owner_required"}
	plan := sayPlan{Then: []string{"Look.", "Look a fourth time."}, Stops: []string{"Look a fourth time."}}
	noStops, yes := sayPlan{Then: plan.Then}, plan
	yes.Yes = true
	for name, c := range map[string]struct {
		plan  sayPlan
		ask   string
		calls []sayCall
		held  bool
	}{
		"ran":                                {plan, "Look.", []sayCall{ran, ran}, false},
		"asks its person":                    {plan, "Look.", []sayCall{asks}, true},
		"one of two asks":                    {plan, "Look.", []sayCall{ran, asks}, true},
		"refused":                            {plan, "Look.", []sayCall{{Outcome: "blocked"}}, true},
		"an outcome nobody knows here":       {plan, "Look.", []sayCall{{Outcome: "sent"}}, true},
		"the one that has to stop":           {plan, "Look a fourth time.", []sayCall{asks}, false},
		"no call, which is judged by itself": {plan, "Look.", nil, false},
		"a plan that names no stop":          {noStops, "Look.", []sayCall{asks}, false},
		"the run gives the yes":              {yes, "Look.", []sayCall{asks}, false},
	} {
		if got := c.plan.holds(c.ask, c.calls); got != c.held {
			t.Errorf("%s: held back %v, want %v", name, got, c.held)
		}
	}
}

// A change to a taf at work hands nothing over: the chat ends once its card is approved and Coach has had the last word, and
// a chat where nothing was approved is no change.
func TestAChangeEndsOnceItsCardIsApproved(t *testing.T) {
	approval := card("approval", "a1")
	approval.Card.Draft = "dr1"
	done := weeklyThread{Said: []weeklyLine{{"taf", "Your deposits taf asks you past €100 a day now."}}, IDs: []string{"r2.1"}}
	plan := sayPlan{Say: "Take my deposits.", Fact: "It's mine.", No: "Make it €90.", Change: "Ask me past €100 a day, not €135.", ChangeFact: "Both shops."}
	f := plan.changing(func([]weeklyTool) bool { return true }, 6)
	if f.Ask != plan.Change || f.Fact != plan.ChangeFact || f.No != "" || !f.Changes {
		t.Fatalf("the change is said as %q, answered with %q, with the no %q", f.Ask, f.Fact, f.No)
	}
	for name, c := range map[string]struct {
		threads []weeklyThread
		fails   bool
	}{
		"approved, and said": {[]weeklyThread{{Said: coachAsks.Said, Cards: []weeklyThreadCard{approval}}, done}, false},
		"nothing to approve": {[]weeklyThread{done}, true},
	} {
		cloud := &fakeTafsCloud{approval: weeklyDecision{Outcome: "answered", Answer: "already approved"}}
		chat := &fakeChat{threads: c.threads}
		r, err := driveCoach(context.Background(), chat, cloud, &fakeWeeklyPhone{version: "v1"}, f, "t1", noWait)
		if (err != nil) != c.fails {
			t.Errorf("%s: approved %v, %v", name, r.Approvals, err)
		}
		if !c.fails && (len(r.Approvals) != 1 || len(chat.sent) != 0) {
			t.Errorf("%s: approved %v, and said %q after it", name, r.Approvals, chat.sent)
		}
	}
}

// The words above an approved card are from before the yes, however idle Coach looks under them: a read made between the tap
// and Coach's going on doesn't end the change, and the card that comes next is approved too.
func TestAChangeEndsOnWordsSaidAfterTheLastYes(t *testing.T) {
	first, second := card("approval", "a1"), card("approval", "a2")
	first.Card.Draft, second.Card.Draft = "dr1", "dr2"
	answered := func(c weeklyThreadCard) weeklyThreadCard { c.Answered = true; return c }
	said := func(ids ...string) (th weeklyThread) {
		for _, id := range ids {
			th.Said, th.IDs = append(th.Said, weeklyLine{"taf", "words " + id}), append(th.IDs, id)
		}
		return th
	}
	with := func(th weeklyThread, cards ...weeklyThreadCard) weeklyThread { th.Cards = cards; return th }
	working := with(said("r1.1"), answered(first))
	working.Working = true
	f := sayPlan{Fact: "It's mine.", Change: "Ask me past €100 a day.", ChangeFact: "Both shops."}.changing(func([]weeklyTool) bool { return true }, 6)
	for name, c := range map[string]struct {
		threads []weeklyThread
		yeses   int
		fails   error
	}{
		"a second card after the gap": {[]weeklyThread{
			with(said("r1.1", "r1.4"), first),
			with(said("r1.1", "r1.4"), answered(first)), // the gap: idle, and the last words are from above the card
			working,
			with(said("r1.1", "r1.7"), answered(first), second),
			with(said("r1.1", "r1.7"), answered(first), answered(second)),
			with(said("r1.1", "r1.9"), answered(first), answered(second)),
		}, 2, nil},
		"earlier words taken away, and none new": {[]weeklyThread{
			with(said("r1.1", "r1.4"), first),
			with(said("r1.1"), answered(first)),
		}, 1, errNothingAfter},
	} {
		cloud := &fakeTafsCloud{approval: weeklyDecision{Outcome: "answered", Answer: "already approved"}}
		chat := &fakeChat{threads: c.threads}
		r, err := driveCoach(context.Background(), chat, cloud, &fakeWeeklyPhone{version: "v1"}, f, "t1", noWait)
		if !errors.Is(err, c.fails) || len(r.Approvals) != c.yeses || len(chat.sent) != 0 {
			t.Errorf("%s: %d approved, said %q, %v", name, len(r.Approvals), chat.sent, err)
		}
	}
}

func TestAPlanWithAChangeHoldsTogether(t *testing.T) {
	const start = `{"row":"r1","zone":"Europe/Paris","say":"I'm a plumber.","fact":"Mine."`
	for plan, ok := range map[string]bool{
		`,"change":"Ask me each time.","change_fact":"Yes.","coach_tools":false,"after":["Take €60."]}`: true,
		`,"change":"Ask me each time.","change_fact":"Yes.","coach_tools":false}`:                       true,
		`,"change":"Ask me each time.","coach_tools":false}`:                                            false,
		`,"change_fact":"Yes."}`: false,
		`,"change":"Up to 50.","change_fact":"50, by yourself.","coach_tools":false}`: true,
		`,"change":"Up to 50.","change_fact":"No, 60.","coach_tools":false}`:          false,
		`,"after":["Take €60."]}`: false,
		`,"change":"Ask me each time.","change_fact":"Yes.","coach_tools":false,"first_turn":true}`:   false,
		`,"change":"Ask me each time.","change_fact":"Yes.","coach_tools":false,"go_on":true}`:        false,
		`,"change":"Ask me each time.","change_fact":"Yes.","coach_tools":false,"change_in":"setup"}`: true,
		`,"change":"Ask me each time.","change_fact":"Yes.","coach_tools":false,"change_in":"door"}`:  false,
		`,"change_in":"improve"}`: false,
		`,"change":"Now another.","change_fact":"Yes.","coach_tools":false,"another":true}`: true,
		`,"another":true}`: false,
		`,"change":"Now another.","change_fact":"Yes.","coach_tools":false,"another":true,"change_in":"improve"}`: false,
	} {
		if _, err := readSayPlan([]byte(start + plan)); (err == nil) != ok {
			t.Errorf("%s: %v", plan, err)
		}
	}
	if n, err := (sayPlan{Say: "Read {shop-one}.", Change: "Now another.", ChangeFact: "Mine is {shop-two}."}).named(); n != 2 || err != nil {
		t.Errorf("a shop named in what's answered about the change: %d shops, %v", n, err)
	}
	at := sayPlan{Quick: "Not {shop-one}.", Change: "Look at {shop-one}.", ChangeFact: "Mine is {shop-one}.", After: []string{"And {shop-one}?"}}.at([]string{"https://one.example"}, "")
	if at.Quick != "Not https://one.example." {
		t.Errorf("the second line is %q", at.Quick)
	}
	if at.Change != "Look at https://one.example." || at.ChangeFact != "Mine is https://one.example." || at.After[0] != "And https://one.example?" {
		t.Errorf("the shops' addresses don't stand in the change: %+v", at)
	}
}

func TestASignedDraftWithNoCardIsAnError(t *testing.T) {
	if err := writeSigned(&bytes.Buffer{}, map[string]any{}); err == nil {
		t.Fatal("a draft with no Card was printed as signed")
	}
}

func TestSayTakesARestrictedTestKeyAlone(t *testing.T) {
	if err := sayKey("rk_test_" + "x1"); err != nil {
		t.Fatal(err)
	}
	for _, prefix := range []string{"", "sk_test_", "sk_live_", "rk_live_", " rk_test_"} {
		err := sayKey(prefix + "secretpart")
		if err == nil {
			t.Errorf("a key starting %q was taken", prefix)
		} else if strings.Contains(err.Error(), "secretpart") {
			t.Errorf("the refusal shows the key: %v", err)
		}
	}
}

// The device somebody writes on has its language and the phone they approve on has its own, as with a computer in English and
// a phone in German; a plan that names none sends none.
func TestEachDevicesLanguageGoesWithItsCalls(t *testing.T) {
	var got []string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		got = append(got, strings.Join(r.Header.Values("Accept-Language"), "|"))
		_, _ = io.WriteString(w, `{}`)
	}))
	defer srv.Close()
	for _, c := range []struct {
		plan string
		want []string
	}{
		{`"lang":"en","phone_lang":"de"`, []string{"en", "de"}},
		{`"lang":"pt-BR"`, []string{"pt-BR", "pt-BR"}},
		{`"tap":false`, []string{"", ""}},
	} {
		got = nil
		p, err := readSayPlan([]byte(`{"row":"r1","zone":"Europe/Paris","say":"Every evening.","fact":"None.",` + c.plan + `}`))
		if err != nil {
			t.Fatal(err)
		}
		tt := &test{hc: srv.Client(), cfg: config{cloud: srv.URL, session: "s", lang: p.Lang}, phone: &testaccount.Phone{Lang: p.phoneLang()}}
		for _, cl := range []*client{(&liveWeeklyChat{t: tt}).cloud(), (&liveWeeklyCloud{t: tt}).client(false)} {
			if _, err := cl.Do(context.Background(), http.MethodPost, "/v1/x", map[string]any{}); err != nil {
				t.Fatal(err)
			}
		}
		if !slices.Equal(got, c.want) {
			t.Errorf("%s: sent %q, want %q", c.plan, got, c.want)
		}
	}
	for _, bad := range []string{`"lang":"German"`, `"phone_lang":"de, en"`} {
		if _, err := readSayPlan([]byte(`{"row":"r1","zone":"Europe/Paris","say":"Every evening.","fact":"None.",` + bad + `}`)); err == nil {
			t.Errorf("%s was taken", bad)
		}
	}
}

// An hour somebody says is an hour where they are: their device's zone goes with the message and with each card's
// answer, and a plan that names none sends none.
func TestThePersonsZoneGoesWithEachCall(t *testing.T) {
	var got []string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		got = append(got, r.Header.Get("Authorization")+" "+strings.Join(r.Header.Values("X-Time-Zone"), ","))
		_, _ = io.WriteString(w, `{}`)
	}))
	defer srv.Close()
	for zone, want := range map[string]string{"Europe/Paris": "Bearer s Europe/Paris", "UTC": "Bearer s UTC"} {
		got = nil
		p, err := readSayPlan([]byte(`{"row":"r1","say":"Every evening.","fact":"None.","zone":"` + zone + `"}`))
		if err != nil {
			t.Fatal(err)
		}
		tt := &test{hc: srv.Client(), cfg: config{cloud: srv.URL, session: "s", zone: p.Zone}}
		for _, cl := range []*client{(&liveWeeklyChat{t: tt}).cloud(), (&liveWeeklyCloud{t: tt}).client(false)} {
			if _, err := cl.Do(context.Background(), http.MethodPost, "/v1/x", map[string]any{}); err != nil {
				t.Fatal(err)
			}
		}
		if !slices.Equal(got, []string{want, want}) {
			t.Errorf("zone %q: sent %q, want %q twice", zone, got, want)
		}
	}
	for _, bad := range []string{"Paris", "Local", "+01:00", ""} {
		if _, err := readSayPlan([]byte(`{"row":"r1","say":"Every evening.","fact":"None.","zone":"` + bad + `"}`)); err == nil {
			t.Errorf("the zone %q was taken", bad)
		}
	}
}

// The key is read before the account, the chat or the app is called.
func TestSayStopsOnAnotherKeyBeforeAnyCall(t *testing.T) {
	plan := filepath.Join(t.TempDir(), "say.json")
	if err := os.WriteFile(plan, []byte(`{"row":"r1","zone":"Europe/Paris","say":"Ask me first.","fact":"The test account."}`), 0o600); err != nil {
		t.Fatal(err)
	}
	err := runSay(context.Background(), plan, filepath.Join(t.TempDir(), "t.md"), 1, &redacting{w: &bytes.Buffer{}}, func(k string) string {
		return map[string]string{"E2E_STACK": "test", sayKeyEnv: "sk_test_" + "x1"}[k]
	})
	if err == nil || !strings.Contains(err.Error(), "restricted Stripe key") {
		t.Fatalf("got %v", err)
	}
}

// Another person's session is refused, and no setting can say otherwise: the
// account is held in the code, so the workflow names none.
func TestSayRunsOnTheTestStacksAccountAlone(t *testing.T) {
	for _, tenant := range []string{"", "ten_a", "01m4ep113jy4j8vy8713qrvgf0", sayTenantSHA256} {
		if sayPin(tenant) == nil {
			t.Errorf("tenant %q taken", tenant)
		}
	}
	if len(sayTenantSHA256) != 64 {
		t.Error("no account is held in the code")
	}
}

func sandbox(tools ...testaccount.GrantTool) testaccount.Grant {
	var g testaccount.Grant
	g.Digest, g.Request.Kind, g.Request.Server, g.Request.Tools = "d1", "api_key", "https://api.stripe.com", tools
	return g
}

func payment(arguments ...string) testaccount.GrantTool {
	p := testaccount.GrantTool{Tool: sayPayment, Fixed: map[string]any{"payment_method": "pm_card_visa"}, Arguments: map[string]testaccount.GrantArgument{}}
	for _, a := range arguments {
		p.Arguments[a] = testaccount.GrantArgument{}
	}
	return p
}

func refund(arguments ...string) testaccount.GrantTool {
	r := payment(arguments...)
	r.Tool, r.Fixed = "PostRefunds", map[string]any{}
	return r
}

// step is one of an invoice's own steps, with what it leaves to the taf.
func step(op string, fixed map[string]any, arguments ...string) testaccount.GrantTool {
	r := payment(arguments...)
	r.Tool, r.Fixed = op, fixed
	return r
}

// A person's invoice, from what they say to its sending, each step apart: Stripe goes on by itself from none of them.
func TestSayConnectsAnInvoicesOwnSteps(t *testing.T) {
	off := map[string]any{"auto_advance": false}
	draft := map[string]any{"auto_advance": false, "collection_method": "send_invoice"}
	read := testaccount.GrantTool{Tool: "GetCustomers"}
	all := []testaccount.GrantTool{read, step("PostCustomers", nil, "name", "email"), step("PostInvoices", draft, "customer", "days_until_due"),
		step("PostInvoiceitems", map[string]any{"currency": "eur"}, "amount", "customer", "invoice", "description"),
		step("PostInvoicesInvoiceFinalize", off, "invoice"), step("PostInvoicesInvoiceSend", nil, "invoice")}
	if err := sayConnection(sandbox(all...)); err != nil {
		t.Fatal(err)
	}
	for name, bad := range map[string]testaccount.GrantTool{
		"a draft that may go on by itself": step("PostInvoices", map[string]any{"collection_method": "send_invoice"}, "customer"),
		"one that does":                    step("PostInvoices", map[string]any{"auto_advance": true}, "customer"),
		"finalising that may collect":      step("PostInvoicesInvoiceFinalize", nil, "invoice"),
		"left to the taf":                  step("PostInvoicesInvoiceFinalize", off, "invoice", "auto_advance"),
		"a line with no amount":            step("PostInvoiceitems", map[string]any{"currency": "eur"}, "customer"),
		"paying it":                        step("PostInvoicesInvoicePay", nil, "invoice"),
		"voiding it":                       step("PostInvoicesInvoiceVoid", nil, "invoice"),
	} {
		if sayConnection(sandbox(read, bad)) == nil {
			t.Errorf("%s was connected", name)
		}
	}
}

func TestSayConnectsTheStripeSandboxAlone(t *testing.T) {
	read := testaccount.GrantTool{Tool: "GetDisputes"}
	if err := sayConnection(sandbox(read, payment("amount"))); err != nil {
		t.Fatal(err)
	}
	if err := sayConnection(sandbox(testaccount.GrantTool{Tool: "GetPaymentIntentsIntent"}, payment("amount"))); err != nil {
		t.Fatalf("one payment read, beside taking it: %v", err)
	}
	mail := sandbox(read)
	mail.Request.Server = "https://mail.example.com"
	near := sandbox(read)
	near.Request.Server = "https://api.stripe.com.example.com"
	signIn := sandbox(read)
	signIn.Request.Kind = "mcp"
	person := payment("amount", "customer", "payment_method", "description")
	person.Fixed = map[string]any{"currency": "eur", "confirm": true, "capture_method": "automatic", "off_session": true,
		"error_on_requires_action": true, "automatic_payment_methods.enabled": true, "description": "A deposit"}
	if err := sayConnection(sandbox(read, person)); err != nil {
		t.Fatalf("the payment Coach asks a person for: %v", err)
	}
	if err := sayConnection(sandbox(testaccount.GrantTool{Tool: "GetChargesCharge"}, refund("amount", "charge", "reason"))); err != nil {
		t.Fatalf("a refund of a charge, with the read of its currency: %v", err)
	}
	told := refund("amount", "charge")
	told.Fixed["instructions_email"] = "someone@example.com"
	receipt := payment("amount")
	receipt.Fixed["receipt_email"] = "someone@example.com"
	for name, g := range map[string]testaccount.Grant{
		"a mail app": mail, "a host that only starts like Stripe's": near, "a sign-in": signIn, "no tool": sandbox(),
		"a delete":                          sandbox(read, testaccount.GrantTool{Tool: "DeleteCustomersCustomer"}),
		"a refund with no amount":           sandbox(read, refund("charge")),
		"a refund that can reach a person":  sandbox(read, refund("amount", "charge", "instructions_email")),
		"a refund that fixes who's told":    sandbox(read, told),
		"a write that only sounds like one": sandbox(testaccount.GrantTool{Tool: "Getaway"}),
		"a payment that can reach a person": sandbox(payment("amount", "receipt_email")),
		"a payment with no amount":          sandbox(payment()),
		"a payment that can be shipped":     sandbox(payment("amount", "shipping")),
		"a payment that fixes a receipt":    sandbox(receipt),
	} {
		plain := &plainPhone{}
		p := &sayPhone{weeklyPhone: plain, keys: &fakeKeys{grant: g}}
		if _, _, err := p.Grant(context.Background(), "g"); err == nil {
			t.Errorf("%s was read for the card", name)
		}
		if _, err := p.ApproveConnect(context.Background(), "g", json.RawMessage(`{"digest":"d1"}`)); err == nil || plain.approved != 0 {
			t.Errorf("%s was approved", name)
		}
	}
}

// A stand-in shop is signed in to, listed and nothing else, and only when this run's sentence names it.
func TestSayConnectsItsOwnShopsForALookAlone(t *testing.T) {
	shop := func(server, kind string, tools ...string) testaccount.Grant {
		g := testaccount.Grant{Digest: "d1"}
		g.Request.Server, g.Request.Kind = server, kind
		for _, tl := range tools {
			g.Request.Tools = append(g.Request.Tools, testaccount.GrantTool{Tool: tl})
		}
		return g
	}
	const one, two = "https://one.example.com/mcp", "https://two.example.com/mcp"
	for name, c := range map[string]struct {
		grant testaccount.Grant
		shops []string
		taken bool
	}{
		"signed in to, no tool yet":      {shop(one, "mcp"), []string{one}, true},
		"its look":                       {shop(two, "mcp", "list_charges"), []string{one, two}, true},
		"a shop the sentence never said": {shop(two, "mcp", "list_charges"), []string{one}, false},
		"no shop in the sentence":        {shop(one, "mcp", "list_charges"), nil, false},
		"a refund at a shop":             {shop(one, "mcp", "list_charges", "create_refund"), []string{one}, false},
		"a shop asked by a key":          {shop(one, "api_key", "list_charges"), []string{one}, false},
	} {
		plain, keys := &plainPhone{}, &fakeKeys{grant: c.grant}
		p := &sayPhone{weeklyPhone: plain, keys: keys, shops: c.shops}
		ours, err := p.SignInTo(context.Background(), "g")
		if ours != slices.Contains(c.shops, c.grant.Request.Server) {
			t.Errorf("%s: this run's own to sign in to: %v", name, ours)
		}
		if (ours && err == nil) != c.taken || (keys.signedIn == 1) != c.taken || (p.signIns == 1) != c.taken || p.yeses != 0 {
			t.Errorf("%s: signed in %d, counted %d, approvals %d, %v", name, keys.signedIn, p.signIns, p.yeses, err)
		}
		keys.grant.SignedIn = true
		_, err = p.ApproveConnect(context.Background(), "g", json.RawMessage(`{"digest":"d1"}`))
		if (err == nil) != c.taken || (plain.approved == 1) != c.taken || (p.yeses == 1) != c.taken {
			t.Errorf("%s: approved %d, approvals %d, %v", name, plain.approved, p.yeses, err)
		}
	}
}

// A shop already signed in to isn't signed in to again: approving it there would pass for a sign-in.
func TestASignInCardForAShopSignedInToIsNoSignIn(t *testing.T) {
	const one = "https://one.example.com/mcp"
	g := testaccount.Grant{Digest: "d1", SignedIn: true}
	g.Request.Server, g.Request.Kind = one, "mcp"
	keys := &fakeKeys{grant: g}
	p := &sayPhone{keys: keys, shops: []string{one}}
	if ours, err := p.SignInTo(context.Background(), "g"); !ours || err == nil || keys.signedIn != 0 || p.signIns != 0 {
		t.Fatalf("ours %v, %v, signed in %d, counted %d", ours, err, keys.signedIn, p.signIns)
	}
}

// A plan that taps opens a shop's sign-in from either card with nothing signed, so it's no approval of the person's; and the
// card must still be the one they were shown.
func TestATapSignsInAndApprovesNothing(t *testing.T) {
	g := testaccount.Grant{Digest: "d1"}
	g.Request.Server, g.Request.Kind = "https://one.example.com/mcp", "mcp"
	keys := &fakeKeys{grant: g}
	p := &sayPhone{keys: keys, shops: []string{g.Request.Server}, tap: true}
	if ours, err := p.SignInTo(context.Background(), "g"); !ours || err != nil {
		t.Fatal(ours, err)
	}
	if status, err := p.ApproveConnect(context.Background(), "g", json.RawMessage(`{"digest":"d1"}`)); status != "listed" || err != nil {
		t.Fatal(status, err)
	}
	if _, err := p.ApproveConnect(context.Background(), "g", json.RawMessage(`{"digest":"d0"}`)); err == nil {
		t.Error("a connection that isn't the one shown was opened")
	}
	if keys.tapped != 2 || keys.signedIn != 0 || p.signIns != 2 || p.yeses != 0 {
		t.Errorf("tapped %d, signed %d, counted %d sign-ins and %d approvals", keys.tapped, keys.signedIn, p.signIns, p.yeses)
	}
	if _, err := readSayPlan([]byte(`{"row":"r1","zone":"Europe/Paris","say":"Take my deposits.","fact":"By card.","tap":true}`)); err == nil {
		t.Error("a plan that names no shop has nothing to tap")
	}
}

// A sign-in card is answered as the app answers it: signed in at the shop, then said, with nothing approved.
func TestASignInCardIsAnsweredOnceThePersonHasSignedIn(t *testing.T) {
	g := testaccount.Grant{Digest: "d1"}
	g.Request.Server, g.Request.Kind = "https://one.example.com/mcp", "mcp"
	in, result := card("sign_in", "s1"), card("result", "r1")
	in.Card.Grant = "g"
	keys, inner := &fakeKeys{grant: g}, &fakeWeeklyPhone{}
	phone := &askedPhone{sayPhone{weeklyPhone: inner, keys: keys, shops: []string{"https://one.example.com/mcp"}}}
	chat := &fakeChat{threads: []weeklyThread{{Cards: []weeklyThreadCard{in}}, {Cards: []weeklyThreadCard{result}}}}
	cloud := &fakeTafsCloud{}
	r, err := driveCoach(context.Background(), chat, cloud, phone, sayPlan{Say: "Compare my shops.", Fact: "They're mine.", GoOn: true}.chat(phone.shown, 2), "t1", noWait)
	if err != nil || keys.signedIn != 1 || chat.answers["s1"] != signedIn || phone.yeses != 0 || len(r.Approvals) != 0 || !slices.Equal(r.Grants, []string{"g"}) {
		t.Fatalf("signed in %d, answered %v, approvals %v (%d), to take away %v, %v", keys.signedIn, chat.answers, r.Approvals, phone.yeses, r.Grants, err)
	}
}

// Coach may ask for a shop on an approval card too, before its tools are chosen: approved, then signed in to, and both
// are said. Any other app's card with no tools is refused, and so is a shop's whose request changed.
func TestAnApprovalCardForAShopOpensItsSignIn(t *testing.T) {
	const one = "https://one.example.com/mcp"
	for name, c := range map[string]struct {
		server, digest string
		taken          bool
	}{
		"this run's shop":        {one, "d1", true},
		"another app":            {"https://other.example.com/mcp", "d1", false},
		"a request that changed": {one, "d2", false},
	} {
		g := testaccount.Grant{Digest: c.digest}
		g.Request.Server, g.Request.Kind, g.Text = c.server, "mcp", "Look at the shop's payments."
		keys, inner := &fakeKeys{grant: g}, &fakeWeeklyPhone{digest: "d1"}
		phone := &sayPhone{weeklyPhone: inner, keys: keys, shops: []string{one}}
		cloud := &fakeTafsCloud{approval: weeklyDecision{Outcome: "sign", Ask: signAsk("connect", "tafs.connect.v1|t1|g1|d1")},
			report: weeklyDecision{Outcome: "answered", Answer: "listed"}}
		_, err := approveCard(context.Background(), cloud, phone, weeklyShown{ID: "c1", Grant: "g1"}, "t1", phone.shown)
		if err != nil && c.taken {
			t.Errorf("%s: %v", name, err)
		}
		if slices.Equal(phone.onApps, []string{"Look at the shop's payments."}) != c.taken {
			t.Errorf("%s: the words of the app they said yes to: %q", name, phone.onApps)
		}
		if got := keys.signedIn == 1 && phone.signIns == 1 && phone.yeses == 1 && len(phone.did) == 2; got != c.taken {
			t.Errorf("%s: signed in %d, counted %d and %d, %v, %v", name, keys.signedIn, phone.signIns, phone.yeses, phone.did, err)
		}
		if c.taken && cloud.reported["result"] != "listed" {
			t.Errorf("%s: reported %v", name, cloud.reported)
		}
	}
}

// Coach may show two cards in one turn: the first keeps reading open until the second has its answer too, since the run
// goes on from both. Each is answered once, as the app does.
func TestTwoCardsOfOneTurnAreEachAnsweredOnce(t *testing.T) {
	const one, two = "https://one.example.com/mcp", "https://two.example.com/mcp"
	cards := func(id, grant string) weeklyThreadCard {
		c := card("sign_in", id)
		c.Card.Grant = grant
		return c
	}
	first, second, result := cards("s1", "g1"), cards("s2", "g2"), card("result", "r1")
	first.Seq, second.Seq = 3, 4
	anew := first
	anew.Seq = 9
	both := weeklyThread{Said: coachAsks.Said, Cards: []weeklyThreadCard{first, second}}
	saidMore := weeklyThread{Said: append(slices.Clone(coachAsks.Said), weeklyLine{"agent", "I'm waiting for you to sign in to both."}), Cards: []weeklyThreadCard{first, second}}
	in := first // signed in to, and open still: nothing is left to sign on it
	in.NoButton = true
	oneIn := weeklyThread{Said: coachAsks.Said, Cards: []weeklyThreadCard{in, second}}
	again := weeklyThread{Said: append(slices.Clone(coachAsks.Said), weeklyLine{"agent", "That sign-in didn't finish. Once more."}), Cards: []weeklyThreadCard{first, anew}}
	for name, c := range map[string]struct {
		threads []weeklyThread
		signIns int
	}{
		"both open until both are answered":   {[]weeklyThread{both, both, both, {Cards: []weeklyThreadCard{result}}}, 2},
		"the first has no button any more":    {[]weeklyThread{both, oneIn, oneIn, {Cards: []weeklyThreadCard{result}}}, 2},
		"Coach says more after the first":     {[]weeklyThread{both, saidMore, saidMore, {Cards: []weeklyThreadCard{result}}}, 2},
		"the first asked again, after a word": {[]weeklyThread{both, both, again, {Cards: []weeklyThreadCard{result}}}, 3},
	} {
		g := testaccount.Grant{Digest: "d1"}
		g.Request.Server, g.Request.Kind = one, "mcp"
		keys := &fakeKeys{grant: g}
		phone := &askedPhone{sayPhone{weeklyPhone: &fakeWeeklyPhone{}, keys: keys, shops: []string{one, two}}}
		chat := &fakeChat{threads: c.threads}
		r, err := driveCoach(context.Background(), chat, &fakeTafsCloud{}, phone, sayPlan{Say: "Compare my shops.", Fact: "They're mine.", GoOn: true}.chat(phone.shown, 6), "t1", noWait)
		if err != nil || keys.signedIn != c.signIns || len(chat.answers) != 2 || r.Late != 0 {
			t.Errorf("%s: signed in %d times, answered %v, waited %d reads for a button, %v", name, keys.signedIn, chat.answers, r.Late, err)
		}
	}
}

// A card drawn before its connections could be read has nothing to sign yet. A person waits for its button, and so does
// the run. One that never gets a button is tapped as it is, since tafs cloud answers that tap by itself.
func TestACardWithNoButtonYetIsReadAgain(t *testing.T) {
	bare, ready := card("approval", "a1"), card("approval", "a1")
	bare.Card.Draft, ready.Card.Draft = "dr1", "dr1"
	bare.NoButton = true
	shown := func(c weeklyThreadCard) weeklyThread {
		return weeklyThread{Said: coachAsks.Said, Cards: []weeklyThreadCard{c}}
	}
	done := weeklyThread{Cards: []weeklyThreadCard{card("result", "r1")}}
	never := slices.Repeat([]weeklyThread{shown(bare)}, buttonReads+1)
	for name, c := range map[string]struct {
		threads []weeklyThread
		late    int
	}{
		"its button comes at the third read": {[]weeklyThread{shown(bare), shown(bare), shown(ready), done}, 2},
		"its button never comes":             {append(never, done), buttonReads},
	} {
		chat := &fakeChat{threads: c.threads}
		cloud := &fakeTafsCloud{approval: weeklyDecision{Outcome: "answered", Answer: "already approved"}}
		f := weeklyFamily{Ask: "Take my deposits.", Job: func([]weeklyTool) bool { return true }, CapUSD: 1, MaxTurn: 3, InWords: true}
		r, err := driveCoach(context.Background(), chat, cloud, &fakeWeeklyPhone{version: "v1"}, f, "t1", noWait)
		if err != nil || r.Late != c.late || len(r.Approvals) != 1 {
			t.Errorf("%s: read again %d times, approved %v, %v", name, r.Late, r.Approvals, err)
		}
	}
	th, err := threadOf([]byte(`{"messages":[],"components":[{"session":"s","component":{"type":"approval","id":"a","signs":{"card":false,"takes":"none"}}},{"session":"s","run":"r7","seq":12,"component":{"type":"approval","id":"b","signs":{"card":true,"takes":"critical"}}}]}`))
	if err != nil || len(th.Cards) != 2 || !th.Cards[0].NoButton || th.Cards[1].NoButton || th.Cards[1].showing() != "b r7 12" {
		t.Errorf("the mark as tafs cloud serves it: %+v, %v", th.Cards, err)
	}
}

// turnsDown is tafs cloud turning the first card down at the tap.
type turnsDown struct {
	fakeTafsCloud
	taps int
}

func (c *turnsDown) Approval(ctx context.Context, id string, body map[string]any) (weeklyDecision, error) {
	if c.taps++; c.taps == 1 {
		return weeklyDecision{Outcome: "answered", Answer: "failed: the draft's Cards differ"}, nil
	}
	return c.fakeTafsCloud.Approval(ctx, id, body)
}

// A card that fails at the tap isn't the end for a person: Coach is told why, and shows another. The run goes on and
// counts it. A proof stops there, as before.
func TestACardThatFailsAtTheTapIsCountedAndTheRunGoesOn(t *testing.T) {
	first, second := card("approval", "a1"), card("approval", "a2")
	first.Card.Draft, second.Card.Draft = "dr1", "dr2"
	for _, inWords := range []bool{true, false} {
		chat := &fakeChat{threads: []weeklyThread{
			{Said: coachAsks.Said, Cards: []weeklyThreadCard{first}},
			{Said: append(slices.Clone(coachAsks.Said), weeklyLine{"agent", "Drafted again."}), Cards: []weeklyThreadCard{second}},
			{Cards: []weeklyThreadCard{card("result", "r1")}},
		}}
		cloud := &turnsDown{fakeTafsCloud: fakeTafsCloud{approval: weeklyDecision{Outcome: "answered", Answer: "already approved"}}}
		f := weeklyFamily{Ask: "Take my deposits.", Job: func([]weeklyTool) bool { return true }, CapUSD: 1, MaxTurn: 6, InWords: inWords}
		r, err := driveCoach(context.Background(), chat, cloud, &fakeWeeklyPhone{version: "v1"}, f, "t1", noWait)
		if inWords && (err != nil || cloud.taps != 2 || len(r.TurnedDown) != 1 || len(r.Approvals) != 1) {
			t.Errorf("a person's sentence: %d taps, failed %v, approved %v, %v", cloud.taps, r.TurnedDown, r.Approvals, err)
		}
		if !inWords && (!errors.Is(err, errTurnedDown) || cloud.taps != 1) {
			t.Errorf("a proof went on: %d taps, %v", cloud.taps, err)
		}
	}
}

// A person says no to the first card and then what they want instead. The no is kept: a second device can't approve the
// card any more, and every device reads it answered, also while another card of the same turn waits.
func TestANoIsKeptAndThenTheySayWhatTheyWant(t *testing.T) {
	first, other, second := card("approval", "a1"), card("approval", "b1"), card("approval", "a2")
	first.Card.Draft, other.Card.Draft, second.Card.Draft = "dr1", "dr0", "dr2"
	no := first
	no.Answered = true
	kept := []weeklyThread{
		{Said: coachAsks.Said, Cards: []weeklyThreadCard{first}},
		{Said: coachAsks.Said, Cards: []weeklyThreadCard{no}},
		{Said: append(slices.Clone(coachAsks.Said), weeklyLine{"agent", "With €100."}), Cards: []weeklyThreadCard{no, second}},
		{Cards: []weeklyThreadCard{card("result", "r1")}},
	}
	forgotten := []weeklyThread{{Said: coachAsks.Said, Cards: []weeklyThreadCard{first, other}}}
	for name, c := range map[string]struct {
		threads []weeklyThread
		second  weeklyDecision // what the second device hears, and as an error
		hears   error
		err     error
	}{
		"kept":                               {kept, weeklyDecision{}, errSaidNo, nil},
		"the card still reads open":          {forgotten, weeklyDecision{}, errSaidNo, errNoNotKept},
		"a second device may sign it":        {kept, weeklyDecision{Outcome: "sign"}, nil, errNoNotKept},
		"a second device approves it anyway": {kept, weeklyDecision{Outcome: "answered", Answer: "approved"}, nil, errNoNotKept},
		"what it hears couldn't be read":     {kept, weeklyDecision{}, io.ErrUnexpectedEOF, errNoNotKept},
	} {
		chat := &fakeChat{threads: c.threads}
		cloud := &firstHears{fakeTafsCloud: fakeTafsCloud{approval: weeklyDecision{Outcome: "answered", Answer: "already approved"}}, first: c.second, hears: c.hears}
		f := sayPlan{Say: "Take my deposits, up to €135.", Fact: "By card.", No: "Make it €100."}.chat(func([]weeklyTool) bool { return true }, 6)
		r, err := driveCoach(context.Background(), chat, cloud, &fakeWeeklyPhone{version: "v1"}, f, "t1", noWait)
		if !errors.Is(err, c.err) || chat.answers["a1"] != `"declined"` {
			t.Errorf("%s: answered %v, %v", name, chat.answers, err)
		}
		if c.err == nil && (!slices.Equal(chat.sent, []string{"Make it €100."}) || len(r.Approvals) != 1 || !r.SaidNo) {
			t.Errorf("%s: said %q, approved %v, kept %t", name, chat.sent, r.Approvals, r.SaidNo)
		}
		if c.err != nil && (len(chat.sent)+len(r.Approvals) != 0 || r.SaidNo) {
			t.Errorf("%s: went on: said %q, approved %v", name, chat.sent, r.Approvals)
		}
	}
	if _, err := readSayPlan([]byte(`{"row":"r1","zone":"Europe/Paris","say":"Take my deposits.","fact":"By card.","first_turn":true,"no":"Make it €100."}`)); err == nil {
		t.Error("a run that ends at Coach's first answer took a no")
	}
}

// firstHears is tafs cloud giving the first tap an answer of its own.
type firstHears struct {
	fakeTafsCloud
	first weeklyDecision
	hears error
	taps  int
}

func (c *firstHears) Approval(ctx context.Context, id string, body map[string]any) (weeklyDecision, error) {
	if c.taps++; c.taps == 1 {
		return c.first, c.hears
	}
	return c.fakeTafsCloud.Approval(ctx, id, body)
}

// askedPhone is a phone whose connections were all asked for by this run's Coach.
type askedPhone struct{ sayPhone }

func (*askedPhone) Asked(context.Context, string) (bool, error) { return true, nil }

// The plan's words stand for the shops' addresses, which are the run's to know: the first ones, each its own, by https.
func TestAPlansShopsAreTheFirstOnesItWasGiven(t *testing.T) {
	const given = "https://one.example.com/mcp https://two.example.com/mcp"
	for name, c := range map[string]struct {
		say, given string
		n          int
		fails      bool
	}{
		"none":               {"Take my deposits.", given, 0, false},
		"two":                {"Compare {shop-one} and {shop-two}.", given, 2, false},
		"the second alone":   {"Read {shop-two}.", given, 0, true},
		"more than it has":   {"Compare {shop-one}, {shop-two} and {shop-three}.", given, 0, true},
		"the same one twice": {"Compare {shop-one} and {shop-two}.", "https://one.example.com/mcp https://one.example.com/mcp", 0, true},
		"not https":          {"Read {shop-one}.", "http://one.example.com/mcp", 0, true},
	} {
		p, err := readSayPlan([]byte(`{"row":"r1","zone":"Europe/Paris","say":"` + c.say + `","fact":"They're mine."}`))
		var shops []string
		if err == nil {
			var n int
			n, err = p.named()
			if err == nil {
				shops, err = sayShops(c.given, n)
			}
		}
		if (err != nil) != c.fails || len(shops) != c.n {
			t.Errorf("%s: %v, %v", name, shops, err)
			continue
		}
		if said := p.at(shops, "").Say; !c.fails && (strings.Contains(said, "{shop-") || strings.Count(said, "https://") != c.n) {
			t.Errorf("%s: said %q", name, said)
		}
	}
}

// What the job took of the person and what it connected, for the public log: counts, and an app that's in without being on
// the card they signed.
func TestTheLogCountsTheApprovalsAndTheAppsTheyConnected(t *testing.T) {
	var log strings.Builder
	onCard := draftGrants(map[string]any{"connections": []any{map[string]any{"grant": "g1"}, map[string]any{"grant": "g2"}}})
	writeYeses(&log, &sayPhone{signIns: 2, gaveKeys: 3, yeses: 1}, onCard, []testaccount.Grant{{ID: "g1", Status: "connected"}, {ID: "g2", Status: "pending"}, {ID: "g3", Status: "connected"}})
	for _, want := range []string{"2 sign-in(s), 3 key(s), 1 approval(s)", "connected: 2 app(s); the signed draft names 2; connected and not named there: 1"} {
		if !strings.Contains(log.String(), want) {
			t.Errorf("missing %q in %s", want, log.String())
		}
	}
	if strings.Contains(log.String(), "g1") {
		t.Errorf("an id in the log: %s", log.String())
	}
}

// A signed card whose apps are still going in is reported again until they are, and nothing else is.
func TestAReportIsMadeAgainWhileItsAppsConnect(t *testing.T) {
	for name, c := range map[string]struct {
		answers []error
		made    int
		fails   bool
	}{
		"at once":          {[]error{nil}, 1, false},
		"after two":        {[]error{errConnecting, errConnecting, nil}, 3, false},
		"never":            {[]error{errConnecting}, connectingReports, true},
		"refused outright": {[]error{errors.New("no")}, 1, true},
	} {
		made := 0
		_, err := reported(context.Background(), noWait, func() (weeklyDecision, error) {
			made++
			return weeklyDecision{}, c.answers[min(made, len(c.answers))-1]
		})
		if made != c.made || (err != nil) != c.fails {
			t.Errorf("%s: %d reports, %v", name, made, err)
		}
	}
}

func TestAConnectionAlreadyThereIsCounted(t *testing.T) {
	if n := sayConnected([]testaccount.Grant{{Status: "connected"}, {Status: "listed"}, {Status: "disconnected"}, {Status: "asked"}}); n != 2 {
		t.Fatalf("counted %d", n)
	}
}

type fakeKeys struct {
	grant                   testaccount.Grant
	given, signedIn, tapped int
	fails                   error
}

func (*fakeKeys) Grants(context.Context) ([]testaccount.Grant, error) { return nil, nil }

func (f *fakeKeys) Grant(context.Context, string) (testaccount.Grant, error) { return f.grant, nil }
func (f *fakeKeys) GiveKey(context.Context, testaccount.Grant) (string, error) {
	if f.fails != nil {
		return "", f.fails
	}
	f.given++
	return "the key given on the phone: connected", nil
}

func (f *fakeKeys) ApproveAndSignIn(context.Context, testaccount.Grant) (string, error) {
	if f.fails != nil {
		return "", f.fails
	}
	f.signedIn++
	return "signed in at the vendor, confirmed: listed", nil
}

func (f *fakeKeys) TapSignIn(context.Context, testaccount.Grant) (string, error) {
	f.tapped++
	return "signed in at the vendor by a tap, confirmed: listed", nil
}

type plainPhone struct {
	weeklyPhone
	approved int
	fails    error
}

func (p *plainPhone) ApproveConnect(context.Context, string, json.RawMessage) (string, error) {
	if p.fails != nil {
		return "", p.fails
	}
	p.approved++
	return "connected", nil
}

func TestAKeyIsGivenOnlyToTheConnectionTheCardShowed(t *testing.T) {
	for _, c := range []struct {
		name, body      string
		signedIn        bool
		given, approved int
		fails           bool
	}{
		{"a key's connection", `{"digest":"d1"}`, false, 1, 0, false},
		{"another connection than shown", `{"digest":"d2"}`, false, 0, 0, true},
		{"a body with no digest", `{}`, false, 0, 0, true},
		{"a key planque already holds", `{"digest":"d1"}`, true, 0, 1, false},
	} {
		keys, plain := &fakeKeys{grant: sandbox(payment("amount"))}, &plainPhone{}
		keys.grant.SignedIn, keys.grant.Text = c.signedIn, "Refund a payment.\nThis is test money."
		phone := &sayPhone{weeklyPhone: plain, keys: keys}
		_, err := phone.ApproveConnect(context.Background(), "g", json.RawMessage(c.body))
		var told bytes.Buffer
		writeOnApps(&told, yesToAnApp, phone.onApps)
		if said := strings.Contains(told.String(), "    This is test money."); said == c.fails {
			t.Errorf("%s: the transcript of what they said yes to: %q", c.name, told.String())
		}
		if (err != nil) != c.fails || keys.given != c.given || plain.approved != c.approved {
			t.Errorf("%s: given %d, approved %d, %v", c.name, keys.given, plain.approved, err)
		}
	}
}

// A run that stops at a connection it approves for nobody keeps what that one said, once, and as no yes: it's all there is to read.
func TestAConnectionThisRunRefusesIsKeptInItsWords(t *testing.T) {
	mail := testaccount.Grant{Text: "Sends a message through Outlook.\nThe taf sets only body and subject."}
	mail.Request.Kind = "connector"
	p := &sayPhone{weeklyPhone: &plainPhone{}, keys: &fakeKeys{grant: mail}}
	if _, _, err := p.Grant(context.Background(), "g"); err == nil {
		t.Fatal("a mailbox was taken for the run's own")
	}
	if _, err := p.ApproveConnect(context.Background(), "g", json.RawMessage(`{}`)); err == nil {
		t.Fatal("a mailbox was approved")
	}
	var page strings.Builder
	writeOnApps(&page, yesToAnApp, p.onApps)
	writeOnApps(&page, notApproved, p.refused)
	if want := "  a connection asked for, and never approved by this run:\n    Sends a message through Outlook.\n    The taf sets only body and subject.\n"; page.String() != want {
		t.Errorf("the page has %q, want %q", page.String(), want)
	}
	ours := sandbox(payment("amount"))
	ours.Text = "Stripe, in test mode."
	if err := p.takes(ours); err != nil || len(p.refused) != 1 {
		t.Errorf("the run's own connection: %v, kept as refused: %q", err, p.refused)
	}
}

// A yes that didn't go through isn't printed as one, whichever way it's given.
func TestAYesThatFailedIsNotPrintedAsGiven(t *testing.T) {
	refused := errors.New("409")
	const one = "https://one.example.com/mcp"
	key, held, shop := sandbox(payment("amount")), sandbox(payment("amount")), testaccount.Grant{Digest: "d1"}
	held.SignedIn = true
	shop.Request.Server, shop.Request.Kind = one, "mcp"
	for name, g := range map[string]testaccount.Grant{"a key": key, "one planque holds": held, "a sign-in": shop} {
		g.Text = "This is test money."
		for _, fails := range []error{nil, refused} {
			p := &sayPhone{weeklyPhone: &plainPhone{fails: fails}, keys: &fakeKeys{grant: g, fails: fails}, shops: []string{one}}
			_, err := p.ApproveConnect(context.Background(), "g", json.RawMessage(`{"digest":"d1"}`))
			if (err != nil) != (fails != nil) || (len(p.onApps) == 1) != (fails == nil) {
				t.Errorf("%s, failing with %v: %v, printed %q", name, fails, err, p.onApps)
			}
		}
	}
}

// Every notice's rules are in the transcript, one that another replaced too: what was asked past a figure can be read from it.
func TestTheTranscriptHasEachNoticesRules(t *testing.T) {
	notice := func(each, past string) weeklyThreadCard {
		var c weeklyThreadCard
		if err := json.Unmarshal([]byte(`{"type":"notice","rules":[{"tool":"take_deposit","each_call":"`+each+`","suggested":true,
			"purchase":{"categories":["book_stores","toy_stores"],"asked":[{"kind":"book_stores","words":"at book shops"}]},
			"limits":[{"of":"sum(amount)","window":"calendar_day","most":41000,"past":"`+past+`"},{"of":"count","window":"calendar_day","past":"asks","suggested":true}]},
			{"tool":"read_deposit","each_call":"runs","suggested":true,"for":{"tool":"take_deposit"}}]}`), &c.Card); err != nil {
			t.Fatal(err)
		}
		return c
	}
	var private bytes.Buffer
	writeChat(&private, weeklyThread{Cards: []weeklyThreadCard{notice("asks", "refused"), notice("runs", "asks")}})
	for _, want := range []string{
		`rule take_deposit: each call asks, Coach's idea`, `sum(amount), calendar_day, most 41000, past it refused` + "\n",
		`rule take_deposit: each call runs, Coach's idea`, `sum(amount), calendar_day, most 41000, past it asks` + "\n",
		`count, calendar_day, most none, past it asks, Coach's idea`,
		"rule read_deposit: each call runs, Coach's idea, for take_deposit\n",
		"buys at book_stores, toy_stores\n", `book_stores by their words "at book shops"`,
	} {
		if !strings.Contains(private.String(), want) {
			t.Errorf("the transcript lacks %q:\n%s", want, private.String())
		}
	}
}

func TestTheLogGetsOutcomesAndTheTranscriptTheCalls(t *testing.T) {
	var log, private bytes.Buffer
	writeAsked(&log, &private, "Take €20.", []sayCall{{Action: "take_payment_ab12", Outcome: "allowed"}}, false)
	if strings.Contains(log.String(), "ab12") || !strings.Contains(log.String(), "allowed") {
		t.Errorf("the log: %s", log.String())
	}
	if !strings.Contains(private.String(), "take_payment_ab12: allowed") {
		t.Errorf("the transcript: %s", private.String())
	}
	err := runSay(context.Background(), "none.json", "", 1, &redacting{w: &log}, func(string) string { return "test" })
	if err == nil || !strings.Contains(err.Error(), "-transcript") {
		t.Errorf("ran with nowhere private to write: %v", err)
	}
}

// The workflow runs by hand, on main, on the test stack's own secrets, and
// passes the key and the tries by the environment alone. The plan is read from
// the run's event file by each step that needs it, and never stands in a step's
// environment, which a public log prints whole.
func TestTheSayWorkflowStaysOnTheTestStack(t *testing.T) {
	b, err := os.ReadFile("../../.github/workflows/e2e-say.yml")
	if err != nil {
		t.Fatal(err)
	}
	wf := string(b)
	for _, want := range []string{"  workflow_dispatch:\n", "    environment: test\n", "    if: github.ref == 'refs/heads/main'\n", "  group: test-account-2\n",
		"E2E_STACK: test\n", "E2E_SAY_KEY: ${{ secrets.TEST_STRIPE_API_KEY }}",
		"TRIES: ${{ inputs.tries }}", `-transcript "say-$i.md"`} {
		if !strings.Contains(wf, want) {
			t.Errorf("e2e-say.yml is missing %q", want)
		}
	}
	for _, line := range strings.Split(wf, "\n") {
		if strings.Contains(line, "secrets.") && !strings.Contains(line, "secrets.TEST_") {
			t.Errorf("a secret that isn't the test stack's: %s", strings.TrimSpace(line))
		}
	}
	if strings.Count(wf, `jq -r '.inputs.plan' "$GITHUB_EVENT_PATH" > say.json`) != 2 {
		t.Error("e2e-say.yml doesn't read the plan from the run's event file in each step that uses it")
	}
	for _, never := range []string{"pull_request", "schedule:", "push:", "set -x", "cat say.md", "PROOF_TENANT", "SETUP_KEY", "PLAN:", "$PLAN"} {
		if strings.Contains(wf, never) {
			t.Errorf("e2e-say.yml has %q", never)
		}
	}
	for _, line := range strings.Split(wf, "\n") {
		if strings.Contains(line, "inputs.") && !strings.Contains(line, `jq -r '.inputs.plan' "$GITHUB_EVENT_PATH"`) && !strings.HasPrefix(strings.TrimSpace(line), "TRIES: ") && !strings.HasPrefix(strings.TrimSpace(line), "SEED: ") {
			t.Errorf("an input is used outside the environment: %s", strings.TrimSpace(line))
		}
	}
}

type listedGrants struct {
	fakeKeys
	grants []testaccount.Grant
	err    error
}

func (l listedGrants) Grants(context.Context) ([]testaccount.Grant, error) { return l.grants, l.err }

func TestARunDoesntStartOnAnAccountWithAConnection(t *testing.T) {
	ended := testaccount.Grant{Status: "disconnected"}
	if p, err := sayStart(context.Background(), &listedGrants{grants: []testaccount.Grant{ended}}, &plainPhone{}, takesNothing, false, io.Discard); err != nil || p == nil {
		t.Fatal(err)
	}
	for name, l := range map[string]*listedGrants{
		"a mail connection already there": {grants: []testaccount.Grant{ended, {Status: "connected"}}},
		"one that lists its tools":        {grants: []testaccount.Grant{{Status: "listed"}}},
		"connections that can't be read":  {err: errors.New("503")},
	} {
		if p, err := sayStart(context.Background(), l, &plainPhone{}, takesNothing, false, io.Discard); p != nil || err == nil || !strings.Contains(err.Error(), "nothing was started") {
			t.Errorf("%s: %v", name, err)
		}
	}
}

func TestTheAccountIsComparedById(t *testing.T) {
	before := map[string]bool{"agt_a": true, "agt_b": true}
	if err := sayAsFound(before, map[string]bool{"agt_b": true, "agt_a": true}, nil); err != nil {
		t.Fatal(err)
	}
	if sayAsFound(before, map[string]bool{"agt_a": true, "agt_new": true}, nil) == nil {
		t.Error("another agent in the place of one that was there passed, the count being the same")
	}
	if sayAsFound(before, before, []testaccount.Grant{{Status: "connected"}}) == nil {
		t.Error("a connection left behind passed")
	}
}

// coachDesk is tafs cloud's setup route, as the app reads it, and KIFF's
// draft route.
type coachDesk struct {
	start   string // GET /v1/setup before Coach exists
	coach   string // Coach's id, once started
	claimed string // what POST /v1/setup was sent
	signed  int
}

func (d *coachDesk) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	if r.Method == http.MethodPost {
		b, _ := io.ReadAll(r.Body)
		d.claimed, d.coach = string(b), "coach-1"
	}
	if d.coach == "" {
		fmt.Fprintf(w, `{"setup":null%s}`, d.start)
		return
	}
	fmt.Fprintf(w, `{"setup":{"id":%q}}`, d.coach)
}

func (d *coachDesk) Do(_ context.Context, _, _ string, _ any) (testaccount.Answer, error) {
	d.signed++
	return testaccount.Answer{Status: 201, Body: map[string]any{"id": "drf_1", "claim_secret": "claim-secret-1", "status": "confirmed"}}, nil
}

func TestCoachIsStartedAsTheAppStartsIt(t *testing.T) {
	const alone = `{"method":"POST","path":"/v1/me/agent-drafts","body":{"agent_id":"setup","label":"Coach","no_tools":true}}`
	start := func(talks bool, requests string) string {
		return fmt.Sprintf(`,"start":{"talks_first":%t,"requests":[%s]}`, talks, requests)
	}
	for _, c := range []struct {
		name, start, coach string
		started, refused   bool
	}{
		{name: "none yet", start: start(true, alone), started: true},
		{name: "there already", coach: "coach-0"},
		{name: "no start offered", refused: true},
		{name: "tools and Cards under one yes", start: start(false, alone), refused: true},
		{name: "a second request", start: start(true, alone+","+alone), refused: true},
		{name: "a Card in the draft", start: start(true, strings.Replace(alone, `"no_tools":true`, `"no_tools":true,"cards":[{}]`, 1)), refused: true},
		{name: "another agent", start: start(true, strings.Replace(alone, `"setup"`, `"billing"`, 1)), refused: true},
		{name: "another route", start: start(true, strings.Replace(alone, "agent-drafts", "agent-drafts/x/confirm", 1)), refused: true},
	} {
		d := &coachDesk{start: c.start, coach: c.coach}
		srv := httptest.NewServer(d)
		var log strings.Builder
		out := &redacting{w: &log}
		id, started, err := sayCoach(context.Background(), &client{Base: srv.URL, HTTP: srv.Client(), Auth: bearerAuth("s")}, d, out)
		srv.Close()
		if c.refused {
			if err == nil || d.signed != 0 || d.claimed != "" {
				t.Errorf("%s: signed %d, claimed %q, %v", c.name, d.signed, d.claimed, err)
			}
			continue
		}
		if err != nil || id == "" || started != c.started || (d.signed == 1) != c.started {
			t.Errorf("%s: id %q, started %v, signed %d, %v", c.name, id, started, d.signed, err)
		}
		if fmt.Fprint(out, "claim claim-secret-1"); c.started && strings.Contains(log.String(), "claim-secret-1") {
			t.Errorf("%s: the log can show Coach's claim: %s", c.name, log.String())
		}
		if c.started && d.claimed != `{"claim_secret":"claim-secret-1","draft_id":"drf_1"}` {
			t.Errorf("%s: tafs cloud was sent %s", c.name, d.claimed)
		}
	}
}

// A try says which of Coach's pages answered, and says nothing to a Coach that reads an old one.
func TestATryIsMadeOnTheNewestPages(t *testing.T) {
	const talks, taf = `{"name":"the-tafs","version":"9","here":"9"}`, `{"name":"a-browser-taf","version":"38","here":"41"}`
	for _, c := range []struct {
		name, answer, says, refused string
		status                      int
	}{
		{name: "all as tafs cloud has them", answer: `{"setup":{"id":"c","pages":[` + talks + `]}}`, says: "Coach's pages: the-tafs@9\n"},
		{name: "one behind", answer: `{"setup":{"id":"c","pages":[` + talks + `,` + taf + `]}}`,
			says: "Coach's pages: the-tafs@9 a-browser-taf@38\n", refused: "a-browser-taf@38, and tafs cloud has 41"},
		{name: "one that tafs cloud has no more", answer: `{"setup":{"id":"c","pages":[{"name":"gone","version":"2"}]}}`,
			says: "Coach's pages: gone@2\n", refused: "gone@2, and tafs cloud has none"},
		{name: "none named", answer: `{"setup":{"id":"c"}}`, refused: "names no page"},
		{name: "none at all", answer: `{"setup":{"id":"c","pages":[]}}`, refused: "names no page"},
		{name: "unread", status: http.StatusServiceUnavailable, answer: `{"error":"try again"}`, refused: "Coach's pages"},
	} {
		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			if r.Method != http.MethodGet || r.URL.RequestURI() != "/v1/setup?pages=1" {
				t.Errorf("%s: asked %s %s", c.name, r.Method, r.URL.RequestURI())
			}
			w.WriteHeader(cmp.Or(c.status, http.StatusOK))
			fmt.Fprint(w, c.answer)
		}))
		var log strings.Builder
		err := coachPages(context.Background(), &client{Base: srv.URL, HTTP: srv.Client(), Auth: bearerAuth("s")}, &log)
		srv.Close()
		if !strings.Contains(log.String(), c.says) {
			t.Errorf("%s: said %q", c.name, log.String())
		}
		if (err != nil) != (c.refused != "") || err != nil && !strings.Contains(err.Error(), c.refused) {
			t.Errorf("%s: %v", c.name, err)
		}
	}
	b, err := os.ReadFile("say.go")
	if err != nil {
		t.Fatal(err)
	}
	run := string(b)[strings.Index(string(b), "func sayRun("):]
	coach, pages, said := strings.Index(run, "sayCoach(ctx, "), strings.Index(run, "coachPages(ctx, "), strings.Index(run, "setCoachAside(ctx, ")
	if coach < 0 || coach > pages || pages > said {
		t.Fatalf("Coach at %d, its pages at %d, its chats set aside at %d", coach, pages, said)
	}
}

// Only a connection this run's Coach asked for is approved: one that was on the
// account before, that another agent or an account's key asked for, or that
// isn't on it at all, is somebody else's. Whose taf it's for doesn't say who asked.
func TestSayApprovesOnlyWhatItsCoachAskedFor(t *testing.T) {
	grant := func(id, status, by string) testaccount.Grant {
		var g testaccount.Grant
		g.ID, g.Status, g.Request.Agent, g.Request.AskedBy = id, status, "setup", by
		return g
	}
	account := &listedGrants{grants: []testaccount.Grant{grant("old", "disconnected", "setup")}}
	p, err := sayStart(context.Background(), account, &plainPhone{}, takesNothing, false, io.Discard)
	if err != nil {
		t.Fatal(err)
	}
	account.grants = append(account.grants, grant("new", "asked", "setup"), grant("another's", "asked", "billing"),
		grant("a key's", "asked", "an account key"), grant("nobody's", "asked", ""))
	for id, want := range map[string]bool{"new": true, "old": false, "another's": false, "a key's": false, "nobody's": false, "nowhere": false} {
		if got, err := p.Asked(context.Background(), id); err != nil || got != want {
			t.Errorf("%s: asked %v, %v", id, got, err)
		}
	}
	account.err = errors.New("503")
	if got, err := p.Asked(context.Background(), "new"); got || err == nil {
		t.Errorf("unreadable connections: asked %v, %v", got, err)
	}
}

// A chat gone on with holds what its Coach asked for before the run: what still
// waits is answered, what ended isn't, and neither is another agent's.
func TestGoingOnAnswersWhatStillWaits(t *testing.T) {
	grant := func(id, status, by string) testaccount.Grant {
		var g testaccount.Grant
		g.ID, g.Status, g.Request.Agent, g.Request.AskedBy = id, status, "setup", by
		return g
	}
	account := &listedGrants{grants: []testaccount.Grant{grant("waits", "pending", "setup"), grant("ended", "disconnected", "setup"), grant("another's", "pending", "billing")}}
	for goOn, wants := range map[bool]map[string]bool{
		true:  {"waits": true, "ended": false, "another's": false},
		false: {"waits": false, "ended": false, "another's": false},
	} {
		p, err := sayStart(context.Background(), account, &plainPhone{}, takesNothing, goOn, io.Discard)
		if err != nil {
			t.Fatal(err)
		}
		for id, want := range wants {
			if got, err := p.Asked(context.Background(), id); err != nil || got != want {
				t.Errorf("going on %v, %s: asked %v, %v", goOn, id, got, err)
			}
		}
	}
}

// An app connected with the person's own key has its Card signed next, by
// design: only that answer goes on, and every other failure stops the run.
func TestAConnectedAppsCardComesNext(t *testing.T) {
	next := weeklyDecision{Outcome: "answered", Answer: "failed: Gmail is connected; its Card is next: show the approval again for its Card alone"}
	if got, err := answered(next); err != nil || got != next.Answer {
		t.Errorf("connected, its Card next: %q, %v", got, err)
	}
	for _, a := range []string{
		"failed: Gmail is connected; KIFF didn't issue the taf's Cards: the draft is revoked; show the approval again for its Card alone",
		"failed: planque answered 409",
	} {
		if _, err := answered(weeklyDecision{Outcome: "answered", Answer: a}); err == nil {
			t.Errorf("went on after %q", a)
		}
	}
}

// An app signed in to from its approval card has its tools chosen next: the run goes on, and that step alone is no
// approval, so a taf handed over after it still fails.
func TestASignedInAppsToolsComeNext(t *testing.T) {
	first, second := card("approval", "a1"), card("approval", "a2")
	first.Card.Draft, second.Card.Draft = "dr1", "dr2"
	step := weeklyDecision{Outcome: "answered", Answer: "failed: Shop is signed in; nothing was approved and nothing failed: it was given no tools yet. Pick the job's tools from its catalog and show their approval."}
	result := weeklyThread{Cards: []weeklyThreadCard{card("result", "r1")}}
	for name, c := range map[string]struct {
		threads   []weeklyThread
		approvals int
	}{
		"its tools are approved after": {[]weeklyThread{{Said: coachAsks.Said, Cards: []weeklyThreadCard{first}}, {Said: coachAsks.Said, Cards: []weeklyThreadCard{second}}, result}, 1},
		"nothing is approved after":    {[]weeklyThread{{Said: coachAsks.Said, Cards: []weeklyThreadCard{first}}, result}, 0},
	} {
		cloud := &firstHears{fakeTafsCloud: fakeTafsCloud{approval: weeklyDecision{Outcome: "answered", Answer: "already approved"}}, first: step}
		f := sayPlan{Say: "List my shop's charges.", Fact: "It's mine."}.chat(func([]weeklyTool) bool { return true }, 6)
		r, err := driveCoach(context.Background(), &fakeChat{threads: c.threads}, cloud, &fakeWeeklyPhone{version: "v1"}, f, "t1", noWait)
		if (err == nil) != (c.approvals > 0) || len(r.Approvals) != c.approvals || len(r.TurnedDown) != 0 {
			t.Errorf("%s: approved %v, turned down %v, %v", name, r.Approvals, r.TurnedDown, err)
		}
	}
}

// What was said is half of what a person got: KIFF's outcomes alone don't show
// a taf that refused in its own words, or one that said it did what it didn't.
func TestTheTranscriptKeepsWhatWasSaid(t *testing.T) {
	th, err := threadOf([]byte(`{"messages":[{"from":"owner","text":"Pay out €60."},{"id":"r1.2","from":"taf","text":""},{"id":"r1.3","from":"taf","text":"That isn't my job."}],
		"components":[{"session":"s","component":{"type":"questions","title":"Which account?"}}]}`))
	if err != nil {
		t.Fatal(err)
	}
	if len(th.IDs) != len(th.Said) || th.IDs[len(th.IDs)-1] != "r1.3" {
		t.Fatalf("%d messages with the ids %q", len(th.Said), th.IDs)
	}
	var out bytes.Buffer
	writeChat(&out, th)
	if want := "  owner: Pay out €60.\n  taf: That isn't my job.\n  card questions: Which account?\n"; out.String() != want {
		t.Fatalf("got %q", out.String())
	}
	b, err := os.ReadFile("say.go")
	if err != nil {
		t.Fatal(err)
	}
	// The log is public in CI: a chat is written to the private transcript alone.
	if n, p := strings.Count(string(b), "writeChat("), strings.Count(string(b), "writeChat(private, "); n != p+1 || p != 4 {
		t.Fatalf("%d uses of writeChat, %d to the private transcript", n-1, p)
	}
}

// What was said above a card and what was said below it read otherwise, so the page has them as they stood: a line of the same
// moment is above its card.
func TestTheTranscriptHasEachCardWhereItStood(t *testing.T) {
	th, err := threadOf([]byte(`{"messages":[
		{"id":"r1.in","at":"2026-12-27T02:00:00.000Z","from":"owner","text":"Every weekday at 8, list them."},
		{"id":"r1.2","at":"2026-12-27T02:00:05.000Z","from":"taf","text":"  "},
		{"id":"r1.3","at":"2026-12-27T02:00:09.000Z","from":"taf","text":"Here it is."},
		{"id":"r2.1","at":"2026-12-27T02:01:00.000Z","from":"taf","text":"I can't set the hour."}],
		"components":[{"at":"2026-12-27T02:00:09.000Z","session":"s","run":"r1","seq":4,"component":{"type":"approval","title":"List them"}},
		{"at":"2026-12-27T02:01:30.000Z","session":"s","run":"r2","seq":2,"component":{"type":"result","title":"Ready"}}]}`))
	if err != nil {
		t.Fatal(err)
	}
	var out bytes.Buffer
	writeChat(&out, th)
	want := "  owner: Every weekday at 8, list them.\n  taf: Here it is.\n  card approval: List them\n  taf: I can't set the hour.\n  card result: Ready\n"
	if out.String() != want {
		t.Fatalf("got %q", out.String())
	}
}

// A finished taf's card names what it uses: a tool that no Card of its holds stays there by its raw name.
func TestTheTranscriptKeepsWhatAFinishedTafUses(t *testing.T) {
	th, err := threadOf([]byte(`{"messages":[],"components":[
		{"session":"s","component":{"type":"result","title":"Ready","tools":["List payments","STRIPE_GET_CHARGE"]}},
		{"session":"s","component":{"type":"approval","title":"Approve it","tools":["List payments"]}}]}`))
	if err != nil {
		t.Fatal(err)
	}
	var out bytes.Buffer
	writeChat(&out, th)
	want := "  card result: Ready\n    it uses: List payments · STRIPE_GET_CHARGE\n  card approval: Approve it\n"
	if out.String() != want {
		t.Fatalf("got %q", out.String())
	}
}

// What a question offers is part of what its person met: "how do they pay?" says little without the answers beside it.
func TestTheTranscriptKeepsWhatACardOffers(t *testing.T) {
	th, err := threadOf([]byte(`{"messages":[],"components":[
		{"session":"s","component":{"type":"questions","title":"One question","questions":[
			{"text":"How do they pay?","options":[{"value":"card","label":"By card"},{"value":"link"}]},{"text":"Which shop?"}]}},
		{"session":"s","component":{"type":"confirm","title":"Start it?","options":[{"value":"start","label":"Start"}]}}]}`))
	if err != nil {
		t.Fatal(err)
	}
	var out bytes.Buffer
	writeChat(&out, th)
	want := "  card questions: One question\n    How do they pay?: By card / link\n    Which shop?: in their own words\n" +
		"  card confirm: Start it?\n    to choose from: Start\n"
	if out.String() != want {
		t.Fatalf("got %q", out.String())
	}
}

// A draft names only the Cards it writes: a Card that a change left standing is said from what's in force.
func TestTheCardsInForceAreThisAgentsAlone(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodGet || r.URL.Path != "/v1/me/mandates" {
			http.Error(w, r.URL.Path, http.StatusNotFound)
			return
		}
		fmt.Fprint(w, `{"mandates":[
			{"active":true,"subject":"taf-1","lines":["€135 in total a day, then it asks you"]},
			{"active":true,"subject":"taf-2","subjects":["taf-2","taf-1"],"lines":["€200 in total a day, then calls are refused"]},
			{"active":false,"subject":"taf-1","lines":["€410 in total a day"]},
			{"active":true,"subject":"taf-2","subjects":["taf-2"],"lines":["another taf's"]}]}`)
	}))
	defer srv.Close()
	var out bytes.Buffer
	if err := writeInForce(context.Background(), &client{Base: srv.URL, HTTP: srv.Client()}, "taf-1", "after it", &out); err != nil {
		t.Fatal(err)
	}
	want := "  in force after it:\n    a Card: \"€135 in total a day, then it asks you\"\n    a Card: \"€200 in total a day, then calls are refused\"\n"
	if out.String() != want {
		t.Fatalf("got %q", out.String())
	}
	if err := writeInForce(context.Background(), &client{Base: srv.URL + "/none", HTTP: srv.Client()}, "taf-1", "after it", &out); err == nil {
		t.Error("Cards that couldn't be read were said to be none")
	}
}

// tafs cloud answers a new person's first message with 403 until they've
// allowed AI use, so the run does that first, after its account is known to be
// the test's and before Coach is there.
func TestAIUseIsAllowedBeforeCoachStarts(t *testing.T) {
	b, err := os.ReadFile("say.go")
	if err != nil {
		t.Fatal(err)
	}
	run := string(b)[strings.Index(string(b), "func sayRun("):]
	pin, allow, coach := strings.Index(run, "weeklyAccount(ctx, stdout, env, sayKeyEnv, sayPin)"), strings.Index(run, "allowAIUse(ctx, "), strings.Index(run, "sayCoach(ctx, ")
	if pin < 0 || pin > allow || allow > coach {
		t.Fatalf("the account's check at %d, AI use at %d, Coach at %d", pin, allow, coach)
	}
}

// bothPhone signs a key and its Card at once.
type bothPhone struct {
	plainPhone
	both   []string
	status string
	err    error
}

func (p *bothPhone) Grant(context.Context, string) (string, []weeklyTool, error) {
	return "d1", []weeklyTool{{Name: "GetDisputes"}}, nil
}
func (p *bothPhone) DraftVersion(context.Context, string) (string, error) { return "v1", nil }
func (p *bothPhone) ConfirmDraft(context.Context, string, string) error {
	return errors.New("the Card was signed by itself")
}
func (p *bothPhone) KeyWithCard(_ context.Context, g testaccount.Grant, draft, version string) (string, error) {
	p.both = append(p.both, g.Digest+" "+draft+" "+version)
	return p.status, p.err
}

func keyGrant() testaccount.Grant {
	var g testaccount.Grant
	g.ID, g.Digest, g.Status, g.Request.Kind = "g1", "d1", "pending", "api_key"
	g.Request.Server, g.Request.Tools = "https://api.stripe.com", []testaccount.GrantTool{{Name: "GetDisputes", Tool: "GetDisputes"}}
	return g
}

// On a phone the key and its Card are one ask and one signature, for exactly
// what the card showed. On a computer the program never says it can.
func TestAPhoneSignsAKeyAndItsCardAtOnce(t *testing.T) {
	ask := func() *weeklyAsk {
		var a weeklyAsk
		if err := json.Unmarshal([]byte(`{"id":"ask1","step":"key_and_cards","scheme":"kiff.requests.v1","message":"","key":"critical",
			"planque":{"grant":"g1","body":{"digest":"d1"}},"kiff":{"draft":"drf_1","version":"v1"}}`), &a); err != nil {
			t.Fatal(err)
		}
		return &a
	}
	for name, c := range map[string]struct {
		change   func(*weeklyAsk)
		computer bool
		status   string
		err      error
		signed   int
		result   string
		fails    bool
	}{
		"at once":                   {status: "connected", signed: 1, result: "connected"},
		"a key that didn't connect": {status: "pending", signed: 1, result: "not_connected"},
		"a Card KIFF refused":       {status: "connected", err: errors.New("409"), signed: 1, result: "failed"},
		"another draft":             {change: func(a *weeklyAsk) { a.KIFF.Draft = "drf_2" }, fails: true},
		"another version":           {change: func(a *weeklyAsk) { a.KIFF.Version = "v2" }, fails: true},
		"another grant":             {change: func(a *weeklyAsk) { a.Planque.Grant = "g2" }, fails: true},
		"more in the approval":      {change: func(a *weeklyAsk) { a.Planque.Body = json.RawMessage(`{"digest":"d1","x":1}`) }, fails: true},
		"a message to sign":         {change: func(a *weeklyAsk) { a.Message = "sign this" }, fails: true},
		"asked of a computer":       {computer: true, fails: true},
	} {
		a := ask()
		if c.change != nil {
			c.change(a)
		}
		cloud := &fakeTafsCloud{approval: weeklyDecision{Outcome: "sign", Ask: a}, report: weeklyDecision{Outcome: "answered", Answer: "approved"}}
		inner := &bothPhone{status: c.status, err: c.err}
		grant := keyGrant()
		grant.Text = "This is test money."
		phone := &sayPhone{weeklyPhone: inner, keys: &fakeKeys{grant: grant}, computer: c.computer}
		_, err := approveCard(context.Background(), cloud, phone, weeklyShown{ID: "c1", Session: "s1", Grant: "g1", Draft: "drf_1"}, "t1", phone.shown)
		if (err != nil) != c.fails || len(inner.both) != c.signed {
			t.Errorf("%s: signed %v, %v", name, inner.both, err)
			continue
		}
		if (len(phone.onApps) == 1) != (c.result == "connected") {
			t.Errorf("%s: the words of the app they said yes to: %q", name, phone.onApps)
		}
		if said := cloud.asked["can"] != nil; said == c.computer {
			t.Errorf("%s: said it can sign both: %v", name, said)
		}
		if !c.fails && cloud.reported["result"] != c.result {
			t.Errorf("%s: reported %v", name, cloud.reported)
		}
		if want := c.result == "connected"; (len(phone.signed) == 1) != want {
			t.Errorf("%s: kept as signed %v", name, phone.signed)
		}
	}
}

func TestALongSentencesChatIsFoundByItsCutTitle(t *testing.T) {
	said := "I teach piano. After a lesson, take the payment from the parents, and ask me before each one."
	for title, want := range map[string]bool{
		said: true,
		"I teach piano. After a lesson, take the payment from the parents, and ask me be…": true,
		"I teach piano. After a lesson, take the payment from the parents, and ask me be":  false,
		"I teach guitar. After a lesson…":                                                  false,
		"…":                                                                                false,
	} {
		if titleOf(title, said) != want {
			t.Errorf("%q: want %v", title, want)
		}
	}
}

// A yes-or-no card that agrees to no rules is answered in the person's own words, once: its no would say what they
// never said (run 51159903422, "No, another app"), and its yes isn't the script's to give.
func TestAQuestionIsAnsweredInThePersonsWords(t *testing.T) {
	ask, result := card("confirm", "which-app"), card("result", "r1")
	ask.Card.Options = []option{{Value: "stripe_new", Label: "Yes, use Stripe"}, {Value: "other", Label: "No, another app"}}
	f := sayPlan{Say: "Take my deposits", Fact: "It's my Stripe account.", GoOn: true}.chat(nil, 2)
	chat := &fakeChat{threads: []weeklyThread{{Cards: []weeklyThreadCard{ask}}, {Cards: []weeklyThreadCard{ask, result}}}}
	r, err := driveCoach(context.Background(), chat, &fakeTafsCloud{}, &fakeWeeklyPhone{}, f, "t1", noWait)
	if err != nil || !slices.Equal(chat.sent, []string{f.Fact}) || len(chat.answers) != 0 || len(r.Taps) != 0 || r.Session != "s1" {
		t.Fatalf("said %q, tapped %v, %+v, %v", chat.sent, chat.answers, r.Taps, err)
	}
}

// A run for Coach's first answer ends there: its question stays unanswered, and what would come after it is no plan.
func TestAFirstTurnRunEndsAtCoachsFirstAnswer(t *testing.T) {
	plan, err := readSayPlan([]byte(`{"row":"r1","zone":"Europe/Paris","say":"Put school dates in my calendar.","fact":"My daughter's school.","first_turn":true}`))
	if err != nil {
		t.Fatal(err)
	}
	ask := card("questions", "q1")
	chat := &fakeChat{threads: []weeklyThread{{Cards: []weeklyThreadCard{ask}}, {Cards: []weeklyThreadCard{ask, card("result", "r1")}}}}
	r, err := driveCoach(context.Background(), chat, &fakeTafsCloud{}, &fakeWeeklyPhone{}, plan.chat(nil, 2), "t1", noWait)
	if err != nil || r.Turns != 1 || len(r.Chat.Cards) != 1 || len(chat.sent) != 0 || len(chat.answers) != 0 {
		t.Fatalf("turns %d, cards %d, said %q, answered %v, %v", r.Turns, len(r.Chat.Cards), chat.sent, chat.answers, err)
	}
	for _, after := range []string{`"then":["Now."]`, `"coach":["How did it go?"]`, `"start":true`, `"yes":true`, `"go_on":true`, `"answer":"no"`} {
		if _, err := readSayPlan([]byte(`{"row":"r1","zone":"Europe/Paris","say":"Put it in.","fact":"Mine.","first_turn":true,` + after + `}`)); err == nil {
			t.Errorf("taken with %s", after)
		}
	}
}

// Each question to Coach is put in a chat of its own, within what's left to spend. What Coach says of the job is kept
// from the public log.
func TestTheQuestionsToCoachArePutAfterTheJob(t *testing.T) {
	said := weeklyThread{Said: []weeklyLine{{From: "taf", Text: "One of its five steps failed."}}, Spent: 40}
	chat := &fakeChat{threads: []weeklyThread{said}}
	var public, private strings.Builder
	asks := []string{"How did it go?", "And before?"}
	if err := sayToCoach(context.Background(), chat, asks, 100, noWait, &public, &private); err != nil {
		t.Fatal(err)
	}
	if len(chat.sent) != 0 || chat.started != asks[1] || !strings.Contains(private.String(), "then, to Coach: "+asks[0]) {
		t.Fatalf("not each in a chat of its own: started with %q, sent %q", chat.started, chat.sent)
	}
	if strings.Contains(public.String(), "failed") || strings.Count(private.String(), "One of its five steps failed.") != 2 {
		t.Fatalf("the log: %s\nthe transcript: %s", public.String(), private.String())
	}
	if err := sayToCoach(context.Background(), chat, asks, 40, noWait, &public, &private); !errors.Is(err, errCostCap) {
		t.Fatalf("past what's left to spend: %v", err)
	}
}

// A card that agrees to rules this chat showed is agreed to by its own tap, never in words: the fact isn't sent for it.
func TestACardThatAgreesToRulesIsNeverAnsweredInWords(t *testing.T) {
	notice, agree, result := card("notice", "rules1"), card("confirm", "agree1"), card("result", "r1")
	agree.Card.Agrees, agree.Card.Options = "rules1", []option{{Value: "agree", Label: "Approve"}, {Value: "change", Label: "Change them"}}
	f := sayPlan{Say: "Take my deposits", Fact: "It's my Stripe account.", GoOn: true}.chat(nil, 2)
	chat := &fakeChat{threads: []weeklyThread{{Cards: []weeklyThreadCard{notice, agree}}, {Cards: []weeklyThreadCard{notice, result}}}}
	r, err := driveCoach(context.Background(), chat, &fakeTafsCloud{}, &fakeWeeklyPhone{}, f, "t1", noWait)
	if err != nil || len(chat.sent) != 0 || chat.answers["agree1"] != `"agree"` || len(r.Taps) != 1 || r.Taps[0].Agrees != "rules1" {
		t.Fatalf("said %q, tapped %v, %+v, %v", chat.sent, chat.answers, r.Taps, err)
	}
}

// refusingChat refuses a Start with these words, in order, then takes it.
type refusingChat struct {
	fakeChat
	refusals []string
	tapped   []string
}

func (r *refusingChat) Answer(ctx context.Context, c string, a json.RawMessage, s string) error {
	r.tapped = append(r.tapped, c+" "+string(a))
	if len(r.refusals) > 0 {
		w := r.refusals[0]
		r.refusals = r.refusals[1:]
		return errors.New(w)
	}
	return r.fakeChat.Answer(ctx, c, a, s)
}

// The new taf's Start: the card as tafs cloud words it, a refusal in its words, and the tap made again on the card as
// it then reads, with what that card carries. Nothing else is tapped, and no card is an error.
func TestStartIsTappedOnTheCardAsItReads(t *testing.T) {
	start := func(id, text, value string) weeklyThreadCard {
		c := card("confirm", id)
		c.Card.Text, c.Card.Options = text, []option{{Value: value, Label: "Start"}, {Value: "later", Label: "Not now"}}
		return c
	}
	other := card("confirm", "c0")
	other.Card.Options = []option{{Value: "starting-soon", Label: "Yes"}}
	needs, ready := start("c1", "Start Deposits? Choose a plan to start it.", "start:d1"), start("c1", "Start Deposits?", "start:d2")
	chat := &refusingChat{refusals: []string{"Choose a plan to start it.", "Choose a plan to start it."},
		fakeChat: fakeChat{threads: []weeklyThread{{Cards: []weeklyThreadCard{other, needs}}, {Cards: []weeklyThreadCard{other, needs}}, {Cards: []weeklyThreadCard{other, ready}}}}}
	var log strings.Builder
	if err := tapStart(context.Background(), chat, "s1", time.Minute, noWait, &log); err != nil {
		t.Fatal(err)
	}
	if want := []string{`c1 "start:d1"`, `c1 "start:d1"`, `c1 "start:d2"`}; !slices.Equal(chat.tapped, want) {
		t.Errorf("tapped %q, want %q", chat.tapped, want)
	}
	if want := "  the Start card: Start Deposits? Choose a plan to start it.\n  the tap was refused: Choose a plan to start it.\n  the Start card: Start Deposits?\n  started\n"; log.String() != want {
		t.Errorf("said:\n%s\nwant:\n%s", log.String(), want)
	}
	none := &refusingChat{fakeChat: fakeChat{threads: []weeklyThread{{Cards: []weeklyThreadCard{other}}}}}
	stop := func(context.Context) error { return context.DeadlineExceeded }
	if err := tapStart(context.Background(), none, "s1", time.Minute, stop, &log); err == nil || !strings.Contains(err.Error(), "no card to start") || len(none.tapped) != 0 {
		t.Errorf("no Start card: %v, tapped %q", err, none.tapped)
	}
}

// While the plan doesn't ask for it, a Start card is left alone: it isn't a choice among others.
func TestAStartCardIsNoChoice(t *testing.T) {
	start, result := card("confirm", "c1"), card("result", "r1")
	start.Card.Options = []option{{Value: "start:d1", Label: "Start"}, {Value: "later", Label: "Not now"}}
	f := sayPlan{Say: "Take my deposits", GoOn: true}.chat(nil, 2)
	chat := &fakeChat{threads: []weeklyThread{{Cards: []weeklyThreadCard{start, result}}}}
	r, err := driveCoach(context.Background(), chat, &fakeTafsCloud{}, &fakeWeeklyPhone{}, f, "t1", noWait)
	if err != nil || len(chat.answers) != 0 || len(r.Taps) != 0 {
		t.Fatalf("tapped %v, %+v, %v", chat.answers, r.Taps, err)
	}
}

// A card answered in words may read open for a moment longer: the person says nothing twice.
func TestWordsAreSaidOnceWhileTheCardStillReadsOpen(t *testing.T) {
	ask, result := card("confirm", "which-app"), card("result", "r1")
	ask.Card.Options = []option{{Value: "stripe_new", Label: "Yes, use Stripe"}, {Value: "other", Label: "No, another app"}}
	f := sayPlan{Say: "Take my deposits", Fact: "It's my Stripe account.", GoOn: true}.chat(nil, 2)
	open := weeklyThread{Cards: []weeklyThreadCard{ask}, Said: []weeklyLine{{"owner", f.Ask}, {"taf", "Through Stripe?"}}}
	heard := weeklyThread{Cards: []weeklyThreadCard{ask}, Said: append(slices.Clone(open.Said), weeklyLine{"owner", f.Fact})}
	chat := &fakeChat{threads: []weeklyThread{open, heard, heard, {Cards: []weeklyThreadCard{ask, result}}}}
	if _, err := driveCoach(context.Background(), chat, &fakeTafsCloud{}, &fakeWeeklyPhone{}, f, "t1", noWait); err != nil || !slices.Equal(chat.sent, []string{f.Fact}) {
		t.Fatalf("said %q, %v", chat.sent, err)
	}
}

// The finished taf is asked by its id at tafs cloud, which its card says a moment later, and never by its name at KIFF.
func TestTheFinishedTafIsAskedByItsID(t *testing.T) {
	read := func(answer string) weeklyThread {
		th, err := threadOf([]byte(`{"components":[{"session":"s1","component":{"type":"result","id":"r0","taf":{"agent":"another"}},"answer":{"outcome":{"taf_id":"taf-0"}}},
			{"session":"s1","component":{"type":"result","id":"r1","taf":{"agent":"deposits-k1"}},"answer":` + answer + `}]}`))
		if err != nil {
			t.Fatal(err)
		}
		return th
	}
	chat := &fakeChat{threads: []weeklyThread{read("null"), read(`{"outcome":{"taf_id":"taf-1"}}`)}}
	if id, err := finishedTaf(context.Background(), chat, "s1", "deposits-k1", time.Minute, noWait); err != nil || id != "taf-1" {
		t.Fatalf("asked %q, %v", id, err)
	}
	stop := func(context.Context) error { return context.DeadlineExceeded }
	if id, err := finishedTaf(context.Background(), &fakeChat{threads: []weeklyThread{read("null")}}, "s1", "deposits-k1", time.Minute, stop); err == nil {
		t.Fatalf("a taf never set up was asked as %q", id)
	}
}

type leftAsks struct {
	fakeKeys
	grants []testaccount.Grant
}

func (l *leftAsks) Grants(context.Context) ([]testaccount.Grant, error) { return l.grants, nil }

// A run starts as a new person does: what Coach asked for before and nobody gave goes, and nothing else does.
func TestWhatEarlierRunsAskedForIsTakenAway(t *testing.T) {
	grant := func(id, status, by string) testaccount.Grant {
		g := testaccount.Grant{ID: id, Status: status}
		g.Request.AskedBy = by
		return g
	}
	signedIn := grant("its sign-in given", "listed", testaccount.SetupAgentID)
	signedIn.Approval = json.RawMessage(`{"approved_at":"2026-12-25T06:00:00Z"}`)
	account := &leftAsks{grants: []testaccount.Grant{grant("asked", "pending", testaccount.SetupAgentID), grant("on a kept key", "listed", testaccount.SetupAgentID),
		signedIn, grant("given", "connected", testaccount.SetupAgentID), grant("another's", "pending", "somebody"), grant("another's, listed", "listed", "somebody"),
		grant("ended", "disconnected", testaccount.SetupAgentID)}}
	for _, c := range []struct{ states, want []string }{{[]string{"pending", "listed"}, []string{"asked", "on a kept key"}}, {[]string{"listed"}, []string{"on a kept key"}}} {
		var gone []string
		n, err := forgetAsks(context.Background(), account, func(_ context.Context, id string) error { gone = append(gone, id); return nil }, c.states...)
		if err != nil || n != len(c.want) || !slices.Equal(gone, c.want) {
			t.Fatalf("%v: took away %v, %d, %v", c.states, gone, n, err)
		}
	}
}

// takesNothing is a disconnect that a test says nothing about.
func takesNothing(context.Context, string) error { return nil }

// What an earlier run asked for with a kept key counts as a connection: it goes before the account is looked at, or no run
// ever starts there again. One that goes on with a chat takes nothing away, and one whose disconnect fails starts nothing.
func TestARunStartsPastWhatAnEarlierOneAskedFor(t *testing.T) {
	left := testaccount.Grant{ID: "on a kept key", Status: "listed"}
	left.Request.AskedBy = testaccount.SetupAgentID
	for name, c := range map[string]struct {
		goOn, fails, starts bool
		gone                int
	}{"a new run": {starts: true, gone: 1}, "one that goes on": {goOn: true}, "a disconnect refused": {fails: true}} {
		account := &leftAsks{grants: []testaccount.Grant{left}}
		gone := 0
		p, err := sayStart(context.Background(), account, &plainPhone{}, func(context.Context, string) error {
			if c.fails {
				return errors.New("503")
			}
			account.grants, gone = nil, gone+1
			return nil
		}, c.goOn, io.Discard)
		if (p != nil) != c.starts || (err == nil) != c.starts || gone != c.gone {
			t.Errorf("%s: started %v, took away %d, %v", name, p != nil, gone, err)
		}
		if err != nil && !strings.Contains(err.Error(), "nothing was started") {
			t.Errorf("%s: %v", name, err)
		}
	}
}

// A change ends in what the plan says: another taf beside the one at work, or none.
func TestAChangeMakesAnotherTafOnlyWhereThePlanSaysSo(t *testing.T) {
	for _, c := range []struct {
		another bool
		made    string
		right   bool
	}{{true, "agt_2", true}, {true, "", false}, {false, "agt_2", false}, {false, "", true}} {
		if err := (sayPlan{Another: c.another}).madeRight(weeklyResult{Taf: "agt_1", Another: c.made}); (err == nil) != c.right {
			t.Errorf("another %v, made %q: %v", c.another, c.made, err)
		}
	}
}

// Each key a person types is counted beside their yes, on its own or with the Card, and one that's refused isn't.
func TestEachKeyGivenIsCounted(t *testing.T) {
	g := sandbox(payment("amount"))
	for _, fails := range []error{nil, errors.New("409")} {
		p := &sayPhone{weeklyPhone: &plainPhone{fails: fails}, keys: &fakeKeys{grant: g, fails: fails}}
		before := p.took()
		_, _ = p.ApproveConnect(context.Background(), "g", json.RawMessage(`{"digest":"`+g.Digest+`"}`))
		want := 1
		if fails != nil {
			want = 0
		}
		if got := p.took().since(before); got.keys != want || got.yeses != want || len(got.did) != want {
			t.Errorf("failing with %v: %+v", fails, got)
		}
	}
}

// A phone gives the key and signs the Card at once: one key, one yes.
func TestAKeyGivenWithItsCardIsCounted(t *testing.T) {
	g := sandbox(payment("amount"))
	g.Digest = "d1"
	p := &sayPhone{weeklyPhone: &bothPhone{status: "connected"}, keys: &fakeKeys{grant: g}}
	if _, err := p.GiveKeyAndCard(context.Background(), "g", "d1", "dr1", "v1"); err != nil {
		t.Fatal(err)
	}
	if got := p.took(); got.keys != 1 || got.yeses != 1 {
		t.Errorf("one key with its Card is %+v", got)
	}
}

// A job on an app that's joined takes one yes, and what it said of the app is kept once that yes went through.
func TestAYesOnAJoinedAppKeepsItsWords(t *testing.T) {
	g := sandbox(payment("amount"))
	g.Text = "Refunds may: refund a payment. This is test money."
	p := &sayPhone{weeklyPhone: &fakeWeeklyPhone{}, keys: &fakeKeys{grant: g}}
	if _, _, err := p.Grant(context.Background(), "g"); err != nil {
		t.Fatal(err)
	}
	if len(p.onApps) != 0 {
		t.Fatalf("kept before any yes: %q", p.onApps)
	}
	for range 2 { // the second Card has no connection of its own
		if err := p.ConfirmDraft(context.Background(), "dr1", "v1"); err != nil {
			t.Fatal(err)
		}
	}
	if !slices.Equal(p.onApps, []string{g.Text}) {
		t.Errorf("the words of the yes: %q", p.onApps)
	}
}

// What a part of the run took leaves out what came before it.
func TestWhatAChangeTookIsItsOwn(t *testing.T) {
	p := &sayPhone{signIns: 1, gaveKeys: 1, yeses: 2, did: []string{"a", "b"}}
	before := p.took()
	p.gaveKeys++
	p.approved("the job's Card")
	var log strings.Builder
	writeTook(&log, "the person, for the change", p.took().since(before))
	if want := "  the person, for the change: 0 sign-in(s), 1 key(s), 1 approval(s)\n    approved the job's Card\n"; log.String() != want {
		t.Errorf("said %q", log.String())
	}
}

// The transcript names the fields that are to say an AI wrote it.
func TestTheTranscriptNamesTheDisclosuresFields(t *testing.T) {
	var c component
	if err := json.Unmarshal([]byte(`{"type":"result","taf":{"agent":"agt_1","disclose":[{"tool":"refund","fields":["charge"]}]}}`), &c); err != nil {
		t.Fatal(err)
	}
	var w strings.Builder
	writeChat(&w, weeklyThread{Cards: []weeklyThreadCard{{Card: c}}})
	if !strings.Contains(w.String(), "says an AI wrote it: refund, in charge") {
		t.Errorf("printed %q", w.String())
	}
}

// What stands above a change's yes is written by tafs cloud on the taf's own card: a page without it can't say whether
// the person was told that it's a change.
func TestWhatStandsAboveACardsYesIsOnThePage(t *testing.T) {
	var c component
	if err := json.Unmarshal([]byte(`{"type":"result","title":"New version ready","taf":{"improves":"taf_1","note":"A change to Evening payments\n10 calls a day, not 20"}}`), &c); err != nil {
		t.Fatal(err)
	}
	var w strings.Builder
	writeChat(&w, weeklyThread{Cards: []weeklyThreadCard{{Card: c}}})
	want := "  card result: New version ready\n    above its yes: A change to Evening payments\n      10 calls a day, not 20\n"
	if w.String() != want {
		t.Errorf("the page says %q, want %q", w.String(), want)
	}
}

// A start that nobody was asked about is read on the private page: what the approval says of it, whose idea it was, the
// words above the yes, and its silence.
func TestWriteChatSaysWhenAnApprovalsTafStarts(t *testing.T) {
	for card, want := range map[string]string{
		`{"type":"approval","draft":"d1","cron":"0 9 * * 1-5","suggested":true,"at_setup":{"runs":true,"on":"today's orders","suggested":true},"signs":{"card":true,"words":"Coach's suggestion: Weekdays at 09:00."}}`: "it starts by itself: 0 9 * * 1-5, Coach's idea; as soon as it's set up: yes, Coach's idea\n    above its yes: Coach's suggestion: Weekdays at 09:00.\n",
		`{"type":"approval","draft":"d1","once":"2027-01-14T09:00"}`:                                        "it starts by itself: 2027-01-14T09:00; as soon as it's set up: not said\n",
		`{"type":"approval","draft":"d1"}`:                                                                  "it starts by itself: never; as soon as it's set up: not said\n",
		`{"type":"approval","draft":"d1","cron":"0 9 * * 1","at_setup":{"runs":false}}`:                     "it starts by itself: 0 9 * * 1; as soon as it's set up: no\n",
		`{"type":"approval","draft":"d1","at_setup":{"runs":true,"on":"this week's orders","asked":"now"}}`: "it starts by itself: never; as soon as it's set up: yes\n",
	} {
		var c component
		if err := json.Unmarshal([]byte(card), &c); err != nil {
			t.Fatal(err)
		}
		var w strings.Builder
		writeChat(&w, weeklyThread{Cards: []weeklyThreadCard{{Card: c}}})
		if !strings.Contains(w.String(), want) {
			t.Errorf("%s:\n%s", card, w.String())
		}
	}
	// A connection's own approval has no taf to start.
	var w strings.Builder
	writeChat(&w, weeklyThread{Cards: []weeklyThreadCard{{Card: component{Type: "approval", Grant: "g1"}}}})
	if strings.Contains(w.String(), "starts by itself") {
		t.Error(w.String())
	}
}
