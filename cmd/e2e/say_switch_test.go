package main

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"slices"
	"strings"
	"testing"
	"time"
)

// handedBack is a result card for a taf; improves is empty on a new one.
func handedBack(t *testing.T, id, improves string) weeklyThreadCard {
	t.Helper()
	c := card("result", id)
	if err := json.Unmarshal(fmt.Appendf(nil, `{"taf":{"agent":"job-deposits","improves":%q}}`, improves), &c.Card); err != nil {
		t.Fatal(err)
	}
	return c
}

func aChange() weeklyFamily {
	return sayPlan{Fact: "It's mine.", Change: "Ask me past €100 a day."}.changing(func([]weeklyTool) bool { return true }, 6)
}

// A change is signed at the switch, so its hand-over ends the chat with no approval in it. A new taf handed over for a change
// has had no yes at all, and is refused as ever.
func TestAChangeHandedOverNeedsNoApprovalInTheChat(t *testing.T) {
	for improves, fails := range map[string]bool{"job-deposits": false, "": true} {
		chat := &fakeChat{threads: []weeklyThread{{Said: coachAsks.Said, Cards: []weeklyThreadCard{handedBack(t, "r1", improves)}}}}
		r, err := driveCoach(context.Background(), chat, &fakeTafsCloud{}, &fakeWeeklyPhone{version: "v1"}, aChange(), "t1", noWait)
		if (err != nil) != fails || r.Improves == fails || r.Taf != "job-deposits" {
			t.Errorf("improves %q: %+v, %v", improves, r.Improves, err)
		}
	}
}

// Asked in words a second time, the person has nothing more to say: the run ends there, with their fact given once.
func TestTheFactIsGivenOnceToAChange(t *testing.T) {
	chat := &fakeChat{threads: []weeklyThread{
		{Said: []weeklyLine{{"taf", "Which account?"}}},
		{Said: []weeklyLine{{"taf", "I couldn't hand it over."}}},
	}}
	chat.threads[1].Said = append([]weeklyLine{}, chat.threads[1].Said...)
	if _, err := driveCoach(context.Background(), chat, &fakeTafsCloud{}, &fakeWeeklyPhone{}, aChange(), "t1", noWait); !errors.Is(err, errAskedAgain) || !slices.Equal(chat.sent, []string{"It's mine."}) {
		t.Fatalf("said %q, %v", chat.sent, err)
	}
}

// The chat that made the taf holds its result card and its cost: neither is the change's. A read from before the change was
// kept is no answer to it.
func TestAChangeInTheSetUpsChatLeavesOutWhatWasThere(t *testing.T) {
	old := weeklyThread{Said: []weeklyLine{{"owner", "Take my deposits."}, {"taf", "It's ready."}}, Cards: []weeklyThreadCard{handedBack(t, "r1", "")}, Spent: 230}
	next := weeklyThread{Said: append(slices.Clone(old.Said), weeklyLine{"taf", "Here it is."}), Cards: append(slices.Clone(old.Cards), handedBack(t, "r2", "job-deposits")), Spent: 300}
	inner := &fakeChat{threads: []weeklyThread{old, old, next}}
	chat, err := changeChat(context.Background(), sayPlan{ChangeIn: inSetup}, inner, nil, "s1", "taf-1")
	if err != nil {
		t.Fatal(err)
	}
	if s, err := chat.Start(context.Background(), "Make it €100."); err != nil || s != "s1" || !slices.Equal(inner.sent, []string{"Make it €100."}) {
		t.Fatalf("the change was said as %q in %q: %v", inner.sent, s, err)
	}
	inner.threads[1] = old // the read that comes too early
	kept := &keptChat{weeklyChat: chat}
	if th, _ := kept.Thread(context.Background(), "s1"); !th.Behind || len(th.Cards) != 0 || th.Spent != 0 {
		t.Errorf("a read from before the change: behind %v, %d cards, spent %d", th.Behind, len(th.Cards), th.Spent)
	}
	if th, _ := kept.Thread(context.Background(), "s1"); th.Behind || len(th.Cards) != 1 || th.Cards[0].Card.ID != "r2" || th.Spent != 70 {
		t.Errorf("after it: behind %v, cards %+v, spent %d", th.Behind, th.Cards, th.Spent)
	}
}

func TestTheVersionIsReadFromTheHandOversAnswer(t *testing.T) {
	th, err := threadOf([]byte(`{"components":[
		{"session":"s1","component":{"type":"result","id":"r1","taf":{"agent":"a","improves":"a"}},"answer":{"outcome":{"version":2}}},
		{"session":"s1","component":{"type":"result","id":"r2","taf":{"agent":"a","improves":"a"}},"answer":{"outcome":{"failed":"no such taf"}}}]}`))
	if err != nil {
		t.Fatal(err)
	}
	unanswered := th.Cards[0]
	unanswered.Version = 0
	for name, c := range map[string]struct {
		threads []weeklyThread
		n       int
		why     string
	}{
		"made, a read later": {[]weeklyThread{{Cards: []weeklyThreadCard{unanswered}}, {Cards: th.Cards[:1]}}, 2, ""},
		"not made":           {[]weeklyThread{{Cards: th.Cards}}, 0, "no such taf"},
		"sent back":          {[]weeklyThread{{Cards: []weeklyThreadCard{unanswered}}, {Working: true}, {}}, 0, "sent back"},
	} {
		n, err := madeVersion(context.Background(), &fakeChat{threads: c.threads}, "s1", time.Second, func(ctx context.Context) error { return ctx.Err() })
		if n != c.n || (err != nil) != (c.why != "") || err != nil && !strings.Contains(err.Error(), c.why) {
			t.Errorf("%s: version %d, %v", name, n, err)
		}
	}
}

// The phone signs the Card the switch names, between the switch and going live. With no Card to sign it signs nothing, and
// what tafs cloud answers that tap is what the run says: a version that may do more is refused there.
func TestTheSwitchSignsItsCardBeforeItGoesLive(t *testing.T) {
	for name, c := range map[string]struct {
		draft                 string
		refused, signs, fails bool
	}{
		"a changed Card":               {draft: "dr2", signs: true},
		"its words alone":              {},
		"more than before, not signed": {refused: true, fails: true},
	} {
		var did []string
		phone := &fakeWeeklyPhone{version: "v7"}
		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			did = append(did, r.Method+" "+r.URL.Path)
			if strings.HasSuffix(r.URL.Path, "/live") {
				if strings.Contains(phone.confirmed, "dr2") != c.signs {
					t.Errorf("%s: signed %q when it went live", name, phone.confirmed)
				}
				if c.refused {
					http.Error(w, `{"error":"this version may do more: sign for it"}`, http.StatusForbidden)
					return
				}
				_, _ = io.WriteString(w, `{"live":2}`)
				return
			}
			_, _ = fmt.Fprintf(w, `{"switching":{"n":2,"draft":%q}}`, c.draft)
		}))
		signed, err := switchTo(context.Background(), &client{Base: srv.URL, HTTP: srv.Client()}, phone, "taf-1", 2)
		srv.Close()
		want := []string{"POST /v1/tafs/taf-1/versions/2/switch", "POST /v1/tafs/taf-1/versions/2/live"}
		if (err != nil) != c.fails || signed != c.signs || !slices.Equal(did, want) {
			t.Errorf("%s: %q, signed %v, %v", name, did, signed, err)
		}
	}
}

func TestImproveOpensAChatThatIsReadAsItStands(t *testing.T) {
	var said string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		b, _ := io.ReadAll(r.Body)
		said = r.URL.Path + " " + string(b)
		_, _ = io.WriteString(w, `{"session":"s9"}`)
	}))
	defer srv.Close()
	inner := &fakeChat{threads: []weeklyThread{coachAsks}}
	chat, err := changeChat(context.Background(), sayPlan{Change: "Make it 100.", ChangeIn: inImprove}, inner, &client{Base: srv.URL, HTTP: srv.Client()}, "s1", "taf-1")
	if err != nil {
		t.Fatal(err)
	}
	if s, err := chat.Start(context.Background(), "Make it 100."); s != "s9" || err != nil || len(inner.sent) != 0 || said != `/v1/tafs/taf-1/improve {"text":"Make it 100."}` {
		t.Fatalf("Improve: %q in %q, then %q, %v", said, s, inner.sent, err)
	}
}
