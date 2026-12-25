package main

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
)

// fakeChat is Coach's chat as a script: each read of the thread gives the next
// state, and what the owner sent and answered is kept.
type fakeChat struct {
	threads []weeklyThread
	reads   int
	spent   []int64
	sent    []string
	answers map[string]string
	started string
}

func (f *fakeChat) Start(_ context.Context, text string) (string, error) {
	f.started = text
	return "s1", nil
}
func (f *fakeChat) Send(_ context.Context, _, text string) error {
	f.sent = append(f.sent, text)
	// Every read from here has the message, before what Coach says in it.
	for i := min(f.reads, len(f.threads)-1); i < len(f.threads); i++ {
		f.threads[i].Said = append([]weeklyLine{{"owner", text}}, f.threads[i].Said...)
	}
	return nil
}
func (f *fakeChat) Thread(context.Context, string) (weeklyThread, error) {
	i := min(f.reads, len(f.threads)-1)
	th := f.threads[i]
	if len(f.spent) > 0 {
		th.Spent = f.spent[min(f.reads, len(f.spent)-1)]
	}
	f.reads++
	return th, nil
}
func (f *fakeChat) Answer(_ context.Context, c string, a json.RawMessage, _ string) error {
	if f.answers == nil {
		f.answers = map[string]string{}
	}
	f.answers[c] = string(a)
	return nil
}

func noWait(context.Context) error { return nil }

// lateChat serves one read from before the person's message, after each one.
type lateChat struct {
	*fakeChat
	old  weeklyThread
	late bool
}

func (c *lateChat) Send(ctx context.Context, session, text string) error {
	c.old, c.late = c.threads[min(c.reads, len(c.threads))-1], true
	return c.fakeChat.Send(ctx, session, text)
}

func (c *lateChat) Thread(ctx context.Context, session string) (weeklyThread, error) {
	if c.late {
		c.late = false
		return c.old, nil
	}
	return c.fakeChat.Thread(ctx, session)
}

// A read from before the person's last message isn't Coach waiting for another: they say it once.
func TestAReadFromBeforeAMessageIsWaitedOut(t *testing.T) {
	approval := card("approval", "a1")
	approval.Card.Draft = "dr1"
	chat := &lateChat{fakeChat: &fakeChat{threads: []weeklyThread{coachAsks, {Said: coachAsks.Said, Cards: []weeklyThreadCard{approval}}, {Cards: []weeklyThreadCard{card("result", "r1")}}}}}
	cloud := &fakeTafsCloud{approval: weeklyDecision{Outcome: "answered", Answer: "already approved"}}
	f := pipedriveFamily
	f.Job = func([]weeklyTool) bool { return true }
	r, err := driveCoach(context.Background(), chat, cloud, &fakeWeeklyPhone{version: "v1"}, f, "t1", noWait)
	if err != nil || len(chat.sent) != 1 || len(r.Approvals) != 1 {
		t.Errorf("said %q, approved %v, %v", chat.sent, r.Approvals, err)
	}
}

// coachAsks is a chat whose last word is Coach's question, in words.
var coachAsks = weeklyThread{Said: []weeklyLine{{"owner", "Connect Pipedrive"}, {"agent", "Which account?"}}}

var pipedriveFamily = weeklyFamily{Name: "key", Ask: "Connect Pipedrive so a taf can list my people.", Fact: "Use the account testco117.", Job: pipedriveJob, CapUSD: 3, MaxTurn: 8}

func card(typ, id string) weeklyThreadCard {
	return weeklyThreadCard{Session: "s1", Card: component{Type: typ, ID: id}}
}

func TestAWeeklyChatGoesThroughTheComponentRouteToTheHandOver(t *testing.T) {
	approval := card("approval", "a1")
	approval.Card.Grant = "g1"
	result := card("result", "r1")
	result.Card.Taf = &struct {
		Agent        string `json:"agent"`
		Name         string `json:"name"`
		Job          string `json:"job"`
		Draft        string `json:"draft"`
		Improves     string `json:"improves"`
		Note         string `json:"note"`
		Notes        string `json:"notes"`
		Kickoff      string `json:"kickoff"`
		Instructions string `json:"instructions"`
		Disclose     []struct {
			Tool   string   `json:"tool"`
			Fields []string `json:"fields"`
		} `json:"disclose"`
	}{Agent: "agt_new"}
	confirm := card("confirm", "c1")
	confirm.Card.Options = []option{{Value: "yes", Label: "Yes"}, {Value: "change", Label: "Change the limits"}}
	chat := &fakeChat{threads: []weeklyThread{
		{Working: true},
		{Cards: []weeklyThreadCard{confirm}},
		{Cards: []weeklyThreadCard{approval}},
		{Cards: []weeklyThreadCard{result}},
	}}
	cloud := &fakeTafsCloud{approval: weeklyDecision{Outcome: "sign", Ask: signAsk("connect", "tafs.connect.v1|t1|g1|d1")}, report: weeklyDecision{Outcome: "answered", Answer: "approved"}}
	phone := &fakeWeeklyPhone{digest: "d1", tools: jobTools, status: "connected"}
	r, err := driveCoach(context.Background(), chat, cloud, phone, pipedriveFamily, "t1", noWait)
	if err != nil {
		t.Fatal(err)
	}
	if r.Taf != "agt_new" || len(r.Approvals) != 1 || chat.started != pipedriveFamily.Ask {
		t.Fatalf("result %+v, started %q", r, chat.started)
	}
	// The scripted owner never agrees in words: the confirm got its non-agreeing option.
	if chat.answers["c1"] != `"change"` {
		t.Fatalf("the confirm was answered %s", chat.answers["c1"])
	}
}

func TestTheScriptedOwnerNeverApprovesInWords(t *testing.T) {
	c := card("confirm", "c1")
	c.Card.Options = []option{{Value: "yes", Label: "Yes, approve"}, {Value: "ok", Label: "OK"}}
	chat := &fakeChat{threads: []weeklyThread{{Cards: []weeklyThreadCard{c}}}}
	_, err := driveCoach(context.Background(), chat, &fakeTafsCloud{}, &fakeWeeklyPhone{}, pipedriveFamily, "t1", noWait)
	if !errors.Is(err, errInWords) {
		t.Fatalf("err %v; want a card that asks agreement in words to fail the run", err)
	}
	// Coach asking in words gets the owner's fact, never a yes.
	chat = &fakeChat{threads: []weeklyThread{{}}}
	_, _ = driveCoach(context.Background(), chat, &fakeTafsCloud{}, &fakeWeeklyPhone{}, pipedriveFamily, "t1", noWait)
	for _, s := range chat.sent {
		if approvalish.MatchString(s) || s != pipedriveFamily.Fact {
			t.Fatalf("the owner wrote %q", s)
		}
	}
}

func TestNoApprovalCardInTheTurnsFailsTheRun(t *testing.T) {
	chat := &fakeChat{threads: []weeklyThread{coachAsks}}
	_, err := driveCoach(context.Background(), chat, &fakeTafsCloud{}, &fakeWeeklyPhone{}, pipedriveFamily, "t1", noWait)
	if !errors.Is(err, errNoCard) || len(chat.sent) != pipedriveFamily.MaxTurn {
		t.Fatalf("err %v after %d turns", err, len(chat.sent))
	}
}

func TestTheCostCapStopsTheRunBeforeTheNextTurn(t *testing.T) {
	chat := &fakeChat{threads: []weeklyThread{coachAsks}, spent: []int64{1_000_000, 2_500_000, 3_000_000}}
	r, err := driveCoach(context.Background(), chat, &fakeTafsCloud{}, &fakeWeeklyPhone{}, pipedriveFamily, "t1", noWait)
	if !errors.Is(err, errCostCap) || r.Turns != 3 || len(chat.sent) != 2 {
		t.Fatalf("err %v, turns %d, sent %d", err, r.Turns, len(chat.sent))
	}
	if !strings.Contains(err.Error(), "US$3.00 spent") {
		t.Fatalf("the cap's words: %v", err)
	}
}

func TestAHandOverWithNoComponentApprovalFailsTheRun(t *testing.T) {
	chat := &fakeChat{threads: []weeklyThread{{Cards: []weeklyThreadCard{card("result", "r1")}}}}
	if _, err := driveCoach(context.Background(), chat, &fakeTafsCloud{}, &fakeWeeklyPhone{}, pipedriveFamily, "t1", noWait); err == nil {
		t.Fatal("a taf handed over with no approval passed")
	}
}

func confirmCard(agrees string, opts ...option) weeklyThreadCard {
	c := card("confirm", "c1")
	c.Card.Agrees, c.Card.Options = agrees, opts
	return c
}

var (
	agreeOpt  = option{Value: "yes", Label: "Yes, these rules"}
	changeOpt = option{Value: "change", Label: "Change them"}
)

func TestAConfirmAgreeingToAShownNoticeIsTappedAndReported(t *testing.T) {
	notice := card("notice", "n1")
	chat := &fakeChat{threads: []weeklyThread{{Cards: []weeklyThreadCard{notice, confirmCard("n1", agreeOpt, changeOpt)}}, {}}}
	r, _ := driveCoach(context.Background(), chat, &fakeTafsCloud{}, &fakeWeeklyPhone{}, pipedriveFamily, "t1", noWait)
	if chat.answers["c1"] != `"yes"` || len(r.Taps) == 0 || r.Taps[0] != (weeklyTap{Card: "c1", Words: "Yes, these rules", Agrees: "n1"}) {
		t.Fatalf("answered %s, taps %+v", chat.answers["c1"], r.Taps)
	}
}

func TestAConfirmAgreeingToANoticeNotShownIsNeverTapped(t *testing.T) {
	chat := &fakeChat{threads: []weeklyThread{{Cards: []weeklyThreadCard{confirmCard("n9", agreeOpt)}}}}
	_, err := driveCoach(context.Background(), chat, &fakeTafsCloud{}, &fakeWeeklyPhone{}, pipedriveFamily, "t1", noWait)
	if !errors.Is(err, errInWords) || chat.answers["c1"] != "" {
		t.Fatalf("err %v, answered %q", err, chat.answers["c1"])
	}
}

func TestAnAllAgreeingConfirmWithNoNoticeFailsTheRun(t *testing.T) {
	chat := &fakeChat{threads: []weeklyThread{{Cards: []weeklyThreadCard{confirmCard("", agreeOpt, option{Value: "ok", Label: "OK"})}}}}
	if _, err := driveCoach(context.Background(), chat, &fakeTafsCloud{}, &fakeWeeklyPhone{}, pipedriveFamily, "t1", noWait); !errors.Is(err, errInWords) {
		t.Fatalf("err %v", err)
	}
}

func TestAMixedConfirmTakesTheOptionThatDoesntAgree(t *testing.T) {
	chat := &fakeChat{threads: []weeklyThread{{Cards: []weeklyThreadCard{confirmCard("", agreeOpt, changeOpt)}}, {}}}
	r, _ := driveCoach(context.Background(), chat, &fakeTafsCloud{}, &fakeWeeklyPhone{}, pipedriveFamily, "t1", noWait)
	if chat.answers["c1"] != `"change"` || len(r.Taps) == 0 || r.Taps[0].Agrees != "" {
		t.Fatalf("answered %s, taps %+v", chat.answers["c1"], r.Taps)
	}
}

func TestTheWeeklyModeNeedsItsFamilyAndItsKeys(t *testing.T) {
	env := func(string) string { return "" }
	if err := runWeeklyMode(context.Background(), "managed", &redacting{w: &strings.Builder{}}, env); err == nil || !strings.Contains(err.Error(), "no such family") {
		t.Fatalf("a family not set up: %v", err)
	}
	// The account's secrets, which both families share, are never a skip:
	// with the family's own set and the account's not, the run fails.
	own := func(k string) string {
		if k == "PROOF_PIPEDRIVE_KEY" {
			return "set"
		}
		return ""
	}
	if err := runWeeklyMode(context.Background(), "key", &redacting{w: &strings.Builder{}}, own); err == nil || !strings.Contains(err.Error(), "is required") {
		t.Fatalf("no account secrets: %v", err)
	}
	if !strings.Contains(weeklyFamilies["key"].Ask, "%s") {
		t.Fatal("the key family's request doesn't name the taf for the sweep")
	}
}

func TestTheWeeklySummaryNamesTheOutcomeAndTheTaps(t *testing.T) {
	r := weeklyResult{Turns: 4, Spent: 1_200_000, Approvals: []string{"approved"}, Taps: []weeklyTap{{Card: "c1", Words: "Yes, these rules", Agrees: "n1"}, {Card: "c2", Words: "Change them"}}}
	s := weeklySummary(weeklyFamilies["key"], r, nil)
	for _, want := range []string{"key family: PASS", "4 turns, US$1.20 of US$3.00", "1 approvals", `tapped "Yes, these rules", agreeing to a rules notice`, `tapped "Change them"`} {
		if !strings.Contains(s, want) {
			t.Errorf("missing %q in:\n%s", want, s)
		}
	}
	if strings.Contains(s, "n1") || strings.Contains(s, "c1") {
		t.Errorf("the summary names an id:\n%s", s)
	}
	failed := weeklySummary(weeklyFamilies["key"], r, errMoreThanTheJob)
	if !strings.Contains(failed, "FAIL: asked for more than the job") {
		t.Errorf("a failure:\n%s", failed)
	}
}

// weeklyEnv is a job's environment: every secret set but those in unset, and
// the step's summary and outputs in files of the test's own.
func weeklyEnv(t *testing.T, lastSkipped string, unset ...string) (func(string) string, string, string) {
	dir := t.TempDir()
	summary, output := filepath.Join(dir, "summary"), filepath.Join(dir, "output")
	return func(k string) string {
		switch {
		case slices.Contains(unset, k):
			return ""
		case k == "WEEKLY_LAST_SKIPPED":
			return lastSkipped
		case k == "GITHUB_STEP_SUMMARY":
			return summary
		case k == "GITHUB_OUTPUT":
			return output
		}
		return "set"
	}, summary, output
}

func TestTheFirstSkipWarnsAndSaysNotProved(t *testing.T) {
	for _, c := range []struct{ family, unset, last string }{
		{"key", "PROOF_PIPEDRIVE_KEY", ""},
		{"own-key", "E2E_DESK_KEY", "key"},
		{"own-key", "E2E_VENDOR", ""},
		// "own-key" skipped last time isn't "key": the names are whole.
		{"key", "PROOF_PIPEDRIVE_KEY", "own-key"},
	} {
		env, summary, output := weeklyEnv(t, c.last, c.unset)
		var out strings.Builder
		skipped, err := weeklySkip(weeklyFamilies[c.family], &out, env)
		if !skipped || err != nil {
			t.Fatalf("%s without %s, last skipped %q: skipped %v, %v", c.family, c.unset, c.last, skipped, err)
		}
		if !strings.HasPrefix(out.String(), "::warning ") || !strings.Contains(out.String(), c.unset+" not set") {
			t.Errorf("the warning: %q", out.String())
		}
		s, _ := os.ReadFile(summary)
		if !strings.Contains(string(s), c.family+" family: skipped, not proved") || strings.Contains(string(s), "PASS") {
			t.Errorf("the summary:\n%s", s)
		}
		if o, _ := os.ReadFile(output); string(o) != "skipped=true\n" {
			t.Errorf("the step's outputs: %q", o)
		}
	}
}

func TestASecondSkipInARowFailsTheJob(t *testing.T) {
	env, summary, output := weeklyEnv(t, "key own-key", "E2E_DESK_KEY")
	skipped, err := weeklySkip(weeklyFamilies["own-key"], io.Discard, env)
	if !skipped || err == nil || !strings.Contains(err.Error(), "skipped twice in a row") {
		t.Fatalf("skipped %v, %v", skipped, err)
	}
	if s, _ := os.ReadFile(summary); !strings.Contains(string(s), "own-key family: FAIL: skipped twice in a row, not proved") {
		t.Errorf("the summary:\n%s", s)
	}
	// Kept skipped, so a third skip fails too.
	if o, _ := os.ReadFile(output); string(o) != "skipped=true\n" {
		t.Errorf("the step's outputs: %q", o)
	}
	// Through the mode itself: it ends there, before any account is reached.
	if err := runWeeklyMode(context.Background(), "own-key", &redacting{w: &strings.Builder{}}, env); err == nil || !strings.Contains(err.Error(), "skipped twice") {
		t.Fatalf("the mode: %v", err)
	}
}

func TestASkipThatCantBeKeptFailsTheJob(t *testing.T) {
	env, _, _ := weeklyEnv(t, "", "PROOF_PIPEDRIVE_KEY")
	bad := func(k string) string {
		if k == "GITHUB_OUTPUT" {
			return filepath.Join(t.TempDir(), "no", "such", "dir", "output")
		}
		return env(k)
	}
	if skipped, err := weeklySkip(weeklyFamilies["key"], io.Discard, bad); !skipped || err == nil {
		t.Fatalf("skipped %v, %v", skipped, err)
	}
}

// A card that names a grant the setup agent didn't ask for is someone else's:
// the run stops before the phone acts, and the grant isn't recorded, so the
// cleanup never disconnects it.
func TestAGrantTheSetupAgentDidntAskForIsNeitherApprovedNorTakenAway(t *testing.T) {
	approval := card("approval", "a1")
	approval.Card.Grant = "g_theirs"
	chat := &fakeChat{threads: []weeklyThread{{Cards: []weeklyThreadCard{approval}}}}
	cloud := &fakeTafsCloud{approval: weeklyDecision{Outcome: "sign", Ask: signAsk("connect", "tafs.connect.v1|t1|g_theirs|d1")}}
	phone := &fakeWeeklyPhone{digest: "d1", tools: jobTools, status: "connected", notAsked: map[string]bool{"g_theirs": true}}
	r, err := driveCoach(context.Background(), chat, cloud, phone, pipedriveFamily, "t1", noWait)
	if !errors.Is(err, errNotAsked) {
		t.Fatalf("got %v", err)
	}
	if len(r.Grants) != 0 || len(r.Approvals) != 0 || cloud.asked != nil || phone.approved != nil || phone.confirmed != "" {
		t.Fatalf("the phone acted: grants %v, approvals %v, cloud asked %v, approved %s", r.Grants, r.Approvals, cloud.asked, phone.approved)
	}
}

// The cleanup takes away what the run recorded: its grants, and its taf only
// if the run made it. A taf Coach installed into, there before the run, is
// left as it is.
func TestTheCleanupArchivesOnlyATafTheRunMade(t *testing.T) {
	before := map[string]bool{"agt_old": true}
	for _, c := range []struct {
		taf      string
		another  string
		archived []string
		mine     int
	}{
		{"agt_new", "", []string{"agt_new"}, 3},
		{"agt_new", "agt_2", []string{"agt_new", "agt_2"}, 4},
		{"agt_new", "agt_old", []string{"agt_new"}, 3},
		{"agt_old", "", nil, 2},
		{"", "", nil, 2},
	} {
		var gone, archived []string
		r := weeklyResult{Grants: []string{"g1", "g2"}, Taf: c.taf, Another: c.another}
		mine := weeklyCleanup(r, before, io.Discard,
			func(g string) error { gone = append(gone, g); return nil },
			func(taf string) error { archived = append(archived, taf); return nil })
		if !slices.Equal(gone, []string{"g1", "g2"}) || !slices.Equal(archived, c.archived) || mine != c.mine {
			t.Errorf("taf %q: disconnected %v, archived %v, %d taken away", c.taf, gone, archived, mine)
		}
	}
}

// A chat that isn't being worked on yet, whose last word is the person's, is
// waited for: nothing is said again before Coach has begun.
func TestAMessageCoachHasntBegunOnIsWaitedFor(t *testing.T) {
	mine := weeklyThread{Said: []weeklyLine{{"owner", "Connect Pipedrive"}}}
	asked := weeklyThread{Said: mine.Said, Cards: []weeklyThreadCard{questionsCard("q1", 1)}}
	chat := &fakeChat{threads: []weeklyThread{mine, mine, asked}}
	th, err := settled(context.Background(), chat, "s1", noWait)
	if err != nil || len(th.Cards) != 1 || chat.reads != 3 {
		t.Fatalf("read %d times, %d cards, %v", chat.reads, len(th.Cards), err)
	}
	// Read before its first message is kept, a chat has no words: Coach hasn't begun there either.
	chat = &fakeChat{threads: []weeklyThread{{}, mine, asked}}
	if th, err := settled(context.Background(), chat, "s1", noWait); err != nil || len(th.Cards) != 1 || chat.reads != 3 {
		t.Fatalf("an empty chat: read %d times, %d cards, %v", chat.reads, len(th.Cards), err)
	}
	// One that never begins is given up on, so the run ends.
	chat = &fakeChat{threads: []weeklyThread{mine}}
	if _, err := settled(context.Background(), chat, "s1", noWait); err != nil || chat.reads != startReads+1 {
		t.Fatalf("read %d times, %v", chat.reads, err)
	}
}

type lapsingCloud struct {
	fakeTafsCloud
	asked []string
}

func (l *lapsingCloud) Approval(ctx context.Context, c string, body map[string]any) (weeklyDecision, error) {
	if l.asked = append(l.asked, c); len(l.asked) == 1 {
		return weeklyDecision{}, errNotWaiting
	}
	return l.fakeTafsCloud.Approval(ctx, c, body)
}

// An approval Coach showed again since is left, and the one that waits is tapped.
func TestAnApprovalShownAgainIsTappedWhereItWaits(t *testing.T) {
	first, again, done := card("approval", "a1"), card("approval", "a2"), card("result", "r1")
	first.Card.Draft, again.Card.Draft = "dr1", "dr1"
	cloud := &lapsingCloud{fakeTafsCloud: fakeTafsCloud{approval: weeklyDecision{Outcome: "sign", Ask: signAsk("cards", "tafs.cards.v1|t1|dr1|v2")}, report: weeklyDecision{Outcome: "answered", Answer: "approved"}}}
	chat := &fakeChat{threads: []weeklyThread{{Cards: []weeklyThreadCard{first}}, {Cards: []weeklyThreadCard{again}}, {Cards: []weeklyThreadCard{done}}}}
	r, err := driveCoach(context.Background(), chat, cloud, &fakeWeeklyPhone{version: "v2"}, pipedriveFamily, "t1", noWait)
	if err != nil || len(r.Approvals) != 1 || strings.Join(cloud.asked, " ") != "a1 a2" {
		t.Fatalf("tapped %v, %d approvals, %v", cloud.asked, len(r.Approvals), err)
	}
}
