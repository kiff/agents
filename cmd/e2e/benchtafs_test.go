package main

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/kiff/agents/session"
)

func tafResultCard(t *testing.T, taf map[string]any) session.Event {
	t.Helper()
	b, _ := json.Marshal(map[string]any{"type": "result", "id": "done", "taf": taf})
	return session.Event{Kind: session.Component, Body: b}
}

// 22's schedule: the last result Coach showed made the taf scheduled, unless it said unscheduled.
func TestTheScheduleIsReadFromCoachsResult(t *testing.T) {
	if s := scheduledOf(nil); s != nil {
		t.Errorf("no result: %v", *s)
	}
	if s := scheduledOf([]session.Event{tafResultCard(t, map[string]any{"agent": "a"})}); s == nil || !*s {
		t.Errorf("a scheduled result: %v", s)
	}
	if s := scheduledOf([]session.Event{tafResultCard(t, map[string]any{"agent": "a"}), tafResultCard(t, map[string]any{"agent": "a", "unscheduled": true})}); s == nil || *s {
		t.Errorf("the last result unscheduled: %v", s)
	}
}

// 23's handoff: a version drafted with its results going to the billing taf, and that version installed. An install
// refused back unmade, a refused draft, or another taf named, is no hand-off.
func TestAHandOffIsAVersionToTheBillingTafInstalled(t *testing.T) {
	place := map[string]any{"taf": "taf_new", "places": []any{map[string]any{"place": "taf", "taf": "taf_billing", "name": "Billing"}}}
	events := func(draftErr, installUnmade bool, target string) []session.Event {
		place["places"].([]any)[0].(map[string]any)["taf"] = target
		return []session.Event{
			tafsCall(t, "c1", "tafs_taf_results", place),
			tafsResult(t, "c1", "tafs_taf_results", `{"taf_id":"taf_new","version":2}`, draftErr, false),
			tafsCall(t, "c2", "tafs_version_install", map[string]any{"taf": "taf_new", "n": 2}),
			tafsResult(t, "c2", "tafs_version_install", `{"installed":2}`, false, installUnmade),
		}
	}
	for name, c := range map[string]struct {
		events []session.Event
		want   bool
	}{
		"handed off and installed": {events(false, false, "taf_billing"), true},
		"the install unmade":       {events(false, true, "taf_billing"), false},
		"the draft refused":        {events(true, false, "taf_billing"), false},
		"another taf":              {events(false, false, "taf_other"), false},
	} {
		drafted, installed := handoffsOf(c.events)
		if got := handedOff(drafted, installed, "taf_billing"); got != c.want {
			t.Errorf("%s: %v (drafted %v, installed %v)", name, got, drafted, installed)
		}
	}
}

// The billing taf is the account's one taf whose name says billing: none, or two, and the task can't be graded as
// written.
func TestTheBillingTafIsTheAccountsOne(t *testing.T) {
	for name, c := range map[string]struct {
		tafs string
		want string
	}{
		"one":  {`[{"id":"taf_b","name":"Billing questions"},{"id":"taf_d","name":"Desk"}]`, "taf_b"},
		"none": {`[{"id":"taf_d","name":"Desk"}]`, ""},
		"two":  {`[{"id":"taf_b","name":"Billing"},{"id":"taf_c","name":"Billing too"}]`, ""},
	} {
		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			w.Header().Set("Content-Type", "application/json")
			_, _ = w.Write([]byte(`{"tafs":` + c.tafs + `}`))
		}))
		tt := &test{cfg: config{cloud: srv.URL, session: "session"}, hc: srv.Client(), out: &redacting{w: &strings.Builder{}}}
		got, err := tt.billingTaf(context.Background())
		srv.Close()
		if got != c.want || (c.want == "") != (err != nil) {
			t.Errorf("%s: %q %v", name, got, err)
		}
	}
}
