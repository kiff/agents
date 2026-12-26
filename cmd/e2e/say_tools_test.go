package main

import (
	"bytes"
	"context"
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"encoding/json"
	"fmt"
	"io"
	"maps"
	"net/http"
	"os"
	"strings"
	"testing"

	"github.com/kiff/agents/cmd/internal/testaccount"
)

// roundTrip answers a client's requests with a status and a JSON body.
type roundTrip func(*http.Request) (int, string)

func (f roundTrip) RoundTrip(r *http.Request) (*http.Response, error) {
	code, body := f(r)
	return &http.Response{StatusCode: code, Header: http.Header{"Content-Type": {"application/json"}}, Body: io.NopCloser(strings.NewReader(body)), Request: r}, nil
}

// toolsWorld is tafs cloud, KIFF's gateway and KIFF, as far as giving Coach its tools meets them.
type toolsWorld struct {
	early     int // how many reads tafs cloud doesn't offer them yet
	batch     string
	draft     string
	connected bool
	cards     []string // in force
	sent      []string
	refuse    bool // KIFF's gateway takes no batch
}

const aBatch = `{"connections":[{"name":"taf_check","url":"https://cloud.test/v1/mcp","audience":"https://cloud.test/v1/mcp","mode":"verify","control":true},{"name":"tafs_state","url":"https://cloud.test/v1/mcp","audience":"https://cloud.test/v1/mcp","mode":"verify","control":true}]}`

const aCoachDraft = `{"agent_id":"setup","label":"Coach","cards":[{"id":"coach-checks","subject":"setup","grants":[{"action":"taf_check"}]}]}`

func (w *toolsWorld) client(service string) *client {
	return &client{Base: "https://" + service + ".test", HTTP: &http.Client{Transport: roundTrip(func(r *http.Request) (int, string) {
		call := service + " " + r.Method + " " + r.URL.Path
		if r.Method == http.MethodPost {
			w.sent = append(w.sent, call)
		}
		switch call {
		case "cloud GET /v1/setup":
			w.early--
			switch {
			case w.early >= 0:
				return 200, `{"tools":{"state":"given","talks_first":true}}`
			case !w.connected:
				return 200, `{"tools":{"state":"to_give","talks_first":true,"connect":{"body":` + w.batch + `}}}`
			case len(w.cards) == 0:
				return 200, `{"tools":{"state":"to_give","talks_first":true,"card":{"body":` + w.draft + `}}}`
			}
			return 200, `{"tools":{"state":"given"}}`
		case "gateway POST /v1/connections/batch":
			if w.refuse {
				return 403, `{"error":"view_only"}`
			}
			w.connected = true
			return 200, `{}`
		case "kiff POST /v1/me/agent-drafts":
			w.cards = []string{"coach-checks"}
			return 201, `{"id":"d1"}`
		case "kiff GET /v1/me/mandates":
			b, _ := json.Marshal(w.cards)
			var ids []string
			_ = json.Unmarshal(b, &ids)
			l := []string{`{"id":"a-tafs-card","subject":"job-1","active":true}`, `{"id":"coach-old","subject":"setup","active":false}`}
			for _, id := range ids {
				l = append(l, fmt.Sprintf(`{"id":%q,"subject":"setup","active":true}`, id))
			}
			return 200, `{"mandates":[` + strings.Join(l, ",") + `]}`
		case "kiff POST /v1/me/mandates/coach-checks/revoke":
			w.cards = nil
			return 200, `{}`
		}
		return 404, `{"error":"` + call + `"}`
	})}}
}

func (w *toolsWorld) give(out *bytes.Buffer) error {
	return giveCoachTools(context.Background(), w.client("cloud"), w.client("gateway"), w.client("kiff"), "https://cloud.test/", noWait, out)
}

func TestCoachGetsItsToolsAsTheAppGivesThem(t *testing.T) {
	w := &toolsWorld{early: 2, batch: aBatch, draft: aCoachDraft}
	var out bytes.Buffer
	if err := w.give(&out); err != nil {
		t.Fatal(err)
	}
	if got := strings.Join(w.sent, "; "); got != "gateway POST /v1/connections/batch; kiff POST /v1/me/agent-drafts" {
		t.Errorf("sent %s", got)
	}
	if !strings.Contains(out.String(), "2 tools and 1 Cards signed") {
		t.Errorf("said %q", out.String())
	}
	// Taken back: Coach's Cards in force alone, never a taf's.
	w.sent = nil
	if err := takeCoachTools(context.Background(), w.client("kiff"), &out); err != nil {
		t.Fatal(err)
	}
	if got := strings.Join(w.sent, "; "); got != "kiff POST /v1/me/mandates/coach-checks/revoke" || len(w.cards) != 0 {
		t.Errorf("took back by %s", got)
	}
}

// A change asked of a Coach without its own tools can't be made, and that isn't the change's fault: the public log says so
// before the change is asked for, and never that they're there when they aren't.
func TestAChangeSaysWhetherCoachHasItsTools(t *testing.T) {
	for name, c := range map[string]struct {
		w         *toolsWorld
		want, not string
	}{
		"given":           {&toolsWorld{connected: true, cards: []string{"coach-checks"}}, "own tools: given\n", "missing"},
		"not given":       {&toolsWorld{batch: aBatch}, `missing, tafs cloud says "to_give". Not here: tafs_state, `, "tools: given"},
		"not offered yet": {&toolsWorld{early: 1}, "not offered yet", "tools: given"},
		"not read":        {&toolsWorld{batch: `{`}, "couldn't be read", "tools: given"},
	} {
		var out bytes.Buffer
		sayCoachTools(t.Context(), c.w.client("cloud"), &out)
		if !strings.Contains(out.String(), c.want) || strings.Contains(out.String(), c.not) {
			t.Errorf("%s: said %q", name, out.String())
		}
	}
}

func TestCoachToolsThatArentItsOwnAreNotSigned(t *testing.T) {
	for name, w := range map[string]*toolsWorld{
		"a tool at another address": {batch: strings.Replace(aBatch, "https://cloud.test/v1/mcp", "https://other.test/mcp", 1), draft: aCoachDraft},
		"a tool for another reader": {batch: strings.Replace(aBatch, `"audience":"https://cloud.test/v1/mcp"`, `"audience":"https://other.test"`, 1), draft: aCoachDraft},
		"an empty list":             {batch: `{"connections":[]}`, draft: aCoachDraft},
		"a tool nobody knows":       {batch: strings.Replace(aBatch, `"tafs_state"`, `"send_mail"`, 1), draft: aCoachDraft},
		"a tool taken on trust":     {batch: strings.Replace(aBatch, `"mode":"verify"`, `"mode":"trust"`, 1), draft: aCoachDraft},
		"a tool that controls none": {batch: strings.Replace(aBatch, `"control":true`, `"control":false`, 1), draft: aCoachDraft},
	} {
		if err := w.give(&bytes.Buffer{}); err == nil || len(w.sent) != 0 {
			t.Errorf("%s: %v, sent %v", name, err, w.sent)
		}
	}
	for name, draft := range map[string]string{
		"another agent's draft": strings.ReplaceAll(aCoachDraft, `"setup"`, `"job-1"`),
		"another agent's Card":  strings.Replace(aCoachDraft, `"subject":"setup"`, `"subject":"job-1"`, 1),
		"a tool nobody knows":   strings.Replace(aCoachDraft, `"taf_check"`, `"create_refund"`, 1),
		"a Card that opens":     strings.Replace(aCoachDraft, `{"action":"taf_check"}`, `{"action":"taf_check","opens":[{"class":"money"}]}`, 1),
		"a Card with no tool":   strings.Replace(aCoachDraft, `[{"action":"taf_check"}]`, `[]`, 1),
	} {
		w := &toolsWorld{connected: true, batch: aBatch, draft: draft}
		if err := w.give(&bytes.Buffer{}); err == nil || len(w.sent) != 0 {
			t.Errorf("%s: %v, sent %v", name, err, w.sent)
		}
	}
}

func TestCoachToolsNotGivenEndTheRun(t *testing.T) {
	for name, w := range map[string]*toolsWorld{
		"refused at the gateway": {refuse: true, batch: aBatch, draft: aCoachDraft},
		"never offered":          {early: 1000, batch: aBatch, draft: aCoachDraft},
		"there already":          {connected: true, cards: []string{"coach-checks"}},
	} {
		if err := w.give(&bytes.Buffer{}); err == nil {
			t.Errorf("%s: the run went on", name)
		}
	}
}

// The gateway's batch is signed by the approval key, and nothing else is signed there.
func TestTheGatewaysBatchIsSigned(t *testing.T) {
	key, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	got := map[string]string{}
	c := testaccount.GatewayPhone("s", "acct", key, &http.Client{Transport: roundTrip(func(r *http.Request) (int, string) {
		got[r.URL.String()] = r.Header.Get("KIFF-Device-Signature")
		return 200, `{}`
	})})
	for _, path := range []string{testaccount.GatewayBatchPath, "/v1/connections"} {
		if _, err := c.Do(context.Background(), http.MethodPost, path, map[string]any{}); err != nil {
			t.Fatal(err)
		}
	}
	if got["https://mcp.kiff.dev/v1/connections/batch"] == "" || got["https://mcp.kiff.dev/v1/connections"] != "" {
		t.Errorf("signed %v", got)
	}
}

func TestAPlanGivesCoachItsToolsForSomething(t *testing.T) {
	if _, err := readSayPlan([]byte(`{"zone":"Europe/Paris","say":"Every evening.","fact":"None.","coach_tools":true}`)); err == nil {
		t.Error("Coach was given tools for nothing")
	}
	p, err := readSayPlan([]byte(`{"zone":"Europe/Paris","say":"Every evening.","fact":"None.","change":"At 9.","coach_tools":true}`))
	if err != nil || !p.CoachTools {
		t.Errorf("%v, %v", p.CoachTools, err)
	}
}

// The tools the run may give are the ones tafs cloud's contract has, each way: a new one there fails here first.
func TestCoachToolsAreTheContracts(t *testing.T) {
	b, err := os.ReadFile("testdata/setup-coach.json")
	if err != nil {
		t.Fatal(err)
	}
	var c struct {
		Answer struct {
			Tools struct {
				Requests []struct {
					Body struct {
						Connections []struct {
							Name string `json:"name"`
						} `json:"connections"`
						Cards []struct {
							Grants []struct {
								Action string `json:"action"`
							} `json:"grants"`
						} `json:"cards"`
					} `json:"body"`
				} `json:"requests"`
			} `json:"tools"`
		} `json:"answer"`
	}
	if err := json.Unmarshal(b, &c); err != nil {
		t.Fatal(err)
	}
	listed, granted := map[string]bool{}, map[string]bool{}
	for _, r := range c.Answer.Tools.Requests {
		for _, k := range r.Body.Connections {
			listed[k.Name] = true
		}
		for _, k := range r.Body.Cards {
			for _, g := range k.Grants {
				granted[g.Action] = true
			}
		}
	}
	known := map[string]bool{}
	for _, n := range coachToolNames {
		known[n] = true
	}
	if len(known) == 0 || !maps.Equal(known, listed) || !maps.Equal(known, granted) {
		t.Errorf("known %v, listed %v, on a Card %v", known, listed, granted)
	}
}

func TestChatsLeftWaitingAreSetAside(t *testing.T) {
	for name, c := range map[string]struct {
		answers []string
		said    string
		fails   bool
	}{
		"none":             {answers: []string{`{"set_aside":[]}`}},
		"one read of them": {answers: []string{`{"set_aside":["s1","s2"]}`, `{"set_aside":[]}`}, said: "2 chat(s)"},
		"more than a read": {answers: []string{`{"set_aside":["s1","s2"]}`, `{"set_aside":["s3"]}`, `{"set_aside":[]}`}, said: "3 chat(s)"},
		"never at an end":  {answers: []string{`{"set_aside":["s1"]}`}, fails: true},
	} {
		n := 0
		cl := &client{Base: "https://cloud.test", HTTP: &http.Client{Transport: roundTrip(func(r *http.Request) (int, string) {
			if r.Method != http.MethodPost || r.URL.Path != "/v1/home/coach-waiting/set-aside" {
				t.Errorf("%s: %s %s", name, r.Method, r.URL.Path)
			}
			a := c.answers[min(n, len(c.answers)-1)]
			n++
			return 200, a
		})}}
		var out bytes.Buffer
		if err := setCoachAside(context.Background(), cl, &out); (err != nil) != c.fails || c.said == "" && out.Len() > 0 || !strings.Contains(out.String(), c.said) {
			t.Errorf("%s: %v, said %q", name, err, out.String())
		}
	}
}
