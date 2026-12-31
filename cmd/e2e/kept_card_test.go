package main

import (
	"context"
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/kiff/agents/cmd/internal/testaccount"
)

func judgeKept(status string, tools ...string) testaccount.Grant {
	var g testaccount.Grant
	g.ID, g.Status = "grt_judgeOutlook4q2", status
	g.Request.Agent = "agt_judge"
	g.Request.Connector.Provider, g.Request.Connector.Toolkit = "composio", "outlook"
	for _, tl := range tools {
		g.Request.Tools = append(g.Request.Tools, testaccount.GrantTool{Tool: tl, Name: strings.ToLower(tl) + "_k"})
	}
	return g
}

// reads is a catalog's word: the listing and the profile are reads, anything else isn't.
func reads(_ testaccount.Grant, tl testaccount.GrantTool) (bool, error) {
	return tl.Tool == "OUTLOOK_LIST_MESSAGES" || tl.Tool == "OUTLOOK_GET_PROFILE", nil
}

// The judge's Card grants, by their KIFF names, the reads on its connected kept connections, and nothing else: a tool
// its catalog doesn't class a read is left off and fails the step, and so does an app with no connected connection.
func TestTheJudgesCardGrantsItsReadsAlone(t *testing.T) {
	var log strings.Builder
	card, failed := judgeReadsCard("agt_judge", []testaccount.Grant{judgeKept("connected", "OUTLOOK_LIST_MESSAGES", "OUTLOOK_SEND_EMAIL", "OUTLOOK_GET_PROFILE")},
		[]string{"connector:composio:outlook", "connector:composio:googlecalendar"}, reads, &redacting{w: &log})
	if failed != 2 || card == nil {
		t.Fatalf("failed %d, card %v: %s", failed, card, log.String())
	}
	got, _ := json.Marshal(card)
	if string(got) != `{"domain":"gateway","grants":[{"action":"outlook_list_messages_k"},{"action":"outlook_get_profile_k"}],"id":"agt_judge-reads","on_exceed":"owner","subject":"agt_judge"}` {
		t.Fatalf("the Card: %s", got)
	}
	if !strings.Contains(log.String(), "OUTLOOK_SEND_EMAIL: "+errNotARead.Error()) || !strings.Contains(log.String(), "connector:composio:googlecalendar: no connected kept connection") ||
		strings.Contains(log.String(), "grt_judgeOutlook4q2") {
		t.Fatalf("the log: %s", log.String())
	}
	// A connection that waits for its yes brings nothing to the Card, and a catalog that can't be read grants nothing.
	log.Reset()
	if card, failed := judgeReadsCard("agt_judge", []testaccount.Grant{judgeKept("pending", "OUTLOOK_LIST_MESSAGES")}, []string{"connector:composio:outlook"}, reads, &redacting{w: &log}); card != nil || failed != 1 {
		t.Fatalf("a connection waiting for its yes: %v, %d", card, failed)
	}
	unread := func(testaccount.Grant, testaccount.GrantTool) (bool, error) { return false, errors.New("503") }
	if card, failed := judgeReadsCard("agt_judge", []testaccount.Grant{judgeKept("connected", "OUTLOOK_LIST_MESSAGES")}, []string{"connector:composio:outlook"}, unread, &redacting{w: &log}); card != nil || failed != 1 {
		t.Fatalf("a catalog not read: %v, %d", card, failed)
	}
}

// The Card is drafted, confirmed as the account's phone, and read back confirmed: one that reads back otherwise fails
// the step, so the judge is never taken to hold a Card it doesn't.
func TestTheJudgesCardIsConfirmedAndReadBack(t *testing.T) {
	for _, after := range []string{"confirmed", "pending"} {
		var seen []string
		kiff := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			seen = append(seen, r.Method+" "+r.URL.Path)
			switch r.Method + " " + r.URL.Path {
			case "POST /v1/me/agent-drafts/preview":
				_ = json.NewEncoder(w).Encode(map[string]any{"openings_digest": "dg"})
			case "POST /v1/me/agent-drafts":
				var d map[string]any
				_ = json.NewDecoder(r.Body).Decode(&d)
				if d["agent_id"] != "agt_judge" || d["openings_digest"] != "dg" {
					http.Error(w, `{"error":"bad draft"}`, http.StatusBadRequest)
					return
				}
				_ = json.NewEncoder(w).Encode(map[string]any{"id": "drf_judge9", "status": "pending", "version": "v1"})
			case "POST /v1/me/agent-drafts/drf_judge9/confirm":
				_ = json.NewEncoder(w).Encode(map[string]any{"status": "confirmed"})
			case "GET /v1/me/agent-drafts/drf_judge9":
				_ = json.NewEncoder(w).Encode(map[string]any{"id": "drf_judge9", "status": after})
			default:
				http.Error(w, `{"error":"not found"}`, http.StatusNotFound)
			}
		}))
		key, _ := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
		tt := &test{kiff: testaccount.KIFFSession(kiff.URL, "s", "tnt", key, kiff.Client())}
		var log strings.Builder
		err := tt.judgeCard(context.Background(), "agt_judge", []testaccount.Grant{judgeKept("connected", "OUTLOOK_LIST_MESSAGES")},
			[]string{"connector:composio:outlook"}, reads, &redacting{w: &log})
		kiff.Close()
		if strings.Join(seen, ",") != "POST /v1/me/agent-drafts/preview,POST /v1/me/agent-drafts,POST /v1/me/agent-drafts/drf_judge9/confirm,GET /v1/me/agent-drafts/drf_judge9" {
			t.Fatalf("KIFF was asked: %v", seen)
		}
		switch {
		case after == "confirmed" && (err != nil || !strings.Contains(log.String(), "the judge's Card: confirmed by the account's phone, and read back so; it reads by outlook_list_messages_k")):
			t.Fatalf("confirmed: %v: %s", err, log.String())
		case after != "confirmed" && (err == nil || !strings.Contains(err.Error(), `reads back "pending", not confirmed`)):
			t.Fatalf("read back %s: %v", after, err)
		}
		if strings.Contains(log.String(), "drf_judge9") {
			t.Fatalf("the log names the draft: %s", log.String())
		}
	}
}
