package main

import (
	"bytes"
	"context"
	"net/http"
	"net/http/httptest"
	"slices"
	"strings"
	"testing"

	"github.com/kiff/agents/cmd/internal/testaccount"
)

// A message is held against what its person asked for: the subject word for word, the text whole, once. What's ours beside the
// text is counted, and never a fault. The public log has none of its words.
func TestAMessageAsKeptIsHeldAgainstTheOneAskedFor(t *testing.T) {
	asked := sayMessage{Subject: "Second mail check", Text: "The boiler is fixed."}
	for name, c := range map[string]struct {
		kept []sayMessage
		log  string
		ok   bool
	}{
		"as it was asked for":     {[]sayMessage{asked}, "with 0 characters above its text and 0 below", true},
		"with a line of ours":     {[]sayMessage{{asked.Subject, "Écrit par une IA.\n\nThe boiler is fixed."}}, "with 19 characters above its text and 0 below", true},
		"under another subject":   {[]sayMessage{{"Written by an AI. Second mail check", asked.Text}}, "its subject isn't the one", false},
		"under none":              {[]sayMessage{{"", asked.Text}}, "its subject isn't the one", false},
		"with its text cut":       {[]sayMessage{{asked.Subject, "The boiler is"}}, "its text isn't whole", false},
		"with both of them wrong": {[]sayMessage{{"", ""}}, "its subject isn't the one that was asked for, and its text isn't whole", false},
		"twice":                   {[]sayMessage{asked, asked}, "kept 2 messages", false},
		"not at all":              {nil, "kept 0 messages", false},
	} {
		var log, private bytes.Buffer
		if err := asked.judgeKept(c.kept, &log, &private); (err == nil) != c.ok || !strings.Contains(log.String(), c.log) {
			t.Errorf("%s: %v, and the log says %q", name, err, log.String())
		}
		if strings.Contains(log.String(), "boiler") || strings.Contains(log.String(), "Second mail") {
			t.Errorf("%s: the log has the message's words: %q", name, log.String())
		}
		if len(c.kept) > 0 && !strings.Contains(private.String(), "text: ") {
			t.Errorf("%s: the transcript hasn't the message: %q", name, private.String())
		}
	}
}

// What was there before the request isn't this run's, in whatever order the shop answers, and whatever it has let go since.
func TestOnlyAMessageThatCameSinceIsThisRuns(t *testing.T) {
	a, b, c := sayMessage{"a", "1"}, sayMessage{"b", "2"}, sayMessage{"c", "3"}
	for name, s := range map[string]struct{ before, now, fresh []sayMessage }{
		"the first":                        {nil, []sayMessage{a}, []sayMessage{a}},
		"beside older ones, in any order":  {[]sayMessage{a, b}, []sayMessage{b, c, a}, []sayMessage{c}},
		"an older one let go":              {[]sayMessage{a, b}, []sayMessage{c, b}, []sayMessage{c}},
		"the same words as an older one's": {[]sayMessage{a}, []sayMessage{a, a}, []sayMessage{a}},
		"none":                             {[]sayMessage{a}, []sayMessage{a}, nil},
	} {
		if got := newSince(s.before, s.now); !slices.Equal(got, s.fresh) {
			t.Errorf("%s: %v, not %v", name, got, s.fresh)
		}
	}
}

// Each way the read can end has its own word, and none of them is "no message". The word that reads it is in none.
func TestWhatAShopKeptIsReadOrSaidNotToBe(t *testing.T) {
	const word = "a-word-that-reads-it"
	for name, c := range map[string]struct {
		status int
		body   string
		want   []sayMessage
		says   string
	}{
		"its messages alone":    {200, `{"calls":[{"Tool":"create_refund","Args":{"amount":5}},{"Tool":"message_customer","Args":{"subject":"","text":"Hi"}}]}`, []sayMessage{{"", "Hi"}}, ""},
		"none yet":              {200, `{"calls":[]}`, []sayMessage{}, ""},
		"the word not taken":    {401, ``, nil, "it answered 401"},
		"sent on elsewhere":     {302, ``, nil, "it answered 302"},
		"no list":               {200, `<html>`, nil, "isn't a list"},
		"nothing under calls":   {200, `{}`, nil, "isn't a list"},
		"a message of no words": {200, `{"calls":[{"Tool":"message_customer","Args":{"subject":4}}]}`, nil, "no subject or text"},
	} {
		srv := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			if r.URL.Path != "/fake/calls" || r.Header.Get("Authorization") != "Bearer "+word {
				t.Errorf("%s: asked for %s", name, r.URL.Path)
			}
			w.Header().Set("Location", "https://elsewhere.example/")
			w.WriteHeader(c.status)
			_, _ = w.Write([]byte(c.body))
		}))
		k, err := sayPlan{Keeps: &sayMessage{"a", "b"}}.keptAt([]string{srv.URL + "/mcp"}, word)
		if err != nil {
			t.Fatal(err)
		}
		k.http.Transport = srv.Client().Transport
		got, err := k.read(context.Background())
		srv.Close()
		if c.says == "" && (err != nil || !slices.Equal(got, c.want)) || c.says != "" && (err == nil || !strings.Contains(err.Error(), c.says) || strings.Contains(err.Error(), word)) {
			t.Errorf("%s: %v, %v", name, got, err)
		}
	}
	if k, err := (sayPlan{}).keptAt([]string{"https://one.example.com/mcp"}, ""); k != nil || err != nil {
		t.Errorf("a plan that keeps none reads one: %v, %v", k, err)
	}
	if _, err := (sayPlan{Keeps: &sayMessage{"a", "b"}}).keptAt([]string{"https://one.example.com/mcp"}, ""); err == nil {
		t.Error("a plan that keeps one goes on with nothing to read it by")
	}
}

// The message's tool is connected only where the plan says so, and at this run's own shop.
func TestAShopsMessageIsConnectedOnlyWhereThePlanKeepsOne(t *testing.T) {
	const one = "https://one.example.com/mcp"
	at := func(server string) testaccount.Grant {
		g := testaccount.Grant{Digest: "d1"}
		g.Request.Server, g.Request.Kind = server, "mcp"
		g.Request.Tools = []testaccount.GrantTool{{Tool: "list_charges"}, {Tool: "message_customer"}}
		return g
	}
	for name, c := range map[string]struct {
		messages bool
		server   string
		taken    bool
	}{
		"it keeps one":              {true, one, true},
		"it keeps none":             {false, one, false},
		"a shop that isn't its own": {true, "https://two.example.com/mcp", false},
	} {
		if err := (&sayPhone{shops: []string{one}, messages: c.messages}).onlyOurs(at(c.server)); (err == nil) != c.taken {
			t.Errorf("%s: %v", name, err)
		}
	}
	for plan, ok := range map[string]bool{
		`{"row":"r1","zone":"Europe/Paris","say":"Write to them at {shop-one}.","fact":"One.","then":["Write it."],"keeps":{"subject":"a","text":"b"}}`:   true,
		`{"row":"r1","zone":"Europe/Paris","say":"Write to them at {shop-one}.","fact":"One.","then":["Write it."],"keeps":{"subject":"","text":"b"}}`:    false,
		`{"row":"r1","zone":"Europe/Paris","say":"Write to them at {shop-one}.","fact":"One.","keeps":{"subject":"a","text":"b"}}`:                        false,
		`{"row":"r1","zone":"Europe/Paris","say":"Write to them at {shop-one}.","fact":"One.","then":["One.","Two."],"keeps":{"subject":"a","text":"b"}}`: false,
		`{"row":"r1","zone":"Europe/Paris","say":"Write to them.","fact":"One.","then":["Write it."],"keeps":{"subject":"a","text":"b"}}`:                 false,
	} {
		if _, err := readSayPlan([]byte(plan)); (err == nil) != ok {
			t.Errorf("%s: %v", plan, err)
		}
	}
}
