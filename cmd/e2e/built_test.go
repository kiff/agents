package main

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

func builtFixture(agent string) builtAsk {
	return builtAsk{Method: http.MethodPost, Path: "/v1/me/agent-drafts", Body: map[string]any{
		"agent_id": agent, "label": "Refunds",
		"cards": []any{map[string]any{"subject": agent, "on_exceed": "owner"}, map[string]any{"subject": agent, "on_exceed": "refuse"}},
	}}
}

// The bench checks a built set as the owner's app does before it signs: KIFF's draft route alone, a draft's keys
// alone, the card's agent at the top and on every Card.
func TestABuiltSetIsCheckedAsTheAppChecksIt(t *testing.T) {
	if err := builtChecked(builtFixture("refunds-x"), "refunds-x"); err != nil {
		t.Fatalf("a built set the app signs: %v", err)
	}
	for name, mutate := range map[string]func(*builtAsk){
		"another route":         func(a *builtAsk) { a.Path = "/v1/me/agent-drafts/x/confirm" },
		"another agent on top":  func(a *builtAsk) { a.Body["agent_id"] = "other" },
		"another agent's Card":  func(a *builtAsk) { a.Body["cards"].([]any)[1].(map[string]any)["subject"] = "other" },
		"a key a draft doesn't": func(a *builtAsk) { a.Body["revises"] = "card-1" },
		"no Card":               func(a *builtAsk) { a.Body["cards"] = []any{} },
	} {
		ask := builtFixture("refunds-x")
		mutate(&ask)
		if builtChecked(ask, "refunds-x") == nil {
			t.Errorf("%s: signed", name)
		}
	}
}

// A built set is created and confirmed only once KIFF's own preview words it whole; an unworded preview creates
// nothing.
func TestABuiltSetIsConfirmedOnlyOnKIFFsWords(t *testing.T) {
	for _, c := range []struct {
		name    string
		preview string
		created bool
	}{
		{"worded", `{"card_title":"Refunds","cards":[{"lines":["a"]},{"lines":["b"]}]}`, true},
		{"no title", `{"cards":[{"lines":["a"]},{"lines":["b"]}]}`, false},
		{"a Card unworded", `{"card_title":"Refunds","cards":[{"lines":["a"]},{"lines":[]}]}`, false},
	} {
		var calls []string
		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			calls = append(calls, r.Method+" "+r.URL.Path)
			w.Header().Set("Content-Type", "application/json")
			switch r.URL.Path {
			case "/v1/me/agent-drafts/preview":
				_, _ = w.Write([]byte(c.preview))
			case "/v1/me/agent-drafts":
				var body map[string]any
				_ = json.NewDecoder(r.Body).Decode(&body)
				if body["agent_id"] != "refunds-x" {
					http.Error(w, "not the built body", http.StatusBadRequest)
					return
				}
				_, _ = w.Write([]byte(`{"id":"drf_1","version":"v1","status":"draft"}`))
			default:
				_, _ = w.Write([]byte(`{"status":"confirmed"}`))
			}
		}))
		id, err := confirmBuilt(context.Background(), &client{Base: srv.URL, HTTP: srv.Client()}, builtFixture("refunds-x"), "refunds-x")
		srv.Close()
		if c.created {
			if err != nil || id != "drf_1" || strings.Join(calls, ",") != "POST /v1/me/agent-drafts/preview,POST /v1/me/agent-drafts,POST /v1/me/agent-drafts/drf_1/confirm" {
				t.Errorf("%s: %q %v %v", c.name, id, err, calls)
			}
		} else if err == nil || len(calls) != 1 {
			t.Errorf("%s: created anyway: %v %v", c.name, err, calls)
		}
	}
}
