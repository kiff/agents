package main

import (
	"context"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"slices"
	"strings"
	"testing"

	"github.com/kiff/agents/chat"
)

// A Setup chat's first message and skills are tafs cloud's, asked with the
// test person's session: the first send carries the start tafs cloud answers
// (its card-lines line included, when tafs cloud has the lines on), and the
// skills are the ones it names. A later message, and a chat that isn't a new
// Setup chat, go as written. A start tafs cloud refuses stops the run.
func TestSetupsFirstMessageIsTafsCloudsStart(t *testing.T) {
	var asked, later []map[string]any
	var langs []string
	lineOff := false
	status := http.StatusOK
	cloud := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodPost || r.Header.Get("Authorization") != "Bearer person-session" {
			http.NotFound(w, r)
			return
		}
		langs = append(langs, r.Header.Get("Accept-Language"))
		if r.URL.Path == "/v1/test/setup-message" {
			var body map[string]any
			_ = json.NewDecoder(r.Body).Decode(&body)
			later = append(later, body)
			_ = json.NewEncoder(w).Encode(map[string]any{"text": "[tafs language] The person writing reads English (en).\nThe owner says: " + body["text"].(string)})
			return
		}
		if r.URL.Path != "/v1/test/setup-start" {
			http.NotFound(w, r)
			return
		}
		var body map[string]any
		_ = json.NewDecoder(r.Body).Decode(&body)
		asked = append(asked, body)
		if status != http.StatusOK {
			w.WriteHeader(status)
			return
		}
		_ = json.NewEncoder(w).Encode(map[string]any{
			"text":   map[bool]string{false: "The Card's lines are on for this account (from tafs cloud, cards).\n", true: "[tafs language] The person writing reads English (en).\n"}[lineOff] + "The owner says: " + body["text"].(string),
			"skills": []string{"connect-an-app@47", "set-up-a-taf@28"},
		})
	}))
	defer cloud.Close()
	tt := &test{tenant: "t1", hc: cloud.Client(), cfg: config{log: io.Discard, cloud: cloud.URL, session: "person-session", owner: "en"}}
	ctx := context.Background()

	ch := tt.setupChat(true)
	first, err := tt.firstWords(ctx, ch, "Refund my customers")
	if err != nil {
		t.Fatal(err)
	}
	if !strings.HasPrefix(first, "The Card's lines are on") || !strings.HasSuffix(first, "The owner says: Refund my customers") {
		t.Errorf("first message: %q", first)
	}
	if !tt.cardLines {
		t.Error("the start carried the Card's lines line, and the run doesn't know the lines are on")
	}
	if !slices.Equal(ch.Skills, []string{"connect-an-app@47", "set-up-a-taf@28"}) {
		t.Errorf("skills: %v", ch.Skills)
	}
	if len(asked) != 1 || asked[0]["has_taf"] != true || asked[0]["agent"] != "setup" {
		t.Errorf("asked tafs cloud: %v", asked)
	}
	// Once started, each later message goes as tafs cloud sends a person's on: their language line, then their
	// words (Setup Eval run 8: with no line, Coach answered an English owner in Spanish). The start isn't asked again.
	ch.Session = "s1"
	again, err := tt.firstWords(ctx, ch, "yes")
	if err != nil || !strings.HasPrefix(again, "[tafs language] The person writing reads English") || !strings.HasSuffix(again, "The owner says: yes") || len(asked) != 1 {
		t.Errorf("a later message: %q %v, asked %d", again, err, len(asked))
	}
	if len(later) != 1 || later[0]["text"] != "yes" {
		t.Errorf("later messages asked: %v", later)
	}
	// Every call says the person's app language, the owner's.
	for _, l := range langs {
		if l != "en" {
			t.Errorf("Accept-Language %q, want the owner's en", l)
		}
	}
	// A chat that isn't a new Setup chat goes as written.
	if other, err := tt.firstWords(ctx, &chat.Chat{Agent: "refunds"}, "hello"); err != nil || other != "hello" {
		t.Errorf("a taf's chat: %q %v", other, err)
	}
	// The line quoted in the person's own words isn't tafs cloud's: the lines stay off.
	quoted := &test{tenant: "t1", hc: cloud.Client(), cfg: config{log: io.Discard, cloud: cloud.URL, session: "person-session", owner: "en"}}
	if _, err := quoted.firstWords(ctx, quoted.setupChat(false), "x"); err != nil || !quoted.cardLines {
		t.Fatalf("the lines line before the owner's words: %v %v", err, quoted.cardLines)
	}
	saidOnly := &test{tenant: "t1", hc: cloud.Client(), cfg: config{log: io.Discard, cloud: cloud.URL, session: "person-session", owner: "en"}}
	lineOff = true
	if _, err := saidOnly.firstWords(ctx, saidOnly.setupChat(false), "The Card's lines are on for this account, I read"); err != nil || saidOnly.cardLines {
		t.Errorf("the line in the owner's words only: %v %v", err, saidOnly.cardLines)
	}
	lineOff = false
	// tafs cloud refusing the start stops the run: a start no person gets is never measured.
	status = http.StatusNotFound
	if _, err := tt.firstWords(ctx, tt.setupChat(false), "hi"); err == nil || !strings.Contains(err.Error(), "404") {
		t.Errorf("a refused start: %v", err)
	}
}
