package main

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
)

// twoLists is one account as tafs cloud lists its tafs and as KIFF lists its agents.
type twoLists struct {
	order  []string          // taf ids, as listed
	agent  map[string]string // taf id to its KIFF agent
	timed  map[string]bool   // taf ids with a timetable
	works  map[string]bool   // agents KIFF hasn't archived
	setup  string
	halves map[string]int  // taf ids whose Delete says "not done" this many times first
	stuck  map[string]bool // taf ids that say done and stay listed
	calls  []string        // each Delete asked for
}

func (l *twoLists) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	id, one := strings.CutPrefix(r.URL.Path, "/v1/tafs/")
	switch {
	case r.Method == http.MethodGet && r.URL.Path == "/v1/tafs":
		tafs := []map[string]any{}
		for _, id := range l.order {
			t := map[string]any{"id": id, "kiff_agent": l.agent[id], "next_run": nil}
			if l.timed[id] {
				t["next_run"] = "2026-12-27T08:00:00Z"
			}
			tafs = append(tafs, t)
		}
		_ = json.NewEncoder(w).Encode(map[string]any{"tafs": tafs})
	case r.Method == http.MethodDelete && one:
		if r.Header.Get("Signed") == "" {
			http.Error(w, `{"code":"signature_required"}`, http.StatusForbidden)
			return
		}
		l.calls = append(l.calls, id)
		if l.halves[id] > 0 {
			l.halves[id]--
			_ = json.NewEncoder(w).Encode(map[string]any{"done": false, "failed": []string{"connections"}})
			return
		}
		if !l.stuck[id] {
			l.order = slices.DeleteFunc(l.order, func(o string) bool { return o == id })
		}
		delete(l.works, l.agent[id])
		_ = json.NewEncoder(w).Encode(map[string]any{"done": true})
	case r.Method == http.MethodGet && r.URL.Path == "/v1/me/access":
		_ = json.NewEncoder(w).Encode(map[string]any{"agents": l.works, "setup_agent": l.setup})
	case r.Method == http.MethodPost && strings.HasSuffix(r.URL.Path, "/archive"):
		delete(l.works, strings.TrimSuffix(strings.TrimPrefix(r.URL.Path, "/v1/me/agents/"), "/archive"))
		fmt.Fprint(w, `{}`)
	default:
		http.NotFound(w, r)
	}
}

func (l *twoLists) clients(t *testing.T) (plain, sealed *client) {
	t.Helper()
	srv := httptest.NewServer(l)
	t.Cleanup(srv.Close)
	return &client{Base: srv.URL, HTTP: srv.Client()},
		&client{Base: srv.URL, HTTP: srv.Client(), Auth: func(r *http.Request, _ []byte) { r.Header.Set("Signed", "yes") }}
}

// One of each: Coach, a taf at work, one that names no agent, one archived with a timetable, and three archived.
func anAccount() *twoLists {
	return &twoLists{
		order: []string{"coach", "work", "nameless", "timed", "old1", "old2", "old3"},
		agent: map[string]string{"coach": "agt_coach", "work": "agt_work", "timed": "agt_timed", "old1": "agt_1", "old2": "agt_2", "old3": "agt_3"},
		timed: map[string]bool{"timed": true}, works: map[string]bool{"agt_coach": true, "agt_work": true}, setup: "agt_coach",
		halves: map[string]int{}, stuck: map[string]bool{},
	}
}

func TestOnlyTafsThatKIFFArchivedAreRemoved(t *testing.T) {
	l := anAccount()
	plain, sealed := l.clients(t)
	var out bytes.Buffer
	if err := finishedTafs(context.Background(), plain, sealed, plain, 2, &out); err != nil {
		t.Fatal(err)
	}
	if want := []string{"coach", "work", "nameless", "timed", "old3"}; !slices.Equal(l.order, want) || !slices.Equal(l.calls, []string{"old1", "old2"}) {
		t.Fatalf("listed after %v, asked to delete %v", l.order, l.calls)
	}
	if err := finishedTafs(context.Background(), plain, sealed, plain, 100, &out); err != nil {
		t.Fatal(err)
	}
	if want := []string{"coach", "work", "nameless", "timed"}; !slices.Equal(l.order, want) || !l.works["agt_work"] {
		t.Fatalf("listed after %v, at work %v", l.order, l.works)
	}
	for _, id := range []string{"agt_", "old1", "coach"} {
		if strings.Contains(out.String(), id) {
			t.Errorf("the public log names %q: %s", id, out.String())
		}
	}
}

func TestTheRemovalStopsAtTheFirstThatIsntWhole(t *testing.T) {
	l := anAccount()
	l.halves["old1"], l.halves["old2"] = tafRemoveCalls-1, tafRemoveCalls
	plain, sealed := l.clients(t)
	err := finishedTafs(context.Background(), plain, sealed, plain, 100, &bytes.Buffer{})
	if err == nil || !strings.Contains(err.Error(), "stopped after 1") || slices.Contains(l.calls, "old3") {
		t.Fatalf("%v, asked to delete %v", err, l.calls)
	}
	l = anAccount()
	l.stuck["old1"] = true
	plain, sealed = l.clients(t)
	if err := finishedTafs(context.Background(), plain, sealed, plain, 1, &bytes.Buffer{}); err == nil {
		t.Fatal("a taf that was removed and is still listed passed")
	}
}

// KIFF's list is what says that a taf is finished, so one that isn't whole removes nothing.
func TestAListOfKIFFsWithoutCoachRemovesNothing(t *testing.T) {
	for _, change := range []func(*twoLists){
		func(l *twoLists) { l.setup = "" },
		func(l *twoLists) { l.works = map[string]bool{} },
	} {
		l := anAccount()
		change(l)
		plain, sealed := l.clients(t)
		if err := finishedTafs(context.Background(), plain, sealed, plain, 100, &bytes.Buffer{}); err == nil || len(l.calls) > 0 {
			t.Fatalf("%v, asked to delete %v", err, l.calls)
		}
	}
}

// A run's own taf leaves both lists, whichever of them had it, and "taken away" is said only once both say so.
func TestARunsOwnTafLeavesBothLists(t *testing.T) {
	l := anAccount()
	plain, sealed := l.clients(t)
	if err := takeTafAway(context.Background(), plain, sealed, plain, "agt_work"); err != nil {
		t.Fatal(err)
	}
	if slices.Contains(l.order, "work") || l.works["agt_work"] || len(l.order) != 6 {
		t.Fatalf("listed %v, at work %v", l.order, l.works)
	}
	l.works["agt_unmade"] = true // drafted and never handed over
	if err := takeTafAway(context.Background(), plain, sealed, plain, "agt_unmade"); err != nil || l.works["agt_unmade"] {
		t.Fatalf("%v, at work %v", err, l.works)
	}
	l.stuck["old1"] = true
	if err := takeTafAway(context.Background(), plain, sealed, plain, "agt_1"); err == nil {
		t.Fatal("a taf still in tafs cloud's list was said to be taken away")
	}
}

// By hand, on the test stack alone, in the test account's group, with no model key.
func TestTheFinishedTafsOneOffRunsAlone(t *testing.T) {
	b, err := os.ReadFile(filepath.Join("..", "..", ".github", "workflows", "e2e-finished-tafs.yml"))
	if err != nil {
		t.Fatal(err)
	}
	s := string(b)
	for _, must := range []string{"workflow_dispatch:", "group: test-account-2", "queue: max", "environment: test", "E2E_STACK: test", "github.ref == 'refs/heads/main'",
		"MOST: ${{ inputs.most }}", `go run ./cmd/e2e -finished-tafs "$MOST"`} {
		if !strings.Contains(s, must) {
			t.Errorf("e2e-finished-tafs.yml lacks %q", must)
		}
	}
	for _, never := range []string{"schedule:", "ANTHROPIC_API_KEY", "cancel-in-progress: true", "secrets.E2E_", "-finished-tafs ${{"} {
		if strings.Contains(s, never) {
			t.Errorf("e2e-finished-tafs.yml has %q", never)
		}
	}
	if err := runFinishedTafs(context.Background(), func(string) string { return "" }, 1, nil); err == nil || !strings.Contains(err.Error(), "test stack alone") {
		t.Errorf("without E2E_STACK=test: %v", err)
	}
}
