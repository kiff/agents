package main

import (
	"bytes"
	"context"
	"encoding/json"
	"io"
	"maps"
	"net/http"
	"os"
	"strings"
	"testing"
)

// roundTrip answers a client's requests with a status and a JSON body.
type roundTrip func(*http.Request) (int, string)

func (f roundTrip) RoundTrip(r *http.Request) (*http.Response, error) {
	code, body := f(r)
	return &http.Response{StatusCode: code, Header: http.Header{"Content-Type": {"application/json"}}, Body: io.NopCloser(strings.NewReader(body)), Request: r}, nil
}

// A change asked of a Coach without its own tools can't be made, and that isn't the change's fault: the public log says so
// before the change is asked for, and never that they're there when they aren't.
func TestAChangeSaysWhetherCoachHasItsTools(t *testing.T) {
	for name, c := range map[string]struct{ answer, want, not string }{
		"given":           {`{"tools":{"state":"given"}}`, "own tools: given\n", "missing"},
		"not given":       {`{"tools":{"state":"to_give","talks_first":true}}`, `missing, tafs cloud says "to_give". Not here: tafs_state, `, "tools: given"},
		"not offered yet": {`{"tools":{"state":"given","talks_first":true}}`, "not offered yet", "tools: given"},
		"not read":        {`{`, "couldn't be read", "tools: given"},
	} {
		cloud := &client{Base: "https://cloud.test", HTTP: &http.Client{Transport: roundTrip(func(r *http.Request) (int, string) {
			if r.Method+" "+r.URL.Path != "GET /v1/setup" {
				return 404, `{}`
			}
			return 200, c.answer
		})}}
		var out bytes.Buffer
		sayCoachTools(t.Context(), cloud, &out)
		if !strings.Contains(out.String(), c.want) || strings.Contains(out.String(), c.not) {
			t.Errorf("%s: said %q", name, out.String())
		}
	}
}

// What Coach needs its own tools for can't be shown on the test stack: such a plan is refused as it's read, before anything is
// paid, and a change that doesn't say whether it needs them is asked to.
func TestAPlanSaysWhatTheTestStackCantShow(t *testing.T) {
	const start = `{"row":"r1","zone":"Europe/Paris","say":"Every evening.","fact":"None."`
	for plan, want := range map[string]string{
		`,"change":"At 9.","change_fact":"Yes.","coach_tools":true}`:                       "can't be given on the test stack",
		`,"change":"Now another.","change_fact":"Yes.","another":true,"coach_tools":true}`: "can't be given on the test stack",
		`,"coach":["What does my taf do?"],"coach_tools":true}`:                            "can't be given on the test stack",
		`,"change":"At 9.","change_fact":"Yes."}`:                                          "a change says coach_tools",
		`,"change":"Now another.","change_fact":"Yes.","another":true}`:                    "a change says coach_tools",
		`,"change":"Ask me each time.","change_fact":"Yes.","coach_tools":false}`:          "",
		`}`: "",
	} {
		if _, err := readSayPlan([]byte(start + plan)); (err == nil) != (want == "") || err != nil && !strings.Contains(err.Error(), want) {
			t.Errorf("%s: %v", plan, err)
		}
	}
}

// The tools a run says are missing are the ones tafs cloud's contract has, each way: a new one there fails here first.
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
