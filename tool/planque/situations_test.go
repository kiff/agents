package planque_test

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/kiff/agents/tool/planque"
)

// What matters in one kind of situation is told by the answer that opens it, whole, and by no other: not by the tool's
// description, which every job reads, and not by the same answer where the situation isn't there.
func TestEachSituationIsToldWhereItOpens(t *testing.T) {
	var tools, grant string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch {
		case strings.HasSuffix(r.URL.Path, "/events"):
			w.Write([]byte(`{"events":[{"event":"NEW_ROW"}]}`))
		case strings.HasSuffix(r.URL.Path, "/api/operations"):
			w.Write([]byte(`{"operations":[{"name":"list_orders"}]}`))
		case strings.HasSuffix(r.URL.Path, "/catalog/tools"):
			w.Write([]byte(`{"tools":[` + tools + `]}`))
		case strings.HasSuffix(r.URL.Path, "/catalog"):
			w.Write([]byte(`{"grant":"grt_1","tools":[` + tools + `]}`))
		case strings.HasSuffix(r.URL.Path, "/grants"):
			w.Write([]byte(`{"grants":[{"id":"grt_0"},{"id":"grt_1"` + grant + `}]}`))
		default:
			w.Write([]byte(`{"id":"grt_1","status":"connected"` + grant + `}`))
		}
	}))
	t.Cleanup(srv.Close)
	tl := planque.New(srv.URL, "tnt_1", "k_setup", nil)

	const plain, runs, managed = `{"name":"list_rows","description":"Lists rows."}`,
		`{"name":"make_event","description":"Makes an event.","runs_with":["title"]}`,
		`{"name":"send_note","slug":"NOTES_SEND","description":"Sends a note."}`
	all := map[string]string{"choosing": planque.Choosing, "runs_with": planque.ChoosingRunsWith, "profile": planque.ChoosingProfile,
		"event": planque.PickingAnEvent, "on demand": planque.OnDemand}
	for _, c := range []struct {
		name, tools, grant, ask string
		told                    []string
	}{
		{"a vendor's tools", plain, "", `{"action":"catalog","grant":"grt_1"}`, []string{"choosing"}},
		{"its tools by words", plain, "", `{"action":"catalog","grant":"grt_1","q":"rows"}`, []string{"choosing"}},
		{"one that runs with some of its arguments", runs, "", `{"action":"catalog","grant":"grt_1"}`, []string{"choosing", "runs_with"}},
		{"a managed app's", managed, "", `{"action":"catalog","grant":"grt_1"}`, []string{"choosing", "profile"}},
		{"one tool of a managed app's, by its name", managed, "", `{"action":"catalog","grant":"grt_1","tool":"send_note"}`, []string{"profile"}},
		{"one tool of a vendor's, by its name", plain, "", `{"action":"catalog","grant":"grt_1","tool":"list_rows"}`, nil},
		{"a search that found none", plain, "", `{"action":"catalog","grant":"grt_1","q":"invoices"}`, nil},
		{"tools found across apps", plain, "", `{"action":"search","q":"rows"}`, []string{"choosing"}},
		{"none found across apps", "", "", `{"action":"search","q":"rows"}`, nil},
		{"a key vendor's operations", "", "", `{"action":"describe","api":{"url":"https://a.example/openapi.json"}}`, []string{"choosing"}},
		{"an app's events", "", "", `{"action":"events","grant":"grt_1"}`, []string{"event"}},
		{"an app nobody reviewed", "", `,"on_demand":true`, `{"action":"status","grant":"grt_1"}`, []string{"on demand"}},
		{"any other connection", "", "", `{"action":"status","grant":"grt_1"}`, nil},
		{"a taf's own, one of them reviewed by nobody", "", `,"on_demand":true`, `{"action":"grants","agent":"desk"}`, []string{"on demand"}},
		{"a taf's own, each reviewed", "", "", `{"action":"grants","agent":"desk"}`, nil},
	} {
		tools, grant = c.tools, c.grant
		text, isErr := call(t, tl, c.ask)
		var said struct {
			Choosing, Note string
			Profile        json.RawMessage
		}
		if err := json.Unmarshal([]byte(text), &said); err != nil || isErr {
			t.Fatalf("%s: %v %s", c.name, err, text)
		}
		heard, profile := said.Choosing+said.Note, false
		for what, words := range all {
			want := false
			for _, told := range c.told {
				want = want || told == what
				profile = profile || told == "profile"
			}
			if got := strings.Contains(heard, words); got != want {
				t.Errorf("%s: %q told %v, want %v: %s", c.name, what, got, want, text)
			}
		}
		if (len(said.Profile) > 0) != profile {
			t.Errorf("%s: the profile's shape is there %v, want %v", c.name, len(said.Profile) > 0, profile)
		}
	}
	d := tl.Spec().Description
	for what, words := range all {
		if strings.Contains(d, strings.TrimSpace(words)[:40]) {
			t.Errorf("every job reads what's for one kind of situation: %s", what)
		}
	}
}

// What planque says itself under a field of that name is what's read: ours is never written over it.
func TestWhatPlanqueSaysItselfStays(t *testing.T) {
	const own = "This account's own admin approves each event."
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.Write([]byte(`{"events":[{"event":"NEW_ROW"}],"note":"` + own + `"}`))
	}))
	defer srv.Close()
	tl := planque.New(srv.URL, "tnt_1", "k_setup", srv.Client())
	text, isErr := call(t, tl, `{"action":"events","grant":"grt_1"}`)
	if isErr || !strings.Contains(text, own) || strings.Contains(text, planque.PickingAnEvent) {
		t.Errorf("planque's own note isn't what's read: %s", text)
	}
}

// What those words hold for a person is there: whom a message reaches, what a limit rests on, and what a draft may reach.
func TestWhatIsToldHoldsWhatThePersonSaid(t *testing.T) {
	for _, want := range []string{
		"never from memory", "goes in fixed_arguments, on a path you read", `one you can't fix is said in the rules notice as "in its instructions"`,
		"Where the owner said who alone gets a message, fix it to an address they typed or picked in this chat",
		"every other field that could add somebody (a copy, a hidden copy, a group) empty or left out", "an owner who didn't say that isn't asked",
	} {
		if !strings.Contains(planque.Choosing, want) {
			t.Errorf("choosing a taf's tools lost %q", want)
		}
	}
	for _, want := range []string{"A send, or a draft email or reply, also carries resource {arg, noun, outside: true}", "a draft that doesn't say is counted as reaching outside"} {
		if !strings.Contains(planque.ChoosingProfile, want) {
			t.Errorf("the profile lost %q", want)
		}
	}
	if !strings.Contains(planque.OnDemand, "ask the owner each time (0 a day, held)") {
		t.Error("an app nobody reviewed no longer asks at each change")
	}
}
