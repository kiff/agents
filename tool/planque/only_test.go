package planque

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"slices"
	"strings"
	"sync/atomic"
	"testing"

	"github.com/kiff/agents/tool"
)

// feature1 are the operations the fresh Coach's first feature gives it.
var feature1 = []string{"search", "guide", "request", "grants", "status", "catalog", "tools", "read", "withdraw"}

func schemaOf(t *testing.T, raw json.RawMessage) (props map[string]json.RawMessage, actions []string) {
	t.Helper()
	var s struct {
		Properties map[string]json.RawMessage `json:"properties"`
	}
	if err := json.Unmarshal(raw, &s); err != nil {
		t.Fatalf("the schema isn't one: %v", err)
	}
	var a struct {
		Enum []string `json:"enum"`
	}
	_ = json.Unmarshal(s.Properties["action"], &a)
	return s.Properties, a.Enum
}

// An agent given some of planque's operations is offered those alone: their actions and the fields they take, and nothing
// of request's other ways. One given none is offered what it always was, byte for byte.
func TestAPlanqueGivenItsOperationsOffersThoseAlone(t *testing.T) {
	all := New("https://planque.test", "t1", "k", nil)
	if string(all.Spec().InputSchema) != string(all.spec().InputSchema) || all.Spec().Description != all.spec().Description {
		t.Fatal("a planque given every operation isn't offered what it always was")
	}
	cut := all.Only(feature1...).Spec()
	props, actions := schemaOf(t, cut.InputSchema)
	want := slices.Clone(feature1)
	slices.Sort(want)
	slices.Sort(actions)
	if !slices.Equal(actions, want) {
		t.Errorf("the actions offered are %v, want %v", actions, want)
	}
	for _, gone := range []string{"server", "api", "browser"} {
		if _, ok := props[gone]; ok {
			t.Errorf("%s is offered", gone)
		}
	}
	for _, kept := range []string{"action", "entry", "reuse", "uses", "q", "grant", "tool", "arguments", "tools", "taf_name", "name", "agent"} {
		if _, ok := props[kept]; !ok {
			t.Errorf("%s isn't offered", kept)
		}
	}
	if len(cut.InputSchema) >= len(all.Spec().InputSchema) {
		t.Errorf("the cut's schema is %d characters, every operation's %d", len(cut.InputSchema), len(all.Spec().InputSchema))
	}
}

// Every field of planque's schema says which operations it is for, so one added later can't stay in every cut unseen.
func TestEachOfPlanquesFieldsSaysWhichOperationsItsFor(t *testing.T) {
	props, actions := schemaOf(t, New("https://planque.test", "t1", "k", nil).spec().InputSchema)
	for name := range props {
		if _, ok := fieldOps[name]; !ok && name != "action" {
			t.Errorf("%s says no operation it's for", name)
		}
	}
	for name, ops := range fieldOps {
		for _, op := range ops {
			if !slices.Contains(Operations, op) {
				t.Errorf("%s is for %s, which is no operation", name, op)
			}
		}
	}
	for _, a := range actions {
		if !slices.Contains(Operations, a) {
			t.Errorf("the action %s is no operation", a)
		}
	}
	if !slices.Equal(Operations, tool.PlanqueOperations) {
		t.Error("planque's operations aren't the definition's")
	}
}

// An operation the agent wasn't given is refused before anything reaches planque, a way of request's as much as an action;
// one it was given goes.
func TestAPlanqueRefusesWhatItWasntGivenAndSendsNothing(t *testing.T) {
	var hits atomic.Int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		hits.Add(1)
		_, _ = w.Write([]byte(`{"grants":[]}`))
	}))
	defer srv.Close()
	p := New(srv.URL, "t1", "k", srv.Client()).Only(feature1...)
	for _, in := range []string{
		`{"action":"describe","api":{"url":"https://x.test/openapi.json"}}`,
		`{"action":"events","entry":"connector:composio:gmail"}`,
		`{"action":"reads_again","grant":"g1"}`,
		`{"action":"request","server":"https://mcp.example.test","name":"a","taf_name":"A"}`,
		`{"action":"request","api":{"url":"https://x.test/openapi.json"},"name":"a","taf_name":"A"}`,
		`{"action":"request","entry":"browser@1","browser":{"sites":["shop.test"]},"name":"a","taf_name":"A"}`,
	} {
		r, err := p.Call(context.Background(), json.RawMessage(in))
		if err != nil || !r.IsError || !strings.Contains(r.Text, "isn't offered here") || r.Code != tool.CodeCoachRequest {
			t.Errorf("%s: %+v %v", in, r, err)
		}
	}
	if n := hits.Load(); n != 0 {
		t.Fatalf("%d calls reached planque", n)
	}
	if r, err := p.Call(context.Background(), json.RawMessage(`{"action":"grants"}`)); err != nil || hits.Load() == 0 {
		t.Errorf("an operation given didn't go: %+v %v", r, err)
	}
}

// A sign-in reused is held to the way it was made by: under feature 1's nine, a browser's or a key's is refused with
// nothing asked of planque but its list, a provider's app goes, and one the list doesn't hold is refused.
func TestAReusedSignInIsHeldToTheWaysGiven(t *testing.T) {
	var posts atomic.Int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method == http.MethodGet {
			_, _ = w.Write([]byte(`{"grants":[{"id":"g_browser","kind":"browser"},{"id":"g_key","kind":"key"},{"id":"g_gmail","kind":"provider"}]}`))
			return
		}
		posts.Add(1)
		_, _ = w.Write([]byte(`{"id":"g_new","status":"pending"}`))
	}))
	defer srv.Close()
	p := New(srv.URL, "t1", "k", srv.Client()).Only(feature1...)
	ask := func(reuse string) (tool.Result, error) {
		return p.Call(context.Background(), json.RawMessage(`{"action":"request","reuse":"`+reuse+`","name":"a","taf_name":"A","tools":[]}`))
	}
	for _, reuse := range []string{"g_browser", "g_key", "g_none"} {
		if r, err := ask(reuse); err != nil || !r.IsError {
			t.Errorf("reusing %s: %+v %v", reuse, r, err)
		}
	}
	if n := posts.Load(); n != 0 {
		t.Fatalf("%d requests reached planque", n)
	}
	if r, err := ask("g_gmail"); err != nil || posts.Load() == 0 {
		t.Errorf("reusing a provider's app didn't go: %+v %v", r, err)
	}
}

// An agent given feature 1's nine is told the base's words: each operation's, shorter than today's, and nothing of an
// operation it wasn't given. One given an operation the base hasn't written words for, or given every one, is told
// today's words whole.
func TestAPlanqueGivenItsOperationsIsToldTheBasesWords(t *testing.T) {
	all := New("https://planque.test", "t1", "k", nil)
	today := all.spec().Description
	base := all.Only(feature1...).Spec().Description
	if base == today || len(base) >= len(today) {
		t.Fatalf("feature 1's words are %d characters, today's %d", len(base), len(today))
	}
	for _, op := range feature1 {
		if !strings.Contains(base, baseWords[op]) {
			t.Errorf("%s's words aren't said", op)
		}
	}
	for _, never := range []string{"describe", "browser", "events", "server", "reads_again", "kiff_draft", "no_tools", "Wikipedia", "€"} {
		if strings.Contains(base, never) {
			t.Errorf("the base's words name %q", never)
		}
	}
	if got := all.Only(append(slices.Clone(feature1), "events")...).Spec().Description; got != today {
		t.Error("an operation with no base words doesn't keep today's words")
	}
	if all.Spec().Description != today {
		t.Error("every operation isn't told today's words")
	}
	for op := range baseWords {
		if !slices.Contains(Operations, op) {
			t.Errorf("%s has words and is no operation", op)
		}
	}
}

// A reuse is refused, with nothing asked of planque but its list, where that list can't be read, where it answers
// something that isn't the list, and where the connection is of a kind the tool can't tell.
func TestAReuseThatCantBeToldIsRefused(t *testing.T) {
	for name, answer := range map[string]func(w http.ResponseWriter){
		"an error":     func(w http.ResponseWriter) { http.Error(w, `{"error":"down"}`, http.StatusInternalServerError) },
		"not the list": func(w http.ResponseWriter) { _, _ = w.Write([]byte(`{"status":"ok"}`)) },
		"not JSON":     func(w http.ResponseWriter) { _, _ = w.Write([]byte(`the list`)) },
		"an unknown kind": func(w http.ResponseWriter) {
			_, _ = w.Write([]byte(`{"grants":[{"id":"g1","kind":"a_kind_from_later"}]}`))
		},
	} {
		var posts atomic.Int32
		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			if r.Method != http.MethodGet {
				posts.Add(1)
				_, _ = w.Write([]byte(`{"id":"g_new","status":"pending"}`))
				return
			}
			answer(w)
		}))
		p := New(srv.URL, "t1", "k", srv.Client()).Only(feature1...)
		r, err := p.Call(context.Background(), json.RawMessage(`{"action":"request","reuse":"g1","name":"a","taf_name":"A","tools":[]}`))
		srv.Close()
		if err != nil || !r.IsError || posts.Load() != 0 {
			t.Errorf("%s: %+v %v, %d requests sent", name, r, err, posts.Load())
		}
	}
}
