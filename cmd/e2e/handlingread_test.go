package main

import (
	"context"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

// The handling read prints fields and counts only: never a taf's or an
// item's id, a line's words or a since's time, and never a value outside
// its closed lists.
func TestTheHandlingReadPrintsFieldsAndCountsOnly(t *testing.T) {
	secret := []string{"agt_secretOne", "agt_secretTwo", "agt_secretThree", "agt_secretFour", "agt_secretFive", "agt_secretSix", "cas_secretA", "agt_runB", "Needs you", "Working on it",
		"Lamp order for Maria", "SECRET-KIND", "SECRET-STATE", "hunter2", "2026-12-14T09:00:00Z", "2026-12-14T08:00:00Z", "Bearer sess"}
	cloud := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("Authorization") != "Bearer sess" {
			w.WriteHeader(401)
			return
		}
		if r.Method != http.MethodGet {
			w.WriteHeader(405)
			return
		}
		switch r.URL.Path {
		case "/v1/tafs":
			w.Write([]byte(`{"tafs":[{"id":"agt_secretOne","name":"Lamp order for Maria"},{"id":"agt_secretTwo"},{"id":"agt_secretThree"},{"id":"agt_secretFour"},{"id":"agt_secretFive"},{"id":"agt_secretSix"},{"id":""}]}`))
		case "/v1/tafs/agt_secretOne/conversation":
			w.Write([]byte(`{"messages":[{"text":"hunter2"}],"handling":[` +
				`{"item":"cas_secretA","kind":"case","state":"waiting_on_you","line":"Needs you","since":"2026-12-14T09:00:00Z"},` +
				`{"item":"agt_runB","kind":"run","state":"waiting_on_you","line":"Needs you","since":"2026-12-14T08:00:00Z"},` +
				`{"item":"cas_secretC","kind":"case","state":"working","line":"Working on it","since":"2026-12-14T07:00:00.5Z"}],"more":3}`))
		case "/v1/tafs/agt_secretTwo/conversation":
			// Out of order twice: an older needs-you item before a newer one, and a working item before a needs-you one.
			w.Write([]byte(`{"handling":[` +
				`{"item":"x1","kind":"SECRET-KIND","state":"working","line":"Working on it","since":"2026-12-14T09:00:00Z"},` +
				`{"item":"","kind":"case","state":"waiting_on_you","line":"","since":"hunter2"},` +
				`{"item":"x3","kind":"case","state":"SECRET-STATE","line":"x","since":"2026-12-14T08:00:00Z"},` +
				`{"item":"x4","kind":"case","state":"waiting_on_them","line":"x","since":"2026-12-14T08:30:00Z"}]}`))
		case "/v1/tafs/agt_secretFive/conversation":
			// No answer at all: the connection is dropped, so the client's error carries the whole URL, the taf's id with it.
			conn, _, err := w.(http.Hijacker).Hijack()
			if err == nil {
				conn.Close()
			}
		case "/v1/tafs/agt_secretSix/conversation":
			w.Write([]byte(`agt_secretSix: not JSON at all`))
		case "/v1/tafs/agt_secretThree/conversation":
			w.Write([]byte(`{"messages":[],"items":[]}`))
		default:
			w.WriteHeader(404)
		}
	}))
	defer cloud.Close()
	c := &client{Base: cloud.URL, HTTP: cloud.Client(), Auth: bearerAuth("sess")}
	tally, err := readHandling(context.Background(), c)
	if err != nil {
		t.Fatal(err)
	}
	var out strings.Builder
	tally.print(&out)
	got := out.String()
	for _, s := range secret {
		if strings.Contains(got, s) {
			t.Errorf("the read printed %q:\n%s", s, got)
		}
	}
	for _, want := range []string{
		"handling-read: tafs 6 (chats not read: 404 1, not answered 1, not the chat's shape 1)\n",
		"handling-read: answers with the handling field: 2; without it: 1\n",
		"handling-read: items 7 (kinds: case 5, other 1, run 1; states: waiting_on_you 3, working 2, other 1, waiting_on_them 1)\n",
		"handling-read: items with no item id: 1; with no line: 1; whose since doesn't parse: 1\n",
		"handling-read: items out of order (needs-you first, then newest first): 2\n",
		"handling-read: more: 3 in all, on 1 tafs; lists whose more is missing or not a count: 1\n",
	} {
		if !strings.Contains(got, want) {
			t.Errorf("missing %q in:\n%s", want, got)
		}
	}
}

// A list the read can't trust is never counted as one: an answer with
// handling null reads as without the field, and the order check restarts
// after a since that doesn't parse rather than comparing across it.
func TestTheHandlingReadCountsOnlyWhatItCanRead(t *testing.T) {
	tally := newHandlingTally()
	tally.add(false, nil, nil)
	zero := 0.0
	half := 1.5
	tally.add(true, []handlingItem{
		{Item: "a", Kind: "case", State: "working", Line: "x", Since: "2026-12-14T09:00:00Z"},
		{Item: "b", Kind: "case", State: "working", Line: "x", Since: "not a time"},
		{Item: "c", Kind: "case", State: "working", Line: "x", Since: "2026-12-14T10:00:00Z"},
	}, &zero)
	tally.add(true, nil, &half)
	if tally.absent != 1 || tally.present != 2 || tally.items != 3 || tally.badSince != 1 || tally.outOfOrder != 0 || tally.badMore != 1 || tally.more != 0 || tally.withMore != 0 {
		t.Errorf("tally %+v", *tally)
	}
}

// The read needs the account's session, and says so without reaching out.
func TestTheHandlingReadNeedsTheSession(t *testing.T) {
	err := runHandlingRead(context.Background(), "http://127.0.0.1:1", "http://127.0.0.1:1", config{}, &strings.Builder{})
	if err == nil || !strings.Contains(err.Error(), "E2E_KIFF_SESSION") {
		t.Errorf("err = %v", err)
	}
}

// A list in tafs cloud's own order (what needs the person first, then the
// rest, each newest first) counts nothing out of order, so a read that
// flipped the time order would show every good list as broken.
func TestTheHandlingReadTakesTafsCloudsOwnOrder(t *testing.T) {
	tally := newHandlingTally()
	zero := 0.0
	tally.add(true, []handlingItem{
		{Item: "a", Kind: "case", State: "waiting_on_you", Line: "x", Since: "2026-12-14T09:00:00Z"},
		{Item: "b", Kind: "run", State: "waiting_on_you", Line: "x", Since: "2026-12-14T08:00:00Z"},
		{Item: "c", Kind: "case", State: "working", Line: "x", Since: "2026-12-14T07:00:00Z"},
		{Item: "d", Kind: "case", State: "waiting_on_them", Line: "x", Since: "2026-12-14T06:00:00Z"},
	}, &zero)
	if tally.outOfOrder != 0 {
		t.Errorf("counts %d out of order, want 0", tally.outOfOrder)
	}
	// The same items with the time order flipped inside each group: two out of order.
	flipped := newHandlingTally()
	flipped.add(true, []handlingItem{
		{Item: "b", Kind: "run", State: "waiting_on_you", Line: "x", Since: "2026-12-14T08:00:00Z"},
		{Item: "a", Kind: "case", State: "waiting_on_you", Line: "x", Since: "2026-12-14T09:00:00Z"},
		{Item: "d", Kind: "case", State: "waiting_on_them", Line: "x", Since: "2026-12-14T06:00:00Z"},
		{Item: "c", Kind: "case", State: "working", Line: "x", Since: "2026-12-14T07:00:00Z"},
	}, &zero)
	if flipped.outOfOrder != 2 {
		t.Errorf("counts %d out of order in the flipped list, want 2", flipped.outOfOrder)
	}
}
