package main

import (
	"bytes"
	"context"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"slices"
	"strings"
	"testing"

	"github.com/kiff/agents/cmd/internal/testaccount"
)

// sample is the answer in one of kiff/tafs' contracts, which its own tests
// write from what tafs cloud and KIFF answer, never by hand. The copies in
// testdata were taken from kiff/tafs' contracts/ at 061411a: when a contract
// changes there, copy it again, whole.
func sample(t *testing.T, name string) []byte {
	t.Helper()
	b, err := os.ReadFile("testdata/" + name)
	if err != nil {
		t.Fatal(err)
	}
	var c struct {
		Answer json.RawMessage `json:"answer"`
	}
	if err := json.Unmarshal(b, &c); err != nil || len(c.Answer) == 0 {
		t.Fatalf("%s holds no answer: %v", name, err)
	}
	return c.Answer
}

// served is a tafs cloud that answers every read with one sample.
func served(t *testing.T, name string) *client {
	t.Helper()
	b := sample(t, name)
	s := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write(b)
	}))
	t.Cleanup(s.Close)
	return &client{Base: s.URL, HTTP: s.Client(), Auth: func(*http.Request, []byte) {}}
}

// unsigned is a phone that fails the test when it's asked to sign.
type unsigned struct{ t *testing.T }

func (u unsigned) Do(_ context.Context, method, path string, _ any) (testaccount.Answer, error) {
	u.t.Fatalf("signed %s %s", method, path)
	return testaccount.Answer{}, nil
}

func TestAnAccountsCoachIsReadAsServed(t *testing.T) {
	cloud := served(t, "setup-coach.json")
	id, err := coachOf(context.Background(), cloud)
	if err != nil || id != "taf-c0ac4000000000000000" {
		t.Fatalf("read %q, %v", id, err)
	}
	id, started, err := sayCoach(context.Background(), cloud, unsigned{t}, &redacting{w: io.Discard})
	if err != nil || started || id != "taf-c0ac4000000000000000" {
		t.Fatalf("read %q, started %v, %v", id, started, err)
	}
}

func TestAServedStartThatAsksForCardsIsNeverSigned(t *testing.T) {
	_, started, err := sayCoach(context.Background(), served(t, "setup-start-draft-alone.json"), unsigned{t}, &redacting{w: io.Discard})
	if err == nil || started || !strings.Contains(err.Error(), "nothing was signed") {
		t.Fatalf("started %v, %v", started, err)
	}
}

func TestASignedDraftIsReadAsServed(t *testing.T) {
	var draft map[string]any
	if err := json.Unmarshal(sample(t, "kiff-agent-draft-from-hold.json"), &draft); err != nil {
		t.Fatal(err)
	}
	var out bytes.Buffer
	if err := writeSigned(&out, draft); err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(out.String(), "refund: up to €320 each; more asks you first") {
		t.Fatalf("the signed Card's own words aren't in it:\n%s", out.String())
	}
	// The lines its person reads are printed too: whose idea a tool was, and what it's needed for, stand there and on no Card.
	draft["category_lines"] = []any{map[string]any{"words": "Needed for what you asked: Find payments"}}
	if err := writeSigned(&out, draft); err != nil || !strings.Contains(out.String(), "read on the card:\n    Needed for what you asked: Find payments\n") {
		t.Fatalf("why a look is on the card isn't said (%v):\n%s", err, out.String())
	}
	if got := signedFigures(jsonList(draft["cards"]), nil); len(got) != 2 {
		t.Fatalf("figures %v, want the refund's and the day's", got)
	}
}

func TestAPlanGoesOnWithTheOneChatThatBeganWithIt(t *testing.T) {
	cloud, inner := served(t, "coach-chats.json"), &fakeChat{}
	chat, err := goOn(context.Background(), inner, cloud, "taf-1", "Set up refunds for my shop")
	if err != nil {
		t.Fatal(err)
	}
	if session, err := chat.Start(context.Background(), "Set up refunds for my shop"); err != nil || session != "sess1" || len(inner.sent) != 0 {
		t.Fatalf("session %q, said again %v, %v", session, inner.sent, err)
	}
	if _, err := goOn(context.Background(), inner, cloud, "taf-1", "Set up refunds"); err == nil {
		t.Fatal("went on with a chat that began with other words")
	}
	twice := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		_, _ = w.Write([]byte(`{"chats":[{"session":"s1","title":"Twice"},{"session":"s2","title":"Twice"}]}`))
	}))
	defer twice.Close()
	if _, err := goOn(context.Background(), inner, &client{Base: twice.URL, HTTP: twice.Client(), Auth: func(*http.Request, []byte) {}}, "taf-1", "Twice"); err == nil {
		t.Fatal("picked one of two chats that began with the same words")
	}
}

// The chat as tafs cloud serves it once a taf is set up: its card is answered
// already, by tafs cloud, and it's the taf the run takes over all the same.
func TestATafTafsCloudSetUpIsTakenOver(t *testing.T) {
	th, err := threadOf(sample(t, "coach-conversation.json"))
	if err != nil {
		t.Fatal(err)
	}
	i := slices.IndexFunc(th.Cards, func(c weeklyThreadCard) bool { return c.Card.Type == "result" })
	if i < 0 || !th.Cards[i].Answered || th.Cards[i].Card.Taf == nil {
		t.Fatal("the sample holds no finished taf that tafs cloud answered")
	}
	done := th.Cards[i]
	done.Session = "s1"
	ask := card("approval", "a1")
	ask.Card.Draft = "dr1"
	again := &fakeChat{threads: []weeklyThread{{Cards: []weeklyThreadCard{ask}}, {Cards: []weeklyThreadCard{done}}}}
	cloud := &fakeTafsCloud{approval: weeklyDecision{Outcome: "sign", Ask: signAsk("cards", "tafs.cards.v1|t1|dr1|v2")}, report: weeklyDecision{Outcome: "answered", Answer: "approved"}}
	r, err := driveCoach(context.Background(), again, cloud, &fakeWeeklyPhone{version: "v2"}, pipedriveFamily, "t1", noWait)
	if err != nil || r.Taf != "refunds-x" || len(again.sent) != 0 {
		t.Fatalf("took over %q, sent %d messages more, %v", r.Taf, len(again.sent), err)
	}
	// Going on with that chat later, there's nothing left to approve: the taf is
	// taken over as it is. A chat this run began must have its own approval.
	for _, goesOn := range []bool{true, false} {
		f := pipedriveFamily
		f.GoesOn = goesOn
		r, err := driveCoach(context.Background(), &fakeChat{threads: []weeklyThread{{Cards: []weeklyThreadCard{done}}}}, &fakeTafsCloud{}, &fakeWeeklyPhone{}, f, "t1", noWait)
		if (err == nil) != goesOn || r.Taf != "refunds-x" {
			t.Errorf("going on %v: took over %q, %v", goesOn, r.Taf, err)
		}
	}
}
