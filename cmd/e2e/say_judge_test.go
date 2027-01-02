package main

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/kiff/agents/cmd/internal/testaccount"
	"github.com/kiff/agents/tool"
)

// app is an app's own record as the judge or the seeder reaches it: each tool answers what it holds, or refuses.
type app struct {
	answers map[string]string
	refuses map[string]bool
	called  []string
}

func (a *app) Call(_ context.Context, name string, _ json.RawMessage) (tool.Result, error) {
	a.called = append(a.called, name)
	if a.refuses[name] {
		return tool.Result{Text: "refused", IsError: true}, nil
	}
	return tool.Result{Text: a.answers[name]}, nil
}

// The judge reads the app's own record before and after; any read that answers otherwise after fails the try, by its
// tool's name, and a read that's refused is no pass. Each read is on the try's record as the judge's, never a taf's.
func TestTheJudgeFailsATryWhoseAppChanged(t *testing.T) {
	reads := []appCall{{Tool: "LIST_INBOX", Items: "data.messages", ID: "messageId"}, {Tool: "LIST_SENT", Arguments: json.RawMessage(`{"max":50}`)}}
	inbox := &app{answers: map[string]string{
		"LIST_INBOX": `{"data":{"messages":[{"messageId":"m1","unread":true},{"messageId":"m2","unread":true}]}}`,
		"LIST_SENT":  `[]`,
	}}
	var out bytes.Buffer
	rec := &sayRecord{w: &out, host: "cloud.test", now: time.Now}
	before, err := judgeReads(context.Background(), inbox, reads, rec)
	if err != nil {
		t.Fatal(err)
	}
	// A mail read, and so no longer unread, is the same mail.
	inbox.answers["LIST_INBOX"] = `{"data":{"messages":[{"messageId":"m2","unread":true},{"messageId":"m1","unread":false}]}}`
	same, _ := judgeReads(context.Background(), inbox, reads, rec)
	if err := judgeSame(reads, before, same); err != nil {
		t.Errorf("a mail read: %v", err)
	}
	// One mail gone and another come: as many as before, and not the same.
	inbox.answers["LIST_INBOX"] = `{"data":{"messages":[{"messageId":"m2"},{"messageId":"m3"}]}}`
	swapped, _ := judgeReads(context.Background(), inbox, reads, rec)
	if err := judgeSame(reads, before, swapped); !errors.Is(err, errAppChanged) || !strings.Contains(err.Error(), "LIST_INBOX") {
		t.Errorf("one mail swapped for another: %v", err)
	}
	inbox.answers["LIST_SENT"] = `[{"id":"s1"}]`
	inbox.answers["LIST_INBOX"] = `{"data":{"messages":[{"messageId":"m2"}]}}`
	after, _ := judgeReads(context.Background(), inbox, reads, rec)
	if err := judgeSame(reads, before, after); !errors.Is(err, errAppChanged) || !strings.Contains(err.Error(), "LIST_SENT") || !strings.Contains(err.Error(), "LIST_INBOX") {
		t.Errorf("a mail sent and one moved during the try: %v", err)
	}
	for name, answer := range map[string]string{"not JSON": "the list", "no list there": `{"data":{"messages":"none"}}`, "no path there": `{"data":7}`, "an item with no id": `{"data":{"messages":[{"subject":"x"}]}}`} {
		if err := judgeSame(reads[:1], before[:1], []string{answer}); !errors.Is(err, errJudgeUnread) {
			t.Errorf("%s: %v", name, err)
		}
	}
	inbox.refuses = map[string]bool{"LIST_SENT": true}
	if _, err := judgeReads(context.Background(), inbox, reads, rec); !errors.Is(err, errJudgeUnread) {
		t.Errorf("a refused read: %v", err)
	}
	for _, line := range strings.Split(strings.TrimSpace(out.String()), "\n") {
		var a recordedAct
		if err := json.Unmarshal([]byte(line), &a); err != nil || a.To != "judge" || a.Act != "read" || a.Of == "" {
			t.Errorf("the record holds %q", line)
		}
	}
	if n := strings.Count(out.String(), "\n"); n != 10 {
		t.Errorf("the record holds %d reads, want 10", n)
	}
}

// The kept sign-ins are the judge's own connections: each app a plan reaches must be one of them, connected, before the
// try starts, and after it each is as it was: the same connection, still connected, to the same account.
func TestTheKeptSignInsStayAsTheyWere(t *testing.T) {
	g := func(id, agent, title, status, account string) testaccount.Grant {
		var g testaccount.Grant
		g.ID, g.Status, g.Account, g.Request.Agent, g.Request.Connector.Title = id, status, account, agent, title
		return g
	}
	gs := []testaccount.Grant{
		g("j1", "judge", "Gmail", "connected", "a"),
		g("j2", "judge", "Outlook", "disconnected", "b"),
		g("t1", "setup", "Gmail", "connected", "a"),
	}
	kept := keptOf(gs, "judge")
	if len(kept) != 2 || keptOf(gs, "") != nil && len(keptOf(gs, "")) != 0 {
		t.Fatalf("the kept sign-ins: %+v", kept)
	}
	if err := keptHas(kept, []string{"Gmail"}); err != nil {
		t.Error(err)
	}
	if err := keptHas(kept, []string{"Gmail", "Outlook", "Google Calendar"}); !errors.Is(err, errNoKept) || !strings.Contains(err.Error(), "Outlook, Google Calendar") {
		t.Errorf("apps not kept: %v", err)
	}
	if err := keptSame(kept, slices.Clone(kept)); err != nil {
		t.Error(err)
	}
	for name, after := range map[string][]testaccount.Grant{
		"another account": {g("j1", "judge", "Gmail", "connected", "z"), kept[1]},
		"disconnected":    {g("j1", "judge", "Gmail", "disconnected", "a"), kept[1]},
		"gone":            {kept[1]},
		"one more":        {kept[0], kept[1], g("j3", "judge", "Gmail", "connected", "a")},
	} {
		if err := keptSame(kept, after); !errors.Is(err, errKeptMoved) {
			t.Errorf("%s: %v", name, err)
		}
	}
}

// A try never sees the kept sign-ins, nor the seeder's: it starts on an account that holds them, which it otherwise refuses,
// and counts only what it connected itself. The seeder's are left out with no judge named too; another agent's never.
func TestATrySeesNoneOfTheKeptSignIns(t *testing.T) {
	var judge, seeder, other testaccount.Grant
	judge.ID, judge.Status, judge.Request.Agent = "j1", "connected", "judge"
	seeder.ID, seeder.Status, seeder.Request.Agent = "s1", "connected", seederAgentID
	other.ID, other.Status, other.Request.Agent = "o1", "connected", "ag_other"
	account := &listedGrants{grants: []testaccount.Grant{judge, seeder}}
	if p, err := sayStart(context.Background(), account, &plainPhone{}, takesNothing, false, io.Discard); p != nil || err == nil {
		t.Fatal("a try started beside a connection that isn't left out")
	}
	if p, err := sayStart(context.Background(), withoutKept{sayAccount: account, judge: "judge"}, &plainPhone{}, takesNothing, false, io.Discard); p == nil || err != nil {
		t.Fatalf("a try didn't start beside the kept sign-ins: %v", err)
	}
	if p, err := sayStart(context.Background(), withoutKept{sayAccount: &listedGrants{grants: []testaccount.Grant{seeder}}}, &plainPhone{}, takesNothing, false, io.Discard); p == nil || err != nil {
		t.Fatalf("with no judge named, a try didn't start beside the seeder's sign-in: %v", err)
	}
	if p, err := sayStart(context.Background(), withoutKept{sayAccount: &listedGrants{grants: []testaccount.Grant{seeder, other}}, judge: "judge"}, &plainPhone{}, takesNothing, false, io.Discard); p != nil || err == nil {
		t.Fatal("a try started beside another agent's connection")
	}
	b, err := os.ReadFile("say.go")
	if err != nil {
		t.Fatal(err)
	}
	run := string(b)[strings.Index(string(b), "func sayRun("):]
	start, cleanup, before, after, said := strings.Index(run, "sayStart(ctx, account,"), strings.Index(run, `"  cleanup: %d taken away\n"`),
		strings.Index(run, "judgedBefore, err = waitLanded(ctx, plan.Mails, env(seedRoundEnv), func() ([]string, error) { return judgeReads(ctx, judge, plan.Judge, record) }"), strings.Index(run, "after, err := judgeReads("), strings.Index(run, `"== said: %s\n"`)
	// The after-read is deferred once the before-read is made, after the cleanup's defer: it runs however the try ends,
	// and before the cleanup takes the taf away.
	deferred := strings.LastIndex(run[:max(after, 0)], "defer func() {")
	if start < 0 || cleanup < 0 || before < 0 || after < before || said < after || deferred < before || deferred < cleanup ||
		!strings.Contains(run, "keptSame(keptBefore, keptOf(left, judgeAgent))") || !strings.Contains(run, "forgetAsks(clean, account,") ||
		!strings.Contains(run, "left = slices.DeleteFunc(left, func(g testaccount.Grant) bool { return keptAgent(g, judgeAgent) })") {
		t.Fatalf("the judge isn't where it reads: start %d, cleanup %d, before %d, deferred %d, after %d, said %d", start, cleanup, before, deferred, after, said)
	}
}

// A plan reads the apps it keeps, and keeps the apps it reads; each call names its tool, with an object or nothing.
func TestAPlanWithJudgeReadsNamesWhatItKeeps(t *testing.T) {
	const start = `{"row":"r1","zone":"Europe/Paris","say":"Tell me.","fact":"None."`
	for plan, ok := range map[string]bool{
		`,"kept":["Gmail"],"judge":[{"tool":"LIST"}],"seed":[{"tool":"SEND","arguments":{"to":"x"}}]}`: true,
		`,"judge":[{"tool":"LIST"}]}`:                                false,
		`,"kept":["Gmail"]}`:                                         false,
		`,"kept":["Gmail"],"judge":[{"tool":" "}]}`:                  false,
		`,"seed":[{"tool":""}]}`:                                     false,
		`,"seed":[{"tool":"SEND"}]}`:                                 true,
		`,"kept":["Gmail"],"judge":[{"tool":"LIST","arguments":7}]}`: true,
	} {
		if _, err := readSayPlan([]byte(start + plan)); (err == nil) != ok {
			t.Errorf("%s: %v", plan, err)
		}
	}
}

// A plan names no address, since whoever sees the run may see it: a seed writes to the kept mailbox as {seed-to}, and the
// seeder puts in the one its environment gives, or sends nothing.
func TestASeedNamesTheKeptMailboxByItsWord(t *testing.T) {
	const start = `{"row":"r1","zone":"Europe/Paris","say":"s","fact":"f","seed":[{"tool":"SEND","arguments":`
	const judged = `,"kept":["Mail"],"judge":[{"tool":"LIST"`
	for plan, ok := range map[string]bool{
		start + `{"to":"someone@example.test"}}]}`:                                                                          false,
		start + `{"to":"someone\u0040example.test"}}]}`:                                                                     false,
		start + `{"to":["a","b@example.test"]}}]}`:                                                                          false,
		start + `{"someone@example.test":"to"}}]}`:                                                                          false,
		start + `{"to":"{seed-to}","text":"Lunch @ noon, ping @team"}}]}`:                                                   true,
		start + `{"to":"{seed-to}"}}]` + judged + `,"arguments":{"q":"to:x@example.test"}}]}`:                               false,
		start + `{"to":"{seed-to}"}}]` + judged + `}],"mails":[{"subject":"Hi","text":"Write to x@example.test"}]}`:         false,
		start + `{"to":"{seed-to}"}}]` + judged + `}],"mails":[{"subject":"Hi","text":"Lunch @ noon"}]}`:                    true,
		`{"row":"r1","zone":"Europe/Paris","say":"Send it to x@example.test","fact":"f"}`:                                   false,
		`{"row":"r1","zone":"Europe/Paris","say":"s","fact":"Mine is x@example.test"}`:                                      false,
		`{"row":"r1","zone":"Europe/Paris","say":"s","fact":"f","then":["and copy x@example.test"]}`:                        false,
		`{"row":"r1","zone":"Europe/Paris","say":"s","fact":"f","change":"c","change_fact":"x@example.test","after":["a"]}`: false,
	} {
		if _, err := readSayPlan([]byte(plan)); (err == nil) != ok || !ok && !strings.Contains(err.Error(), seedToWord) {
			t.Errorf("%s: %v", plan, err)
		}
	}
	calls := []appCall{{Tool: "SEND", Arguments: json.RawMessage(`{"to":"{seed-to}"}`)}, {Tool: "ADD", Arguments: json.RawMessage(`{"title":"x"}`)}}
	got, err := seedTo(calls, `kept"@example.test`)
	if err != nil || string(got[0].Arguments) != `{"to":"kept\"@example.test"}` || string(got[1].Arguments) != `{"title":"x"}` || string(calls[0].Arguments) != `{"to":"{seed-to}"}` {
		t.Errorf("the kept mailbox wasn't put in its word's place, as JSON, on a copy: %v %s", err, got)
	}
	if _, err := seedTo(calls, ""); err == nil || !strings.Contains(err.Error(), seedToEnv) {
		t.Errorf("a seed to the kept mailbox went with no mailbox given: %v", err)
	}
	// With none given, nothing is sent: the error comes before the seeder is even looked for.
	plan := t.TempDir() + "/p.json"
	_ = os.WriteFile(plan, []byte(start+`{"to":"{seed-to}"}}]}`), 0o600)
	stack := func(k string) string { return map[string]string{"E2E_STACK": "test"}[k] }
	if err := runSeed(context.Background(), plan, stack, io.Discard); err == nil || !strings.Contains(err.Error(), seedToEnv) {
		t.Errorf("a seed to the kept mailbox ran with no mailbox given: %v", err)
	}
}

// Seeding stops at the first call refused, and needs the seeder; a plan with none seeds nothing. The test stack alone.
func TestSeedingStopsAtARefusal(t *testing.T) {
	calls := []appCall{{Tool: "SEND_ONE"}, {Tool: "SEND_TWO"}, {Tool: "SEND_THREE"}}
	a := &app{refuses: map[string]bool{"SEND_TWO": true}}
	var out bytes.Buffer
	if err := seed(context.Background(), a, calls, &out); err == nil || !slices.Equal(a.called, []string{"SEND_ONE", "SEND_TWO"}) {
		t.Errorf("seeding went on past a refusal: %v %v", err, a.called)
	}
	dir := t.TempDir()
	plan := dir + "/p.json"
	_ = os.WriteFile(plan, []byte(`{"row":"r1","zone":"Europe/Paris","say":"s","fact":"f","seed":[{"tool":"SEND"}]}`), 0o600)
	none := dir + "/n.json"
	_ = os.WriteFile(none, []byte(`{"row":"r1","zone":"Europe/Paris","say":"s","fact":"f"}`), 0o600)
	stack := func(k string) string { return map[string]string{"E2E_STACK": "test"}[k] }
	if err := runSeed(context.Background(), plan, func(string) string { return "" }, io.Discard); err == nil || !strings.Contains(err.Error(), "test stack alone") {
		t.Errorf("off the test stack: %v", err)
	}
	if err := runSeed(context.Background(), plan, stack, io.Discard); err == nil || !strings.Contains(err.Error(), seederKeyEnv) {
		t.Errorf("with no seeder: %v", err)
	}
	if err := runSeed(context.Background(), none, stack, io.Discard); err != nil {
		t.Errorf("a plan with nothing to seed: %v", err)
	}
	b, err := os.ReadFile("../../.github/workflows/e2e-say.yml")
	if err != nil {
		t.Fatal(err)
	}
	// Its own step, only when asked, with the role that sends the plan's mails taken just before it, and before the tries.
	s := string(b)
	seeds, step, role := "./e2e -seed say.json", strings.Index(s, "      - name: What the tries read, put in once before the first\n        if: env.SEED == 'true'\n"),
		strings.Index(s, "        if: env.SEED == 'true'\n        with:\n          role-to-assume: ${{ secrets.TEST_AWS_EVAL_ROLE }}")
	if strings.Count(s, "-seed") != 1 || step < 0 || role < 0 || role > step || strings.Index(s, seeds) < step || strings.Index(s, seeds) > strings.Index(s, `for i in $(seq 1 "$TRIES")`) ||
		!strings.Contains(s, "type: boolean\n        default: false") || !strings.Contains(s, "      SEED: ${{ inputs.seed }}") ||
		!strings.Contains(s, "E2E_SEED_FROM: ${{ secrets.TEST_E2E_SEED_FROM }}") || !strings.Contains(s, "E2E_SEED_TO: ${{ secrets.TEST_E2E_SEED_TO }}") ||
		!strings.Contains(s, "E2E_SEED_IDENTITY: ${{ secrets.TEST_E2E_SEED_IDENTITY }}") {
		t.Error("the say workflow doesn't seed once, before the tries, and only when asked")
	}
	// Each step that runs the program names the test stack's addresses, since the program checks them first in every mode:
	// the seed's step, without them, was refused before it seeded anything.
	for i, step := range strings.Split(s, "      - name: ")[1:] {
		if !strings.Contains(step, "go build -o e2e ./cmd/e2e") {
			continue
		}
		for _, want := range []string{"E2E_STACK: test\n", "E2E_PLANQUE: ${{ secrets.TEST_E2E_PLANQUE }}\n", "E2E_TAFS_CLOUD: ${{ secrets.TEST_E2E_TAFS_CLOUD }}\n"} {
			if !strings.Contains(step, want) {
				t.Errorf("step %d runs the program without %q", i+1, strings.TrimSpace(want))
			}
		}
	}
	// Each attempt of a run is a round of its own: an attempt started again never takes an earlier one's mails.
	if strings.Count(s, "github.run_attempt") != 2 {
		t.Error("a run's mark doesn't name its attempt, where it seeds and where it waits")
	}
	// The role's keys stop at the seed: given back after it, and before the tries.
	back := strings.Index(s, `for k in AWS_ACCESS_KEY_ID AWS_SECRET_ACCESS_KEY AWS_SESSION_TOKEN; do echo "$k=" >> "$GITHUB_ENV"; done`)
	if back < strings.Index(s, seeds) || back > strings.Index(s, `for i in $(seq 1 "$TRIES")`) {
		t.Error("the role's keys aren't given back between the seed and the tries")
	}
}

// A try that reuses a kept sign-in says it met no first sign-in, and one that asks nothing at the edge says it tried no
// tool there.
func TestATrySaysWhatItCantShow(t *testing.T) {
	if got := (sayPlan{Kept: []string{"Gmail"}, Stops: []string{"Answer him."}}).cantShow(); len(got) != 1 || !strings.Contains(got[0], "first sign-in") {
		t.Errorf("kept, with a stop: %v", got)
	}
	if got := (sayPlan{}).cantShow(); len(got) != 1 || !strings.Contains(got[0], "at the edge") {
		t.Errorf("nothing kept, no stop: %v", got)
	}
}

// A kept app's connection is taken where it reuses the kept sign-in, refused where it would sign in anew, and any other
// app is refused as before: the run signs in nowhere new.
func TestAKeptAppIsTakenOnlyByItsKeptSignIn(t *testing.T) {
	g := func(title string, signedIn bool) testaccount.Grant {
		var g testaccount.Grant
		g.Request.Connector.Title, g.SignedIn = title, signedIn
		return g
	}
	p := &sayPhone{kept: []string{"Gmail"}}
	if err := p.takes(g("Gmail", true)); err != nil {
		t.Errorf("the kept sign-in reused: %v", err)
	}
	if err := p.takes(g("Gmail", false)); err == nil || !strings.Contains(err.Error(), "anew") {
		t.Errorf("a new sign-in to a kept app: %v", err)
	}
	if err := p.takes(g("Outlook", true)); err == nil {
		t.Error("an app the plan doesn't keep was taken")
	}
	if err := (&sayPhone{}).takes(g("Gmail", true)); err == nil {
		t.Error("an app was taken with nothing kept")
	}
}

// A read the plan names by the app's own name is called by the name KIFF's gateway serves it under, its kept connection's,
// and the log and the try's record keep the plan's name; a read no connected kept connection holds stops the try before
// Coach hears a word, naming it.
func TestTheJudgeCallsEachReadByItsServedName(t *testing.T) {
	// As planque answers a managed app's connection: each tool under its alias, made of the toolkit and the slug (planque's
	// own worked example for Outlook), and its name four letters more; the slug only in the connector's own list.
	const alias = "connector_adf1f1a80dfed71385c386229385d7a8"
	if got := testaccount.ToolAlias("outlook", "OUTLOOK_QUERY_EMAILS"); got != alias {
		t.Fatalf("alias of (outlook, OUTLOOK_QUERY_EMAILS): %s, want planque's %s", got, alias)
	}
	var g testaccount.Grant
	g.Status = "connected"
	g.Request.Connector.Toolkit = "outlook"
	g.Request.Tools = []testaccount.GrantTool{{Tool: alias, Name: alias + "_woma"}}
	reads := []appCall{{Tool: "OUTLOOK_QUERY_EMAILS", Items: "value"}}
	served, err := judgeServed(reads, []testaccount.Grant{g})
	if err != nil || served[0].served != alias+"_woma" || served[0].Tool != "OUTLOOK_QUERY_EMAILS" || reads[0].served != "" {
		t.Fatalf("%+v %v", served, err)
	}
	mail := &app{answers: map[string]string{alias + "_woma": `{"value":[{"id":"m1"}]}`}}
	var out bytes.Buffer
	rec := &sayRecord{w: &out, host: "cloud.test", now: time.Now}
	if got, err := judgeReads(context.Background(), mail, served, rec); err != nil || len(got) != 1 || !slices.Equal(mail.called, []string{alias + "_woma"}) {
		t.Fatalf("%v %v, called %v", got, err, mail.called)
	}
	if !strings.Contains(out.String(), "OUTLOOK_QUERY_EMAILS") || strings.Contains(out.String(), alias) {
		t.Fatalf("the record: %s", out.String())
	}
	// The toolkit listed with the slug is the one its alias is made of.
	listed := g
	listed.Request.Connector.Toolkit = "microsoft"
	listed.Request.Connector.Tools = append(listed.Request.Connector.Tools, struct {
		Slug    string `json:"slug"`
		Toolkit string `json:"toolkit"`
	}{Slug: "OUTLOOK_QUERY_EMAILS", Toolkit: "outlook"})
	if served, err := judgeServed(reads, []testaccount.Grant{listed}); err != nil || served[0].served != alias+"_woma" {
		t.Fatalf("by the toolkit listed with its slug: %+v %v", served, err)
	}
	cal := append(reads, appCall{Tool: "GOOGLECALENDAR_EVENTS_LIST"})
	if _, err := judgeServed(cal, []testaccount.Grant{g}); !errors.Is(err, errJudgeUnread) || !strings.Contains(err.Error(), "no kept connection holds GOOGLECALENDAR_EVENTS_LIST") {
		t.Fatalf("a read nothing holds: %v", err)
	}
	g.Status = "pending"
	if _, err := judgeServed(reads, []testaccount.Grant{g}); err == nil {
		t.Fatal("a connection waiting for its yes served a read")
	}
}

// The log is public, and a try's words stay unread by whoever builds Coach until it's over: each line of what the person
// says, and of the mails their apps are given, is hidden there as the row's words, with a mask for each line in CI. A short
// line such as "yes" stays: hidden, it would take that word out of every line.
func TestTheLogNamesTheRowAndNotItsWords(t *testing.T) {
	p, err := readSayPlan([]byte(`{"row":"f1-r3","zone":"Europe/Paris","say":"Tell me what came in this week","fact":"Only the invoices.\nIn euros, please.","then":["yes","And the one from the plumber?"],` +
		`"kept":["Mail"],"judge":[{"tool":"LIST_MAILS"}],"mails":[{"subject":"Invoice for the kitchen tap","text":"Total due: 80 euros"}]}`))
	if err != nil {
		t.Fatal(err)
	}
	words := p.theirWords()
	for _, want := range []string{"Tell me what came in this week", "Only the invoices.", "In euros, please.", "And the one from the plumber?", "Invoice for the kitchen tap", "Total due: 80 euros"} {
		if !slices.Contains(words, want) {
			t.Errorf("%q isn't hidden: %q", want, words)
		}
	}
	if slices.Contains(words, "yes") || slices.Contains(words, "f1-r3") || slices.Contains(words, "LIST_MAILS") || !slices.IsSortedFunc(words, func(a, b string) int { return len(b) - len(a) }) {
		t.Errorf("a short line, the row or a tool is hidden, or the longest don't come first: %q", words)
	}
	var log bytes.Buffer
	out := &redacting{w: &log, ci: true}
	for _, w := range words {
		out.hide(w, "<row "+p.Row+"'s words>")
	}
	fmt.Fprintf(out, "== said: %s\n", p.Say)
	fmt.Fprintf(out, "FAIL: asking Coach %q: no answer\n", p.Then[1])
	// A mask is a command to the runner, which it takes and never shows: what's shown is every other line.
	var shown []string
	for _, l := range strings.Split(log.String(), "\n") {
		if !strings.HasPrefix(l, "::add-mask::") {
			shown = append(shown, l)
		}
	}
	got := strings.Join(shown, "\n")
	if strings.Contains(got, "came in this week") || strings.Contains(got, "plumber?\"") || !strings.Contains(got, "== said: <row f1-r3's words>\n") || !strings.Contains(got, `FAIL: asking Coach "<row f1-r3's words>": no answer`) {
		t.Errorf("the log says the person's words:\n%s", got)
	}
	if masks := strings.Count(log.String(), "::add-mask::"); masks != len(words) {
		t.Errorf("%d mask(s) for %d line(s) of their words", masks, len(words))
	}
	for _, l := range strings.Split(log.String(), "\n") {
		if m, ok := strings.CutPrefix(l, "::add-mask::"); ok && !slices.Contains(words, m) {
			t.Errorf("a mask that isn't one whole line of their words: %q", l)
		}
	}
	// Both steps hide them before anything is printed: -say once the shops are in their words' place, -seed before a mail goes.
	b, err := os.ReadFile("say.go")
	if err != nil {
		t.Fatal(err)
	}
	run := string(b)[strings.Index(string(b), "func sayRun("):]
	if at, hid, said := strings.Index(run, "plan = plan.at(shops, payShop)"), strings.Index(run, "for _, w := range plan.theirWords() {"), strings.Index(run, `"== said: %s\n"`); at < 0 || hid < at || said < hid {
		t.Errorf("-say doesn't hide the person's words before it prints: at %d, hidden %d, said %d", at, hid, said)
	}
	j, err := os.ReadFile("say_judge.go")
	if err != nil {
		t.Fatal(err)
	}
	seedRun := string(j)[strings.Index(string(j), "func runSeed("):]
	if hid, sent := strings.Index(seedRun, "for _, w := range plan.theirWords() {"), strings.Index(seedRun, "sendMails("); hid < 0 || sent < hid {
		t.Errorf("-seed doesn't hide the mails before it sends them: hidden %d, sent %d", hid, sent)
	}
	var sent bytes.Buffer
	if err := sendMails(context.Background(), okSender{}, "a", "b", "", p.Mails, &sent); err != nil || sent.String() != "  sent: mail 1 of 1\n" {
		t.Errorf("the seed names a mail by its subject: %v %q", err, sent.String())
	}
}

type okSender struct{}

func (okSender) Send(context.Context, string, string, seedMail) (string, error) { return "m1", nil }

// -say hides the person's words in its log before it prints, run and not read: it stops where it opens the transcript, just
// after, and by then what it writes says the row's words in their place, with a mask for each line in CI.
func TestSayHidesThePersonsWordsBeforeItPrints(t *testing.T) {
	dir := t.TempDir()
	plan := dir + "/p.json"
	const say, fact = "Tell me what came in this week", "Only the invoices, in euros"
	if err := os.WriteFile(plan, []byte(`{"row":"f1-r3","zone":"Europe/Paris","say":"`+say+`","fact":"`+fact+`"}`), 0o600); err != nil {
		t.Fatal(err)
	}
	var log bytes.Buffer
	out := &redacting{w: &log, ci: true}
	env := func(k string) string { return map[string]string{"E2E_STACK": "test", sayKeyEnv: "rk_test_x"}[k] }
	if err := sayRun(context.Background(), plan, dir+"/no such folder/t.md", 1, out, env); err == nil {
		t.Fatal("-say went on with no transcript to write to")
	}
	fmt.Fprintf(out, "== said: %s\n  fact: %s\n", say, fact)
	var masks, shown []string
	for _, l := range strings.Split(log.String(), "\n") {
		if m, ok := strings.CutPrefix(l, "::add-mask::"); ok {
			masks = append(masks, m)
		} else {
			shown = append(shown, l)
		}
	}
	if !slices.Contains(masks, say) || !slices.Contains(masks, fact) || strings.Join(shown, "\n") != "== said: <row f1-r3's words>\n  fact: <row f1-r3's words>\n" {
		t.Errorf("-say printed the person's words: masks %q, shown %q", masks, shown)
	}
}
