package main

import (
	"context"
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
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

	"github.com/kiff/agents/cmd/internal/testaccount"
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
	return sayPlan{Fact: "It's mine.", Change: "Ask me past €100 a day.", ChangeFact: "Both shops."}.changing(func([]weeklyTool) bool { return true }, 6)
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
	if _, err := driveCoach(context.Background(), chat, &fakeTafsCloud{}, &fakeWeeklyPhone{}, aChange(), "t1", noWait); !errors.Is(err, errAskedAgain) || !slices.Equal(chat.sent, []string{"Both shops."}) {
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

// One yes for a new version, on what it changes: its Card where the switch names one, the install itself where tafs cloud
// asks a fingerprint for it, and nothing where a tap is enough. The install's signature is by the approval key alone.
func TestANewVersionTakesOneYes(t *testing.T) {
	approval, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	for name, c := range map[string]struct{ switched, signed string }{
		"a changed Card":           {`{"switching":{"n":2,"draft":"dr2"},"change":{"confirm":"fingerprint"}}`, "its Card"},
		"its words alone":          {`{"switching":{"n":2},"change":{"confirm":"fingerprint"}}`, "the install"},
		"a tap is enough":          {`{"switching":{"n":2},"change":{"confirm":"tap"}}`, "nothing"},
		"nothing said of the yes":  {`{"switching":{"n":2}}`, "the install"},
		"refused, whatever signed": {`{"switching":{"n":2},"change":{"confirm":"tap"},"refuse":true}`, ""},
	} {
		var did []string
		phone := &fakeWeeklyPhone{version: "v7"}
		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			did = append(did, r.Method+" "+r.URL.Path)
			sealed := r.Header.Get("KIFF-Device-Signature")
			if !strings.HasSuffix(r.URL.Path, "/live") {
				if sealed != "" {
					t.Errorf("%s: the switch was signed", name)
				}
				_, _ = io.WriteString(w, c.switched)
				return
			}
			if (phone.confirmed != "") != (c.signed == "its Card") {
				t.Errorf("%s: confirmed %q when it went live", name, phone.confirmed)
			}
			if (sealed != "") != (c.signed == "the install") || sealed != "" && !signedBy(&approval.PublicKey, "ten_1", r, sealed) {
				t.Errorf("%s: the install was signed %q", name, sealed)
			}
			if strings.Contains(c.switched, "refuse") {
				http.Error(w, `{"error":"no"}`, http.StatusForbidden)
				return
			}
			_, _ = io.WriteString(w, `{"live":2}`)
		}))
		tt := &test{hc: srv.Client(), tenant: "ten_1", cfg: config{cloud: srv.URL, session: "s"}, phone: &testaccount.Phone{ApprovalKey: approval}}
		signed, err := switchTo(context.Background(), &client{Base: srv.URL, HTTP: srv.Client()}, tt.sealed(), phone, "taf-1", 2)
		srv.Close()
		want := []string{"POST /v1/tafs/taf-1/versions/2/switch", "POST /v1/tafs/taf-1/versions/2/live"}
		if (err != nil) != (c.signed == "") || signed != c.signed || !slices.Equal(did, want) {
			t.Errorf("%s: %q, signed %q, %v", name, did, signed, err)
		}
	}
}

// signedBy is whether key made the header's signature over this request, as KIFF reads it (kiff.request.v1).
func signedBy(key *ecdsa.PublicKey, tenant string, r *http.Request, header string) bool {
	at, v1, _ := strings.Cut(strings.TrimPrefix(header, "t="), ",v1=")
	sig, err := base64.StdEncoding.DecodeString(v1)
	body, _ := io.ReadAll(r.Body)
	sum := sha256.Sum256(body)
	digest := sha256.Sum256([]byte(strings.Join([]string{"kiff.request.v1", tenant, r.Method, r.URL.Path, hex.EncodeToString(sum[:]), at}, "\n")))
	return err == nil && ecdsa.VerifyASN1(key, digest[:], sig)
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

// A taf's next run is read as its person has it on their list, and one that wasn't read never passes for a taf with no hours.
func TestTheNextRunIsWhatItsPersonReads(t *testing.T) {
	for name, c := range map[string]struct {
		status       int
		answer, want string
	}{
		"it has one":      {200, `{"tafs":[{"id":"taf-0","next_run_words":"Next run Mon 08:00"},{"id":"taf-1","next_run_words":"Next run Tue 07:00"}]}`, "Next run Tue 07:00"},
		"it has none":     {200, `{"tafs":[{"id":"taf-1"}]}`, "no next run"},
		"not on the list": {200, `{"tafs":[{"id":"taf-0","next_run_words":"Next run Mon 08:00"}]}`, "not on the list"},
		"not read":        {503, `{"error":"try again"}`, "not read"},
	} {
		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
			w.WriteHeader(c.status)
			_, _ = io.WriteString(w, c.answer)
		}))
		if got := nextRun(context.Background(), &client{Base: srv.URL, HTTP: srv.Client()}, "taf-1"); got != c.want {
			t.Errorf("%s: %q, want %q", name, got, c.want)
		}
		srv.Close()
	}
}
